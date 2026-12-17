package handler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

func TestSaveUserCacheQueuesEveryPendingUserInMultiMode(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = false

	now := time.Now()
	deltas := map[uint]usageDelta{
		101: {count: 101, used: 1, funding: fundingUsageBreakdown{Subscription: .7, Payg: .3}},
		102: {count: 102, used: 2},
		103: {},           // clean
		104: {count: 104}, // inactive but still pending
		105: {used: 2.5, funding: fundingUsageBreakdown{Payg: 2.5}},
	}
	for id, delta := range deltas {
		user := &models.User{
			ID: id, OID: 1, Level: 1, VirtualLevel: 2, CreatedAt: now, UpdatedAt: now,
			AllowedDomains: models.AllowSet{fmt.Sprintf("domain-%d.example", id): {}},
			CreditBalance: models.CreditBalance{
				{Balance: 10, Amount: 10, Reference: "[SUB] Plan", ExpiresAt: now.Add(time.Hour)},
				{Balance: 10, Amount: 10, Reference: "addon", ExpiresAt: now.Add(2 * time.Hour)},
			},
		}
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
		env.p.getUserLock(id).pending = &delta
	}
	env.p.userTime.Store(uint(104), now.Add(-3*time.Hour))
	env.p.userCache.Store("invalid", "not-a-user")
	env.p.SaveUserCache(env.p.date, env.p.month)
	if got := len(env.p.usage.Updates); got != 1 {
		t.Fatalf("queued %d usage messages, want one maintenance pass", got)
	}
	if got := len(env.p.userChan); got != 4 {
		t.Fatalf("queued %d accounts, want 4", got)
	}

	// Canceled or superseded saves must leave pending increments available
	// to the worker or to a concurrent full write.
	for range 4 {
		id := (<-env.p.userChan).ID
		want := deltas[id]
		mu := env.p.getUserLock(id)
		if !mu.hasPending() || *mu.pending != want {
			t.Fatalf("user %d pending = %+v, want %+v", id, mu.pending, want)
		}
		if err := env.p.persistUserUsage(id); err != nil {
			t.Fatal(err)
		}
		if mu.hasPending() {
			t.Fatalf("user %d pending after save = %+v", id, mu.pending)
		}
		got, err := env.redis.GetUserByID(id)
		if err != nil {
			t.Fatal(err)
		}
		checkAccountTotals(t, got, want.count, want.used, 20-want.used)
		if _, ok := got.AllowedDomains[fmt.Sprintf("domain-%d.example", id)]; !ok || got.Level != 1 {
			t.Fatalf("user %d lost configuration", id)
		}
		if want.funding.total() > 0 {
			if payg := models.CalculateFundingBalance(got.CreditBalance, models.FundingSourcePayg); !floatEquals(payg, 10-want.funding.Payg) {
				t.Fatalf("user %d payg balance = %g", id, payg)
			}
		}
	}
}

func TestSaveUserCacheContextKeepsUsedOnlyDeltaWhenEnqueueIsCanceled(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = false
	env.p.userChan = make(chan userItem)

	now := time.Now()
	user := &models.User{ID: 201, OID: 1, Level: 1, ModelMapper: make(models.ModelMapper)}
	cacheKey := user.ID
	env.p.userCache.Store(cacheKey, user)
	env.p.userTime.Store(cacheKey, now)
	env.p.getUserLock(user.ID).delta().count = 0
	env.p.getUserLock(user.ID).delta().used = 3.5
	env.p.getUserLock(user.ID).delta().funding = fundingUsageBreakdown{Payg: 3.5}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := env.p.SaveUserCacheContext(ctx, env.p.date, env.p.month)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SaveUserCacheContext() error = %v, want deadline exceeded", err)
	}

	if got := env.p.getUserLock(user.ID).delta().used; got != 3.5 {
		t.Fatalf("restored used = %g, want 3.5", got)
	}
	if got := env.p.getUserLock(user.ID).delta().funding.Payg; got != 3.5 {
		t.Fatalf("restored payg used = %g, want 3.5", got)
	}
}

func TestSaveUserCacheContextContinuesAfterUsageHSetError(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = true

	now := time.Now()
	user := env.createUser(t, testUserSeed{
		name:          "hset-continue-user",
		email:         "hset-continue-user@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		factor:        1,
		level:         1,
		gear:          1,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, ExpiresAt: now.AddDate(0, 1, 0)}},
		updatedAt:     now,
	})
	cached := env.cacheUser(user)
	cached.Alias = "persisted-after-hset-error"

	// Force only the aggregate Usage write to fail with WRONGTYPE. User keys
	// remain writable, so the save must report the error and continue.
	if err := conf.Redis.Set("Usage", "not-a-hash"); err != nil {
		t.Fatalf("failed to prepare wrong-type Usage key: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := env.p.SaveUserCacheContext(ctx, env.p.date, env.p.month)
	if err == nil {
		t.Fatal("SaveUserCacheContext() returned nil after Usage HSET failed")
	}
	if !strings.Contains(err.Error(), "WRONGTYPE") {
		t.Fatalf("SaveUserCacheContext() error = %v, want WRONGTYPE", err)
	}

	redisUser, err := conf.Redis.GetUserByID(cached.ID)
	if err != nil {
		t.Fatalf("GetUserByID() after Usage HSET failure: %v", err)
	}
	if redisUser.Alias != cached.Alias {
		t.Fatalf("Redis alias = %q, want %q", redisUser.Alias, cached.Alias)
	}
}

func TestSaveUserCacheContextContinuesAfterIndividualUserRedisErrors(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = true

	now := time.Now()
	newCachedUser := func(name string) *models.User {
		user := env.createUser(t, testUserSeed{
			name:          name,
			email:         name + "@example.com",
			pid:           1,
			oid:           1,
			dna:           ".1.",
			rates:         1,
			factor:        1,
			level:         1,
			gear:          1,
			creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, ExpiresAt: now.AddDate(0, 1, 0)}},
			updatedAt:     now,
		})
		return env.cacheUser(user)
	}

	bad := newCachedUser("bad-persistence-user")
	bad.CreditUsed = math.NaN() // encoding/json rejects this user's snapshot.
	secondBad := newCachedUser("second-persistence-failure")
	secondBad.CreditUsed = math.NaN()
	good := newCachedUser("good-persistence-user")
	good.Alias = "persisted-despite-peer-error"

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := env.p.SaveUserCacheContext(ctx, env.p.date, env.p.month)
	if err == nil {
		t.Fatal("SaveUserCacheContext() returned nil after individual users failed")
	}
	if !strings.Contains(err.Error(), "unsupported value: NaN") {
		t.Fatalf("SaveUserCacheContext() error = %v, want NaN marshal failure", err)
	}
	if !strings.Contains(err.Error(), "1 additional persistence errors") {
		t.Fatalf("SaveUserCacheContext() error = %v, want both user failures summarized", err)
	}

	redisUser, err := conf.Redis.GetUserByID(good.ID)
	if err != nil {
		t.Fatalf("GetUserByID() for unaffected user: %v", err)
	}
	if redisUser.Alias != good.Alias {
		t.Fatalf("Redis alias = %q, want %q", redisUser.Alias, good.Alias)
	}
}
