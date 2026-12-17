package handler

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

func payDebtCarry(amount float64) models.Credit {
	return models.Credit{Amount: -amount, Balance: -amount, Reference: models.DebtCarryReferenceBase, GrantedAt: time.Now()}
}

func TestSystemSubscriptionLevelResetKeepsDebt(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "reset-keeps-debt", models.CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] legacy subscription", ExpiresAt: integrationTestFutureTime(2, 0)},
		payDebtCarry(30),
	})

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-DEBT-1","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("system subscription fulfillment: got %d %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 2 {
		t.Fatalf("level = %d, want 2", updated.Level)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 80) {
		t.Fatalf("subscription balance = %.6f, want only the new 80", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, -30) {
		t.Fatalf("PAYG balance = %.6f, want the -30 debt kept", got)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 50) {
		t.Fatalf("total balance = %.6f, want 50", got)
	}

	var outbox models.NotificationOutbox
	if err := env.db.Where("event_type = ? AND event_key = ?",
		models.NotificationEventTypeSubscriptionLevelReset,
		fmt.Sprintf("subscription-level-reset:%d:ORDER-DEBT-1", child.ID),
	).First(&outbox).Error; err != nil {
		t.Fatalf("load reset notification outbox: %v", err)
	}
	var event subscriptionLevelResetEvent
	if err := json.Unmarshal([]byte(outbox.Payload), &event); err != nil {
		t.Fatalf("decode reset event: %v", err)
	}
	if !floatEquals(event.BeforeTotal, 70) || !floatEquals(event.ClearedTotal, 100) || !floatEquals(event.AfterTotal, 50) {
		t.Fatalf("reset event before/cleared/after = %.2f/%.2f/%.2f, want 70/100/50",
			event.BeforeTotal, event.ClearedTotal, event.AfterTotal)
	}
}

func TestRootProfileResetKeepsDebt(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "profile-reset-keeps-debt", models.CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] old profile", ExpiresAt: integrationTestFutureTime(2, 0)},
		payDebtCarry(30),
	})

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":20,"PlanType":"payg","ProfileReset":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile reset: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 0) {
		t.Fatalf("subscription balance = %.6f, want the old profile cleared", got)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, -10) {
		t.Fatalf("total balance = %.6f, want the 20 grant to repay the 30 debt", got)
	}
}

func TestDropSubscriptionCreditsKeepsDebt(t *testing.T) {
	kept := dropSubscriptionCredits(models.CreditBalance{
		{Amount: 50, Balance: 50, Reference: "[SUB] plan"},
		{Amount: -20, Balance: -20, Reference: "[SUB] " + models.DebtCarryReferenceBase},
		{Amount: 10, Balance: 10, Reference: "manual credit"},
	})
	if len(kept) != 2 || !floatEquals(models.CalculateBalance(kept), -10) {
		t.Fatalf("expected the subscription debt and the PAYG credit to remain, got %#v", kept)
	}
}

// newLevelBoundaryFamily seeds a non-owner parent that already moved to Level
// 20 with Gear 0, and a sub-user still on the old Level 1 with Gear 1.
func newLevelBoundaryFamily(t *testing.T, env *handlerTestEnv, name string, parentBalance, childBalance float64) (*models.User, *models.User) {
	t.Helper()
	conf.XAPIFee = 0
	parent := env.createUser(t, testUserSeed{
		name:          name + "-parent",
		email:         name + "-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         20,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: parentBalance, Balance: parentBalance, Reference: "parent", ExpiresAt: integrationTestFutureTime(8, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	parent.Gear = 0
	if err := env.p.user.UpdateUser(parent); err != nil {
		t.Fatalf("persist parent gear: %v", err)
	}
	env.cacheUser(parent)
	child := env.createUser(t, testUserSeed{
		name:          name + "-child",
		email:         name + "-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{{Amount: childBalance, Balance: childBalance, Reference: "child-old-level", ExpiresAt: integrationTestFutureTime(4, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(child)
	return parent, child
}

func TestSubUserFollowingParentLevelClearsBalanceAndGear(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, child := newLevelBoundaryFamily(t, env, "follow-level", 100, 100)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"Alias":"moved"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("parent update: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 20 || updated.Gear != 0 {
		t.Fatalf("child level/gear = %d/%d, want 20/0", updated.Level, updated.Gear)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 0) {
		t.Fatalf("child balance = %.6f, want the old-Level balance cleared", got)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("parent balance = %.6f, want unchanged 100", got)
	}
}

func TestSubUserOnAnotherLevelCannotReturnBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, child := newLevelBoundaryFamily(t, env, "no-return", 100, 100)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":-50}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "different Level") {
		t.Fatalf("reclaim across Levels: got %d %s, want 403", rec.Code, rec.Body.String())
	}
	unchanged := env.mustGetUser(t, child.ID)
	if unchanged.Level != 1 || !floatEquals(models.CalculateBalance(unchanged.CreditBalance), 100) {
		t.Fatalf("child changed on a rejected reclaim: level %d balance %.6f", unchanged.Level, models.CalculateBalance(unchanged.CreditBalance))
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("parent balance = %.6f, want unchanged 100", got)
	}
}

func TestSubUserGrantAcrossLevelStartsFromCleanBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, child := newLevelBoundaryFamily(t, env, "grant-across", 100, 100)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":10}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("grant across Levels: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 20 || updated.Gear != 0 {
		t.Fatalf("child level/gear = %d/%d, want 20/0", updated.Level, updated.Gear)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 10) {
		t.Fatalf("child balance = %.6f, want only the new 10", got)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 90) {
		t.Fatalf("parent balance = %.6f, want 90", got)
	}
}

func TestDelUserAcrossLevelDoesNotReturnPositiveBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, child := newLevelBoundaryFamily(t, env, "delete-across", 500, 5000)
	conf.XAPIFee = 10

	rec := env.performDelete(t, parent.SecretKey, child.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete across Levels: got %d %s", rec.Code, rec.Body.String())
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 490) {
		t.Fatalf("parent balance = %.6f, want 490 (fee only, no balance returned)", got)
	}
	if _, err := env.p.user.Get(child.ID); err == nil {
		t.Fatalf("expected the child to be deleted")
	}
}

func TestDelUserSettlesDebtOfLowTPDSubUser(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, child := newLevelBoundaryFamily(t, env, "delete-low-tpd", 500, 0)
	conf.XAPIFee = 10
	// Lowering the child's TPD before deleting it must not waive its debt.
	child.Level = parent.Level
	child.TPD = conf.TPDThreshold
	child.CreditBalance = models.CreditBalance{
		{Amount: 50, Balance: 50, Reference: "child", ExpiresAt: integrationTestFutureTime(4, 0)},
		payDebtCarry(30),
	}
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("persist low-TPD child: %v", err)
	}
	env.cacheUser(child)

	rec := env.performDelete(t, parent.SecretKey, child.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete low-TPD child: got %d %s", rec.Code, rec.Body.String())
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 460) {
		t.Fatalf("parent balance = %.6f, want 460 (debt and fee charged, positive balance kept back)", got)
	}
}

func TestBatchCreditSkipsSubUsersOnAnotherLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent, stale := newLevelBoundaryFamily(t, env, "batch-across", 100, 100)
	current := env.createUser(t, testUserSeed{
		name:      "batch-across-current",
		email:     "batch-across-current@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     1,
		level:     20,
		factor:    1,
		tpd:       1000,
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	current.Gear = 0
	if err := env.p.user.UpdateUser(current); err != nil {
		t.Fatalf("persist current child gear: %v", err)
	}
	env.cacheUser(current)

	decode := func(body []byte) map[uint]string {
		var response batchCreditResponse
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatalf("decode batch response: %v", err)
		}
		statuses := make(map[uint]string, len(response.Results))
		for _, result := range response.Results {
			statuses[result.ID] = result.Status
		}
		return statuses
	}

	grant := env.performBatchCredit(t, parent.SecretKey, fmt.Sprintf(`{"CreditGranted":10,"IDs":[%d,%d],"Order":"id_asc"}`, stale.ID, current.ID))
	if grant.Code != http.StatusOK {
		t.Fatalf("batch grant: got %d %s", grant.Code, grant.Body.String())
	}
	statuses := decode(grant.Body.Bytes())
	if statuses[stale.ID] != "skipped_level_mismatch" || statuses[current.ID] != "applied" {
		t.Fatalf("unexpected batch grant statuses: %v", statuses)
	}

	reclaim := env.performBatchCredit(t, parent.SecretKey, fmt.Sprintf(`{"CreditGranted":-50,"IDs":[%d],"Order":"id_asc"}`, stale.ID))
	if reclaim.Code != http.StatusOK {
		t.Fatalf("batch reclaim: got %d %s", reclaim.Code, reclaim.Body.String())
	}
	if status := decode(reclaim.Body.Bytes())[stale.ID]; status != "skipped_level_mismatch" {
		t.Fatalf("batch reclaim status = %q, want skipped_level_mismatch", status)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, stale.ID).CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("stale child balance = %.6f, want untouched 100", got)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 90) {
		t.Fatalf("parent balance = %.6f, want 90 after funding only the current child", got)
	}
}

func TestSubUserGearNeverOutranksParent(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent := env.createUser(t, testUserSeed{
		name:          "gear-parent",
		email:         "gear-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(8, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	parent.Gear = 0
	if err := env.p.user.UpdateUser(parent); err != nil {
		t.Fatalf("persist parent gear: %v", err)
	}
	env.cacheUser(parent)
	child := env.createUser(t, testUserSeed{
		name:      "gear-child",
		email:     "gear-child@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":10}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("parent grant on the same Level: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if updated.Gear != 0 {
		t.Fatalf("child gear = %d, want it capped at the parent's 0", updated.Gear)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 10) {
		t.Fatalf("child balance = %.6f, want 10", got)
	}
}

func TestSubUserRatesInheritedFromParentRescaleBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent := env.createUser(t, testUserSeed{
		name:          "rates-parent",
		email:         "rates-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         2,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         2,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(8, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	newChild := func(name string, credits models.CreditBalance) *models.User {
		child := env.createUser(t, testUserSeed{
			name:          name,
			email:         name + "@example.com",
			pid:           parent.ID,
			oid:           1,
			dna:           fmt.Sprintf(".1.%d.", parent.ID),
			rates:         1,
			level:         1,
			gear:          1,
			factor:        1,
			tpd:           1000,
			creditBalance: credits,
			updatedAt:     time.Now().Add(-5 * time.Minute),
		})
		env.cacheUser(child)
		return child
	}
	funded := newChild("rates-funded", models.CreditBalance{{Amount: 100, Balance: 100, Reference: "child", ExpiresAt: integrationTestFutureTime(4, 0)}})
	indebted := newChild("rates-indebted", models.CreditBalance{payDebtCarry(30)})

	for _, tc := range []struct {
		child *models.User
		want  float64
	}{{funded, 200}, {indebted, -60}} {
		rec := env.performUpdate(t, parent.SecretKey, tc.child.ID, `{"Alias":"rates-follow"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("parent update: got %d %s", rec.Code, rec.Body.String())
		}
		updated := env.mustGetUser(t, tc.child.ID)
		if !floatEquals(updated.Rates, 2) {
			t.Fatalf("child rates = %.2f, want the parent's 2", updated.Rates)
		}
		if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, tc.want) {
			t.Fatalf("child balance = %.6f, want %.2f after rescaling to the parent's Rates", got, tc.want)
		}
	}
}

func TestAddUserInheritsRoutingFromLockedParent(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	conf.UserMinBalance = 0
	parent := env.createUser(t, testUserSeed{
		name:          "lockedrouteparent",
		email:         "lockedrouteparent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 3000, Balance: 3000, Reference: "parent", ExpiresAt: integrationTestFutureTime(3, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)

	// Billing on another instance is already ahead of this instance's cache.
	latest := cloneUserState(parent)
	latest.CreditBalance = models.UpdateBalance(latest.CreditBalance, -25, "Deduction")
	latest.CreditUsed, latest.Requests = 25, 3
	env.mustUpdateRedisUser(t, latest)

	// A package switch commits while the request waits for the parent lock.
	oldHook := addUserLockedParentHook
	addUserLockedParentHook = func(lockedParent *models.User) {
		if lockedParent == nil || lockedParent.ID != parent.ID {
			return
		}
		lockedParent.Level = 20
		lockedParent.Gear = 0
		lockedParent.Factor = 2
		lockedParent.Rates = 1.5
		lockedParent.Role = 3
		lockedParent.DailyLimit = 200
		lockedParent.UserLimit = 64
		lockedParent.RPM, lockedParent.RPH, lockedParent.RPD = 10, 20, 30
		lockedParent.TPM, lockedParent.TPH = 1000, 2000
		lockedParent.AllowIPs = models.AllowSet{"127.0.0.1": {}}
		lockedParent.ModelLimits = models.ModelLimits{"gpt-*": {RPM: 5}}
		lockedParent.AllowLevels = models.LevelSet{20: struct{}{}}
		lockedParent.LevelMapper = models.LevelMapper{"*": 20}
	}
	defer func() {
		addUserLockedParentHook = oldHook
	}()

	rec := env.performAdd(t, parent.SecretKey, `{"Name":"lockedroutechild","Email":"lockedroutechild@example.com","Rates":1,"UserLimit":72,"RPM":7,"RPH":100,"CreditGranted":100}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("add user: got %d %s", rec.Code, rec.Body.String())
	}
	got := env.mustGetCachedUser(t, parent.ID)
	if got.CreditUsed != 25 || got.Requests != 3 || models.CalculateBalance(got.CreditBalance) != 2875 {
		t.Errorf("parent lost usage during creation: used=%v requests=%d balance=%v", got.CreditUsed, got.Requests, models.CalculateBalance(got.CreditBalance))
	}
	child, err := env.p.user.GetByName("lockedroutechild")
	if err != nil {
		t.Fatalf("load created child: %v", err)
	}
	if child.Level != 20 || child.Gear != 0 || !floatEquals(child.Factor, 2) || child.LevelMapper["*"] != 20 {
		t.Fatalf("child level/gear/factor/mapper = %d/%d/%.2f/%v, want the locked parent's 20/0/2/*=20",
			child.Level, child.Gear, child.Factor, child.LevelMapper)
	}
	if _, ok := child.AllowLevels[20]; !ok || len(child.AllowLevels) != 1 {
		t.Fatalf("child AllowLevels = %v, want only 20", child.AllowLevels)
	}
	var response struct{ User struct{ Updates models.User } }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for source, got := range map[string]*models.User{"database": child, "response": &response.User.Updates} {
		if got.Level != 20 || got.Gear != 0 || got.Role != 3 || got.Rates != 1.5 || got.DailyLimit != 200 {
			t.Errorf("%s used stale routing or price: level=%d gear=%d role=%d rates=%v daily=%v", source, got.Level, got.Gear, got.Role, got.Rates, got.DailyLimit)
		}
		if got.UserLimit != 64 || got.RPM != 7 || got.RPH != 20 || got.RPD != 30 || got.TPM != 1000 || got.TPH != 2000 {
			t.Errorf("%s limits = %d/%d/%d/%d/%d/%d", source, got.UserLimit, got.RPM, got.RPH, got.RPD, got.TPM, got.TPH)
		}
		if _, ok := got.AllowIPs["127.0.0.1"]; !ok || len(got.AllowIPs) != 1 || got.ModelLimits["gpt-*"].RPM != 5 {
			t.Errorf("%s used stale ACLs: ips=%v limits=%v", source, got.AllowIPs, got.ModelLimits)
		}
	}
}

func TestOrderCannotMoveSubUserOffParentLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	root := cacheRootForAuthenticatedUpdate(t, env)
	parent := env.createUser(t, testUserSeed{
		name:          "plan-parent",
		email:         "plan-parent@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(8, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	sub := env.createUser(t, testUserSeed{
		name:          "plan-sub",
		email:         "plan-sub@example.com",
		pid:           parent.ID,
		oid:           root.ID,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "sub", ExpiresAt: integrationTestFutureTime(4, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(sub)

	for name, body := range map[string]string{
		"subscription": `{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-SUB-OFF","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`,
		"payg policy":  `{"CreditGranted":80,"PlanType":"payg","Level":2,"ReferralOrderRef":"ORDER-PAYG-OFF"}`,
	} {
		rec := env.performUpdate(t, root.SecretKey, sub.ID, body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "follow the parent") {
			t.Fatalf("%s order moving a sub-user off its Level: got %d %s, want 409", name, rec.Code, rec.Body.String())
		}
		unchanged := env.mustGetUser(t, sub.ID)
		if unchanged.Level != 1 || !floatEquals(models.CalculateBalance(unchanged.CreditBalance), 50) {
			t.Fatalf("%s: rejected order changed the sub-user to level %d balance %.6f", name, unchanged.Level, models.CalculateBalance(unchanged.CreditBalance))
		}
	}

	// Same-Level renewals stay allowed, and so do admin edits without an order.
	renew := env.performUpdate(t, root.SecretKey, sub.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":1,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-SUB-SAME","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if renew.Code != http.StatusOK {
		t.Fatalf("same-Level renewal for a sub-user: got %d %s", renew.Code, renew.Body.String())
	}
	manual := env.performUpdate(t, root.SecretKey, sub.ID, `{"Level":3}`)
	if manual.Code != http.StatusOK || env.mustGetUser(t, sub.ID).Level != 3 {
		t.Fatalf("manual Level edit by root: got %d %s", manual.Code, manual.Body.String())
	}
}

func TestDashboardStatusReportsPlanFollowsParent(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	top := env.createUser(t, testUserSeed{
		name: "status-top", email: "status-top@example.com", pid: root.ID, oid: root.ID, dna: ".1.",
		rates: 1, level: 1, gear: 1, factor: 1, tpd: 1000, userLimit: 10, userN: 1,
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(top)
	sub := env.createUser(t, testUserSeed{
		name: "status-sub", email: "status-sub@example.com", pid: top.ID, oid: root.ID, dna: fmt.Sprintf(".1.%d.", top.ID),
		rates: 1, level: 1, gear: 1, factor: 1, tpd: 1000,
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(sub)

	for _, tc := range []struct {
		user *models.User
		want bool
	}{{root, false}, {top, false}, {sub, true}} {
		rec := env.performDashboardStatus(t, tc.user)
		if rec.Code != http.StatusOK {
			t.Fatalf("dashboard status for %s: got %d %s", tc.user.Name, rec.Code, rec.Body.String())
		}
		var status struct {
			PlanFollowsParent bool `json:"plan_follows_parent"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatalf("decode dashboard status: %v", err)
		}
		if status.PlanFollowsParent != tc.want {
			t.Fatalf("plan_follows_parent for %s = %v, want %v", tc.user.Name, status.PlanFollowsParent, tc.want)
		}
	}
}

// The 全模型 package puts a customer back on the default profile: ypay sends
// "*" to clear the package's own mappers and "-*,+*" to restore the parent's
// model whitelist, and the purchase allows eight sub-accounts. Leaving another
// Level clears the old balance; staying on Level 1 keeps it.
func TestAllModelsPackageRestoresDefaultProfile(t *testing.T) {
	env := newHandlerTestEnv(t)
	// Mappings to unknown models or Levels are pruned on every update, which
	// would hide whether the package itself clears them.
	loadTestPricing(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	env.p.ownerLevels[root.ID] = models.LevelSet{1: {}, 4: {}, 5: {}}

	for _, tc := range []struct {
		name        string
		level       int
		factor      float64
		levelMapper models.LevelMapper
		wantBalance float64
	}{
		// A Level change drops mappings to the old Level by itself; gpt*=4
		// stays unless the package clears the mapper.
		{"volc", 5, 0.6, models.LevelMapper{"*": 5, "gpt*": 4}, 100},
		{"official", 1, 1, models.LevelMapper{"*": 1, "gpt*": 4}, 150},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := newLevelResetTestChild(t, env, root, "all-models-from-"+tc.name, models.CreditBalance{
				{Amount: 50, Balance: 50, Reference: "[SUB] deepseek package", ExpiresAt: integrationTestFutureTime(2, 0)},
			})
			child.Level, child.Gear, child.Factor = tc.level, 0, tc.factor
			child.LevelMapper = tc.levelMapper
			child.ModelMapper = models.ModelMapper{"gpt*": "deepseek-flash", "claude*": "deepseek-flash"}
			child.AllowModels = models.AllowSet{"deepseek*": {}}
			if err := env.p.user.UpdateUser(child); err != nil {
				t.Fatalf("persist package profile: %v", err)
			}
			env.cacheUser(child)

			// The body ypay sends for the xsi-all-models-100 plan.
			rec := env.performUpdate(t, root.SecretKey, child.ID, fmt.Sprintf(
				`{"CreditGranted":100,"Role":0,"Gear":1,"Level":1,"AllowModels":"-*,+*","SubscriptionReset":false,"DailyLimit":120000,"PlanType":"subscription","SubscriptionUnitCredit":100,"SubscriptionDurationDays":365,"ModelMapper":"*","LevelMapper":"*","Factor":1,"UserLimit":8,"ReferralOrderRef":"ORDER-ALL-MODELS-%s","FulfillmentSource":"system_subscription","ExpectedCurrentLevel":%d}`,
				tc.name, tc.level))
			if rec.Code != http.StatusOK {
				t.Fatalf("apply all-models package: got %d %s", rec.Code, rec.Body.String())
			}

			updated := env.mustGetUser(t, child.ID)
			if updated.Level != 1 || updated.Gear != 1 || updated.Factor != 1 || updated.UserLimit != 8 {
				t.Fatalf("level/gear/factor/user limit = %d/%d/%v/%d, want 1/1/1/8",
					updated.Level, updated.Gear, updated.Factor, updated.UserLimit)
			}
			if len(updated.LevelMapper) != 0 || len(updated.ModelMapper) != 0 {
				t.Fatalf("mappers = %v / %v, want both cleared", updated.LevelMapper, updated.ModelMapper)
			}
			if !maps.Equal(updated.AllowModels, root.AllowModels) || !modelAllowedBy(updated.AllowModels, "gpt-4o") {
				t.Fatalf("allow models = %v, want the parent's %v", updated.AllowModels, root.AllowModels)
			}
			if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, tc.wantBalance) {
				t.Fatalf("balance = %.2f, want %.2f", got, tc.wantBalance)
			}
		})
	}
}
