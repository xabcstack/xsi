package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/models"
	"xsi/repo"
)

func TestProxyRejectsRepeatedInvalidKeyWithoutRedisOrDB(t *testing.T) {
	env := newHandlerTestEnv(t)

	badKey := xcrypto.GenerateKey("sk-Xvs")
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("Authorization", "Bearer "+badKey)

	rec := httptest.NewRecorder()
	env.p.Proxy(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected first invalid proxy request to return 401, got %d", rec.Code)
	}
	if !env.p.hasRecentInvalidAuth(badKey) {
		t.Fatalf("expected invalid key %q to be cached locally after first failure", badKey)
	}

	oldRedis := conf.Redis
	conf.Redis = nil
	t.Cleanup(func() {
		conf.Redis = oldRedis
	})

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	req = httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("Authorization", "Bearer "+badKey)

	rec = httptest.NewRecorder()
	env.p.Proxy(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected repeated invalid proxy request to be rejected locally with 401, got %d", rec.Code)
	}
}

func TestAuthenticateRequestRejectsWrongLengthKeyWithoutRedisOrDB(t *testing.T) {
	env := newHandlerTestEnv(t)

	oldRedis := conf.Redis
	conf.Redis = nil
	t.Cleanup(func() {
		conf.Redis = oldRedis
	})

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	badKey := "sk-Xvs-too-short"
	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.RemoteAddr = "198.51.100.11:1234"
	req.Header.Set("Authorization", "Bearer "+badKey)

	ctx, status, err := authenticateRequest(req, env.p)
	if ctx != nil {
		t.Fatalf("expected malformed key request to return no auth context")
	}
	if err == nil {
		t.Fatalf("expected malformed key request to fail")
	}
	if status != http.StatusUnauthorized {
		t.Fatalf("expected malformed key request to return 401, got %d", status)
	}
}

func TestAuthenticateRequestBlocksInvalidKeyBurstByIP(t *testing.T) {
	env := newHandlerTestEnv(t)
	ip := "198.51.100.77:4321"

	for i := int64(0); i < authInvalidBurstLimit; i++ {
		req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
		req.RemoteAddr = ip
		req.Header.Set("Authorization", "Bearer "+xcrypto.GenerateKey("sk-Xvs"))

		ctx, status, err := authenticateRequest(req, env.p)
		if ctx != nil {
			t.Fatalf("expected no auth context during invalid burst attempt %d", i+1)
		}
		if err == nil {
			t.Fatalf("expected invalid burst attempt %d to fail", i+1)
		}
		if status != http.StatusUnauthorized {
			t.Fatalf("expected invalid burst attempt %d to return 401, got %d", i+1, status)
		}
	}

	if _, _, blocked := env.p.invalidAuthIPStats("198.51.100.77"); !blocked {
		t.Fatalf("expected ip 198.51.100.77 to be blocked after %d invalid attempts", authInvalidBurstLimit)
	}

	oldRedis := conf.Redis
	conf.Redis = nil
	t.Cleanup(func() {
		conf.Redis = oldRedis
	})

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.RemoteAddr = ip
	req.Header.Set("Authorization", "Bearer "+xcrypto.GenerateKey("sk-Xvs"))

	ctx, status, err := authenticateRequest(req, env.p)
	if ctx != nil {
		t.Fatalf("expected blocked ip request to return no auth context")
	}
	if err == nil {
		t.Fatalf("expected blocked ip request to fail")
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("expected blocked ip request to return 429, got %d", status)
	}
}

func TestAuthenticateRequestAllowsCachedValidKeyFromBlockedIP(t *testing.T) {
	env := newHandlerTestEnv(t)
	ip := "198.51.100.88:9999"

	user := env.createUser(t, testUserSeed{
		name:          "cachedauthguard",
		email:         "cachedauthguard@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	for i := int64(0); i < authInvalidBurstLimit; i++ {
		req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
		req.RemoteAddr = ip
		req.Header.Set("Authorization", "Bearer "+xcrypto.GenerateKey("sk-Xvs"))

		ctx, status, err := authenticateRequest(req, env.p)
		if ctx != nil {
			t.Fatalf("expected no auth context during invalid burst attempt %d", i+1)
		}
		if err == nil {
			t.Fatalf("expected invalid burst attempt %d to fail", i+1)
		}
		if status != http.StatusUnauthorized {
			t.Fatalf("expected invalid burst attempt %d to return 401, got %d", i+1, status)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.RemoteAddr = ip
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)

	ctx, status, err := authenticateRequest(req, env.p)
	if err != nil {
		t.Fatalf("expected cached valid key to bypass blocked ip, got error: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("expected cached valid key to return 200, got %d", status)
	}
	if ctx == nil || ctx.User == nil || ctx.User.ID != user.ID {
		t.Fatalf("expected cached valid user %d to authenticate successfully", user.ID)
	}
}

func TestAuthenticateRequestTransientLookupFailureDoesNotRecordInvalidAuth(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "transientauthguard",
		email:         "transientauthguard@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.RemoteAddr = "198.51.100.12:1234"
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)

	ctx, status, err := authenticateRequest(req, env.p)
	if ctx != nil {
		t.Fatalf("expected no auth context during transient lookup failure")
	}
	if err == nil {
		t.Fatalf("expected transient lookup failure to return unauthorized")
	}
	if status != http.StatusUnauthorized {
		t.Fatalf("expected transient lookup failure to return 401, got %d", status)
	}
	if env.p.hasRecentInvalidAuth(user.SecretKey) {
		t.Fatalf("transient lookup failure should not record recent invalid auth for a valid cold key")
	}
	if burst, _, _ := env.p.invalidAuthIPStats("198.51.100.12"); burst != 0 {
		t.Fatalf("transient lookup failure should not increment invalid auth counters, got %d", burst)
	}

	reopenedDB, err := gorm.Open(sqlite.Open(env.dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to reopen sqlite: %v", err)
	}
	env.db = reopenedDB
	env.p.user = repo.NewUserRepository(reopenedDB)

	req = httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.RemoteAddr = "198.51.100.12:1234"
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)

	ctx, status, err = authenticateRequest(req, env.p)
	if err != nil {
		t.Fatalf("expected valid key to recover after transient lookup failure, got %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("expected recovered valid key to return 200, got %d", status)
	}
	if ctx == nil || ctx.User == nil || ctx.User.ID != user.ID {
		t.Fatalf("expected recovered valid user %d to authenticate successfully", user.ID)
	}
}

func TestRecentInvalidAuthCacheMaxEntries(t *testing.T) {
	cache := newRecentInvalidAuthCache(3)

	cache.Set("sk-Xvsaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", time.Minute)
	cache.Set("sk-Xvsbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", time.Minute)
	cache.Set("sk-Xvsccccccccccccccccccccccccccccccccccccccccccccc", time.Minute)
	cache.Set("sk-Xvsddddddddddddddddddddddddddddddddddddddddddddd", time.Minute)

	if got := cache.Len(); got != 3 {
		t.Fatalf("expected cache length 3, got %d", got)
	}
	if cache.Exists("sk-Xvsaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("expected oldest recent invalid auth entry to be evicted")
	}
	if !cache.Exists("sk-Xvsddddddddddddddddddddddddddddddddddddddddddddd") {
		t.Fatalf("expected newest recent invalid auth entry to remain present")
	}
}

func TestInvalidAuthIPCacheMaxEntries(t *testing.T) {
	cache := newInvalidAuthIPCache(3)

	cache.RecordInvalid("198.51.100.1")
	cache.RecordInvalid("198.51.100.2")
	cache.RecordInvalid("198.51.100.3")
	cache.RecordInvalid("198.51.100.4")

	if got := cache.Len(); got != 3 {
		t.Fatalf("expected ip cache length 3, got %d", got)
	}
	if burst, long, blocked := cache.Stats("198.51.100.1"); burst != 0 || long != 0 || blocked {
		t.Fatalf("expected oldest ip auth entry to be evicted")
	}
	if burst, long, blocked := cache.Stats("198.51.100.4"); burst == 0 || long == 0 || blocked {
		t.Fatalf("expected newest ip auth entry to remain with active counters")
	}
}
