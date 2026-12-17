package handler

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

const (
	testSubscriptionUnitCredit   = 310.0
	testSubscriptionDurationDays = 31.0
)

func TestSubscriptionRenewalBaseExpiryUsesCurrentTimeForTinyCarryover(t *testing.T) {
	now := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	credits := models.CreditBalance{
		{Amount: 5, Balance: 5, Reference: "[SUB] carryover", ExpiresAt: now.AddDate(0, 0, 90)},
	}

	got := subscriptionRenewalBaseExpiry(credits, testSubscriptionUnitCredit, testSubscriptionDurationDays, now)
	if !got.Equal(now) {
		t.Fatalf("expected renewal to restart at %v, got %v", now, got)
	}
}

func TestSubscriptionRenewalBaseExpiryCarriesMeaningfulLatestBalance(t *testing.T) {
	now := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	latestExpiry := now.AddDate(0, 0, 90)
	credits := models.CreditBalance{
		{Amount: 300, Balance: 300, Reference: "[SUB] older", ExpiresAt: now.AddDate(0, 0, 30)},
		{Amount: 10, Balance: 10, Reference: "[SUB] latest", ExpiresAt: latestExpiry},
	}

	got := subscriptionRenewalBaseExpiry(credits, testSubscriptionUnitCredit, testSubscriptionDurationDays, now)
	if !got.Equal(latestExpiry) {
		t.Fatalf("expected renewal to carry over latest expiry %v, got %v", latestExpiry, got)
	}
}

func TestSubscriptionPlanTypeDrivesSubscriptionSemantics(t *testing.T) {
	if !isSubscriptionPlanType(" subscription ") {
		t.Fatal("expected subscription plan type to be recognized")
	}
	if isSubscriptionPlanType("payg") {
		t.Fatal("did not expect payg plan type to be recognized as subscription")
	}
	if !shouldUseSubscriptionReference("subscription", models.FundingSourceAuto, false) {
		t.Fatal("expected subscription plan type to default to subscription funding reference")
	}
	if shouldUseSubscriptionReference("payg", models.FundingSourceAuto, false) {
		t.Fatal("did not expect payg plan type to default to subscription funding reference")
	}
}

func TestUpdateUserRootSubscriptionRenewalIgnoresTinyCarryoverBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := cacheRootForAuthenticatedUpdate(t, env)

	carryoverExpiry := time.Now().UTC().Truncate(time.Second).AddDate(0, 4, 0)
	child := env.createUser(t, newSubscriptionCarryoverChildSeed(
		root.ID,
		"renew-child",
		"renew-child@example.com",
		5,
		carryoverExpiry,
		5*time.Minute,
	))
	env.cacheUser(child)

	before := time.Now().UTC().Truncate(time.Second)
	rec := env.performUpdate(t, root.SecretKey, child.ID, subscriptionRenewalUpdateBody(3))
	after := time.Now().UTC().Truncate(time.Second)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	recharge := findCreditBucketByReferenceSubstring(t, childDB.CreditBalance, "Recharge through")
	if !models.IsSubscriptionCreditReference(recharge.Reference) {
		t.Fatalf("expected renewal to stay on subscription funding, got %q", recharge.Reference)
	}

	minExpected := before.AddDate(0, 0, 31)
	maxExpected := after.AddDate(0, 0, 31).Add(2 * time.Second)
	if recharge.ExpiresAt.Before(minExpected) || recharge.ExpiresAt.After(maxExpected) {
		t.Fatalf("expected renewal expiry between %v and %v, got %v", minExpected, maxExpected, recharge.ExpiresAt)
	}
	if !recharge.ExpiresAt.Before(carryoverExpiry) {
		t.Fatalf("expected tiny carryover expiry %v to be ignored, got recharge expiry %v", carryoverExpiry, recharge.ExpiresAt)
	}
}

func TestUpdateUserRootSubscriptionRenewalCarriesMeaningfulLatestBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := cacheRootForAuthenticatedUpdate(t, env)

	carryoverExpiry := time.Now().UTC().Truncate(time.Second).AddDate(0, 2, 0)
	child := env.createUser(t, newSubscriptionCarryoverChildSeed(
		root.ID,
		"root-sub-child",
		"root-sub-child@example.com",
		20,
		carryoverExpiry,
		time.Minute,
	))
	env.cacheUser(child)

	rec := env.performUpdate(t, root.SecretKey, child.ID, subscriptionRenewalUpdateBody(3))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	recharge := findCreditBucketByReferenceSubstring(t, childDB.CreditBalance, "Recharge through")
	expectedExpiry := carryoverExpiry.AddDate(0, 0, 31)
	if !recharge.ExpiresAt.Equal(expectedExpiry) {
		t.Fatalf("expected renewal expiry %v, got %v", expectedExpiry, recharge.ExpiresAt)
	}
}

func TestUpdateUserRootSubscriptionRenewalSupportsNonRole3Plans(t *testing.T) {
	for _, role := range []int{1, 2} {
		t.Run(fmt.Sprintf("role_%d", role), func(t *testing.T) {
			env := newHandlerTestEnv(t)
			conf.XAPIFee = 0

			root := cacheRootForAuthenticatedUpdate(t, env)

			carryoverExpiry := time.Now().UTC().Truncate(time.Second).AddDate(0, 2, 0)
			child := env.createUser(t, newSubscriptionCarryoverChildSeed(
				root.ID,
				fmt.Sprintf("root-sub-role-%d-child", role),
				fmt.Sprintf("root-sub-role-%d-child@example.com", role),
				20,
				carryoverExpiry,
				time.Minute,
			))
			env.cacheUser(child)

			rec := env.performUpdate(t, root.SecretKey, child.ID, subscriptionRenewalUpdateBody(role))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}

			childDB := env.mustGetUser(t, child.ID)
			recharge := findCreditBucketByReferenceSubstring(t, childDB.CreditBalance, "Recharge through")
			if !models.IsSubscriptionCreditReference(recharge.Reference) {
				t.Fatalf("expected renewal to stay on subscription funding, got %q", recharge.Reference)
			}

			expectedExpiry := carryoverExpiry.AddDate(0, 0, 31)
			if !recharge.ExpiresAt.Equal(expectedExpiry) {
				t.Fatalf("expected renewal expiry %v, got %v", expectedExpiry, recharge.ExpiresAt)
			}
		})
	}
}

func findCreditBucketByReferenceSubstring(t *testing.T, credits models.CreditBalance, needle string) models.Credit {
	t.Helper()
	for _, credit := range credits {
		if strings.Contains(credit.Reference, needle) {
			return credit
		}
	}
	t.Fatalf("expected to find credit bucket containing %q in %+v", needle, credits)
	return models.Credit{}
}

// Keep the client's original credential separate from the live user. A refresh
// can replace the live fields with the encrypted value from the database.
func cacheRootForAuthenticatedUpdate(t *testing.T, env *handlerTestEnv) *models.User {
	t.Helper()

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	return root
}

func newSubscriptionCarryoverChildSeed(rootID uint, name, email string, balance float64, expiry time.Time, updatedAgo time.Duration) testUserSeed {
	return testUserSeed{
		name:      name,
		email:     email,
		pid:       rootID,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		role:      3,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: balance, Balance: balance, Reference: "[SUB] carryover", ExpiresAt: expiry},
		},
		updatedAt: time.Now().Add(-updatedAgo),
	}
}

func subscriptionRenewalUpdateBody(role int) string {
	return fmt.Sprintf(
		`{"CreditGranted":%.0f,"PlanType":"subscription","Role":%d,"SubscriptionUnitCredit":%.0f,"SubscriptionDurationDays":%.0f}`,
		testSubscriptionUnitCredit,
		role,
		testSubscriptionUnitCredit,
		testSubscriptionDurationDays,
	)
}
