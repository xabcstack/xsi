package conf

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"
)

// OwnerConfig 每个一级账户(主账户)的独立配置,作为其自身与其后代用户的系统配置
type OwnerConfig struct {
	OID uint
	// 邮件配置
	XAIMail     string
	EmailPort   string
	EmailSMTP   string
	EmailAuth   string
	EmailPass   string
	EmailSender string

	emailSenderExplicit bool

	// 映射器配置
	ModelMapper   models.ModelMapper
	ModelFailover models.ModelMapper
	// LevelMapper is the persisted configuration truth loaded from LEVEL_MAPPER.
	// RuntimeLevelMapper is an instance-local exact-match cache and must never be
	// serialized back into the owner configuration hash.
	LevelMapper        models.LevelMapper
	RuntimeLevelMapper models.LevelMapper `json:"-"`
	// runtimeLevelOverrides marks exact entries temporarily owned by
	// SwitchOver. Ordinary wildcard/identity cache fills must never overwrite
	// these entries; the switch owner restores them with a compare-and-delete.
	runtimeLevelOverrides models.AllowSet
	Resources             models.AllowSet
	ModelLimits           models.ModelLimits
	SwitchOver            map[int]int
	StickyLevels          models.LevelSet

	// 价格配置（JSON 字符串，按 pricing.json 结构，允许局部覆盖）
	Pricing string

	// 注册安全配置（仅 root 生效）
	SignupAllowDomains []string
	SignupDenyDomains  []string

	// 其他配置
	UserMinBalance float64
	UserApiBalance float64
	BalanceLimit   float64

	loadedFromRedis bool
	configVersion   int64
}

// OwnerConfigManager 管理所有主账户的配置
type OwnerConfigManager struct {
	mu           sync.RWMutex
	redis        *repo.RedisClient
	configs      map[uint]*OwnerConfig // OID -> Config
	versions     map[uint]int64        // OID -> Version
	loadFailures map[uint]time.Time    // OID -> last failed Redis load (retry backoff)
	loadGroup    singleflight.Group    // 合并同一 oid 的并发加载
	notifyGroup  singleflight.Group    // 合并同一 oid 的突发配置通知
	oidLocks     sync.Map              // OID -> *sync.Mutex, serializes load/update for one owner
}

// ownerConfigLoadRetryInterval bounds how often a failed Redis load is retried.
// Without it, a Redis outage turns every request into a synchronous reload.
const ownerConfigLoadRetryInterval = 5 * time.Second

const ownerConfigLoadMaxAttempts = 8

func ownerConfigLoadKey(oid uint) string {
	return strconv.FormatUint(uint64(oid), 10)
}

func (ocm *OwnerConfigManager) oidLock(oid uint) *sync.Mutex {
	lock, _ := ocm.oidLocks.LoadOrStore(oid, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func cloneStringSlice(src []string) []string {
	if len(src) == 0 {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

func cloneModelMapper(src models.ModelMapper) models.ModelMapper {
	if len(src) == 0 {
		return make(models.ModelMapper)
	}
	dst := make(models.ModelMapper, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneLevelMapper(src models.LevelMapper) models.LevelMapper {
	if len(src) == 0 {
		return make(models.LevelMapper)
	}
	dst := make(models.LevelMapper, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func levelMappersEqual(left, right models.LevelMapper) bool {
	if len(left) != len(right) {
		return false
	}
	for model, level := range left {
		if other, ok := right[model]; !ok || other != level {
			return false
		}
	}
	return true
}

func cloneAllowSet(src models.AllowSet) models.AllowSet {
	if len(src) == 0 {
		return make(models.AllowSet)
	}
	dst := make(models.AllowSet, len(src))
	for key := range src {
		dst[key] = struct{}{}
	}
	return dst
}

func cloneModelLimits(src models.ModelLimits) models.ModelLimits {
	if len(src) == 0 {
		return make(models.ModelLimits)
	}
	dst := make(models.ModelLimits, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneSwitchOver(src map[int]int) map[int]int {
	if len(src) == 0 {
		return make(map[int]int)
	}
	dst := make(map[int]int, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneLevelSet(src models.LevelSet) models.LevelSet {
	if len(src) == 0 {
		return make(models.LevelSet)
	}
	dst := make(models.LevelSet, len(src))
	for key := range src {
		dst[key] = struct{}{}
	}
	return dst
}

func CloneOwnerConfig(config *OwnerConfig) *OwnerConfig {
	if config == nil {
		return nil
	}

	return &OwnerConfig{
		OID:                   config.OID,
		XAIMail:               config.XAIMail,
		EmailPort:             config.EmailPort,
		EmailSMTP:             config.EmailSMTP,
		EmailAuth:             config.EmailAuth,
		EmailPass:             config.EmailPass,
		EmailSender:           config.EmailSender,
		emailSenderExplicit:   config.emailSenderExplicit,
		ModelMapper:           cloneModelMapper(config.ModelMapper),
		ModelFailover:         cloneModelMapper(config.ModelFailover),
		LevelMapper:           cloneLevelMapper(config.LevelMapper),
		RuntimeLevelMapper:    cloneLevelMapper(config.RuntimeLevelMapper),
		runtimeLevelOverrides: cloneAllowSet(config.runtimeLevelOverrides),
		Resources:             cloneAllowSet(config.Resources),
		ModelLimits:           cloneModelLimits(config.ModelLimits),
		SwitchOver:            cloneSwitchOver(config.SwitchOver),
		StickyLevels:          cloneLevelSet(config.StickyLevels),
		Pricing:               config.Pricing,
		SignupAllowDomains:    cloneStringSlice(config.SignupAllowDomains),
		SignupDenyDomains:     cloneStringSlice(config.SignupDenyDomains),
		UserMinBalance:        config.UserMinBalance,
		UserApiBalance:        config.UserApiBalance,
		BalanceLimit:          config.BalanceLimit,
		loadedFromRedis:       config.loadedFromRedis,
		configVersion:         config.configVersion,
	}
}

// cloneOwnerConfigForRuntimeUpdate keeps the persisted snapshot immutable
// while copying only the two maps a runtime cache write can change. All other
// maps are themselves immutable copy-on-write values owned by the snapshot.
func cloneOwnerConfigForRuntimeUpdate(config *OwnerConfig) *OwnerConfig {
	if config == nil {
		return nil
	}
	next := *config
	next.RuntimeLevelMapper = cloneLevelMapper(config.RuntimeLevelMapper)
	next.runtimeLevelOverrides = cloneAllowSet(config.runtimeLevelOverrides)
	return &next
}

// RuntimeLevelIsOverride reports whether model is currently controlled by a
// temporary SwitchOver entry rather than the ordinary exact-match cache.
func (config *OwnerConfig) RuntimeLevelIsOverride(model string) bool {
	if config == nil {
		return false
	}
	_, ok := config.runtimeLevelOverrides[model]
	return ok
}

var (
	OwnerConfigs    *OwnerConfigManager
	ownerConfigKeys = []string{
		"XAI_MAIL",
		"EMAIL_PORT",
		"EMAIL_SMTP",
		"EMAIL_AUTH",
		"EMAIL_PASS",
		"EMAIL_SENDER",
		"MODEL_MAPPER",
		"LEVEL_MAPPER",
		"RESOURCES",
		"SWITCH_OVER",
		"STICKY_LEVELS",
		"MODEL_FAILOVER",
		"MODEL_LIMITS",
		"PRICING",
		"SIGNUP_ALLOW_DOMAINS",
		"SIGNUP_DENY_DOMAINS",
	}

	levelMapperDelimiter  = regexp.MustCompile(`[,;]+`)
	stickyLevelsDelimiter = regexp.MustCompile(`[,;\s]+`)
)

func parseModelLimitsValue(raw string) (models.ModelLimits, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return make(models.ModelLimits), nil
	}

	var payload map[string]map[string]float64
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return nil, err
	}

	limits := make(models.ModelLimits, len(payload))
	for model, fields := range payload {
		limit := models.ModelLimit{
			RPM: MaxInt64Limit,
			RPH: MaxInt64Limit,
			RPD: MaxInt64Limit,
			TPM: MaxInt64Limit,
			TPH: MaxInt64Limit,
			TPD: MaxInt64Limit,
		}

		if rpm, ok := fields["rpm"]; ok {
			limit.RPM = int64(rpm)
		}
		if rph, ok := fields["rph"]; ok {
			limit.RPH = int64(rph)
			if limit.RPM > limit.RPH {
				limit.RPM = limit.RPH
			}
		}
		if rpd, ok := fields["rpd"]; ok {
			limit.RPD = int64(rpd)
			if limit.RPH > limit.RPD {
				limit.RPH = limit.RPD
			}
			if limit.RPM > limit.RPH {
				limit.RPM = limit.RPH
			}
		}
		if tpm, ok := fields["tpm"]; ok {
			limit.TPM = int64(tpm)
		}
		if tph, ok := fields["tph"]; ok {
			limit.TPH = int64(tph)
			if limit.TPM > limit.TPH {
				limit.TPM = limit.TPH
			}
		}
		if tpd, ok := fields["tpd"]; ok {
			limit.TPD = int64(tpd)
			if limit.TPH > limit.TPD {
				limit.TPH = limit.TPD
			}
			if limit.TPM > limit.TPH {
				limit.TPM = limit.TPH
			}
		}

		limits[model] = limit
	}

	return limits, nil
}

// NormalizeLevelMapper deduplicates and canonicalizes model level mapping strings.
// Returns the effective mapping alongside its stable string form.
func NormalizeLevelMapper(raw string) (models.LevelMapper, string) {
	mapper := make(models.LevelMapper)
	if raw != "" {
		for _, pair := range xstring.SplitString(raw, levelMapperDelimiter) {
			if pair == "" {
				continue
			}
			model, levelStr, found := strings.Cut(pair, "=")
			if !found {
				continue
			}

			model = strings.TrimSpace(model)
			levelStr = strings.TrimSpace(levelStr)
			if model == "" || levelStr == "" {
				continue
			}

			level, err := strconv.Atoi(levelStr)
			if err != nil {
				continue
			}

			mapper[model] = level
		}
	}

	return mapper, FormatLevelMapper(mapper)
}

// FormatLevelMapper produces a stable `k=v` comma-separated string ordered by level then model.
func FormatLevelMapper(mapper map[string]int) string {
	if len(mapper) == 0 {
		return ""
	}

	type pair struct {
		model string
		level int
	}

	pairs := make([]pair, 0, len(mapper))
	for model, level := range mapper {
		pairs = append(pairs, pair{model: model, level: level})
	}

	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].level == pairs[j].level {
			return pairs[i].model < pairs[j].model
		}
		return pairs[i].level < pairs[j].level
	})

	var b strings.Builder
	for idx, p := range pairs {
		if idx > 0 {
			b.WriteByte(',')
		}
		b.WriteString(p.model)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(p.level))
	}

	return b.String()
}

// NormalizeStickyLevels deduplicates and canonicalizes sticky level list strings.
// Returns the effective set and its stable comma-separated form.
func NormalizeStickyLevels(raw string) (models.LevelSet, string) {
	levels := make(models.LevelSet)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "*" || trimmed == "=" {
		return levels, ""
	}

	for _, token := range xstring.SplitString(trimmed, stickyLevelsDelimiter) {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		level, err := strconv.Atoi(token)
		if err != nil || level < 0 {
			continue
		}
		levels[level] = struct{}{}
	}

	return levels, FormatStickyLevels(levels)
}

// FormatStickyLevels produces a stable comma-separated level list ordered ascending.
func FormatStickyLevels(levels models.LevelSet) string {
	if len(levels) == 0 {
		return ""
	}

	levelList := make([]int, 0, len(levels))
	for level := range levels {
		levelList = append(levelList, level)
	}
	sort.Ints(levelList)

	parts := make([]string, len(levelList))
	for i, level := range levelList {
		parts[i] = strconv.Itoa(level)
	}

	return strings.Join(parts, ",")
}

func InitOwnerConfigManagerWithOptions(redis *repo.RedisClient, watch bool) *OwnerConfigManager {
	ocm := &OwnerConfigManager{
		redis:        redis,
		configs:      make(map[uint]*OwnerConfig),
		versions:     make(map[uint]int64),
		loadFailures: make(map[uint]time.Time),
	}

	if watch {
		// 启动配置监听器
		go ocm.watchConfigChanges()
	}

	return ocm
}

// GetOrLoadConfig 获取或加载主账户配置
func (ocm *OwnerConfigManager) GetOrLoadConfig(oid uint) *OwnerConfig {
	ocm.mu.RLock()
	config, exists := ocm.configs[oid]
	needsReload := !exists || !config.loadedFromRedis
	ocm.mu.RUnlock()

	if needsReload {
		return ocm.LoadConfig(oid)
	}

	return config
}

// runtimeConfigForOwner and publishRuntimeConfig are used while oidLock(oid)
// is held. Copying a growing runtime map therefore does not hold the manager's
// global mutex or block unrelated owners from reading their snapshots.
func (ocm *OwnerConfigManager) runtimeConfigForOwner(oid uint) (*OwnerConfig, bool) {
	ocm.mu.RLock()
	config, exists := ocm.configs[oid]
	ocm.mu.RUnlock()
	return config, exists
}

func (ocm *OwnerConfigManager) publishRuntimeConfig(oid uint, config *OwnerConfig) {
	ocm.mu.Lock()
	ocm.configs[oid] = config
	ocm.mu.Unlock()
}

// SetRuntimeLevelMapperValue fills an empty instance-local owner exact cache
// entry without changing the persisted LevelMapper configuration.
// It uses copy-on-write so previously returned configs remain immutable snapshots.
func (ocm *OwnerConfigManager) SetRuntimeLevelMapperValue(oid uint, model string, level int) {
	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists {
		baseConfig = ocm.createDefaultConfig(oid)
	}
	if _, exists := baseConfig.RuntimeLevelMapper[model]; exists {
		return
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper[model] = level
	ocm.publishRuntimeConfig(oid, next)
}

// SetRuntimeLevelMapperValueForConfig adds an exact cache entry only if the
// supplied immutable snapshot was resolved against the current persisted
// mapper. Existing runtime values are never overwritten: they may belong to a
// newer cache fill or a temporary SwitchOver override.
func (ocm *OwnerConfigManager) SetRuntimeLevelMapperValueForConfig(oid uint, expected *OwnerConfig, model string, level int) bool {
	if expected == nil {
		return false
	}

	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists || baseConfig == nil || !levelMappersEqual(baseConfig.LevelMapper, expected.LevelMapper) {
		return false
	}
	if current, exists := baseConfig.RuntimeLevelMapper[model]; exists {
		return current == level
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper[model] = level
	ocm.publishRuntimeConfig(oid, next)
	return true
}

// ReplaceRuntimeLevelMapperValueForConfig conditionally updates an ordinary
// exact cache entry after a successful cross-level retry. It may replace only
// the level observed by that request and never a SwitchOver-owned value.
func (ocm *OwnerConfigManager) ReplaceRuntimeLevelMapperValueForConfig(
	oid uint,
	expected *OwnerConfig,
	model string,
	fromLevel int,
	toLevel int,
) bool {
	if expected == nil {
		return false
	}

	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists || baseConfig == nil || !levelMappersEqual(baseConfig.LevelMapper, expected.LevelMapper) || baseConfig.RuntimeLevelIsOverride(model) {
		return false
	}
	if current, exists := baseConfig.RuntimeLevelMapper[model]; exists && current != fromLevel {
		return false
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper[model] = toLevel
	ocm.publishRuntimeConfig(oid, next)
	return true
}

// SwitchRuntimeLevelMapperValueForConfig conditionally installs a temporary
// SwitchOver value. The current exact value, when present, must still match
// fromLevel, and the persisted mapper must be the one used by the caller.
func (ocm *OwnerConfigManager) SwitchRuntimeLevelMapperValueForConfig(
	oid uint,
	expected *OwnerConfig,
	model string,
	fromLevel int,
	toLevel int,
) bool {
	if expected == nil {
		return false
	}

	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists || baseConfig == nil || !levelMappersEqual(baseConfig.LevelMapper, expected.LevelMapper) {
		return false
	}
	if current, exists := baseConfig.RuntimeLevelMapper[model]; exists && current != fromLevel {
		return false
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper[model] = toLevel
	next.runtimeLevelOverrides[model] = struct{}{}
	ocm.publishRuntimeConfig(oid, next)
	return true
}

// RestoreRuntimeLevelMapperValueForConfig restores the exact value that was
// active before SwitchOver, but only while the switch still owns the entry.
// The prior value may itself be a retry-resolved runtime cache entry and must
// therefore not be reconstructed solely from the persisted wildcard rules.
func (ocm *OwnerConfigManager) RestoreRuntimeLevelMapperValueForConfig(
	oid uint,
	expected *OwnerConfig,
	model string,
	fromLevel int,
	toLevel int,
) bool {
	if expected == nil {
		return false
	}

	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists || baseConfig == nil || !levelMappersEqual(baseConfig.LevelMapper, expected.LevelMapper) {
		return false
	}
	current, exists := baseConfig.RuntimeLevelMapper[model]
	if !exists || current != fromLevel || !baseConfig.RuntimeLevelIsOverride(model) {
		return false
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper[model] = toLevel
	delete(next.runtimeLevelOverrides, model)
	ocm.publishRuntimeConfig(oid, next)
	return true
}

// ReplaceRuntimeLevelMapperForConfig replaces a compacted cache only if no
// config or runtime writer has published a newer immutable snapshot since the
// caller computed it. Active SwitchOver ownership is preserved.
func (ocm *OwnerConfigManager) ReplaceRuntimeLevelMapperForConfig(
	oid uint,
	expected *OwnerConfig,
	mapper models.LevelMapper,
) bool {
	if expected == nil {
		return false
	}

	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	baseConfig, exists := ocm.runtimeConfigForOwner(oid)
	if !exists || baseConfig == nil || baseConfig != expected {
		return false
	}

	next := cloneOwnerConfigForRuntimeUpdate(baseConfig)
	next.RuntimeLevelMapper = cloneLevelMapper(mapper)
	next.runtimeLevelOverrides = make(models.AllowSet)
	for model := range baseConfig.runtimeLevelOverrides {
		if level, retained := baseConfig.RuntimeLevelMapper[model]; retained {
			next.RuntimeLevelMapper[model] = level
			next.runtimeLevelOverrides[model] = struct{}{}
		}
	}
	ocm.publishRuntimeConfig(oid, next)
	return true
}

func (ocm *OwnerConfigManager) LoadedConfigIDs() []uint {
	if ocm == nil {
		return nil
	}

	ocm.mu.RLock()
	ids := make([]uint, 0, len(ocm.configs))
	for oid := range ocm.configs {
		ids = append(ids, oid)
	}
	ocm.mu.RUnlock()

	sort.Slice(ids, func(i, j int) bool {
		return ids[i] < ids[j]
	})
	return ids
}

func (ocm *OwnerConfigManager) configAfterLoadFailure(oid uint) *OwnerConfig {
	ocm.mu.Lock()
	defer ocm.mu.Unlock()

	if ocm.loadFailures == nil {
		ocm.loadFailures = make(map[uint]time.Time)
	}
	ocm.loadFailures[oid] = time.Now()
	if config, exists := ocm.configs[oid]; exists {
		next := CloneOwnerConfig(config)
		next.loadedFromRedis = false
		ocm.configs[oid] = next
		return next
	}

	config := ocm.createDefaultConfig(oid)
	config.loadedFromRedis = false
	ocm.configs[oid] = config
	return config
}

func (ocm *OwnerConfigManager) configAfterLoadContention(oid uint) *OwnerConfig {
	ocm.mu.Lock()
	defer ocm.mu.Unlock()

	if config, exists := ocm.configs[oid]; exists {
		next := CloneOwnerConfig(config)
		next.loadedFromRedis = false
		ocm.configs[oid] = next
		return next
	}
	config := ocm.createDefaultConfig(oid)
	config.loadedFromRedis = false
	ocm.configs[oid] = config
	return config
}

// LoadConfig 加载特定主账户的配置。Redis I/O 在管理器锁外执行，并用
// singleflight 合并同一 oid 的并发加载；加载失败后在退避窗口内直接返回
// 现有配置，避免 Redis 故障期间每个请求都触发一次同步往返（雪崩放大）。
func (ocm *OwnerConfigManager) LoadConfig(oid uint) *OwnerConfig {
	result, _, _ := ocm.loadGroup.Do(ownerConfigLoadKey(oid), func() (interface{}, error) {
		return ocm.loadConfigOnce(oid), nil
	})
	if config, ok := result.(*OwnerConfig); ok {
		return config
	}
	return ocm.createDefaultConfig(oid)
}

func (ocm *OwnerConfigManager) loadConfigOnce(oid uint) *OwnerConfig {
	return ocm.loadConfigOnceWithObserver(oid, nil)
}

// loadConfigOnceWithObserver keeps the production path free of mutable test
// hooks while allowing package tests to pause a fetched snapshot at the exact
// cross-instance race boundary.
func (ocm *OwnerConfigManager) loadConfigOnceWithObserver(oid uint, afterSnapshot func(uint)) *OwnerConfig {
	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	return ocm.loadConfigLockedWithObserver(oid, afterSnapshot)
}

// loadConfigLockedWithObserver loads and publishes one complete Redis
// snapshot while the caller holds oidLock(oid). Update paths use this directly
// after a version gap: calling LoadConfig there would try to acquire the same
// per-owner lock through singleflight and deadlock.
func (ocm *OwnerConfigManager) loadConfigLockedWithObserver(oid uint, afterSnapshot func(uint)) *OwnerConfig {
	ocm.mu.RLock()
	existing, exists := ocm.configs[oid]
	lastFailure := ocm.loadFailures[oid]
	ocm.mu.RUnlock()

	if !lastFailure.IsZero() && time.Since(lastFailure) < ownerConfigLoadRetryInterval && exists {
		return existing
	}

	for attempt := 1; attempt <= ownerConfigLoadMaxAttempts; attempt++ {
		// 从 Redis 加载配置（锁外 I/O）
		configKey := fmt.Sprintf("conf:%d", oid)
		configData, err := ocm.redis.HGetAll(configKey)
		if err != nil {
			log.Printf("OwnerConfig: failed to load config for oid=%d: %v", oid, err)
			return ocm.configAfterLoadFailure(oid)
		}

		// 归一化产生的回写收集到这里，随后与读取到的 version 做条件回写。
		pendingWrites := map[string]string{}

		// 先从默认配置开始，再叠加 Redis 中已显式设置的字段。
		// 这样部分配置缺失时仍然可以保留环境变量默认值，避免出现
		// EMAIL_AUTH/EMAIL_PASS 已覆盖但 EMAIL_SMTP 缺失时退回零值的问题。
		config := ocm.createDefaultConfig(oid)
		config.loadedFromRedis = true

		// Email配置
		if val, ok := configData["XAI_MAIL"]; ok {
			config.XAIMail = val
		}
		if val, ok := configData["EMAIL_PORT"]; ok {
			config.EmailPort = val
		}
		if val, ok := configData["EMAIL_SMTP"]; ok {
			config.EmailSMTP = val
		}
		if val, ok := configData["EMAIL_AUTH"]; ok {
			applyEmailAuth(config, val)
		}
		if val, ok := configData["EMAIL_PASS"]; ok {
			config.EmailPass = val
		}
		if val, ok := configData["EMAIL_SENDER"]; ok {
			config.EmailSender = val
			config.emailSenderExplicit = true
		}

		// 余额配置
		if val, ok := configData["USER_MIN_BALANCE"]; ok {
			config.UserMinBalance, _ = strconv.ParseFloat(val, 64)
		}
		if val, ok := configData["USER_API_BALANCE"]; ok {
			config.UserApiBalance, _ = strconv.ParseFloat(val, 64)
		}
		config.BalanceLimit = config.UserMinBalance - 0.01

		// 模型映射
		if val, ok := configData["MODEL_MAPPER"]; ok && val != "" {
			for _, pair := range xstring.SplitString(val, levelMapperDelimiter) {
				key, value, found := strings.Cut(pair, "=")
				if found {
					config.ModelMapper[strings.TrimSpace(key)] = strings.TrimSpace(value)
				}
			}
		}

		// 模型主备映射
		if val, ok := configData["MODEL_FAILOVER"]; ok && val != "" {
			for _, pair := range xstring.SplitString(val, levelMapperDelimiter) {
				key, value, found := strings.Cut(pair, "=")
				if found {
					config.ModelFailover[strings.TrimSpace(key)] = strings.TrimSpace(value)
				}
			}
		}

		// 级别映射
		if val, ok := configData["LEVEL_MAPPER"]; ok {
			mapper, normalized := NormalizeLevelMapper(val)
			config.LevelMapper = mapper
			if normalized != val {
				pendingWrites["LEVEL_MAPPER"] = normalized
			}
		}

		// 资源权限
		if val, ok := configData["RESOURCES"]; ok && val != "" {
			for _, resource := range xstring.SplitString(val, stickyLevelsDelimiter) {
				if xstring.IsValidPath(resource) {
					config.Resources[resource] = struct{}{}
				}
			}
		}

		// 切换映射
		if val, ok := configData["SWITCH_OVER"]; ok && val != "" {
			for _, pair := range xstring.SplitString(val, levelMapperDelimiter) {
				key, value, found := strings.Cut(pair, "=")
				if found {
					from, _ := strconv.Atoi(strings.TrimSpace(key))
					to, _ := strconv.Atoi(strings.TrimSpace(value))
					if from > 0 && to > 0 {
						config.SwitchOver[from] = to
					}
				}
			}
		}

		// 粘性分组
		if val, ok := configData["STICKY_LEVELS"]; ok {
			levels, normalized := NormalizeStickyLevels(val)
			config.StickyLevels = levels
			if normalized != val {
				pendingWrites["STICKY_LEVELS"] = normalized
			}
		}

		// 模型限制
		if val, ok := configData["MODEL_LIMITS"]; ok && val != "" {
			if modelLimits, err := parseModelLimitsValue(val); err == nil {
				config.ModelLimits = modelLimits
			}
		}

		// 价格配置（原样保留，解析在 handler 层完成以避免循环依赖）
		if val, ok := configData["PRICING"]; ok {
			config.Pricing = val
		}

		if val, ok := configData["SIGNUP_ALLOW_DOMAINS"]; ok {
			rules, normalized, _ := NormalizeSignupAllowDomains(val)
			config.SignupAllowDomains = rules
			if normalized != val {
				pendingWrites["SIGNUP_ALLOW_DOMAINS"] = normalized
			}
		}

		if val, ok := configData["SIGNUP_DENY_DOMAINS"]; ok {
			rules, normalized, _ := NormalizeSignupDenyDomains(val)
			config.SignupDenyDomains = rules
			if normalized != val {
				pendingWrites["SIGNUP_DENY_DOMAINS"] = normalized
			}
		}

		if afterSnapshot != nil {
			afterSnapshot(oid)
		}

		expectedVersion := configData["version"]
		stable, err := ocm.redis.CompareAndSetVersionedHashFields(configKey, expectedVersion, pendingWrites)
		if err != nil {
			log.Printf("OwnerConfig: failed to verify config version for oid=%d: %v", oid, err)
			return ocm.configAfterLoadFailure(oid)
		}
		if !stable {
			// Another instance updated this owner after HGETALL. Discard the parsed
			// snapshot and retry; in particular, never write its normalized values
			// over the newer hash.
			continue
		}

		version, _ := strconv.ParseInt(expectedVersion, 10, 64)
		config.configVersion = version
		ocm.mu.Lock()
		// A full reload is also used for notifications about unrelated owner
		// fields. Preserve instance-local exact values (including active
		// SwitchOver ownership) when the persisted mapper they were resolved
		// against is semantically unchanged. A real LEVEL_MAPPER change starts
		// from the empty runtime maps created above.
		if previous := ocm.configs[oid]; previous != nil && levelMappersEqual(previous.LevelMapper, config.LevelMapper) {
			config.RuntimeLevelMapper = cloneLevelMapper(previous.RuntimeLevelMapper)
			config.runtimeLevelOverrides = cloneAllowSet(previous.runtimeLevelOverrides)
		}
		ocm.versions[oid] = version
		ocm.configs[oid] = config
		delete(ocm.loadFailures, oid)
		ocm.mu.Unlock()
		return config
	}

	log.Printf("OwnerConfig: config for oid=%d changed during %d consecutive load attempts", oid, ownerConfigLoadMaxAttempts)
	return ocm.configAfterLoadContention(oid)
}

// applyVersionedLocalUpdate applies a Redis write incrementally only when the
// cached config is known to be the complete snapshot immediately preceding the
// returned Redis version. A version gap means another instance wrote fields we
// have not loaded; mark the cache unavailable so readers cannot mistake that
// partial snapshot for the new version.
func (ocm *OwnerConfigManager) applyVersionedLocalUpdate(oid uint, version int64, apply func(*OwnerConfig)) bool {
	ocm.mu.Lock()
	defer ocm.mu.Unlock()

	baseConfig, configExists := ocm.configs[oid]
	localVersion, versionExists := ocm.versions[oid]
	if !configExists || baseConfig == nil || !baseConfig.loadedFromRedis || !versionExists || localVersion != version-1 {
		if configExists && baseConfig != nil {
			stale := CloneOwnerConfig(baseConfig)
			stale.loadedFromRedis = false
			ocm.configs[oid] = stale
		}
		// A successful Redis write proves the backend is reachable now. Do not let
		// an earlier read-failure backoff suppress the mandatory full reload.
		delete(ocm.loadFailures, oid)
		return false
	}

	next := CloneOwnerConfig(baseConfig)
	apply(next)
	next.loadedFromRedis = true
	next.configVersion = version
	ocm.configs[oid] = next
	ocm.versions[oid] = version
	delete(ocm.loadFailures, oid)
	return true
}

// reloadAfterVersionedWriteLocked must be called while oidLock(oid) is held.
// A nil return guarantees that the published local config is a complete Redis
// snapshot at least as new as the write that triggered the reload.
func (ocm *OwnerConfigManager) reloadAfterVersionedWriteLocked(oid uint, minimumVersion int64) error {
	ocm.loadConfigLockedWithObserver(oid, nil)

	ocm.mu.RLock()
	config := ocm.configs[oid]
	version, versionExists := ocm.versions[oid]
	loaded := config != nil && config.loadedFromRedis
	ocm.mu.RUnlock()
	if !loaded || !versionExists || version < minimumVersion {
		return fmt.Errorf(
			"reload owner config after Redis version %d: loaded=%t local_version=%d",
			minimumVersion,
			loaded,
			version,
		)
	}
	return nil
}

// UpdateConfig 更新主账户配置
func (ocm *OwnerConfigManager) UpdateConfig(oid uint, key string, value string) error {
	// 验证配置键
	if !xstring.Contains(ownerConfigKeys, key) {
		return fmt.Errorf("invalid config key: %s", key)
	}
	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	configKey := fmt.Sprintf("conf:%d", oid)

	if key == "LEVEL_MAPPER" {
		_, normalized := NormalizeLevelMapper(value)
		value = normalized
	}
	if key == "STICKY_LEVELS" {
		_, normalized := NormalizeStickyLevels(value)
		value = normalized
	}
	if key == "SIGNUP_ALLOW_DOMAINS" {
		_, normalized, _ := NormalizeSignupAllowDomains(value)
		value = normalized
	}
	if key == "SIGNUP_DENY_DOMAINS" {
		_, normalized, _ := NormalizeSignupDenyDomains(value)
		value = normalized
	}
	// 字段与版本在 Redis 内原子提交；版本由 Redis 单调递增，跨实例和同秒
	// 更新也不会复用同一个值。
	version, err := ocm.redis.UpdateVersionedHash(configKey, map[string]string{key: value})
	if err != nil {
		return err
	}

	localUpdated := ocm.applyVersionedLocalUpdate(oid, version, func(config *OwnerConfig) {
		ocm.applyConfigUpdate(config, key, value)
	})

	// 发布更新通知
	message := fmt.Sprintf("%s:%s", key, value)
	ocm.redis.Publish(fmt.Sprintf("conf:update:%d", oid), message)

	if localUpdated {
		return nil
	}
	return ocm.reloadAfterVersionedWriteLocked(oid, version)
}

// reloadConfigFromNotification always attempts a fresh read. A successful
// publisher proves Redis was reachable, so an older local failure backoff must
// not hide the notification. The caller runs this asynchronously to keep one
// slow owner from blocking notifications for every other owner.
func (ocm *OwnerConfigManager) reloadConfigFromNotification(oid uint) {
	_, _, _ = ocm.notifyGroup.Do(ownerConfigLoadKey(oid), func() (interface{}, error) {
		oidMu := ocm.oidLock(oid)
		oidMu.Lock()
		defer oidMu.Unlock()

		// Clear the failure only after acquiring the per-owner load gate. A
		// concurrent failed reader therefore cannot reinstall backoff between
		// this clear and the notification's fresh Redis read.
		ocm.mu.Lock()
		delete(ocm.loadFailures, oid)
		ocm.mu.Unlock()
		return ocm.loadConfigLockedWithObserver(oid, nil), nil
	})
}

// watchConfigChanges 监听配置变化
func (ocm *OwnerConfigManager) watchConfigChanges() {
	ticker := time.NewTicker(3 * time.Minute)
	defer ticker.Stop()

	// 订阅所有配置更新
	pubsub := ocm.redis.PSubscribe("conf:update:*")
	defer pubsub.Close()
	messages := pubsub.Channel()

	for {
		select {
		case <-ticker.C:
			// 定期检查已加载配置的版本
			for _, oid := range ocm.LoadedConfigIDs() {
				go ocm.checkConfigVersion(oid)
			}

		case msg, ok := <-messages:
			if !ok {
				return
			}
			// 处理配置更新通知
			if msg == nil {
				continue
			}
			parts := strings.Split(msg.Channel, ":")
			if len(parts) < 3 {
				continue
			}
			oid, err := strconv.ParseUint(parts[2], 10, 32)
			if err != nil || oid == 0 {
				continue
			}
			go ocm.reloadConfigFromNotification(uint(oid))
		}
	}
}

// checkConfigVersion 检查配置版本
func (ocm *OwnerConfigManager) checkConfigVersion(oid uint) {
	configKey := fmt.Sprintf("conf:%d", oid)
	if version, err := ocm.redis.HGet(configKey, "version"); err == nil {
		ocm.mu.RLock()
		currentVersion := ocm.versions[oid]
		ocm.mu.RUnlock()
		if v, _ := strconv.ParseInt(version, 10, 64); v != currentVersion {
			ocm.loadGroup.Forget(ownerConfigLoadKey(oid))
			ocm.LoadConfig(oid)
		}
	}
}

// createDefaultConfig 创建默认配置
func (ocm *OwnerConfigManager) createDefaultConfig(oid uint) *OwnerConfig {
	defaultEmailAuth := GetEnv("EMAIL_AUTH")
	defaultSender, emailSenderExplicit := defaultEmailSender(defaultEmailAuth)
	return &OwnerConfig{
		OID:                   oid,
		XAIMail:               GetEnv("XAI_MAIL"),
		EmailPort:             GetEnv("EMAIL_PORT", "465"),
		EmailSMTP:             GetEnv("EMAIL_SMTP"),
		EmailAuth:             defaultEmailAuth,
		EmailPass:             GetEnv("EMAIL_PASS"),
		EmailSender:           defaultSender,
		emailSenderExplicit:   emailSenderExplicit,
		ModelMapper:           make(models.ModelMapper),
		ModelFailover:         make(models.ModelMapper),
		LevelMapper:           make(models.LevelMapper),
		RuntimeLevelMapper:    make(models.LevelMapper),
		runtimeLevelOverrides: make(models.AllowSet),
		Resources:             make(models.AllowSet),
		ModelLimits:           make(models.ModelLimits),
		SwitchOver:            make(map[int]int),
		StickyLevels:          make(models.LevelSet),
		loadedFromRedis:       false,
	}
}

// UpdateConfigs 批量更新配置
func (ocm *OwnerConfigManager) UpdateConfigs(oid uint, configs map[string]string) error {
	// 验证所有配置键
	for key := range configs {
		if !xstring.Contains(ownerConfigKeys, key) {
			return fmt.Errorf("invalid config key: %s", key)
		}
	}
	if len(configs) == 0 {
		return nil
	}
	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	configKey := fmt.Sprintf("conf:%d", oid)

	// 先归一化，再把整批字段和单调版本作为一个 Redis 原子操作提交。
	for key, value := range configs {
		sanitized := value
		if key == "LEVEL_MAPPER" {
			_, normalized := NormalizeLevelMapper(value)
			sanitized = normalized
		}
		if key == "STICKY_LEVELS" {
			_, normalized := NormalizeStickyLevels(value)
			sanitized = normalized
		}
		if key == "SIGNUP_ALLOW_DOMAINS" {
			_, normalized, _ := NormalizeSignupAllowDomains(value)
			sanitized = normalized
		}
		if key == "SIGNUP_DENY_DOMAINS" {
			_, normalized, _ := NormalizeSignupDenyDomains(value)
			sanitized = normalized
		}
		configs[key] = sanitized
	}

	version, err := ocm.redis.UpdateVersionedHash(configKey, configs)
	if err != nil {
		return err
	}

	localUpdated := ocm.applyVersionedLocalUpdate(oid, version, func(config *OwnerConfig) {
		for key, value := range configs {
			if key == "EMAIL_SENDER" {
				continue
			}
			ocm.applyConfigUpdate(config, key, value)
		}
		if value, ok := configs["EMAIL_SENDER"]; ok {
			ocm.applyConfigUpdate(config, "EMAIL_SENDER", value)
		}
	})

	// 发布更新通知
	ocm.redis.Publish(fmt.Sprintf("conf:update:%d", oid), "batch_update")

	if localUpdated {
		return nil
	}
	return ocm.reloadAfterVersionedWriteLocked(oid, version)
}

// applyConfigUpdate 应用配置更新
func (ocm *OwnerConfigManager) applyConfigUpdate(config *OwnerConfig, key string, value string) {
	switch key {
	case "XAI_MAIL":
		config.XAIMail = value
	case "EMAIL_PORT":
		config.EmailPort = value
	case "EMAIL_SMTP":
		config.EmailSMTP = value
	case "EMAIL_AUTH":
		applyEmailAuth(config, value)
	case "EMAIL_PASS":
		config.EmailPass = value
	case "EMAIL_SENDER":
		config.EmailSender = value
		config.emailSenderExplicit = true
	case "RESOURCES":
		resources := make(models.AllowSet)
		for _, resource := range xstring.SplitString(value, stickyLevelsDelimiter) {
			if xstring.IsValidPath(resource) {
				resources[resource] = struct{}{}
			}
		}
		config.Resources = resources
	case "MODEL_MAPPER":
		modelMapper := make(models.ModelMapper)
		for _, pair := range xstring.SplitString(value, levelMapperDelimiter) {
			k, v, found := strings.Cut(pair, "=")
			if found {
				modelMapper[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		config.ModelMapper = modelMapper
	case "MODEL_FAILOVER":
		modelFailover := make(models.ModelMapper)
		for _, pair := range xstring.SplitString(value, levelMapperDelimiter) {
			k, v, found := strings.Cut(pair, "=")
			if found {
				modelFailover[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		config.ModelFailover = modelFailover
	case "LEVEL_MAPPER":
		levelMapper := make(models.LevelMapper)
		for _, pair := range xstring.SplitString(value, levelMapperDelimiter) {
			k, v, found := strings.Cut(pair, "=")
			if found {
				if level, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					levelMapper[strings.TrimSpace(k)] = level
				}
			}
		}
		config.LevelMapper = levelMapper
		// Exact cache entries were resolved against the previous configuration.
		// Drop them so they cannot shadow a newly written exact or wildcard rule.
		config.RuntimeLevelMapper = make(models.LevelMapper)
		config.runtimeLevelOverrides = make(models.AllowSet)
	case "SWITCH_OVER":
		switchOver := make(map[int]int)
		for _, pair := range xstring.SplitString(value, levelMapperDelimiter) {
			k, v, found := strings.Cut(pair, "=")
			if found {
				from, _ := strconv.Atoi(strings.TrimSpace(k))
				to, _ := strconv.Atoi(strings.TrimSpace(v))
				if from > 0 && to > 0 {
					switchOver[from] = to
				}
			}
		}
		config.SwitchOver = switchOver
	case "STICKY_LEVELS":
		levels, _ := NormalizeStickyLevels(value)
		config.StickyLevels = levels
	case "MODEL_LIMITS":
		if modelLimits, err := parseModelLimitsValue(value); err == nil {
			config.ModelLimits = modelLimits
		}
	case "PRICING":
		config.Pricing = value
	case "SIGNUP_ALLOW_DOMAINS":
		rules, _, _ := NormalizeSignupAllowDomains(value)
		config.SignupAllowDomains = rules
	case "SIGNUP_DENY_DOMAINS":
		rules, _, _ := NormalizeSignupDenyDomains(value)
		config.SignupDenyDomains = rules
	}
}

func derivedEmailSender(auth string) string {
	if strings.TrimSpace(auth) == "" {
		return ""
	}
	return fmt.Sprintf("XSI<%s>", auth)
}

func defaultEmailSender(auth string) (string, bool) {
	if value, exists := os.LookupEnv("EMAIL_SENDER"); exists {
		return value, true
	}
	return derivedEmailSender(auth), false
}

func applyEmailAuth(config *OwnerConfig, value string) {
	config.EmailAuth = value
	if !config.emailSenderExplicit {
		config.EmailSender = derivedEmailSender(value)
	}
}

// DeleteConfig 删除配置项（恢复默认值）
func (ocm *OwnerConfigManager) DeleteConfig(oid uint, key string) error {
	if !xstring.Contains(ownerConfigKeys, key) {
		return fmt.Errorf("invalid config key: %s", key)
	}
	oidMu := ocm.oidLock(oid)
	oidMu.Lock()
	defer oidMu.Unlock()

	configKey := fmt.Sprintf("conf:%d", oid)

	version, err := ocm.redis.DeleteVersionedHashField(configKey, key)
	if err != nil {
		return err
	}

	localUpdated := ocm.applyVersionedLocalUpdate(oid, version, func(next *OwnerConfig) {
		defaultConfig := ocm.createDefaultConfig(oid)
		if key == "EMAIL_SENDER" {
			next.EmailSender, next.emailSenderExplicit = defaultEmailSender(next.EmailAuth)
		} else {
			ocm.applyConfigUpdate(next, key, ocm.getDefaultValue(defaultConfig, key))
		}
	})

	// 发布更新通知
	ocm.redis.Publish(fmt.Sprintf("conf:update:%d", oid), fmt.Sprintf("%s:deleted", key))

	if localUpdated {
		return nil
	}
	return ocm.reloadAfterVersionedWriteLocked(oid, version)
}

// getDefaultValue 获取默认值
func (ocm *OwnerConfigManager) getDefaultValue(config *OwnerConfig, key string) string {
	switch key {
	case "XAI_MAIL":
		return config.XAIMail
	case "EMAIL_PORT":
		return config.EmailPort
	case "EMAIL_SMTP":
		return config.EmailSMTP
	case "EMAIL_AUTH":
		return config.EmailAuth
	case "EMAIL_PASS":
		return config.EmailPass
	case "EMAIL_SENDER":
		return config.EmailSender
	case "RESOURCES":
		return ""
	case "MODEL_MAPPER":
		return ""
	case "MODEL_FAILOVER":
		return ""
	case "LEVEL_MAPPER":
		return ""
	case "SWITCH_OVER":
		return ""
	case "STICKY_LEVELS":
		return ""
	case "MODEL_LIMITS":
		return "{}"
	case "PRICING":
		return ""
	case "SIGNUP_ALLOW_DOMAINS":
		return ""
	case "SIGNUP_DENY_DOMAINS":
		return ""
	default:
		return ""
	}
}
