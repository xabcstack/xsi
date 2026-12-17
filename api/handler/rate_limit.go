package handler

import (
	"fmt"
	"strconv"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

const (
	requestLimitThreshold int64 = 1000000000000
	tokenLimitThreshold   int64 = 9000000000000
)

type limitReasonCode int64

const (
	limitReasonNone limitReasonCode = iota
	limitReasonRPM
	limitReasonRPH
	limitReasonRPD
	limitReasonTPM
	limitReasonTPH
	limitReasonTPD
)

func hasRequestLimit(limit int64) bool {
	return limit < requestLimitThreshold
}

func hasTokenLimit(limit int64) bool {
	return limit < tokenLimitThreshold
}

func userHasAnyRateLimit(user *models.User) bool {
	if user == nil {
		return false
	}
	return hasRequestLimit(user.RPM) ||
		hasRequestLimit(user.RPH) ||
		hasRequestLimit(user.RPD) ||
		hasTokenLimit(user.TPM) ||
		hasTokenLimit(user.TPH) ||
		hasTokenLimit(user.TPD)
}

func modelLimitEnabled(limit models.ModelLimit) bool {
	return hasRequestLimit(limit.RPM) ||
		hasRequestLimit(limit.RPH) ||
		hasRequestLimit(limit.RPD) ||
		hasTokenLimit(limit.TPM) ||
		hasTokenLimit(limit.TPH) ||
		hasTokenLimit(limit.TPD)
}

func limitReasonFromString(reason string) limitReasonCode {
	switch reason {
	case "RPM":
		return limitReasonRPM
	case "RPH":
		return limitReasonRPH
	case "RPD":
		return limitReasonRPD
	case "TPM":
		return limitReasonTPM
	case "TPH":
		return limitReasonTPH
	case "TPD":
		return limitReasonTPD
	default:
		return limitReasonNone
	}
}

func limitReasonString(code limitReasonCode) string {
	switch code {
	case limitReasonRPM:
		return "RPM"
	case limitReasonRPH:
		return "RPH"
	case limitReasonRPD:
		return "RPD"
	case limitReasonTPM:
		return "TPM"
	case limitReasonTPH:
		return "TPH"
	case limitReasonTPD:
		return "TPD"
	default:
		return ""
	}
}

func userCooldownKey(userID uint) string {
	return fmt.Sprintf("cooldown:%d", userID)
}

func modelCooldownKey(userID uint, model string) string {
	return fmt.Sprintf("cooldown:%d:%s", userID, model)
}

func userDailyRequestKey(userID uint, date string) string {
	return fmt.Sprintf("rpd_day:%s:%d", date, userID)
}

func userDailyTokenKey(userID uint, date string) string {
	return fmt.Sprintf("tpd_day:%s:%d", date, userID)
}

func modelDailyRequestKey(userID uint, model, date string) string {
	return fmt.Sprintf("rpd_day:%s:%d:%s", date, userID, model)
}

func modelDailyTokenKey(userID uint, model, date string) string {
	return fmt.Sprintf("tpd_day:%s:%d:%s", date, userID, model)
}

func singleModeUserDaySeedKey(userID uint, date string) string {
	return fmt.Sprintf("seed_day:%s:%d", date, userID)
}

func singleModeModelDaySeedKey(userID uint, model, date string) string {
	return fmt.Sprintf("seed_day:%s:%d:%s", date, userID, model)
}

func (p *ProxyHandler) limitDate() string {
	if p != nil {
		date, _ := p.currentUsagePeriod()
		if date != "" {
			return date
		}
	}
	return time.Now().Format(conf.DateFormat)
}

func dayCounterTTL(now time.Time) time.Duration {
	nextMidnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	ttl := nextMidnight.Sub(now) + 24*time.Hour
	if ttl <= 0 {
		return 24 * time.Hour
	}
	return ttl
}

func cooldownTTL(reason limitReasonCode, now time.Time) time.Duration {
	switch reason {
	case limitReasonRPM, limitReasonTPM:
		return time.Minute
	case limitReasonRPH, limitReasonTPH:
		return time.Hour
	case limitReasonRPD, limitReasonTPD:
		nextMidnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		return nextMidnight.Sub(now)
	default:
		return 0
	}
}

func getInt64Value(raw string) int64 {
	if raw == "" {
		return 0
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return val
}

func dailyUsageTokenCount(stats *repo.UserStats) int64 {
	if stats == nil {
		return 0
	}
	return int64(tokenSummaryFromUserStats(stats).ProcessedTotal)
}

func sumModelUsageForCandidates(stats *repo.UserStats, candidates []string) (int64, int64) {
	if stats == nil || len(stats.ModelUsage) == 0 {
		return 0, 0
	}

	var requests int64
	var tokens int64
	for _, candidate := range candidates {
		modelStats, ok := stats.ModelUsage[candidate]
		if !ok || modelStats == nil {
			continue
		}
		requests += int64(modelStats.Requests)
		tokens += int64(tokenSummaryFromModelStats(modelStats).ProcessedTotal)
	}
	return requests, tokens
}

func (p *ProxyHandler) rateLimitUsageStats(user *models.User, date string, quota *requestQuotaState) *repo.UserStats {
	if p == nil || p.usage == nil || user == nil || date == "" {
		return nil
	}
	if quota != nil && quota.shouldTrackBusinessUsage() {
		return p.usage.GetUserQuotaUsageStrict(conf.Redis, user.ID, date)
	}
	return p.usage.GetUserUsage(conf.Redis, user.ID, date)
}

func (p *ProxyHandler) ensureSingleModeUserDayCountersLoaded(user *models.User, date string, quota *requestQuotaState) {
	if !conf.SingleMode || p == nil || p.local == nil || user == nil || date == "" {
		return
	}

	seedKey := singleModeUserDaySeedKey(user.ID, date)
	if p.local.Exists(seedKey) {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.Lock()
	defer userMu.Unlock()

	if p.local.Exists(seedKey) {
		return
	}

	now := time.Now()
	ttl := dayCounterTTL(now)
	stats := p.rateLimitUsageStats(user, date, quota)
	requests := int64(0)
	tokens := int64(0)
	if stats != nil {
		requests = int64(stats.Requests)
		tokens = dailyUsageTokenCount(stats)
	}

	p.local.SetWithExpiry(userDailyRequestKey(user.ID, date), requests, ttl)
	p.local.SetWithExpiry(userDailyTokenKey(user.ID, date), tokens, ttl)
	p.local.Set(seedKey, 1, ttl)
}

func (p *ProxyHandler) ensureSingleModeModelDayCountersLoaded(user *models.User, limitModel, date string, quota *requestQuotaState) {
	if !conf.SingleMode || p == nil || p.local == nil || user == nil || limitModel == "" || date == "" {
		return
	}

	seedKey := singleModeModelDaySeedKey(user.ID, limitModel, date)
	if p.local.Exists(seedKey) {
		return
	}

	userMu := p.getUserLock(user.ID)
	userMu.Lock()
	defer userMu.Unlock()

	if p.local.Exists(seedKey) {
		return
	}

	now := time.Now()
	ttl := dayCounterTTL(now)
	stats := p.rateLimitUsageStats(user, date, quota)
	requests, tokens := sumModelUsageForCandidates(stats, []string{limitModel})

	p.local.SetWithExpiry(modelDailyRequestKey(user.ID, limitModel, date), requests, ttl)
	p.local.SetWithExpiry(modelDailyTokenKey(user.ID, limitModel, date), tokens, ttl)
	p.local.Set(seedKey, 1, ttl)
}

func (p *ProxyHandler) getCounterValue(key string) int64 {
	if conf.SingleMode {
		return p.local.Get(key)
	}
	if conf.Redis == nil {
		return 0
	}
	raw, err := conf.Redis.Get(key)
	if err != nil {
		return 0
	}
	return getInt64Value(raw)
}

func (p *ProxyHandler) getBackendCounterValue(localKey, redisKey string) int64 {
	if conf.SingleMode {
		return p.local.Get(localKey)
	}
	if conf.Redis == nil {
		return 0
	}
	raw, err := conf.Redis.Get(redisKey)
	if err != nil {
		return 0
	}
	return getInt64Value(raw)
}

func (p *ProxyHandler) incrDayCounter(key string, delta int64, now time.Time) {
	ttl := dayCounterTTL(now)
	if conf.SingleMode {
		p.local.IncrWithExpiry(key, delta, ttl)
		return
	}
	if conf.Redis == nil {
		return
	}
	_, _ = conf.Redis.IncrByWithExpiry(key, delta, ttl)
}

func (p *ProxyHandler) tryConsumeDailyRequest(key string, limit int64, now time.Time) bool {
	ttl := dayCounterTTL(now)
	if conf.SingleMode {
		_, allowed, _ := p.local.TryIncrWithCapAndExpiry(key, 1, limit, ttl)
		return allowed
	}
	if conf.Redis == nil {
		return true
	}
	allowed, _, err := conf.Redis.TryIncrWithCapAndExpiry(key, 1, limit, ttl)
	if err != nil {
		return true
	}
	return allowed
}

type consumedWindowCounter struct {
	localKey string
	redisKey string
}

func userRequestWindowKeys(userID uint, code limitReasonCode) (string, string, time.Duration) {
	switch code {
	case limitReasonRPM:
		return fmt.Sprintf("RPM:%d", userID), fmt.Sprintf("rpm:%d", userID), time.Minute
	case limitReasonRPH:
		return fmt.Sprintf("RPH:%d", userID), fmt.Sprintf("rph:%d", userID), time.Hour
	default:
		return "", "", 0
	}
}

func userTokenWindowKeys(userID uint, code limitReasonCode) (string, string) {
	switch code {
	case limitReasonTPM:
		return fmt.Sprintf("TPM:%d", userID), fmt.Sprintf("tpm:%d", userID)
	case limitReasonTPH:
		return fmt.Sprintf("TPH:%d", userID), fmt.Sprintf("tph:%d", userID)
	default:
		return "", ""
	}
}

func modelRequestWindowKeys(userID uint, model string, code limitReasonCode) (string, string, time.Duration) {
	switch code {
	case limitReasonRPM:
		return fmt.Sprintf("RPM:%d:%s", userID, model), fmt.Sprintf("rpm:%s:%d", model, userID), time.Minute
	case limitReasonRPH:
		return fmt.Sprintf("RPH:%d:%s", userID, model), fmt.Sprintf("rph:%s:%d", model, userID), time.Hour
	default:
		return "", "", 0
	}
}

func modelTokenWindowKeys(userID uint, model string, code limitReasonCode) (string, string) {
	switch code {
	case limitReasonTPM:
		return fmt.Sprintf("TPM:%d:%s", userID, model), fmt.Sprintf("tpm:%s:%d", model, userID)
	case limitReasonTPH:
		return fmt.Sprintf("TPH:%d:%s", userID, model), fmt.Sprintf("tph:%s:%d", model, userID)
	default:
		return "", ""
	}
}

func (p *ProxyHandler) tryConsumeWindowCounter(localKey, redisKey string, limit int64, ttl time.Duration) bool {
	if localKey == "" || limit <= 0 {
		return true
	}
	if conf.SingleMode {
		_, allowed, _ := p.local.TryIncrWithCapAndExpiry(localKey, 1, limit, ttl)
		return allowed
	}
	if conf.Redis == nil {
		return true
	}
	allowed, _, err := conf.Redis.TryIncrWithCapAndExpiry(redisKey, 1, limit, ttl)
	if err != nil {
		return true
	}
	return allowed
}

func (p *ProxyHandler) rollbackWindowCounters(consumed []consumedWindowCounter) {
	for i := len(consumed) - 1; i >= 0; i-- {
		counter := consumed[i]
		if conf.SingleMode {
			p.local.Add(counter.localKey, -1)
			continue
		}
		if conf.Redis != nil {
			_, _ = conf.Redis.IncrKey(counter.redisKey, -1)
		}
	}
}

func (p *ProxyHandler) getCooldownReason(key string) limitReasonCode {
	if conf.SingleMode {
		return limitReasonCode(p.local.Get(key))
	}
	if conf.Redis == nil {
		return limitReasonNone
	}
	raw, err := conf.Redis.Get(key)
	if err != nil {
		return limitReasonNone
	}
	return limitReasonCode(getInt64Value(raw))
}

func (p *ProxyHandler) touchCooldown(key string, reason limitReasonCode, now time.Time) {
	ttl := cooldownTTL(reason, now)
	if ttl <= 0 {
		return
	}
	if conf.SingleMode {
		p.local.Set(key, int64(reason), ttl)
		return
	}
	if conf.Redis == nil {
		return
	}
	_ = conf.Redis.Set(key, int64(reason), ttl)
}

func (p *ProxyHandler) clearRuntimeKey(key string) {
	if key == "" {
		return
	}
	if conf.SingleMode {
		p.local.DelKeys(key)
		return
	}
	if conf.Redis == nil {
		return
	}
	_ = conf.Redis.Delete(key)
}

func (p *ProxyHandler) userCooldownStillActive(user *models.User, reason limitReasonCode, date string) bool {
	if user == nil {
		return false
	}

	switch reason {
	case limitReasonRPM:
		if !hasRequestLimit(user.RPM) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("RPM:%d", user.ID),
			fmt.Sprintf("rpm:%d", user.ID),
		) > user.RPM
	case limitReasonRPH:
		if !hasRequestLimit(user.RPH) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("RPH:%d", user.ID),
			fmt.Sprintf("rph:%d", user.ID),
		) > user.RPH
	case limitReasonRPD:
		if !hasRequestLimit(user.RPD) {
			return false
		}
		return p.getCounterValue(userDailyRequestKey(user.ID, date)) >= user.RPD
	case limitReasonTPM:
		if !hasTokenLimit(user.TPM) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("TPM:%d", user.ID),
			fmt.Sprintf("tpm:%d", user.ID),
		) > user.TPM
	case limitReasonTPH:
		if !hasTokenLimit(user.TPH) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("TPH:%d", user.ID),
			fmt.Sprintf("tph:%d", user.ID),
		) > user.TPH
	case limitReasonTPD:
		if !hasTokenLimit(user.TPD) {
			return false
		}
		return p.getCounterValue(userDailyTokenKey(user.ID, date)) > user.TPD
	default:
		return false
	}
}

func (p *ProxyHandler) modelCooldownStillActive(userID uint, model string, limit models.ModelLimit, reason limitReasonCode, date string) bool {
	if userID == 0 || model == "" {
		return false
	}

	switch reason {
	case limitReasonRPM:
		if !hasRequestLimit(limit.RPM) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("RPM:%d:%s", userID, model),
			fmt.Sprintf("rpm:%s:%d", model, userID),
		) > limit.RPM
	case limitReasonRPH:
		if !hasRequestLimit(limit.RPH) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("RPH:%d:%s", userID, model),
			fmt.Sprintf("rph:%s:%d", model, userID),
		) > limit.RPH
	case limitReasonRPD:
		if !hasRequestLimit(limit.RPD) {
			return false
		}
		return p.getCounterValue(modelDailyRequestKey(userID, model, date)) >= limit.RPD
	case limitReasonTPM:
		if !hasTokenLimit(limit.TPM) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("TPM:%d:%s", userID, model),
			fmt.Sprintf("tpm:%s:%d", model, userID),
		) > limit.TPM
	case limitReasonTPH:
		if !hasTokenLimit(limit.TPH) {
			return false
		}
		return p.getBackendCounterValue(
			fmt.Sprintf("TPH:%d:%s", userID, model),
			fmt.Sprintf("tph:%s:%d", model, userID),
		) > limit.TPH
	case limitReasonTPD:
		if !hasTokenLimit(limit.TPD) {
			return false
		}
		return p.getCounterValue(modelDailyTokenKey(userID, model, date)) > limit.TPD
	default:
		return false
	}
}

func (p *ProxyHandler) activeCooldown(key string, now time.Time, stillActive func(limitReasonCode) bool) (string, bool) {
	reason := p.getCooldownReason(key)
	if reason == limitReasonNone {
		return "", false
	}
	if limitReasonString(reason) == "" {
		p.clearRuntimeKey(key)
		return "", false
	}
	if stillActive != nil && !stillActive(reason) {
		p.clearRuntimeKey(key)
		return "", false
	}
	p.touchCooldown(key, reason, now)
	return limitReasonString(reason), true
}

func uniqueModelCandidates(candidates ...string) []string {
	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if _, exists := seen[candidate]; exists {
			continue
		}
		seen[candidate] = struct{}{}
		out = append(out, candidate)
	}
	return out
}

func modelCandidates(user *models.User, requestedModel, upstreamModel string) []string {
	if user == nil {
		return uniqueModelCandidates(requestedModel, upstreamModel)
	}
	canonical := resolveBillingModelFor(user.OID, requestedModel, upstreamModel, "")
	return uniqueModelCandidates(requestedModel, upstreamModel, canonical)
}

// lockedModelLimit is getEffectiveModelLimit for a user that may be the live
// cached object: it reads the one ModelLimits entry under the user lock
// instead of cloning the whole user.
func (p *ProxyHandler) lockedModelLimit(user *models.User, model string) (models.ModelLimit, bool) {
	if user == nil || model == "" {
		return models.ModelLimit{}, false
	}
	userMu := p.getUserLock(user.ID)
	userMu.RLock()
	limit, ok := user.ModelLimits[model]
	userMu.RUnlock()
	if ok {
		return limit, true
	}
	config := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if config == nil {
		return models.ModelLimit{}, false
	}
	limit, ok = config.ModelLimits[model]
	return limit, ok
}

func resolveModelLimitTargetWithConfig(user *models.User, requestedModel, upstreamModel string, config *conf.OwnerConfig) (string, models.ModelLimit, bool) {
	if upstreamModel == "" {
		return "", models.ModelLimit{}, false
	}
	if limit, ok := getEffectiveModelLimitWithConfig(user, upstreamModel, config); ok {
		return upstreamModel, limit, true
	}
	return "", models.ModelLimit{}, false
}

func displayModelName(requestedModel, upstreamModel, fallback string) string {
	for _, candidate := range []string{requestedModel, upstreamModel, fallback} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}
