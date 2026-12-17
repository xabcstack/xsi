package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type UpdateUsage struct {
	flush chan error
	// An in-flight request may enqueue its usage after DeleteUser. Share its
	// account's deletion flag without retaining a separate list of deleted IDs.
	UserDeleted        *atomic.Bool `json:"-"`
	UserID             uint
	Requests           int
	Prompt             float64
	Completion         float64
	Reasoning          float64
	CreditUsed         float64
	TrackBusinessQuota bool
	maintenance        bool
	deleteUser         bool
	Month              string
	Date               string
	Model              string
	Find               float64
	PageN              float64
	QueryN             float64
	ImageN             float64
	ImageCost          float64
	SizeHigh           float64
	SizeMedium         float64
	SizeLow            float64
	CachedDetails      map[string]float64
	PromptDetails      map[string]float64
	CompletionDetails  map[string]float64
}

type ModelStats struct {
	Requests          int
	Prompt            float64
	Completion        float64
	Reasoning         float64
	CreditUsed        float64
	Find              float64
	PageN             float64
	QueryN            float64
	ImageN            float64
	ImageCost         float64
	SizeHigh          float64
	SizeMedium        float64
	SizeLow           float64
	CachedDetails     map[string]float64
	PromptDetails     map[string]float64
	CompletionDetails map[string]float64
}

type UserStats struct {
	ModelStats
	ModelUsage map[string]*ModelStats
	revision   *usageRevision // Only multi-node settlement needs a shared baseline.
	dirty      bool           // Live usage waiting for Redis, excluded from JSON and snapshots.
	loadErr    error          // Until the baseline is known, these counters are deltas only.
	quotaSeed  *UserStats     // Pre-request total, used only if a failed quota read later returns a miss.
}

type Usage struct {
	Data       map[string]*UserStats
	Updates    chan UpdateUsage
	mu         sync.RWMutex
	loadGroup  singleflight.Group
	singleMode bool
}

type boundedUpdaterErrors struct {
	mu    sync.Mutex
	first error
	count uint64
}

func (e *boundedUpdaterErrors) add(err error) {
	if err == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.first == nil {
		e.first = err
	}
	e.count++
}

func (e *boundedUpdaterErrors) take() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.first == nil {
		return nil
	}
	err := e.first
	if e.count > 1 {
		err = fmt.Errorf("%w (and %d additional persistence errors)", e.first, e.count-1)
	}
	e.first = nil
	e.count = 0
	return err
}

func NewUsage(singleMode bool) *Usage {
	return &Usage{
		Data:       make(map[string]*UserStats),
		Updates:    make(chan UpdateUsage, 1000),
		singleMode: singleMode,
	}
}

func quotaUsageKey(key string) string {
	if key == "" {
		return ""
	}
	userID, period, ok := strings.Cut(key, ":")
	if !ok {
		return "quota:" + key
	}
	return userID + ":quota:" + period
}

// DeleteUser queues cleanup behind any usage already accepted for this user.
func (u *Usage) DeleteUser(userID uint) {
	if u != nil && u.Updates != nil && userID != 0 {
		u.Updates <- UpdateUsage{UserID: userID, deleteUser: true}
	}
}

// StartUpdater 启动异步更新器
func (u *Usage) StartUpdater(redis *RedisClient) {
	var pendingErrors boundedUpdaterErrors
	var deletions sync.WaitGroup
	defer deletions.Wait()
	var batch sharedUsageBatch
	for update := range u.Updates {
		if batch.size > 0 && (update.flush != nil || update.maintenance || update.deleteUser) {
			pendingErrors.add(batch.flush(u, redis))
		}
		if update.flush != nil {
			deletions.Wait()
			update.flush <- pendingErrors.take()
			continue
		}
		if update.deleteUser {
			id := update.UserID
			prefix := strconv.FormatUint(uint64(id), 10) + ":"
			u.mu.Lock()
			maps.DeleteFunc(u.Data, func(key string, _ *UserStats) bool { return strings.HasPrefix(key, prefix) })
			u.mu.Unlock()

			// A full hash scan must not stall other users' settlements.
			if redis != nil {
				deletions.Go(func() {
					if err := redis.deleteUsageEntries(id); err != nil {
						log.Printf("Failed to delete usage for user %d: %v", id, err)
						pendingErrors.add(fmt.Errorf("delete usage for user %d: %w", id, err))
					}
				})
			}
			continue
		}
		if update.maintenance {
			pendingErrors.add(u.saveAndCleanup(redis, update.Date, update.Month))
			continue
		}
		if update.UserDeleted != nil && update.UserDeleted.Load() {
			if batch.size > 0 && len(u.Updates) == 0 {
				pendingErrors.add(batch.flush(u, redis))
			}
			continue
		}
		userIDStr := strconv.FormatUint(uint64(update.UserID), 10)

		// 更新月度和日度统计（内存）
		keyMonth := userIDStr + ":" + update.Month
		keyDate := userIDStr + ":" + update.Date

		if update.TrackBusinessQuota {
			u.ensureQuotaUsageSeeded(redis, keyMonth)
			u.ensureQuotaUsageSeeded(redis, keyDate)
		}

		u.updateUsage(redis, keyMonth, update)
		u.updateUsage(redis, keyDate, update)
		if update.TrackBusinessQuota {
			u.updateUsage(redis, quotaUsageKey(keyMonth), update)
			u.updateUsage(redis, quotaUsageKey(keyDate), update)
		}

		if !u.singleMode && redis != nil {
			// Drain only work already queued. Never wait for another turn.
			batch.add(keyMonth, keyDate, update)
			if len(u.Updates) == 0 || batch.size >= 32 {
				pendingErrors.add(batch.flush(u, redis))
			}
		} else if update.Requests == 0 {
			// A Live continuation adds usage to an already-counted session.
			keys := []string{keyMonth, keyDate, quotaUsageKey(keyMonth), quotaUsageKey(keyDate)}
			pendingErrors.add(u.persistKeys(redis, keys, nil))
		}
	}
}

// Flush waits until the updater has fully processed every update queued before
// the barrier. Callers must keep StartUpdater running while Flush executes.
func (u *Usage) Flush(ctx context.Context) error {
	if u == nil {
		return nil
	}
	done := make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case u.Updates <- UpdateUsage{flush: done}:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

// updateUsage 更新使用统计。u.mu 是整个 Usage 子系统唯一的锁，任何 Redis
// I/O 都必须在锁外完成，否则一次 Redis 慢查询会卡死全部统计读写。
func (u *Usage) updateUsage(redis *RedisClient, key string, update UpdateUsage) {
	u.mu.Lock()
	stats, exists := u.Data[key]
	if !exists {
		u.mu.Unlock()
		loaded := u.loadStatsFromRedis(redis, key)
		u.mu.Lock()
		stats = u.storeLoadedStatsLocked(key, loaded)
	}
	applyUsageUpdate(stats, update)
	stats.dirty = stats.Requests > 0 || stats.loadErr != nil
	u.mu.Unlock()
}

// loadStatsFromRedis fetches and decodes one usage entry WITHOUT holding u.mu.
func (u *Usage) loadStatsFromRedis(redis *RedisClient, key string) *UserStats {
	if redis == nil {
		return nil
	}
	loaded, err, shared := u.loadGroup.Do(key, func() (interface{}, error) {
		data, err := redis.HGet("Usage", key)
		if err != nil {
			return nil, err
		}
		stats, err := decodeUsageStats(data)
		if err != nil {
			log.Printf("Failed to unmarshal usage data for %s: %v", key, err)
			return nil, err
		}
		if !u.singleMode {
			stats.revision = &usageRevision{base: usageVersion(data)}
		}
		return stats, nil
	})
	if err != nil && !errors.Is(err, goredis.Nil) {
		return &UserStats{loadErr: err}
	}
	if loaded == nil {
		return nil
	}
	// Only coalesced loads share the decoded object before publication.
	stats := loaded.(*UserStats)
	if shared {
		copy := cloneUserStats(stats)
		if stats.revision != nil {
			copy.revision = &usageRevision{base: stats.revision.base}
		}
		return copy
	}
	return stats
}

// Older records may contain null models or omit detail maps. Normalize the
// freshly decoded snapshot in place so callers can safely mutate every model.
func decodeUsageStats(data string) (*UserStats, error) {
	if strings.TrimSpace(data) == "null" {
		return nil, errors.New("null usage record")
	}
	stats := &UserStats{}
	if err := json.Unmarshal([]byte(data), stats); err != nil {
		return nil, err
	}
	ensureUserStatsInitialized(stats)
	for name, model := range stats.ModelUsage {
		if model == nil {
			delete(stats.ModelUsage, name)
			continue
		}
		ensureModelStatsInitialized(model)
	}
	return stats, nil
}

// storeLoadedStatsLocked publishes a pre-loaded entry under u.mu with a
// double-check: if a concurrent goroutine already stored one, keep that.
func (u *Usage) storeLoadedStatsLocked(key string, loaded *UserStats) *UserStats {
	if stats, exists := u.Data[key]; exists {
		return stats
	}
	if loaded == nil {
		loaded = newUserStats()
	}
	u.Data[key] = loaded
	return loaded
}

func newUserStats() *UserStats {
	return &UserStats{
		ModelStats: ModelStats{
			CachedDetails:     make(map[string]float64),
			PromptDetails:     make(map[string]float64),
			CompletionDetails: make(map[string]float64),
		},
		ModelUsage: make(map[string]*ModelStats),
	}
}

func cloneUserStats(stats *UserStats) *UserStats {
	if stats == nil {
		return newUserStats()
	}

	cloned := &UserStats{
		ModelStats: cloneModelStats(stats.ModelStats),
		ModelUsage: make(map[string]*ModelStats, len(stats.ModelUsage)),
	}
	for model, modelStats := range stats.ModelUsage {
		if modelStats != nil {
			snapshot := cloneModelStats(*modelStats)
			cloned.ModelUsage[model] = &snapshot
		}
	}
	return cloned
}

func cloneModelStats(stats ModelStats) ModelStats {
	stats.CachedDetails = cloneUsageFloatMap(stats.CachedDetails)
	stats.PromptDetails = cloneUsageFloatMap(stats.PromptDetails)
	stats.CompletionDetails = cloneUsageFloatMap(stats.CompletionDetails)
	return stats
}

func cloneUsageFloatMap(src map[string]float64) map[string]float64 {
	if len(src) == 0 {
		return make(map[string]float64)
	}
	dst := make(map[string]float64, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func ensureUserStatsInitialized(stats *UserStats) {
	if stats == nil {
		return
	}
	ensureModelStatsInitialized(&stats.ModelStats)
	if stats.ModelUsage == nil {
		stats.ModelUsage = make(map[string]*ModelStats)
	}
}

func ensureModelStatsInitialized(stats *ModelStats) {
	if stats == nil {
		return
	}
	if stats.CachedDetails == nil {
		stats.CachedDetails = make(map[string]float64)
	}
	if stats.PromptDetails == nil {
		stats.PromptDetails = make(map[string]float64)
	}
	if stats.CompletionDetails == nil {
		stats.CompletionDetails = make(map[string]float64)
	}
}

// Add accumulates the scalar counters and token breakdowns into stats.
func (stats *ModelStats) Add(update *ModelStats) {
	if stats == nil {
		return
	}
	ensureModelStatsInitialized(stats)

	stats.Requests += update.Requests
	stats.Prompt += update.Prompt
	stats.Completion += update.Completion
	stats.Reasoning += update.Reasoning
	stats.CreditUsed += update.CreditUsed
	stats.Find += update.Find
	stats.PageN += update.PageN
	stats.QueryN += update.QueryN
	stats.ImageN += update.ImageN
	stats.ImageCost += update.ImageCost
	stats.SizeHigh += update.SizeHigh
	stats.SizeMedium += update.SizeMedium
	stats.SizeLow += update.SizeLow

	for k, v := range update.CachedDetails {
		stats.CachedDetails[k] += v
	}
	for k, v := range update.PromptDetails {
		stats.PromptDetails[k] += v
	}
	for k, v := range update.CompletionDetails {
		stats.CompletionDetails[k] += v
	}
}

func applyUsageUpdate(stats *UserStats, update UpdateUsage) {
	if stats == nil {
		return
	}
	ensureUserStatsInitialized(stats)
	delta := ModelStats{
		Requests: update.Requests, Prompt: update.Prompt, Completion: update.Completion,
		Reasoning: update.Reasoning, CreditUsed: update.CreditUsed,
		Find: update.Find, PageN: update.PageN, QueryN: update.QueryN,
		ImageN: update.ImageN, ImageCost: update.ImageCost,
		SizeHigh: update.SizeHigh, SizeMedium: update.SizeMedium, SizeLow: update.SizeLow,
		CachedDetails: update.CachedDetails, PromptDetails: update.PromptDetails, CompletionDetails: update.CompletionDetails,
	}
	stats.ModelStats.Add(&delta)

	modelStats, exists := stats.ModelUsage[update.Model]
	if !exists {
		modelStats = &ModelStats{}
		stats.ModelUsage[update.Model] = modelStats
	}
	modelStats.Add(&delta)
}

// ApplyUsageUpdate applies a usage delta to a standalone stats snapshot.
// The caller owns the returned stats object and may mutate it freely.
func ApplyUsageUpdate(stats *UserStats, update UpdateUsage) *UserStats {
	if stats == nil {
		stats = newUserStats()
	}
	applyUsageUpdate(stats, update)
	return stats
}

// A failed cold HGET must never turn the next successful HMSET into a
// replacement of the user's history. Only the updater calls this method.
// It restores the baseline once, even if the following write also fails.
func (u *Usage) recoverBaseline(redis *RedisClient, key string, stats *UserStats) error {
	base := u.loadStatsFromRedis(redis, key)
	if base != nil && base.loadErr != nil {
		return base.loadErr
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if base == nil && stats.quotaSeed != nil {
		base = stats.quotaSeed
		if base.loadErr != nil {
			return base.loadErr
		}
	}
	// If both reads failed, the frozen quota seed is also missing this
	// total's history. Never seed it from a total already including the turn.
	if stats.quotaSeed == nil {
		quota := u.Data[quotaUsageKey(key)]
		if quota != nil && quota.quotaSeed != nil && quota.quotaSeed.loadErr != nil {
			quota.quotaSeed.restore(base)
		}
	}
	if base != nil && base.revision != nil {
		if stats.revision == nil {
			stats.revision = &usageRevision{}
		}
		stats.revision.base = base.revision.base
	}
	stats.restore(base)
	return nil
}

func (stats *UserStats) restore(base *UserStats) {
	stats.loadErr, stats.quotaSeed = nil, nil
	if base == nil {
		return
	}
	stats.ModelStats.Add(&base.ModelStats)
	for name, model := range base.ModelUsage {
		if current := stats.ModelUsage[name]; current != nil {
			current.Add(model)
		} else {
			copy := cloneModelStats(*model)
			stats.ModelUsage[name] = &copy
		}
	}
}

// Only StartUpdater mutates live counters and evicts entries. It can serialize
// stats outside the lock and mark them clean only after a successful write.
func (u *Usage) persistKeys(redis *RedisClient, keys []string, turns map[string][]*UpdateUsage) error {
	if redis == nil {
		return nil
	}

	if !u.singleMode {
		return u.saveShared(redis, keys, turns)
	}
	fields := make([]interface{}, 0, len(keys)*2)
	var resultErr error
	for _, key := range keys {
		if key == "" {
			continue
		}

		u.mu.RLock()
		stats, ok := u.Data[key]
		u.mu.RUnlock()
		if !ok || stats == nil || !stats.dirty {
			continue
		}

		if stats.loadErr != nil {
			if err := u.recoverBaseline(redis, key, stats); err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("recover usage %s: %w", key, err))
				continue
			}
		}
		data, err := json.Marshal(stats)
		if err != nil {
			log.Printf("Failed to marshal usage stats(%s): %v", key, err)
			resultErr = errors.Join(resultErr, err)
			continue
		}
		fields = append(fields, key, string(data))
	}

	if len(fields) == 0 {
		return resultErr
	}

	if err := redis.HMSet("Usage", fields...); err != nil {
		log.Printf("Failed to HMSET usage to Redis: %v", err)
		return errors.Join(resultErr, err)
	}
	u.mu.Lock()
	for i := 0; i < len(fields); i += 2 {
		u.Data[fields[i].(string)].dirty = false
	}
	u.mu.Unlock()
	return resultErr
}

// GetUserUsage 获取用户使用统计快照
func (u *Usage) GetUserUsage(redis *RedisClient, userID uint, subKey string) *UserStats {
	key := fmt.Sprintf("%d:%s", userID, subKey)
	return u.getUsageSnapshotByKey(redis, key)
}

func decodeUsageField(raw any) (*UserStats, error) {
	switch value := raw.(type) {
	case nil:
		return nil, nil
	case string:
		return decodeUsageStats(value)
	case []byte:
		return decodeUsageStats(string(value))
	default:
		return nil, fmt.Errorf("unexpected usage type %T", raw)
	}
}

// GetUserReportUsage reads both dashboard periods without publishing shared
// Redis values into a multi-node gateway's settlement cache.
func (u *Usage) GetUserReportUsage(redis *RedisClient, userID uint, date, month string) (*UserStats, *UserStats) {
	if u.singleMode {
		return u.GetUserUsage(redis, userID, date), u.GetUserUsage(redis, userID, month)
	}
	prefix := strconv.FormatUint(uint64(userID), 10) + ":"
	keys := []string{prefix + date, prefix + month}
	var values []any
	if redis != nil {
		var err error
		values, err = redis.HMGet("Usage", keys...)
		if err != nil {
			log.Printf("Failed to load usage report for user %d: %v", userID, err)
			values = nil
		}
	}
	read := func(i int) *UserStats {
		var stats *UserStats
		var err error
		if values != nil {
			stats, err = decodeUsageField(values[i])
			if err != nil {
				log.Printf("Failed to decode usage report for %s: %v", keys[i], err)
			}
		}
		u.mu.RLock()
		local := u.Data[keys[i]]
		if values == nil || err != nil || (local != nil && local.dirty) {
			stats = cloneUserStats(local)
		}
		u.mu.RUnlock()
		if stats == nil {
			return newUserStats()
		}
		return stats
	}
	return read(0), read(1)
}

// cloneUserStatsTopLevel copies the aggregate counters and top-level detail
// maps but skips the per-model ModelUsage breakdown, which is by far the most
// expensive part of a full clone for active multi-model users.
func cloneUserStatsTopLevel(stats *UserStats) *UserStats {
	if stats == nil {
		return newUserStats()
	}
	return &UserStats{
		ModelStats: cloneModelStats(stats.ModelStats),
		ModelUsage: make(map[string]*ModelStats),
	}
}

// GetUserUsageTopLevel returns a snapshot of the user's aggregate usage with
// the per-model breakdown omitted. Hot paths that only need top-level figures
// (quota checks, log projections) should prefer this over GetUserUsage.
func (u *Usage) GetUserUsageTopLevel(redis *RedisClient, userID uint, subKey string) *UserStats {
	key := fmt.Sprintf("%d:%s", userID, subKey)

	u.mu.RLock()
	if stats, exists := u.Data[key]; exists {
		cloned := cloneUserStatsTopLevel(stats)
		u.mu.RUnlock()
		return cloned
	}
	u.mu.RUnlock()

	loaded := u.loadStatsFromRedis(redis, key)
	if loaded != nil && loaded.loadErr != nil {
		return newUserStats()
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	return cloneUserStatsTopLevel(u.storeLoadedStatsLocked(key, loaded))
}

// GetUserUsageTotals returns GetUserUsageTopLevel's CreditUsed and Requests
// without copying any map, for callers that read nothing else.
func (u *Usage) GetUserUsageTotals(redis *RedisClient, userID uint, subKey string) (float64, int) {
	return u.usageTotalsByKey(redis, fmt.Sprintf("%d:%s", userID, subKey), false)
}

// GetUserQuotaUsageTotalsStrict is GetUserUsageTotals for
// GetUserQuotaUsageStrict: a key missing from Redis is not published.
func (u *Usage) GetUserQuotaUsageTotalsStrict(redis *RedisClient, userID uint, subKey string) (float64, int) {
	return u.usageTotalsByKey(redis, quotaUsageKey(fmt.Sprintf("%d:%s", userID, subKey)), true)
}

func (u *Usage) usageTotalsByKey(redis *RedisClient, key string, strict bool) (float64, int) {
	u.mu.RLock()
	stats, exists := u.Data[key]
	if exists {
		var creditUsed float64
		var requests int
		if stats != nil {
			creditUsed, requests = stats.CreditUsed, stats.Requests
		}
		u.mu.RUnlock()
		return creditUsed, requests
	}
	u.mu.RUnlock()

	loaded := u.loadStatsFromRedis(redis, key)
	if loaded != nil && loaded.loadErr != nil {
		return 0, 0
	}
	if loaded == nil && strict {
		return 0, 0
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	stats = u.storeLoadedStatsLocked(key, loaded)
	if stats == nil {
		return 0, 0
	}
	return stats.CreditUsed, stats.Requests
}

// GetMutableUserUsage 获取可变的内部统计对象，仅用于需要直接修改内部状态的场景
func (u *Usage) GetMutableUserUsage(redis *RedisClient, userID uint, subKey string) *UserStats {
	key := fmt.Sprintf("%d:%s", userID, subKey)
	return u.getUsageByKey(redis, key)
}

func (u *Usage) getUsageSnapshotByKey(redis *RedisClient, key string) *UserStats {
	u.mu.RLock()
	if stats, exists := u.Data[key]; exists {
		cloned := cloneUserStats(stats)
		u.mu.RUnlock()
		return cloned
	}
	u.mu.RUnlock()

	loaded := u.loadStatsFromRedis(redis, key)
	if loaded != nil && loaded.loadErr != nil {
		return newUserStats()
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	return cloneUserStats(u.storeLoadedStatsLocked(key, loaded))
}

func (u *Usage) getUsageByKey(redis *RedisClient, key string) *UserStats {
	// 优先从内存获取（使用读锁）
	u.mu.RLock()
	if stats, exists := u.Data[key]; exists {
		u.mu.RUnlock()
		return stats
	}
	u.mu.RUnlock()

	// 加载在锁外进行，发布时双重检查
	loaded := u.loadStatsFromRedis(redis, key)

	u.mu.Lock()
	defer u.mu.Unlock()
	return u.storeLoadedStatsLocked(key, loaded)
}

func (u *Usage) getUsageByKeyStrictSnapshot(redis *RedisClient, key string) *UserStats {
	u.mu.RLock()
	if stats, exists := u.Data[key]; exists {
		cloned := cloneUserStats(stats)
		u.mu.RUnlock()
		return cloned
	}
	u.mu.RUnlock()

	loaded := u.loadStatsFromRedis(redis, key)
	if loaded != nil && loaded.loadErr != nil {
		return newUserStats()
	}
	if loaded == nil {
		return newUserStats()
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if existing, exists := u.Data[key]; exists {
		return cloneUserStats(existing)
	}
	u.Data[key] = loaded
	return cloneUserStats(loaded)
}

func (u *Usage) GetUserQuotaUsage(redis *RedisClient, userID uint, subKey string) *UserStats {
	totalKey := fmt.Sprintf("%d:%s", userID, subKey)
	u.ensureQuotaUsageSeeded(redis, totalKey)
	return u.getUsageSnapshotByKey(redis, quotaUsageKey(totalKey))
}

// GetMutableUserQuotaUsage 获取可变的内部配额统计对象，仅用于需要直接修改内部状态的场景
func (u *Usage) GetMutableUserQuotaUsage(redis *RedisClient, userID uint, subKey string) *UserStats {
	totalKey := fmt.Sprintf("%d:%s", userID, subKey)
	u.ensureQuotaUsageSeeded(redis, totalKey)
	return u.getUsageByKey(redis, quotaUsageKey(totalKey))
}

func (u *Usage) GetUserQuotaUsageStrict(redis *RedisClient, userID uint, subKey string) *UserStats {
	totalKey := fmt.Sprintf("%d:%s", userID, subKey)
	return u.getUsageByKeyStrictSnapshot(redis, quotaUsageKey(totalKey))
}

func (u *Usage) ensureQuotaUsageSeeded(redis *RedisClient, totalKey string) {
	if totalKey == "" {
		return
	}
	quotaKey := quotaUsageKey(totalKey)

	u.mu.RLock()
	if _, exists := u.Data[quotaKey]; exists {
		u.mu.RUnlock()
		return
	}
	u.mu.RUnlock()

	quota := u.loadStatsFromRedis(redis, quotaKey)
	var total *UserStats
	if quota == nil || quota.loadErr != nil {
		// Read outside the lock. Keep the original total in memory so a
		// failed baseline lookup is retried before its dependent quota.
		total = u.getUsageByKey(redis, totalKey)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, exists := u.Data[quotaKey]; exists {
		return
	}
	if total != nil {
		seed := cloneUserStats(total)
		if quota == nil && total.loadErr == nil {
			u.Data[quotaKey] = seed
			return
		}
		seed.loadErr = total.loadErr
		if quota == nil {
			quota = &UserStats{loadErr: total.loadErr}
		}
		quota.quotaSeed = seed
	}
	u.Data[quotaKey] = quota
}

const usageRangeHMGetBatchSize = 256

type usageRangeLookup struct {
	userID uint
	date   string
}

// GetUsersUsageRange 批量获取多个用户在指定日期范围内的统计，减少 Redis 往返。
// Redis 读取失败时返回错误，不返回缺少部分用量的结果。
// 只读：从 Redis 读到的条目只返回，不写入 u.Data。写入可能覆盖更新器刚发布的
// 条目，而且账单查询到的历史日期没有任何清理会回收。
func (u *Usage) GetUsersUsageRange(userIDs []uint, startDate, endDate time.Time, redis *RedisClient) (map[uint]map[string]*UserStats, error) {
	result := make(map[uint]map[string]*UserStats, len(userIDs))
	if len(userIDs) == 0 || endDate.Before(startDate) {
		return result, nil
	}

	add := func(ref usageRangeLookup, stats *UserStats) {
		if result[ref.userID] == nil {
			result[ref.userID] = make(map[string]*UserStats)
		}
		result[ref.userID][ref.date] = stats
	}

	// Batch misses across dates as well as users. A single-user monthly bill
	// otherwise pays a Redis round trip for each historical day.
	var fields []string
	var missing []usageRangeLookup
	loadMissing := func() error {
		if len(fields) == 0 {
			return nil
		}
		if redis == nil {
			return fmt.Errorf("load usage: Redis is not initialized")
		}
		values, err := redis.HMGet("Usage", fields...)
		if err != nil {
			return fmt.Errorf("load usage from Redis: %w", err)
		}
		for i, raw := range values {
			stats, err := decodeUsageField(raw)
			if err != nil {
				return fmt.Errorf("decode usage for %s: %w", fields[i], err)
			}
			if stats != nil && stats.Requests > 0 {
				add(missing[i], stats)
			}
		}
		fields, missing = fields[:0], missing[:0]
		return nil
	}

	for d := startDate; !d.After(endDate); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		for _, userID := range userIDs {
			key := strconv.FormatUint(uint64(userID), 10) + ":" + date
			ref := usageRangeLookup{userID, date}
			u.mu.RLock()
			stats, exists := u.Data[key]
			if stats != nil && stats.loadErr != nil {
				err := stats.loadErr
				u.mu.RUnlock()
				return nil, fmt.Errorf("incomplete usage for %s: %w", key, err)
			}
			// A peer can have advanced any clean local record since it loaded.
			useLocal := exists && (u.singleMode || (stats != nil && stats.dirty))
			var snapshot *UserStats
			if useLocal && stats != nil && stats.Requests > 0 {
				snapshot = cloneUserStats(stats)
			}
			u.mu.RUnlock()
			if useLocal {
				if snapshot != nil {
					add(ref, snapshot)
				}
				continue
			}
			fields = append(fields, key)
			missing = append(missing, ref)
			if len(fields) == usageRangeHMGetBatchSize {
				if err := loadMissing(); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := loadMissing(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetUserUsageRange 获取指定日期范围的用户统计
func (u *Usage) GetUserUsageRange(userID uint, startDate, endDate time.Time, redis *RedisClient) (map[string]*UserStats, error) {
	usageMap, err := u.GetUsersUsageRange([]uint{userID}, startDate, endDate, redis)
	if err != nil {
		return nil, err
	}
	if usage, ok := usageMap[userID]; ok {
		return usage, nil
	}
	return make(map[string]*UserStats), nil
}

// UsageMaintenance asks StartUpdater to save all dirty entries and evict
// completed periods. The cutoff is always the current day and month.
func UsageMaintenance(date, month string) UpdateUsage {
	return UpdateUsage{maintenance: true, Date: date, Month: month}
}

const usageWriteBatchSize = 256

func (u *Usage) saveAndCleanup(redis *RedisClient, date, month string) error {
	var pending, expired []string
	u.mu.RLock()
	for key, stats := range u.Data {
		if stats != nil && stats.dirty {
			pending = append(pending, key)
		}
		_, period, _ := strings.Cut(key, ":")
		period = strings.TrimPrefix(period, "quota:")
		if (len(period) == len(date) && period < date) ||
			(len(period) == len(month) && period < month) {
			expired = append(expired, key)
		}
	}
	u.mu.RUnlock()

	// Keep a user's daily, monthly and quota fields in one write, even
	// when the batch boundary falls inside that user's group.
	slices.Sort(pending)
	var errs boundedUpdaterErrors
	for len(pending) > 0 {
		n := min(len(pending), usageWriteBatchSize)
		if n < len(pending) {
			id, _, _ := strings.Cut(pending[n-1], ":")
			for n < len(pending) && strings.HasPrefix(pending[n], id+":") {
				n++
			}
		}
		errs.add(u.persistKeys(redis, pending[:n], nil))
		pending = pending[n:]
	}

	// Failed writes stay dirty for the next maintenance pass.
	u.mu.Lock()
	for _, key := range expired {
		if stats := u.Data[key]; stats == nil || !stats.dirty {
			delete(u.Data, key)
		}
	}
	u.mu.Unlock()
	return errs.take()
}

// GetUserIDStats 获取指定用户的所有统计数据
func (u *Usage) GetUserIDStats(userID uint) map[string]*UserStats {
	u.mu.RLock()
	defer u.mu.RUnlock()

	result := make(map[string]*UserStats)
	prefix := fmt.Sprintf("%d:", userID)

	for key, stats := range u.Data {
		if strings.HasPrefix(key, prefix) && stats.Requests > 0 {
			result[key] = cloneUserStats(stats)
		}
	}

	return result
}
