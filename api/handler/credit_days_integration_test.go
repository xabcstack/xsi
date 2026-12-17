package handler

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

func createDelegationExpiryFixture(t *testing.T, env *handlerTestEnv, prefix string) (*models.User, *models.User, time.Time, time.Time) {
	t.Helper()

	soonExpiry := integrationTestFutureTime(0, 2)
	// This deliberately exceeds the USER_FILTER default of 365 days. Automatic
	// delegated funding must preserve it instead of silently truncating it.
	latestExpiry := integrationTestFutureTime(0, 768)
	parent := env.createUser(t, testUserSeed{
		name:      prefix + "-parent",
		email:     prefix + "-parent@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      2,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		// Deliberately put the latest bucket first. Delegation must inspect the
		// active buckets rather than trusting the last slice element.
		creditBalance: models.CreditBalance{
			{Amount: 100, Balance: 100, Reference: "new parent credit", ExpiresAt: latestExpiry},
			{Amount: 20, Balance: 20, Reference: "old parent credit", ExpiresAt: soonExpiry},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          prefix + "-child",
		email:         prefix + "-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: nil,
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)
	return parent, child, soonExpiry, latestExpiry
}

func TestUpdateUserAutomaticDaysPreservesLockedParentBucketExpiries(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent, child, soonExpiry, latestExpiry := createDelegationExpiryFixture(t, env, "auto-days-update")

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":50,"Days":0.23,"DaysExplicit":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if len(childDB.CreditBalance) != 2 {
		t.Fatalf("expected allocation to preserve two parent expiry buckets, got %+v", childDB.CreditBalance)
	}
	assertCreditBucket(t, childDB.CreditBalance[0], 20, soonExpiry)
	assertCreditBucket(t, childDB.CreditBalance[1], 30, latestExpiry)
}

func TestUpdateUserOmittedDaysPreservesLockedParentBucketExpiries(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent, child, soonExpiry, latestExpiry := createDelegationExpiryFixture(t, env, "omitted-days-update")

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":50}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if len(childDB.CreditBalance) != 2 {
		t.Fatalf("expected allocation to preserve two parent expiry buckets, got %+v", childDB.CreditBalance)
	}
	assertCreditBucket(t, childDB.CreditBalance[0], 20, soonExpiry)
	assertCreditBucket(t, childDB.CreditBalance[1], 30, latestExpiry)
}

func TestUpdateUserExplicitDaysStillAllowsShortDelegation(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent, child, _, _ := createDelegationExpiryFixture(t, env, "explicit-days-update")

	before := time.Now()
	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":50,"Days":0.23,"DaysExplicit":true}`)
	after := time.Now()
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if len(childDB.CreditBalance) != 1 {
		t.Fatalf("expected explicit cap to merge transferred buckets, got %+v", childDB.CreditBalance)
	}
	wantDuration := time.Duration(0.23 * 24 * float64(time.Hour))
	gotExpiry := childDB.CreditBalance[0].ExpiresAt
	if gotExpiry.Before(before.Add(wantDuration)) || gotExpiry.After(after.Add(wantDuration)) {
		t.Fatalf("expected explicit 0.23-day expiry between %v and %v, got %v", before.Add(wantDuration), after.Add(wantDuration), gotExpiry)
	}
}

func TestBatchCreditAutomaticDaysPreservesLockedParentBucketExpiries(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent, child, soonExpiry, latestExpiry := createDelegationExpiryFixture(t, env, "auto-days-batch")

	body := fmt.Sprintf(`{"CreditGranted":50,"IDs":[%d],"Days":0.23,"DaysExplicit":false}`, child.ID)
	rec := env.performBatchCredit(t, parent.SecretKey, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if len(childDB.CreditBalance) != 2 {
		t.Fatalf("expected batch allocation to preserve two parent expiry buckets, got %+v", childDB.CreditBalance)
	}
	assertCreditBucket(t, childDB.CreditBalance[0], 20, soonExpiry)
	assertCreditBucket(t, childDB.CreditBalance[1], 30, latestExpiry)
}

func TestBatchCreditOmittedDaysPreservesLockedParentBucketExpiries(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	parent, child, soonExpiry, latestExpiry := createDelegationExpiryFixture(t, env, "omitted-days-batch")

	body := fmt.Sprintf(`{"CreditGranted":50,"IDs":[%d]}`, child.ID)
	rec := env.performBatchCredit(t, parent.SecretKey, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if len(childDB.CreditBalance) != 2 {
		t.Fatalf("expected batch allocation to preserve two parent expiry buckets, got %+v", childDB.CreditBalance)
	}
	assertCreditBucket(t, childDB.CreditBalance[0], 20, soonExpiry)
	assertCreditBucket(t, childDB.CreditBalance[1], 30, latestExpiry)
}
