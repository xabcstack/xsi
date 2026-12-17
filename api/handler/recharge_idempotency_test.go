package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func createRechargeTestChild(t *testing.T, env *handlerTestEnv, root *models.User, name string, credits models.CreditBalance) *models.User {
	t.Helper()
	child := env.createUser(t, testUserSeed{
		name:          name,
		email:         name + "@example.com",
		pid:           root.ID,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          3,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: credits,
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(child)
	return child
}

func rechargeTestCredits(balance float64, reference string) models.CreditBalance {
	return models.CreditBalance{{
		Amount:    balance,
		Balance:   balance,
		Reference: reference,
		ExpiresAt: integrationTestFutureTime(2, 0),
	}}
}

func mustRechargeLedgerCount(t *testing.T, env *handlerTestEnv, orderRef string) int64 {
	t.Helper()
	var count int64
	if err := env.db.Model(&models.RechargeLedger{}).Where("order_ref = ?", orderRef).Count(&count).Error; err != nil {
		t.Fatalf("count recharge ledger %q: %v", orderRef, err)
	}
	return count
}

func mustPersistedBalance(t *testing.T, env *handlerTestEnv, userID uint) float64 {
	t.Helper()
	return models.CalculateBalance(env.mustGetUser(t, userID).CreditBalance)
}

func isDuplicateRechargeResponse(rec *httptest.ResponseRecorder) bool {
	return strings.Contains(rec.Body.String(), `"Duplicate":true`)
}

func performConcurrentRecharge(p *ProxyHandler, actorKey string, userID uint, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/x-users/%d", userID), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	UpdateUser(rec, req, p)
	return rec
}

func mustRechargeCachedBalance(t *testing.T, p *ProxyHandler, userID uint) float64 {
	t.Helper()
	value, ok := p.userCache.Load(userID)
	if !ok {
		t.Fatalf("handler cache missing user %d", userID)
	}
	user, ok := value.(*models.User)
	if !ok || user == nil {
		t.Fatalf("handler cache user %d has type %T", userID, value)
	}
	return models.CalculateBalance(user.CreditBalance)
}

func newRechargePeerHandler(env *handlerTestEnv) *ProxyHandler {
	return &ProxyHandler{
		key:               repo.NewKeyRepository(env.db),
		user:              repo.NewUserRepository(env.db),
		local:             repo.NewLocal(),
		recentInvalidAuth: newRecentInvalidAuthCache(authRecentInvalidKeyLimit),
		invalidAuthIPs:    newInvalidAuthIPCache(authInvalidIPLimit),
		usage:             repo.NewUsage(conf.SingleMode),
		ownerLevels:       map[uint]models.LevelSet{1: {1: struct{}{}}},
		date:              time.Now().Format(conf.DateFormat),
		month:             time.Now().Format(conf.MonthFormat),
		timers:            make(map[string]map[uint]*time.Timer),
		modelFailovers:    make(map[uint]map[string]*modelFailoverState),
	}
}

func cacheRechargePeerUser(p *ProxyHandler, user *models.User) {
	cached := cloneUserState(user)
	cacheKey := cached.ID
	p.userCache.Store(cacheKey, cached)
	p.userTime.Store(cacheKey, cached.UpdatedAt)
	if strings.HasPrefix(cached.SecretKey, "sk-Xvs") {
		p.rememberUserKey(cached.SecretKey, cached)
	}
}

func TestUpdateUserRechargeWithOrderRefIsDurablyIdempotent(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "idem-child", rechargeTestCredits(100, "seed"))
	body := `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"ORD-20260728-001"}`

	first := env.performUpdate(t, root.SecretKey, child.ID, body)
	if first.Code != http.StatusOK || isDuplicateRechargeResponse(first) {
		t.Fatalf("first recharge: got %d %s", first.Code, first.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("first recharge balance = %.6f, want 150", got)
	}
	if got := mustRechargeLedgerCount(t, env, "ORD-20260728-001"); got != 1 {
		t.Fatalf("ledger count = %d, want 1", got)
	}

	// Remove both runtime and Redis user state. The duplicate decision must come
	// from the Postgres ledger, not from a SETNX key or an in-memory bucket tag.
	env.p.userCache.Delete(child.ID)
	if err := conf.Redis.DelKeys(
		fmt.Sprintf("user:%d", child.ID),
		fmt.Sprintf("recharge_ref:%d:%d:%s", root.ID, child.ID, "ORD-20260728-001"),
	); err != nil {
		t.Fatalf("clear redis state: %v", err)
	}

	second := env.performUpdate(t, root.SecretKey, child.ID, body)
	if second.Code != http.StatusOK || !isDuplicateRechargeResponse(second) {
		t.Fatalf("durable duplicate: got %d %s", second.Code, second.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("duplicate changed persisted balance to %.6f", got)
	}

	third := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"ORD-20260728-002"}`)
	if third.Code != http.StatusOK || isDuplicateRechargeResponse(third) {
		t.Fatalf("distinct order: got %d %s", third.Code, third.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 200) {
		t.Fatalf("distinct order balance = %.6f, want 200", got)
	}
}

func TestUpdateUserNegativeRechargeWithOrderRefIsIdempotent(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "negative-idem-child", rechargeTestCredits(100, "seed"))
	body := `{"CreditGranted":-30,"PlanType":"payg","ReferralOrderRef":"refund-reversal-credit:REF-001"}`

	first := env.performUpdate(t, root.SecretKey, child.ID, body)
	second := env.performUpdate(t, root.SecretKey, child.ID, body)
	if first.Code != http.StatusOK || isDuplicateRechargeResponse(first) {
		t.Fatalf("first negative mutation: got %d %s", first.Code, first.Body.String())
	}
	if second.Code != http.StatusOK || !isDuplicateRechargeResponse(second) {
		t.Fatalf("duplicate negative mutation: got %d %s", second.Code, second.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 70) {
		t.Fatalf("negative idempotent balance = %.6f, want 70", got)
	}
	if got := mustRechargeLedgerCount(t, env, "refund-reversal-credit:REF-001"); got != 1 {
		t.Fatalf("ledger count = %d, want 1", got)
	}
}

func TestUpdateUserRechargeOrderParameterConflict(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "conflict-child", rechargeTestCredits(100, "seed"))

	first := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"ORDER-CONFLICT-001"}`)
	if first.Code != http.StatusOK {
		t.Fatalf("first recharge: got %d %s", first.Code, first.Body.String())
	}
	conflict := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":60,"PlanType":"payg","ReferralOrderRef":"ORDER-CONFLICT-001"}`)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflicting retry: got %d %s", conflict.Code, conflict.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("conflict changed balance to %.6f", got)
	}
}

func TestUpdateUserRechargeOrderIsGloballyUniqueAcrossTargets(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	firstChild := createRechargeTestChild(t, env, root, "global-order-first", rechargeTestCredits(100, "seed"))
	secondChild := createRechargeTestChild(t, env, root, "global-order-second", rechargeTestCredits(100, "seed"))
	body := `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"GLOBAL-ORDER-001"}`

	first := env.performUpdate(t, root.SecretKey, firstChild.ID, body)
	if first.Code != http.StatusOK {
		t.Fatalf("first target: got %d %s", first.Code, first.Body.String())
	}
	conflict := env.performUpdate(t, root.SecretKey, secondChild.ID, body)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("same order on another target: got %d %s", conflict.Code, conflict.Body.String())
	}
	if got := mustPersistedBalance(t, env, firstChild.ID); !floatEquals(got, 150) {
		t.Fatalf("first target balance = %.6f, want 150", got)
	}
	if got := mustPersistedBalance(t, env, secondChild.ID); !floatEquals(got, 100) {
		t.Fatalf("second target balance = %.6f, want 100", got)
	}
}

func TestUpdateUserRechargeFailedAttemptDoesNotClaimOrder(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "retry-after-failure-child", rechargeTestCredits(100, "seed"))
	orderRef := "ORDER-RETRY-AFTER-FAILURE"

	failed := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":50,"FundingType":"invalid","ReferralOrderRef":"ORDER-RETRY-AFTER-FAILURE"}`)
	if failed.Code != http.StatusBadRequest {
		t.Fatalf("invalid first attempt: got %d %s", failed.Code, failed.Body.String())
	}
	if got := mustRechargeLedgerCount(t, env, orderRef); got != 0 {
		t.Fatalf("rolled-back attempt left %d ledger rows", got)
	}

	retry := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":50,"FundingType":"payg","ReferralOrderRef":"ORDER-RETRY-AFTER-FAILURE"}`)
	if retry.Code != http.StatusOK || isDuplicateRechargeResponse(retry) {
		t.Fatalf("retry after rollback: got %d %s", retry.Code, retry.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("retry balance = %.6f, want 150", got)
	}
}

func TestUpdateUserRechargeDoesNotDependOnRedis(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "redis-down-child", rechargeTestCredits(100, "seed"))
	body := `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"ORDER-REDIS-DOWN"}`

	env.mini.SetError("LOADING Redis is unavailable")
	defer env.mini.SetError("")
	first := env.performUpdate(t, root.SecretKey, child.ID, body)
	second := env.performUpdate(t, root.SecretKey, child.ID, body)
	if first.Code != http.StatusOK || isDuplicateRechargeResponse(first) {
		t.Fatalf("first request with redis unavailable: got %d %s", first.Code, first.Body.String())
	}
	if second.Code != http.StatusOK || !isDuplicateRechargeResponse(second) {
		t.Fatalf("duplicate with redis unavailable: got %d %s", second.Code, second.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("redis-unavailable balance = %.6f, want 150", got)
	}
}

func TestUpdateUserConcurrentRechargeCommitsOnce(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "concurrent-idem-child", rechargeTestCredits(100, "seed"))
	body := `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"ORDER-CONCURRENT"}`
	peer := newRechargePeerHandler(env)
	cacheRechargePeerUser(peer, root)
	cacheRechargePeerUser(peer, child)

	// SQLite serializes the actual writes on one connection, but each handler
	// reaches the transaction with an independent stale cache and runtime lock.
	// This reproduces the old multi-instance fail-open path. Redis is forced down
	// so only the shared database ledger can decide the winner.
	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	env.mini.SetError("LOADING Redis is unavailable")
	defer env.mini.SetError("")

	start := make(chan struct{})
	type concurrentRechargeResult struct {
		handler  *ProxyHandler
		recorder *httptest.ResponseRecorder
	}
	results := make(chan concurrentRechargeResult, 2)
	var wg sync.WaitGroup
	handlers := []*ProxyHandler{env.p, peer}
	for _, handler := range handlers {
		handler := handler
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- concurrentRechargeResult{
				handler:  handler,
				recorder: performConcurrentRecharge(handler, root.SecretKey, child.ID, body),
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	duplicates := 0
	var losingHandler *ProxyHandler
	for result := range results {
		rec := result.recorder
		if rec.Code != http.StatusOK {
			t.Fatalf("concurrent request: got %d %s", rec.Code, rec.Body.String())
		}
		if isDuplicateRechargeResponse(rec) {
			duplicates++
			losingHandler = result.handler
		}
	}
	if duplicates != 1 {
		t.Fatalf("duplicate responses = %d, want 1", duplicates)
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("concurrent balance = %.6f, want 150", got)
	}
	if got := mustRechargeLedgerCount(t, env, "ORDER-CONCURRENT"); got != 1 {
		t.Fatalf("ledger count = %d, want 1", got)
	}
	if losingHandler == nil {
		t.Fatal("could not identify duplicate handler")
	}
	if got := mustRechargeCachedBalance(t, losingHandler, child.ID); !floatEquals(got, 150) {
		t.Fatalf("duplicate handler child cache balance = %.6f, want 150", got)
	}
	persistedParentBalance := mustPersistedBalance(t, env, root.ID)
	if got := mustRechargeCachedBalance(t, losingHandler, root.ID); !floatEquals(got, persistedParentBalance) {
		t.Fatalf("duplicate handler parent cache balance = %.6f, want persisted %.6f", got, persistedParentBalance)
	}
}

func TestUpdateUserRechargeFieldsAreStrictlyValidated(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "strict-fields-child", rechargeTestCredits(100, "seed"))
	tests := []struct {
		name string
		body string
	}{
		{name: "credit key casing", body: `{"creditgranted":50,"ReferralOrderRef":"STRICT-1"}`},
		{name: "credit type", body: `{"CreditGranted":"50","ReferralOrderRef":"STRICT-2"}`},
		{name: "reference key casing", body: `{"CreditGranted":50,"referralorderref":"STRICT-3"}`},
		{name: "reference type", body: `{"CreditGranted":50,"ReferralOrderRef":3}`},
		{name: "blank reference", body: `{"CreditGranted":50,"ReferralOrderRef":"  "}`},
		{name: "unsafe reference", body: `{"CreditGranted":50,"ReferralOrderRef":"bad] [order:other"}`},
		{name: "zero mutation", body: `{"CreditGranted":0,"ReferralOrderRef":"STRICT-4"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := env.performUpdate(t, root.SecretKey, child.ID, tt.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("got %d %s", rec.Code, rec.Body.String())
			}
		})
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 100) {
		t.Fatalf("invalid requests changed balance to %.6f", got)
	}
	var count int64
	if err := env.db.Model(&models.RechargeLedger{}).Count(&count).Error; err != nil {
		t.Fatalf("count ledger: %v", err)
	}
	if count != 0 {
		t.Fatalf("invalid requests created %d ledger rows", count)
	}
}

func TestUpdateUserMigratesLegacyBucketOrderTag(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := createRechargeTestChild(t, env, root, "legacy-order-child", rechargeTestCredits(150, "Recharge through root [order:LEGACY-ORDER-1]"))
	body := `{"CreditGranted":50,"PlanType":"payg","ReferralOrderRef":"LEGACY-ORDER-1"}`

	rec := env.performUpdate(t, root.SecretKey, child.ID, body)
	if rec.Code != http.StatusOK || !isDuplicateRechargeResponse(rec) {
		t.Fatalf("legacy duplicate: got %d %s", rec.Code, rec.Body.String())
	}
	if got := mustPersistedBalance(t, env, child.ID); !floatEquals(got, 150) {
		t.Fatalf("legacy migration changed balance to %.6f", got)
	}
	if got := mustRechargeLedgerCount(t, env, "LEGACY-ORDER-1"); got != 1 {
		t.Fatalf("legacy migration ledger count = %d, want 1", got)
	}
}
