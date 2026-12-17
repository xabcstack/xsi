package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func withRateLimitConfig(t *testing.T, singleMode bool, redisClient *repo.RedisClient) {
	t.Helper()

	oldSingleMode := conf.SingleMode
	oldRedis := conf.Redis
	oldOwnerConfigs := conf.OwnerConfigs

	conf.SingleMode = singleMode
	conf.Redis = redisClient
	ownerConfigRedis := redisClient
	if ownerConfigRedis == nil {
		mini := miniredis.RunT(t)
		ownerConfigRedis = repo.NewRedisClient(mini.Addr(), "", 0)
	}
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(ownerConfigRedis, false)

	t.Cleanup(func() {
		conf.SingleMode = oldSingleMode
		conf.Redis = oldRedis
		conf.OwnerConfigs = oldOwnerConfigs
	})
}

func newRateLimitProxy(date string) *ProxyHandler {
	return &ProxyHandler{
		local: repo.NewLocal(),
		usage: repo.NewUsage(conf.SingleMode),
		date:  date,
	}
}

func unlimitedUser() *models.User {
	return &models.User{
		ID:   1,
		OID:  1,
		Role: 2,
		RPM:  conf.MaxInt64Limit,
		RPH:  conf.MaxInt64Limit,
		RPD:  conf.MaxInt64Limit,
		TPM:  conf.MaxInt64Limit,
		TPH:  conf.MaxInt64Limit,
		TPD:  conf.MaxInt64Limit,
	}
}

func splitFundingCredits() models.CreditBalance {
	expiry := time.Now().AddDate(0, 1, 0)
	return models.CreditBalance{
		{Amount: 10, Balance: 10, Reference: "[SUB] monthly", ExpiresAt: expiry},
		{Amount: 20, Balance: 20, Reference: "addon", ExpiresAt: expiry},
	}
}

func seedQuotaUsageSnapshot(t *testing.T, redisClient *repo.RedisClient, userID uint, subKey string, stats *repo.UserStats) {
	t.Helper()

	data, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("failed to marshal quota usage snapshot: %v", err)
	}
	if err := redisClient.HSet("Usage", fmt.Sprintf("%d:quota:%s", userID, subKey), string(data)); err != nil {
		t.Fatalf("failed to seed quota usage snapshot: %v", err)
	}
}

func TestSingleModeRateLimitUsesNaturalDayCounterAndCooldown(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPD = 2
	quota := newRequestQuotaState(user)

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("second request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("third request should hit RPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.local.Get(userDailyRequestKey(user.ID, date)); got != 2 {
		t.Fatalf("expected daily request counter to stay at 2, got %d", got)
	}

	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("cooldown retry should still hit RPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.local.Get(userDailyRequestKey(user.ID, date)); got != 2 {
		t.Fatalf("expected blocked retry not to increase daily request counter, got %d", got)
	}
}

func TestRedisRateLimitUsesNaturalDayCounterAndCooldown(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, false, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPD = 1
	quota := newRequestQuotaState(user)

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("second request should hit RPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.getCounterValue(userDailyRequestKey(user.ID, date)); got != 1 {
		t.Fatalf("expected redis daily request counter to stay at 1, got %d", got)
	}

	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("cooldown retry should still hit RPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.getCounterValue(userDailyRequestKey(user.ID, date)); got != 1 {
		t.Fatalf("expected blocked retry not to increase redis daily request counter, got %d", got)
	}
}

func TestSingleModeRateLimitSeedsDailyCountersFromUsageSnapshot(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, true, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPD = 2
	user.TPD = 100

	seedQuotaUsageSnapshot(t, redisClient, user.ID, date, &repo.UserStats{
		ModelStats: repo.ModelStats{
			Requests:   2,
			Prompt:     60,
			Completion: 50,
		},
		ModelUsage: map[string]*repo.ModelStats{},
	})

	quota := newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("expected first request after restore to hit RPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.local.Get(userDailyRequestKey(user.ID, date)); got != 2 {
		t.Fatalf("expected restored daily request counter 2, got %d", got)
	}
	if got := p.local.Get(userDailyTokenKey(user.ID, date)); got != 110 {
		t.Fatalf("expected restored daily token counter 110, got %d", got)
	}
}

func TestSingleModeRateLimitUsesRPMWindow(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPM = 1
	user.RPH = 5
	user.RPD = 5
	quota := newRequestQuotaState(user)

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPM" {
		t.Fatalf("second request should hit RPM, got allowed=%v reason=%s", allowed, reason)
	}
}

func TestSingleModeRateLimitUsesTokenWindows(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)

	t.Run("TPM", func(t *testing.T) {
		user := unlimitedUser()
		user.TPM = 10
		p.local.Set(fmt.Sprintf("TPM:%d", user.ID), 11, time.Hour)

		if allowed, reason := p.RateLimit(user, newRequestQuotaState(user)); allowed || reason != "TPM" {
			t.Fatalf("expected TPM limit, got allowed=%v reason=%s", allowed, reason)
		}
	})

	t.Run("TPH", func(t *testing.T) {
		user := unlimitedUser()
		user.TPM = conf.MaxInt64Limit
		user.TPH = 10
		p.local.DelKeys(fmt.Sprintf("TPM:%d", user.ID))
		p.local.Set(fmt.Sprintf("TPH:%d", user.ID), 11, time.Hour)

		if allowed, reason := p.RateLimit(user, newRequestQuotaState(user)); allowed || reason != "TPH" {
			t.Fatalf("expected TPH limit, got allowed=%v reason=%s", allowed, reason)
		}
	})
}

func TestRedisRateLimitUsesTokenWindows(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, false, redisClient)

	user := unlimitedUser()
	user.TPM = 10

	if err := redisClient.Set(fmt.Sprintf("tpm:%d", user.ID), 11, time.Hour); err != nil {
		t.Fatalf("failed to seed redis tpm key: %v", err)
	}

	if allowed, reason := newRateLimitProxy(time.Now().Format(conf.DateFormat)).RateLimit(user, newRequestQuotaState(user)); allowed || reason != "TPM" {
		t.Fatalf("expected TPM limit from redis-backed counters, got allowed=%v reason=%s", allowed, reason)
	}
}

func TestSingleModeRateLimitSeedsDailyTokenCounterFromUsageSnapshot(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, true, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.TPD = 100

	seedQuotaUsageSnapshot(t, redisClient, user.ID, date, &repo.UserStats{
		ModelStats: repo.ModelStats{
			Prompt:     60,
			Completion: 50,
		},
		ModelUsage: map[string]*repo.ModelStats{},
	})

	quota := newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "TPD" {
		t.Fatalf("expected first request after restore to hit TPD, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.local.Get(userDailyTokenKey(user.ID, date)); got != 110 {
		t.Fatalf("expected restored daily token counter 110, got %d", got)
	}
}

func TestSingleModeCooldownClearsWhenUserLimitIncreases(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPH = 1
	quota := newRequestQuotaState(user)

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPH" {
		t.Fatalf("second request should hit RPH, got allowed=%v reason=%s", allowed, reason)
	}

	user.RPH = 5

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("limit increase should clear stale cooldown, got allowed=%v reason=%s", allowed, reason)
	}
	if p.local.Exists(userCooldownKey(user.ID)) {
		t.Fatalf("expected stale user cooldown to be cleared after limit increase")
	}
	if got := p.local.Get(fmt.Sprintf("RPH:%d", user.ID)); got != 3 {
		t.Fatalf("expected hourly counter to continue from previous usage, got %d", got)
	}
}

func TestRedisCooldownClearsWhenUserLimitIncreases(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, false, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.RPH = 1
	quota := newRequestQuotaState(user)

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPH" {
		t.Fatalf("second request should hit RPH, got allowed=%v reason=%s", allowed, reason)
	}

	user.RPH = 5

	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("limit increase should clear stale redis cooldown, got allowed=%v reason=%s", allowed, reason)
	}
	if got := p.getCooldownReason(userCooldownKey(user.ID)); got != limitReasonNone {
		t.Fatalf("expected stale redis cooldown to be cleared, got %v", got)
	}
	if got := getInt64Value(func() string {
		raw, err := redisClient.Get(fmt.Sprintf("rph:%d", user.ID))
		if err != nil {
			t.Fatalf("expected redis hourly counter to exist: %v", err)
		}
		return raw
	}()); got != 3 {
		t.Fatalf("expected redis hourly counter to continue from previous usage, got %d", got)
	}
}

func TestModelAclResolvesCanonicalLimitModel(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: conf.MaxInt64Limit,
			RPD: 1,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: conf.MaxInt64Limit,
		},
	}

	allowed, status, limitModel, err := modelAcl(user, "gpt-4o-latest", "gpt-4o", p, newRequestQuotaState(user))
	if !allowed || status != 200 || err != nil {
		t.Fatalf("expected first model request to pass, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if limitModel != "gpt-4o" {
		t.Fatalf("expected canonical limit model gpt-4o, got %s", limitModel)
	}

	allowed, status, limitModel, err = modelAcl(user, "gpt-4o-latest", "gpt-4o", p, newRequestQuotaState(user))
	if allowed || status != http.StatusTooManyRequests || err == nil {
		t.Fatalf("expected second model request to be rate-limited, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if !strings.Contains(err.Error(), "RPD") {
		t.Fatalf("expected RPD error, got %v", err)
	}
	if got := p.local.Get(modelDailyRequestKey(user.ID, limitModel, date)); got != 1 {
		t.Fatalf("expected model daily request counter to stay at 1, got %d", got)
	}
}

func TestSingleModeModelAclSeedsDailyCountersFromUsageSnapshot(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, true, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: conf.MaxInt64Limit,
			RPD: 1,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: 100,
		},
	}

	// Usage snapshots are stored under the resolved billing model.
	seedQuotaUsageSnapshot(t, redisClient, user.ID, date, &repo.UserStats{
		ModelStats: repo.ModelStats{},
		ModelUsage: map[string]*repo.ModelStats{
			"gpt-4o": {
				Requests:   1,
				Prompt:     60,
				Completion: 50,
			},
		},
	})

	allowed, status, limitModel, err := modelAcl(user, "gpt-4o-latest", "gpt-4o", p, newRequestQuotaState(user))
	if allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "RPD") {
		t.Fatalf("expected restored model request to hit RPD, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if limitModel != "gpt-4o" {
		t.Fatalf("expected canonical limit model gpt-4o, got %s", limitModel)
	}
	if got := p.local.Get(modelDailyRequestKey(user.ID, limitModel, date)); got != 1 {
		t.Fatalf("expected restored model daily request counter 1, got %d", got)
	}
	if got := p.local.Get(modelDailyTokenKey(user.ID, limitModel, date)); got != 110 {
		t.Fatalf("expected restored model daily token counter 110, got %d", got)
	}
}

func TestSingleModeModelAclSeedsDailyTokenCounterFromUsageSnapshot(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, true, redisClient)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: conf.MaxInt64Limit,
			RPD: conf.MaxInt64Limit,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: 100,
		},
	}

	// Usage snapshots are stored under the resolved billing model.
	seedQuotaUsageSnapshot(t, redisClient, user.ID, date, &repo.UserStats{
		ModelStats: repo.ModelStats{},
		ModelUsage: map[string]*repo.ModelStats{
			"gpt-4o": {
				Prompt:     60,
				Completion: 50,
			},
		},
	})

	allowed, status, limitModel, err := modelAcl(user, "gpt-4o-latest", "gpt-4o", p, newRequestQuotaState(user))
	if allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "TPD") {
		t.Fatalf("expected restored model request to hit TPD, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if limitModel != "gpt-4o" {
		t.Fatalf("expected canonical limit model gpt-4o, got %s", limitModel)
	}
}

func TestSingleModeModelAclUsesTokenWindows(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: conf.MaxInt64Limit,
			RPD: conf.MaxInt64Limit,
			TPM: 10,
			TPH: conf.MaxInt64Limit,
			TPD: conf.MaxInt64Limit,
		},
	}

	p.local.Set(fmt.Sprintf("TPM:%d:%s", user.ID, "gpt-4o"), 11, time.Hour)
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "TPM") {
		t.Fatalf("expected model TPM limit, got allowed=%v status=%d err=%v", allowed, status, err)
	}
}

func TestOwnerConfigModelLimitAppliesWhenUserModelLimitMissing(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_LIMITS", `{"gpt-4o":{"rpd":1}}`); err != nil {
		t.Fatalf("failed to seed owner model limit: %v", err)
	}

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.OID = 1

	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("first owner-configured model request unexpected result: allowed=%v status=%d err=%v", allowed, status, err)
	}
	limit, ok := getEffectiveModelLimit(user, "gpt-4o")
	if !ok || limit.RPM != 1 || limit.RPH != 1 || limit.RPD != 1 {
		t.Fatalf("expected normalized owner-configured limit 1/1/1, got %+v ok=%v", limit, ok)
	}
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "RPM 1") {
		t.Fatalf("second owner-configured model request should hit normalized RPM 1, got allowed=%v status=%d err=%v", allowed, status, err)
	}
}

func TestRole8InheritsOwnerConfigModelLimit(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_LIMITS", `{"gpt-4o":{"rpd":1}}`); err != nil {
		t.Fatalf("failed to seed owner model limit: %v", err)
	}

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.OID = 1
	user.Role = 8

	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("first role 8 model request unexpected result: allowed=%v status=%d err=%v", allowed, status, err)
	}
	limit, ok := getEffectiveModelLimit(user, "gpt-4o")
	if !ok || limit.RPM != 1 || limit.RPH != 1 || limit.RPD != 1 {
		t.Fatalf("expected role 8 to inherit normalized owner-configured limit 1/1/1, got %+v ok=%v", limit, ok)
	}
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "RPM 1") {
		t.Fatalf("second role 8 model request should hit inherited RPM 1, got allowed=%v status=%d err=%v", allowed, status, err)
	}
}

func TestOwnerConfigModelTokenLimitAppliesWhenUserModelLimitMissing(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_LIMITS", `{"gpt-4o":{"tpm":10}}`); err != nil {
		t.Fatalf("failed to seed owner model token limit: %v", err)
	}

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.OID = 1

	p.local.Set(fmt.Sprintf("TPM:%d:%s", user.ID, "gpt-4o"), 11, time.Hour)
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "TPM") {
		t.Fatalf("owner-configured model TPM limit should apply, got allowed=%v status=%d err=%v", allowed, status, err)
	}
}

func TestModelAclIgnoresRequestedAliasLimitWhenActualModelDiffers(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"claude-opus-4-6": {
			RPM: 1,
			RPH: 1,
			RPD: 1,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: conf.MaxInt64Limit,
		},
	}

	allowed, status, limitModel, err := modelAcl(user, "claude-opus-4-6", "gpt-5.4", p, newRequestQuotaState(user))
	if !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("alias-only limit should not apply to actual model, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if limitModel != "" {
		t.Fatalf("expected no resolved limit model when actual model has no limit, got %q", limitModel)
	}
}

func TestSingleModeModelCooldownClearsWhenLimitIncreases(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: 1,
			RPD: conf.MaxInt64Limit,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: conf.MaxInt64Limit,
		},
	}

	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("first model request unexpected result: allowed=%v status=%d err=%v", allowed, status, err)
	}
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); allowed || status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "RPH") {
		t.Fatalf("second model request should hit RPH, got allowed=%v status=%d err=%v", allowed, status, err)
	}

	limit := user.ModelLimits["gpt-4o"]
	limit.RPH = 5
	user.ModelLimits["gpt-4o"] = limit

	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, newRequestQuotaState(user)); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("model limit increase should clear stale cooldown, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if p.local.Exists(modelCooldownKey(user.ID, "gpt-4o")) {
		t.Fatalf("expected stale model cooldown to be cleared after limit increase")
	}
	if got := p.local.Get(fmt.Sprintf("RPH:%d:%s", user.ID, "gpt-4o")); got != 3 {
		t.Fatalf("expected model hourly counter to continue from previous usage, got %d", got)
	}
}

func TestRole3RateLimitFallsBackToPaygWithoutCounterPollution(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.Role = 3
	user.RPD = 1
	user.CreditBalance = splitFundingCredits()

	quota := newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if quota.fundingSource() != models.FundingSourceSubscription {
		t.Fatalf("expected first request to use subscription funding, got %s", quota.fundingSource())
	}

	quota = newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("second request should fall back to payg, got allowed=%v reason=%s", allowed, reason)
	}
	if quota.fundingSource() != models.FundingSourcePayg {
		t.Fatalf("expected fallback funding source payg, got %s", quota.fundingSource())
	}
	if got := p.local.Get(userDailyRequestKey(user.ID, date)); got != 1 {
		t.Fatalf("expected subscription request counter to stay at 1, got %d", got)
	}
}

func TestRole3RateLimitFallsBackToPaygForHourlyRequestLimit(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.Role = 3
	user.RPH = 1
	user.CreditBalance = splitFundingCredits()

	quota := newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}
	if quota.fundingSource() != models.FundingSourceSubscription {
		t.Fatalf("expected first request to use subscription funding, got %s", quota.fundingSource())
	}

	quota = newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("second request should fall back to payg, got allowed=%v reason=%s", allowed, reason)
	}
	if quota.fundingSource() != models.FundingSourcePayg {
		t.Fatalf("expected fallback funding source payg, got %s", quota.fundingSource())
	}
	if got := p.local.Get(fmt.Sprintf("RPH:%d", user.ID)); got != 1 {
		t.Fatalf("expected subscription hourly counter to stay at 1, got %d", got)
	}
}

func TestRole2RateLimitStaysStrictEvenWithPaygBalance(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	date := time.Now().Format(conf.DateFormat)
	p := newRateLimitProxy(date)
	user := unlimitedUser()
	user.Role = 2
	user.RPD = 1
	user.CreditBalance = splitFundingCredits()

	quota := newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); !allowed || reason != "ok" {
		t.Fatalf("first request unexpected result: allowed=%v reason=%s", allowed, reason)
	}

	quota = newRequestQuotaState(user)
	if allowed, reason := p.RateLimit(user, quota); allowed || reason != "RPD" {
		t.Fatalf("second request should remain blocked, got allowed=%v reason=%s", allowed, reason)
	}
}

func TestRole3ModelAclFallsBackToPaygWithoutCounterPollution(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.Role = 3
	user.CreditBalance = splitFundingCredits()
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: conf.MaxInt64Limit,
			RPH: 1,
			RPD: conf.MaxInt64Limit,
			TPM: conf.MaxInt64Limit,
			TPH: conf.MaxInt64Limit,
			TPD: conf.MaxInt64Limit,
		},
	}

	quota := newRequestQuotaState(user)
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, quota); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("first model request unexpected result: allowed=%v status=%d err=%v", allowed, status, err)
	}
	if quota.fundingSource() != models.FundingSourceSubscription {
		t.Fatalf("expected first model request to use subscription funding, got %s", quota.fundingSource())
	}

	quota = newRequestQuotaState(user)
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, quota); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("second model request should fall back to payg, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if quota.fundingSource() != models.FundingSourcePayg {
		t.Fatalf("expected model fallback funding payg, got %s", quota.fundingSource())
	}
	if got := p.local.Get(fmt.Sprintf("RPH:%d:%s", user.ID, "gpt-4o")); got != 1 {
		t.Fatalf("expected model hourly counter to stay at 1, got %d", got)
	}
}

func TestRole0ModelAclSkipsBusinessLimitChecks(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	p := newRateLimitProxy(time.Now().Format(conf.DateFormat))
	user := unlimitedUser()
	user.Role = 0
	user.ModelLimits = models.ModelLimits{
		"gpt-4o": {
			RPM: 1,
			RPH: 1,
			RPD: 1,
			TPM: 1,
			TPH: 1,
			TPD: 1,
		},
	}

	quota := newRequestQuotaState(user)
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, quota); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("expected disabled quota profile to skip model limit checks, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if allowed, status, _, err := modelAcl(user, "gpt-4o", "gpt-4o", p, quota); !allowed || status != http.StatusOK || err != nil {
		t.Fatalf("expected repeated request to keep skipping model limit checks, got allowed=%v status=%d err=%v", allowed, status, err)
	}
	if got := p.local.Get(modelDailyRequestKey(user.ID, "gpt-4o", p.date)); got != 0 {
		t.Fatalf("expected disabled quota profile not to touch model counters, got %d", got)
	}
}
