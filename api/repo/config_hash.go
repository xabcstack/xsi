package repo

import (
	"fmt"
	"sort"

	"github.com/redis/go-redis/v9"
)

var (
	updateVersionedHashScript = redis.NewScript(`
		if (#ARGV % 2) ~= 0 then
			return redis.error_reply('field/value arguments must be paired')
		end
		for i = 1, #ARGV, 2 do
			if ARGV[i] == 'version' then
				return redis.error_reply('version is managed by the script')
			end
			redis.call('HSET', KEYS[1], ARGV[i], ARGV[i + 1])
		end

		local current = redis.call('HGET', KEYS[1], 'version')
		if not current or not string.match(current, '^%-?%d+$') then
			redis.call('HSET', KEYS[1], 'version', '0')
		end
		return redis.call('HINCRBY', KEYS[1], 'version', 1)
	`)

	compareAndSetVersionedHashScript = redis.NewScript(`
		local current = redis.call('HGET', KEYS[1], 'version') or ''
		if current ~= ARGV[1] then
			return 0
		end
		if ((#ARGV - 1) % 2) ~= 0 then
			return redis.error_reply('field/value arguments must be paired')
		end
		for i = 2, #ARGV, 2 do
			if ARGV[i] == 'version' then
				return redis.error_reply('version cannot be changed conditionally')
			end
			redis.call('HSET', KEYS[1], ARGV[i], ARGV[i + 1])
		end
		return 1
	`)

	deleteVersionedHashFieldScript = redis.NewScript(`
		if ARGV[1] == 'version' then
			return redis.error_reply('version is managed by the script')
		end
		redis.call('HDEL', KEYS[1], ARGV[1])

		local current = redis.call('HGET', KEYS[1], 'version')
		if not current or not string.match(current, '^%-?%d+$') then
			redis.call('HSET', KEYS[1], 'version', '0')
		end
		return redis.call('HINCRBY', KEYS[1], 'version', 1)
	`)
)

func sortedHashFieldArgs(fields map[string]string) ([]interface{}, error) {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		if key == "version" {
			return nil, fmt.Errorf("version is managed internally")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	args := make([]interface{}, 0, len(keys)*2)
	for _, key := range keys {
		args = append(args, key, fields[key])
	}
	return args, nil
}

// UpdateVersionedHash atomically applies fields and advances the hash's
// monotonically increasing version. All writers using this operation share the
// same Redis-side sequence, including writers in other service instances.
func (r *RedisClient) UpdateVersionedHash(key string, fields map[string]string) (int64, error) {
	args, err := sortedHashFieldArgs(fields)
	if err != nil {
		return 0, err
	}
	redisKey := fmt.Sprintf("XAI:%s", key)
	return updateVersionedHashScript.Run(ctx, r.client, []string{redisKey}, args...).Int64()
}

// CompareAndSetVersionedHashFields applies fields only while the hash version
// still matches expectedVersion. An empty fields map performs a read-only
// freshness check atomically on Redis.
func (r *RedisClient) CompareAndSetVersionedHashFields(key, expectedVersion string, fields map[string]string) (bool, error) {
	fieldArgs, err := sortedHashFieldArgs(fields)
	if err != nil {
		return false, err
	}
	args := make([]interface{}, 0, len(fieldArgs)+1)
	args = append(args, expectedVersion)
	args = append(args, fieldArgs...)

	redisKey := fmt.Sprintf("XAI:%s", key)
	result, err := compareAndSetVersionedHashScript.Run(ctx, r.client, []string{redisKey}, args...).Int64()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

// DeleteVersionedHashField atomically deletes one field and advances the same
// Redis-side version sequence used by UpdateVersionedHash.
func (r *RedisClient) DeleteVersionedHashField(key, field string) (int64, error) {
	if field == "version" {
		return 0, fmt.Errorf("version is managed internally")
	}
	redisKey := fmt.Sprintf("XAI:%s", key)
	return deleteVersionedHashFieldScript.Run(ctx, r.client, []string{redisKey}, field).Int64()
}
