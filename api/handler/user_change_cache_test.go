package handler

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func TestHandleUserChangeCacheMissPreservesConcurrentColdLoadWinner(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = redisClient
	conf.SingleMode = true
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	now := time.Now().UTC().Truncate(time.Second)
	source := &models.User{
		ID:         77,
		OID:        77,
		Name:       "changed-user",
		Alias:      "notification-config",
		PartialKey: "user-change-partial",
		Level:      2,
		Status:     true,
		CreditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   99,
			GrantedAt: now.Add(-time.Hour),
			ExpiresAt: now.Add(24 * time.Hour),
		}},
		CreditUsed: 1,
		Requests:   1,
		UpdatedAt:  now,
	}
	if err := redisClient.UpdateUser(source); err != nil {
		t.Fatalf("seed Redis user: %v", err)
	}

	p := &ProxyHandler{}
	cacheKey := uint(77)
	liveUser := cloneUserState(source)
	liveUser.Alias = "cold-load-config"

	p.handleUserChangeWithObserver(UserChange{UserID: source.ID}, func() {
		published, won := publishMutableUser(cacheKey, liveUser, p)
		if !won || published != liveUser {
			t.Fatalf("concurrent cold load did not win publication: won=%t published=%p live=%p", won, published, liveUser)
		}

		// Model the request that immediately uses the cold-loaded pointer while
		// the subscriber is still between its cache miss and final publication.
		userMu := p.getUserLock(liveUser.ID)
		userMu.Lock()
		liveUser.CreditBalance = models.CreditBalance{{
			Amount:    100,
			Balance:   70,
			GrantedAt: now.Add(-time.Hour),
			ExpiresAt: now.Add(24 * time.Hour),
		}}
		liveUser.CreditUsed = 30
		liveUser.Requests = 9
		liveUser.UpdatedAt = now.Add(time.Minute)
		userMu.Unlock()
	})

	value, ok := p.userCache.Load(cacheKey)
	if !ok {
		t.Fatal("updated user missing from cache")
	}
	cachedUser, ok := value.(*models.User)
	if !ok || cachedUser == nil {
		t.Fatalf("cached value type = %T", value)
	}
	if cachedUser != liveUser {
		t.Fatalf("subscriber replaced the cold-load winner: cached=%p winner=%p", cachedUser, liveUser)
	}
	if cachedUser.Alias != source.Alias || cachedUser.Level != source.Level {
		t.Fatalf("notification config was not merged in place: alias=%q level=%d", cachedUser.Alias, cachedUser.Level)
	}
	if cachedUser.CreditUsed != 30 || cachedUser.Requests != 9 {
		t.Fatalf("live usage was overwritten: credit_used=%g requests=%d", cachedUser.CreditUsed, cachedUser.Requests)
	}
	if balance := models.CalculateBalance(cachedUser.CreditBalance); balance != 70 {
		t.Fatalf("live balance was overwritten: got %g, want 70", balance)
	}

	redisUser, err := redisClient.GetUserByID(source.ID)
	if err != nil {
		t.Fatalf("load final Redis user: %v", err)
	}
	if redisUser.Alias != source.Alias || redisUser.CreditUsed != 30 || redisUser.Requests != 9 {
		t.Fatalf("final Redis snapshot is stale: alias=%q credit_used=%g requests=%d", redisUser.Alias, redisUser.CreditUsed, redisUser.Requests)
	}
	if balance := models.CalculateBalance(redisUser.CreditBalance); balance != 70 {
		t.Fatalf("Redis balance = %g, want 70", balance)
	}
}

func TestHandleUserChangeCacheHitDoesNotRollBackNewerLocalConfig(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = redisClient
	conf.SingleMode = true
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	now := time.Now().UTC().Truncate(time.Second)
	liveUser := &models.User{
		ID:         78,
		OID:        78,
		Name:       "cache-hit-user",
		Alias:      "older-config",
		PartialKey: "cache-hit-partial",
		Level:      1,
		Status:     true,
		CreditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   90,
			GrantedAt: now.Add(-time.Hour),
			ExpiresAt: now.Add(24 * time.Hour),
		}},
		CreditUsed: 10,
		Requests:   4,
		UpdatedAt:  now,
	}

	p := &ProxyHandler{}
	cacheKey := uint(78)
	p.userCache.Store(cacheKey, liveUser)
	p.handleUserChangeWithObserver(UserChange{UserID: liveUser.ID}, func() {
		// Simulate a second persistUserConfig completing after the subscriber
		// captured its cache-hit snapshot but before it publishes the result.
		userMu := p.getUserLock(liveUser.ID)
		userMu.Lock()
		liveUser.Alias = "newer-config"
		liveUser.Level = 3
		liveUser.UpdatedAt = now.Add(time.Minute)
		newerSnapshot := cloneUserState(liveUser)
		userMu.Unlock()
		if err := redisClient.UpdateUser(newerSnapshot); err != nil {
			t.Fatalf("persist newer Redis config: %v", err)
		}
	})

	value, ok := p.userCache.Load(cacheKey)
	if !ok || value != liveUser {
		t.Fatalf("cache-hit notification replaced live pointer: value=%p live=%p", value, liveUser)
	}
	if liveUser.Alias != "newer-config" || liveUser.Level != 3 || liveUser.VirtualLevel != 3 {
		t.Fatalf("newer live config was rolled back: alias=%q level=%d virtual=%d", liveUser.Alias, liveUser.Level, liveUser.VirtualLevel)
	}

	redisUser, err := redisClient.GetUserByID(liveUser.ID)
	if err != nil {
		t.Fatalf("load final Redis user: %v", err)
	}
	if redisUser.Alias != "newer-config" || redisUser.Level != 3 {
		t.Fatalf("newer Redis config was rolled back: alias=%q level=%d", redisUser.Alias, redisUser.Level)
	}
}
