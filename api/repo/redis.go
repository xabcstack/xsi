package repo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"xsi/internal/xcrypto"
	"xsi/models"

	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
)

var ctx = context.Background()

const (
	userUpdatedZSetKey = "XAI:UserUpdated"
	userCacheTTL       = 8856 * time.Hour
)

type RedisClient struct {
	client                  *redis.Client
	counter                 sync.Map
	requestExpire           sync.Map
	decryptedSecretKeyCache sync.Map
}

type URLStats struct {
	URL       string `json:"url"`
	Visits    int64  `json:"visits"`
	UniqueIPs int64  `json:"unique_ips"`
}

func NewRedisClient(addr string, password string, db int) *RedisClient {
	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
		PoolSize: 100,
		MaintNotificationsConfig: &maintnotifications.Config{
			Mode: maintnotifications.ModeDisabled,
		},
	})

	return &RedisClient{
		client: client,
	}
}

func buildKey(prefix string, idOrPartialKey interface{}) string {
	return fmt.Sprintf("XAI:%s:%v", prefix, idOrPartialKey)
}

func processKey(key string) (string, bool) {
	var realKey string
	var needDecrypt bool

	if len(key) > 20 {
		realKey = buildKey("user", key[len(key)-20:])
		needDecrypt = true
	} else {
		realKey = buildKey("user", key)
		needDecrypt = false
	}

	return realKey, needDecrypt
}

// Rate-limit Lua scripts are registered once and executed via EVALSHA (go-redis
// Script.Run falls back to EVAL automatically on NOSCRIPT), instead of
// resending the full script text to Redis on every request.
var (
	requestCountScript = redis.NewScript(`
	local rpm = redis.call('INCR', KEYS[1])
	local rph = redis.call('INCR', KEYS[2])

	if rpm == 1 then redis.call('EXPIRE', KEYS[1], 60) end
	if rph == 1 then redis.call('EXPIRE', KEYS[2], 3600) end

	return {rpm, rph}
	`)

	tokenCountScript = redis.NewScript(`
	local tpm = redis.call('INCRBY', KEYS[1], ARGV[1])
	local tph = redis.call('INCRBY', KEYS[2], ARGV[1])

	if tpm - ARGV[1] < 1 then redis.call('EXPIRE', KEYS[1], 60) end
	if tph - ARGV[1] < 1 then redis.call('EXPIRE', KEYS[2], 3600) end

	return {tpm, tph}
	`)

	delKeysScript = redis.NewScript(`
	for i = 1, #KEYS do
		redis.call('DEL', KEYS[i])
	end
	return 1
	`)

	incrByWithExpiryScript = redis.NewScript(`
	local next = redis.call('INCRBY', KEYS[1], ARGV[1])
	if next == tonumber(ARGV[1]) then
		redis.call('EXPIRE', KEYS[1], ARGV[2])
	end
	return next
	`)

	tryIncrWithCapScript = redis.NewScript(`
	local current = tonumber(redis.call('GET', KEYS[1]) or '0')
	local delta = tonumber(ARGV[1])
	local limit = tonumber(ARGV[2])
	if current + delta > limit then
		return {0, current}
	end
	local next = redis.call('INCRBY', KEYS[1], delta)
	if next == delta then
		redis.call('EXPIRE', KEYS[1], ARGV[3])
	end
	return {1, next}
	`)
)

func (r *RedisClient) RateLimit(user *models.User) (bool, string) {
	keys := []string{
		buildKey("rpm", user.ID),
		buildKey("rph", user.ID),
	}

	result, err := requestCountScript.Run(ctx, r.client, keys).Result()
	if err != nil {
		return true, "ok"
	}

	counts, ok := result.([]interface{})
	if !ok || len(counts) != 2 {
		return true, "ok"
	}

	rpm := counts[0].(int64)
	if rpm > user.RPM {
		return false, "RPM"
	}

	rph := counts[1].(int64)
	if rph > user.RPH {
		return false, "RPH"
	}
	return true, "ok"
}

func (r *RedisClient) TokenLimit(user *models.User, tokens int64) (bool, string) {
	keys := []string{
		buildKey("tpm", user.ID),
		buildKey("tph", user.ID),
	}
	args := []interface{}{tokens}

	result, err := tokenCountScript.Run(ctx, r.client, keys, args...).Result()
	if err != nil {
		return true, "ok"
	}

	counts, ok := result.([]interface{})
	if !ok || len(counts) != 2 {
		return true, "ok"
	}

	tpm := counts[0].(int64)
	if tpm > user.TPM {
		return false, "TPM"
	}

	tph := counts[1].(int64)
	if tph > user.TPH {
		return false, "TPH"
	}
	return true, "ok"
}

func (r *RedisClient) ResetLimits(user *models.User) error {
	date := currentLimitDate()
	keys := []string{
		buildKey("rpm", user.ID),
		buildKey("rph", user.ID),
		buildKey("rpd", user.ID),
		buildKey("tpm", user.ID),
		buildKey("tph", user.ID),
		buildKey("tpd", user.ID),
		fmt.Sprintf("XAI:%s", userDailyRequestCounterKey(user.ID, date)),
		fmt.Sprintf("XAI:%s", userDailyTokenCounterKey(user.ID, date)),
		buildKey("cooldown", user.ID),
	}

	_, err := delKeysScript.Run(ctx, r.client, keys).Result()
	if err != nil {
		return fmt.Errorf("failed to reset limits: %w", err)
	}

	return nil
}

func (r *RedisClient) ModelRateLimit(userID uint, model string, limit *models.ModelLimit) (bool, string) {
	keys := []string{
		buildKey(fmt.Sprintf("rpm:%s", model), userID),
		buildKey(fmt.Sprintf("rph:%s", model), userID),
	}

	result, err := requestCountScript.Run(ctx, r.client, keys).Result()
	if err != nil {
		return true, "ok"
	}

	counts, ok := result.([]interface{})
	if !ok || len(counts) != 2 {
		return true, "ok"
	}

	if limit != nil {
		rpm := counts[0].(int64)
		if rpm > limit.RPM {
			return false, "RPM"
		}

		rph := counts[1].(int64)
		if rph > limit.RPH {
			return false, "RPH"
		}
	}

	return true, "ok"
}

func (r *RedisClient) ModelTokenLimit(userID uint, model string, tokens int64, limit *models.ModelLimit) (bool, string) {
	keys := []string{
		buildKey(fmt.Sprintf("tpm:%s", model), userID),
		buildKey(fmt.Sprintf("tph:%s", model), userID),
	}
	args := []interface{}{tokens}

	result, err := tokenCountScript.Run(ctx, r.client, keys, args...).Result()
	if err != nil {
		return true, "ok"
	}

	counts, ok := result.([]interface{})
	if !ok || len(counts) != 2 {
		return true, "ok"
	}

	if limit != nil {
		tpm := counts[0].(int64)
		if tpm > limit.TPM {
			return false, "TPM"
		}

		tph := counts[1].(int64)
		if tph > limit.TPH {
			return false, "TPH"
		}
	}

	return true, "ok"
}

func (r *RedisClient) ResetModelLimit(user *models.User, model string) error {
	date := currentLimitDate()

	keys := []string{
		buildKey(fmt.Sprintf("rpm:%s", model), user.ID),
		buildKey(fmt.Sprintf("rph:%s", model), user.ID),
		buildKey(fmt.Sprintf("rpd:%s", model), user.ID),
		buildKey(fmt.Sprintf("tpm:%s", model), user.ID),
		buildKey(fmt.Sprintf("tph:%s", model), user.ID),
		buildKey(fmt.Sprintf("tpd:%s", model), user.ID),
		fmt.Sprintf("XAI:%s", modelDailyRequestCounterKey(user.ID, model, date)),
		fmt.Sprintf("XAI:%s", modelDailyTokenCounterKey(user.ID, model, date)),
		buildKey(fmt.Sprintf("cooldown:%d", user.ID), model),
	}

	_, err := delKeysScript.Run(ctx, r.client, keys).Result()
	if err != nil {
		return fmt.Errorf("failed to reset model limits: %w", err)
	}

	return nil
}

func (r *RedisClient) ResetModelLimits(user *models.User) error {
	for model := range user.ModelLimits {
		if err := r.ResetModelLimit(user, model); err != nil {
			return fmt.Errorf("failed to reset limits for model %s: %w", model, err)
		}
	}
	return nil
}

func (r *RedisClient) GetUserByKey(key string) (*models.User, error) {
	_, needDecrypt := processKey(key)
	partialKey := key
	if len(key) > 20 {
		partialKey = key[len(key)-20:]
	}

	// 首先通过 PartialKey 获取用户 ID
	userID, err := r.getUserIDByPartialKey(partialKey)
	if err != nil {
		return nil, fmt.Errorf("User not found in cache")
	}

	// 使用用户 ID 获取用户数据
	userKey := fmt.Sprintf("XAI:user:%d", userID)
	userData, err := r.client.Get(ctx, userKey).Result()
	if err != nil {
		if err == redis.Nil {
			return nil, fmt.Errorf("User not found in cache")
		}
		return nil, err
	}

	var user models.User
	err = json.Unmarshal([]byte(userData), &user)
	if err != nil {
		return nil, err
	}
	if user.ID == 0 {
		return nil, ErrUserNotFound
	}

	if needDecrypt {
		cacheKey := fmt.Sprintf("%s\x00%s", key, user.SecretKey)
		decryptedSecretKey, ok := r.decryptedSecretKeyCache.Load(cacheKey)
		if !ok {
			decryptedSecretKey, err = xcrypto.Decrypt(user.SecretKey, key)
			if err != nil {
				return nil, err
			}
			r.decryptedSecretKeyCache.Store(cacheKey, decryptedSecretKey)
		}

		if decryptedSecretKey != key {
			r.decryptedSecretKeyCache.Delete(cacheKey)
			return nil, ErrSecretKeyMismatch
		}
	}

	return &user, nil
}

func (r *RedisClient) GetAllUsers() ([]*models.User, error) {
	keys, err := r.client.Keys(ctx, "XAI:user:*").Result()
	if err != nil {
		return nil, err
	}

	users := make([]*models.User, 0, len(keys))

	for _, key := range keys {
		userData, err := r.client.Get(ctx, key).Result()
		if err != nil {
			if err == redis.Nil {
				continue
			}
			return nil, err
		}

		var user models.User
		if err := json.Unmarshal([]byte(userData), &user); err != nil {
			continue
		}

		users = append(users, &user)
	}

	return users, nil
}

func (r *RedisClient) GetActiveUsers(date time.Time) ([]*models.User, error) {
	keys, err := r.client.Keys(ctx, "XAI:user:*").Result()
	if err != nil {
		return nil, err
	}

	users := make([]*models.User, 0, len(keys))

	for _, key := range keys {
		userData, err := r.client.Get(ctx, key).Result()
		if err != nil {
			if err == redis.Nil {
				continue
			}
			return nil, err
		}

		var user models.User
		if err := json.Unmarshal([]byte(userData), &user); err != nil {
			continue
		}

		if user.UpdatedAt.After(date) {
			users = append(users, &user)
		}
	}

	return users, nil
}

func (r *RedisClient) UpdateUser(user *models.User) error {
	return r.updateUser(ctx, user, "")
}

func (r *RedisClient) UpdateUserContext(updateCtx context.Context, user *models.User) error {
	if updateCtx == nil {
		updateCtx = context.Background()
	}
	return r.updateUser(updateCtx, user, "")
}

func (r *RedisClient) UpdateUserReplacingPartial(user *models.User, previousPartialKey string) error {
	return r.updateUser(ctx, user, previousPartialKey)
}

func (r *RedisClient) updateUser(updateCtx context.Context, user *models.User, previousPartialKey string) error {
	userData, err := json.Marshal(user)
	if err != nil {
		return err
	}

	updatedAt := user.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}

	// 管理写入和单节点快照共用一次 pipeline 往返。
	pipe := r.client.Pipeline()

	// 更新用户数据 (使用 ID 作为 key)
	userKey := fmt.Sprintf("XAI:user:%d", user.ID)
	pipe.Set(updateCtx, userKey, string(userData), userCacheTTL)

	// 更新 PartialKey -> ID 的映射
	idKey := fmt.Sprintf("XAI:id:%s", user.PartialKey)
	pipe.Set(updateCtx, idKey, fmt.Sprintf("%d", user.ID), userCacheTTL)
	if previousPartialKey != "" && previousPartialKey != user.PartialKey {
		pipe.Del(updateCtx, fmt.Sprintf("XAI:id:%s", previousPartialKey))
	}

	// Update user updated_at index
	pipe.ZAdd(updateCtx, userUpdatedZSetKey, redis.Z{Score: float64(updatedAt.Unix()), Member: fmt.Sprintf("%d", user.ID)})

	_, err = pipe.Exec(updateCtx)
	if err != nil {
		return err
	}

	return nil
}

// Compare the revision (or the full legacy record) before touching either
// index. An exact replay of the same Redis command is safe. Separate saves
// have distinct revisions even when both gateways charged identical amounts.
var saveAccountUsage = redis.NewScript(`
	local current = redis.call('GET', KEYS[1]) or ''
	local previous = ARGV[1]
	if current ~= previous and current ~= ARGV[2] and
		(previous == '' or string.sub(current, 1, #previous) ~= previous) then
		return 0
	end
	redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[4])
	redis.call('SET', KEYS[2], ARGV[3], 'EX', ARGV[4])
	redis.call('ZADD', KEYS[3], ARGV[5], ARGV[3])
	return 1
`)

// UpdateUserIfUnchanged reports false on a conflict. An empty previous value
// means the account was loaded from SQL after a Redis miss.
func (r *RedisClient) UpdateUserIfUnchanged(user *models.User, previous string) (bool, error) {
	raw, err := json.Marshal(struct {
		Version string `json:"_v"`
		*models.User
	}{rand.Text(), user})
	if err != nil {
		return false, err
	}
	id := strconv.FormatUint(uint64(user.ID), 10)
	keys := []string{"XAI:user:" + id, "XAI:id:" + user.PartialKey, userUpdatedZSetKey}
	return saveAccountUsage.Run(ctx, r.client, keys, usageVersion(previous), raw, id, int64(userCacheTTL/time.Second), user.UpdatedAt.Unix()).Bool()
}

func (r *RedisClient) DelUserByKey(key string) error {
	partialKey := key
	if len(key) > 20 {
		partialKey = key[len(key)-20:]
	}

	// 获取用户 ID
	userID, err := r.getUserIDByPartialKey(partialKey)
	if err != nil {
		return err
	}

	// 使用 pipeline 删除所有相关键
	pipe := r.client.Pipeline()

	// 删除用户数据
	userKey := fmt.Sprintf("XAI:user:%d", userID)
	pipe.Del(ctx, userKey)

	// 删除 PartialKey -> ID 映射
	idKey := fmt.Sprintf("XAI:id:%s", partialKey)
	pipe.Del(ctx, idKey)

	_, err = pipe.Exec(ctx)
	return err
}

// DeleteUserArtifacts removes the cached user before resetting rate limits.
// Usage.DeleteUser orders usage cleanup with outstanding settlements.
func (r *RedisClient) DeleteUserArtifacts(user *models.User) error {
	if user == nil {
		return fmt.Errorf("user cannot be nil")
	}

	pipe := r.client.Pipeline()
	pipe.Del(ctx, buildKey("user", user.ID))
	pipe.Del(ctx, callerIPKey(user.ID))
	if user.PartialKey != "" {
		pipe.Del(ctx, buildKey("id", user.PartialKey))
	}
	pipe.ZRem(ctx, userUpdatedZSetKey, fmt.Sprintf("%d", user.ID))

	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return fmt.Errorf("failed to delete cached user artifacts: %w", err)
	}

	return errors.Join(r.ResetLimits(user), r.ResetModelLimits(user))
}

func (r *RedisClient) deleteUsageEntries(userID uint) error {
	const usageKey = "XAI:Usage"
	pattern := fmt.Sprintf("%d:*", userID)

	iter := r.client.HScan(ctx, usageKey, 0, pattern, 1024).Iterator()
	fields := make([]string, 0, usageWriteBatchSize)

	for iter.Next(ctx) {
		field := iter.Val()

		// Skip value entry.
		if !iter.Next(ctx) {
			break
		}

		fields = append(fields, field)
		if len(fields) == cap(fields) {
			if err := r.client.HDel(ctx, usageKey, fields...).Err(); err != nil {
				return err
			}
			fields = fields[:0]
		}
	}

	if err := iter.Err(); err != nil {
		return err
	}

	if len(fields) > 0 {
		return r.client.HDel(ctx, usageKey, fields...).Err()
	}
	return nil
}

func (r *RedisClient) SetAllKeys(keys []*models.Key) error {
	keysData, err := json.Marshal(keys)
	if err != nil {
		return err
	}

	err = r.client.Set(ctx, "XAI:KeysSyned", string(keysData), 8100*time.Second).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) GetCountFromSet(key string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	count, err := r.client.SCard(ctx, redisKey).Result()
	if err != nil {
		return 0, err
	}

	return count, nil
}

func (r *RedisClient) AddMembersToSet(key string, values ...string) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	interfaceSlice := make([]interface{}, len(values))
	for i, v := range values {
		interfaceSlice[i] = v
	}

	err := r.client.SAdd(ctx, redisKey, interfaceSlice...).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) DelMemberFromSet(key string, values ...string) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	interfaceSlice := make([]interface{}, len(values))
	for i, v := range values {
		interfaceSlice[i] = v
	}

	err := r.client.SRem(ctx, redisKey, interfaceSlice...).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) IsMemberOfSet(key string, member string) bool {
	redisKey := fmt.Sprintf("XAI:%s", key)

	isMember, err := r.client.SIsMember(ctx, redisKey, member).Result()
	if err != nil {
		return false
	}

	return isMember
}

func (r *RedisClient) GetMembersFromSet(key string) ([]string, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	members, err := r.client.SMembers(ctx, redisKey).Result()
	if err != nil {
		return nil, err
	}

	return members, nil
}

func (r *RedisClient) AddValueToListWithLimit(key string, value string, limit int64) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	err := r.client.RPush(ctx, redisKey, value).Err()
	if err != nil {
		return err
	}

	counterValue, _ := r.counter.LoadOrStore(key, 0)
	newCounterValue := counterValue.(int) + 1
	r.counter.Store(key, newCounterValue)

	if newCounterValue%20 == 0 {
		listLen, err := r.client.LLen(ctx, redisKey).Result()
		if err != nil {
			return err
		}

		if listLen > limit {
			err = r.client.LTrim(ctx, redisKey, listLen-limit, -1).Err()
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (r *RedisClient) GetListLength(key string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	listLen, err := r.client.LLen(ctx, redisKey).Result()
	if err != nil {
		return 0, err
	}
	return listLen, nil
}

type Data struct {
	Date      string
	Time      string
	SecretKey string
	Level     int
	Provider  string
}

func (r *RedisClient) GetAllDataFromList(key string) ([]Data, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	elements, err := r.client.LRange(ctx, redisKey, 0, -1).Result()
	if err != nil {
		return nil, err
	}

	var allData []Data
	for _, element := range elements {
		var data Data
		_, err := fmt.Sscanf(element, "%s %s %s %d %s", &data.Date, &data.Time, &data.SecretKey, &data.Level, &data.Provider)
		if err != nil {
			return nil, err
		}

		allData = append(allData, data)
	}

	return allData, nil
}

func (r *RedisClient) GetTodaysDataFromList(key string) ([]Data, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	elements, err := r.client.LRange(ctx, redisKey, 0, -1).Result()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	currentDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	var todaysData []Data
	for _, element := range elements {
		var data Data
		_, err := fmt.Sscanf(element, "%s %s %s %d %s", &data.Date, &data.Time, &data.SecretKey, &data.Level, &data.Provider)
		if err != nil {
			return nil, err
		}

		timestamp, err := time.Parse("2006-01-02 15:04:05", data.Date+" "+data.Time)
		if err != nil {
			return nil, err
		}

		if timestamp.After(currentDate) {
			todaysData = append(todaysData, data)
		}
	}

	return todaysData, nil
}

func (r *RedisClient) Save() error {
	return r.SaveContext(ctx)
}

func (r *RedisClient) SaveContext(saveCtx context.Context) error {
	if saveCtx == nil {
		saveCtx = context.Background()
	}
	_, err := r.client.Save(saveCtx).Result()
	if err != nil {
		return err
	}
	return nil
}

func (r *RedisClient) Set(key string, value interface{}, expiration ...time.Duration) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	if len(expiration) > 0 {
		err := r.client.Set(ctx, redisKey, value, expiration[0]).Err()
		if err != nil {
			return err
		}
	} else {
		err := r.client.Set(ctx, redisKey, value, 0).Err()
		if err != nil {
			return err
		}
	}

	return nil
}

func (r *RedisClient) SetIfAbsent(key string, value interface{}, expiration time.Duration) (bool, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.SetNX(ctx, redisKey, value, expiration).Result()
}

func (r *RedisClient) Get(key string) (string, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	value, err := r.client.Get(ctx, redisKey).Result()
	if err != nil {
		return "", err
	}

	return value, nil
}

func (r *RedisClient) Delete(keys ...string) error {
	if len(keys) == 0 {
		return nil
	}

	redisKeys := make([]string, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		redisKeys = append(redisKeys, fmt.Sprintf("XAI:%s", key))
	}
	if len(redisKeys) == 0 {
		return nil
	}

	return r.client.Del(ctx, redisKeys...).Err()
}

func (r *RedisClient) Expire(key string, expiration time.Duration) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	err := r.client.Expire(ctx, redisKey, expiration).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) IncrByWithExpiry(key string, delta int64, expiration time.Duration) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	result, err := incrByWithExpiryScript.Run(ctx, r.client, []string{redisKey}, delta, int64(expiration/time.Second)).Result()
	if err != nil {
		return 0, err
	}

	switch v := result.(type) {
	case int64:
		return v, nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	default:
		return 0, fmt.Errorf("unexpected increment result type %T", result)
	}
}

func (r *RedisClient) TryIncrWithCapAndExpiry(key string, delta int64, limit int64, expiration time.Duration) (bool, int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	result, err := tryIncrWithCapScript.Run(ctx, r.client, []string{redisKey}, delta, limit, int64(expiration/time.Second)).Result()
	if err != nil {
		return false, 0, err
	}

	values, ok := result.([]interface{})
	if !ok || len(values) != 2 {
		return false, 0, fmt.Errorf("unexpected cap increment result %T", result)
	}

	allowed, ok := values[0].(int64)
	if !ok {
		return false, 0, fmt.Errorf("unexpected allowed result type %T", values[0])
	}
	current, ok := values[1].(int64)
	if !ok {
		return false, 0, fmt.Errorf("unexpected counter result type %T", values[1])
	}
	return allowed == 1, current, nil
}

func (r *RedisClient) Exists(key string) bool {
	exists, err := r.ExistsResult(key)
	return err == nil && exists
}

// ExistsResult is the error-preserving form of Exists. Admin/security paths
// use it when a Redis outage must not be mistaken for an absent alert marker.
func (r *RedisClient) ExistsResult(key string) (bool, error) {
	if r == nil || r.client == nil {
		return false, fmt.Errorf("redis is not initialized")
	}
	redisKey := fmt.Sprintf("XAI:%s", key)
	exists, err := r.client.Exists(ctx, redisKey).Result()
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}

func (r *RedisClient) DelKeys(keys ...string) error {
	redisKeys := make([]string, len(keys))
	for i, key := range keys {
		redisKeys[i] = fmt.Sprintf("XAI:%s", key)
	}

	err := r.client.Del(ctx, redisKeys...).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) IncrKey(key string, increments ...int64) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	increment := int64(1)
	if len(increments) > 0 {
		increment = increments[0]
	}

	incr, err := r.client.IncrBy(ctx, redisKey, increment).Result()
	if err != nil {
		return 0, err
	}

	return incr, nil
}

func (r *RedisClient) IncrWithExpiry(key string, expiration time.Duration) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	incr, err := r.client.Incr(ctx, redisKey).Result()
	if err != nil {
		return 0, err
	}

	err = r.client.Expire(ctx, redisKey, expiration).Err()
	if err != nil {
		return 0, err
	}

	return incr, nil
}

func (r *RedisClient) IsIncrKeyTwo(key string) bool {
	redisKey := fmt.Sprintf("XAI:%s", key)

	val, err := r.client.Get(ctx, redisKey).Int64()
	if err != nil {
		return false
	}

	if val == 2 || val%10 == 0 {
		return true
	}

	return false
}

func (r *RedisClient) Subscribe(channel string) *redis.PubSub {
	return r.client.Subscribe(ctx, channel)
}

func (r *RedisClient) PSubscribe(pattern string) *redis.PubSub {
	return r.client.PSubscribe(ctx, pattern)
}

func (r *RedisClient) Publish(channel string, message string) error {
	err := r.client.Publish(ctx, channel, message).Err()
	if err != nil {
		return err
	}
	return nil
}

func (r *RedisClient) HSet(key string, field string, value interface{}) error {
	return r.HSetContext(ctx, key, field, value)
}

func (r *RedisClient) HSetContext(updateCtx context.Context, key string, field string, value interface{}) error {
	if updateCtx == nil {
		updateCtx = context.Background()
	}
	redisKey := fmt.Sprintf("XAI:%s", key)

	err := r.client.HSet(updateCtx, redisKey, field, value).Err()
	if err != nil {
		return err
	}

	return nil
}

func (r *RedisClient) HIncrByFloat(key string, field string, increment float64) (float64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.HIncrByFloat(ctx, redisKey, field, increment).Result()
}

func (r *RedisClient) HGet(key string, field string) (string, error) {
	return r.HGetContext(ctx, key, field)
}

func (r *RedisClient) HGetContext(getCtx context.Context, key string, field string) (string, error) {
	if getCtx == nil {
		getCtx = context.Background()
	}
	redisKey := fmt.Sprintf("XAI:%s", key)

	value, err := r.client.HGet(getCtx, redisKey, field).Result()
	if err != nil {
		return "", err
	}

	return value, nil
}

func (r *RedisClient) HMGet(key string, fields ...string) ([]interface{}, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.HMGet(ctx, redisKey, fields...).Result()
}

func (r *RedisClient) HDel(key string, field string) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	_, err := r.client.HDel(ctx, redisKey, field).Result()
	if err != nil {
		return err
	}

	return nil
}

// UserUpdatedIDsByScore returns user IDs whose updated_at score falls within [min, max].
func (r *RedisClient) UserUpdatedIDsByScore(min, max string) ([]uint, error) {
	result, err := r.client.ZRangeByScore(ctx, userUpdatedZSetKey, &redis.ZRangeBy{
		Min: min,
		Max: max,
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get users from user-updated index: %w", err)
	}

	ids := make([]uint, 0, len(result))
	for _, member := range result {
		userID, err := strconv.ParseUint(member, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("failed to parse user ID: %w", err)
		}
		ids = append(ids, uint(userID))
	}

	return ids, nil
}

func (r *RedisClient) ZAddWithScore(key string, score float64, member string) error {
	redisKey := fmt.Sprintf("XAI:%s", key)
	_, err := r.client.ZAdd(ctx, redisKey, redis.Z{Score: score, Member: member}).Result()
	return err
}

func (r *RedisClient) ZRemRangeByScore(key string, min, max string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.ZRemRangeByScore(ctx, redisKey, min, max).Result()
}

func (r *RedisClient) ZRange(key string) ([]string, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.ZRange(ctx, redisKey, 0, -1).Result()
}

func (r *RedisClient) ZCard(key string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.ZCard(ctx, redisKey).Result()
}

func (r *RedisClient) ZRem(key string, members ...string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	interfaceSlice := make([]interface{}, len(members))
	for i, v := range members {
		interfaceSlice[i] = v
	}

	return r.client.ZRem(ctx, redisKey, interfaceSlice...).Result()
}

func (r *RedisClient) ZIsMember(key string, member string) bool {
	redisKey := fmt.Sprintf("XAI:%s", key)

	_, err := r.client.ZScore(ctx, redisKey, member).Result()
	if err != nil {
		return false
	}

	return true
}

func (r *RedisClient) GetListRange(key string, start, stop int64) ([]string, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	elements, err := r.client.LRange(ctx, redisKey, start, stop).Result()
	if err != nil {
		return nil, err
	}

	return elements, nil
}

func (r *RedisClient) HGetAll(key string) (map[string]string, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)
	return r.client.HGetAll(ctx, redisKey).Result()
}

func (r *RedisClient) HMSet(key string, fieldsValues ...interface{}) error {
	redisKey := fmt.Sprintf("XAI:%s", key)

	if len(fieldsValues)%2 != 0 {
		return fmt.Errorf("HMSet requires an even number of arguments")
	}

	data := make(map[string]interface{})
	for i := 0; i < len(fieldsValues); i += 2 {
		field, ok := fieldsValues[i].(string)
		if !ok {
			return fmt.Errorf("field must be string")
		}
		data[field] = fieldsValues[i+1]
	}

	return r.client.HMSet(ctx, redisKey, data).Err()
}

func (r *RedisClient) GetUserByID(userID uint) (*models.User, error) {
	user, _, err := r.GetUserForUpdate(userID)
	return user, err
}

// GetUserForUpdate retains the original GET result for a conditional save.
// Ordinary reads need no revision extraction or additional Redis lookup.
func (r *RedisClient) GetUserForUpdate(userID uint) (*models.User, string, error) {
	raw, err := r.client.Get(ctx, fmt.Sprintf("XAI:user:%d", userID)).Result()
	if err == redis.Nil {
		return nil, "", ErrUserNotFound
	}
	if err != nil {
		return nil, "", err
	}
	var user models.User
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return nil, "", err
	}
	if user.ID != userID || user.ID == 0 {
		return nil, "", fmt.Errorf("unexpected cached user ID for %d", userID)
	}
	return &user, raw, nil
}

func (r *RedisClient) getUserIDByPartialKey(partialKey string) (uint, error) {
	idKey := fmt.Sprintf("XAI:id:%s", partialKey)
	userIDStr, err := r.client.Get(ctx, idKey).Result()
	if err != nil {
		return 0, fmt.Errorf("user ID not found for key: %s", partialKey)
	}

	userID, err := strconv.ParseUint(userIDStr, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid user ID format: %s", userIDStr)
	}

	return uint(userID), nil
}

// 在 RedisClient 中添加批量获取方法
func (r *RedisClient) GetUsersByIDs(userIDs []uint) ([]*models.User, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}

	pipe := r.client.Pipeline()
	cmds := make([]*redis.StringCmd, len(userIDs))

	for i, userID := range userIDs {
		userKey := fmt.Sprintf("XAI:user:%d", userID)
		cmds[i] = pipe.Get(ctx, userKey)
	}

	_, err := pipe.Exec(ctx)
	if err != nil && err != redis.Nil {
		return nil, err
	}

	users := make([]*models.User, 0, len(userIDs))
	for i, cmd := range cmds {
		userData, err := cmd.Result()
		if err == redis.Nil {
			continue
		}
		if err != nil {
			return nil, err
		}
		var user models.User
		if err := json.Unmarshal([]byte(userData), &user); err != nil {
			return nil, fmt.Errorf("decode user %d: %w", userIDs[i], err)
		}
		if user.ID != userIDs[i] {
			return nil, fmt.Errorf("unexpected account ID for user %d", userIDs[i])
		}
		users = append(users, &user)
	}

	return users, nil
}

// 添加缓存预热方法
func (r *RedisClient) WarmupUserCache(userIDs []uint) error {
	users, err := r.GetUsersByIDs(userIDs)
	if err != nil {
		return err
	}

	pipe := r.client.Pipeline()
	for _, user := range users {
		idKey := fmt.Sprintf("XAI:id:%s", user.PartialKey)
		pipe.Set(ctx, idKey, fmt.Sprintf("%d", user.ID), userCacheTTL)
	}

	_, err = pipe.Exec(ctx)
	return err
}

func (r *RedisClient) Keys(pattern string) ([]string, error) {
	return r.client.Keys(ctx, pattern).Result()
}

func (r *RedisClient) IncrBy(key string, delta int64) (int64, error) {
	return r.client.IncrBy(ctx, key, delta).Result()
}

func (r *RedisClient) GetInt64(key string) (int64, error) {
	redisKey := fmt.Sprintf("XAI:%s", key)

	val, err := r.client.Get(ctx, redisKey).Result()
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(val, 10, 64)
}

// GetRawBatch fetches raw keys via pipeline, returning only successful values.
func (r *RedisClient) GetRawBatch(keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return map[string]string{}, nil
	}

	pipe := r.client.Pipeline()
	cmds := make([]*redis.StringCmd, len(keys))
	for i, key := range keys {
		cmds[i] = pipe.Get(ctx, key)
	}

	_, err := pipe.Exec(ctx)
	if err != nil && err != redis.Nil {
		return nil, err
	}

	values := make(map[string]string, len(keys))
	for i, cmd := range cmds {
		if val, err := cmd.Result(); err == nil {
			values[keys[i]] = val
		}
	}

	return values, nil
}

// SetRaw 设置原始key的值，不添加XAI:前缀
func (r *RedisClient) SetRaw(key string, value interface{}, expiration time.Duration) error {
	return r.client.Set(ctx, key, value, expiration).Err()
}

func (r *RedisClient) DelKeysRaw(keys ...string) error {
	err := r.client.Del(ctx, keys...).Err()
	if err != nil {
		return err
	}

	return nil
}
