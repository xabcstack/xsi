package repo

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	goredis "github.com/redis/go-redis/v9"
)

// Multi-node writers send a short revision with each absolute JSON record.
// Compare and publish a whole turn in one Redis round trip. Redis never
// decodes or re-encodes the billing numbers. Unversioned rows from previous
// releases are compared verbatim on the first write.
var saveSharedUsage = goredis.NewScript(`
	local conflicts, blocked = {}, {}
	for i = 1, #ARGV, 3 do
		local key, previous, next = ARGV[i], ARGV[i+1], ARGV[i+2]
		local value = redis.call('HGET', KEYS[1], key)
		if value and value ~= next and value ~= previous and
			(previous == '' or string.sub(value, 1, #previous) ~= previous) then
			blocked[string.match(key, "^%d+")] = true
			conflicts[#conflicts+1] = key
			conflicts[#conflicts+1] = value
		end
	end
	local fields = {}
	for i = 1, #ARGV, 3 do
		local key = ARGV[i]
		if #conflicts == 0 or not blocked[string.match(key, "^%d+")] then
			fields[#fields+1] = key
			fields[#fields+1] = ARGV[i+2]
		end
	end
	if #fields > 0 then redis.call('HSET', KEYS[1], unpack(fields)) end
	return conflicts
`)

type usageRevision struct {
	base string
	// Only a failed write needs to retain its deltas across turns.
	pending *UserStats
}

func usageVersion(raw string) string {
	const prefix = `{"_v":"`
	if strings.HasPrefix(raw, prefix) {
		if end := strings.IndexByte(raw[len(prefix):], '"'); end >= 0 {
			return strings.Clone(raw[:len(prefix)+end+1])
		}
	}
	return raw
}

// Collect only queued work and keep each original turn until its first
// write completes. Successful writes need no extra copies of model maps.
type sharedUsageBatch struct {
	keys  []string
	turns map[string][]*UpdateUsage
	size  int
}

func (b *sharedUsageBatch) add(month, day string, turn UpdateUsage) {
	if b.turns == nil {
		b.turns = make(map[string][]*UpdateUsage)
	}
	add := func(key string) {
		if len(b.turns[key]) == 0 {
			b.keys = append(b.keys, key)
		}
		b.turns[key] = append(b.turns[key], &turn)
	}
	add(month)
	add(day)
	if turn.TrackBusinessQuota {
		add(quotaUsageKey(month))
		add(quotaUsageKey(day))
	}
	b.size++
}

func (b *sharedUsageBatch) flush(u *Usage, redis *RedisClient) error {
	err := u.persistKeys(redis, b.keys, b.turns)
	if err != nil {
		u.mu.Lock()
		for key, turns := range b.turns {
			stats := u.Data[key]
			if stats == nil || !stats.dirty {
				continue
			}
			if stats.revision == nil {
				stats.revision = &usageRevision{}
			}
			for _, turn := range turns {
				stats.revision.pending = ApplyUsageUpdate(stats.revision.pending, *turn)
			}
		}
		u.mu.Unlock()
	}
	clear(b.turns)
	b.keys, b.size = b.keys[:0], 0
	return err
}

type sharedUsageField struct {
	key, id string
	stats   *UserStats
}

// A bad baseline or a busy peer defers only that account. The worker is the
// sole writer, so it can marshal outside the lock even while reports run.
func (u *Usage) saveShared(redis *RedisClient, keys []string, turns map[string][]*UpdateUsage) error {
	var errs boundedUpdaterErrors
	fields := make([]sharedUsageField, 0, len(keys))
	failed := make(map[string]bool)
	for _, key := range keys {
		id, _, _ := strings.Cut(key, ":")
		if failed[id] {
			continue
		}
		u.mu.RLock()
		stats := u.Data[key]
		u.mu.RUnlock()
		if stats == nil || !stats.dirty {
			continue
		}
		if stats.loadErr != nil {
			if err := u.recoverBaseline(redis, key, stats); err != nil {
				errs.add(fmt.Errorf("recover usage %s: %w", key, err))
				failed[id] = true
				continue
			}
		}
		if stats.revision == nil {
			stats.revision = &usageRevision{}
		}
		fields = append(fields, sharedUsageField{key, id, stats})
	}
	if len(failed) > 0 {
		fields = slices.DeleteFunc(fields, func(f sharedUsageField) bool { return failed[f.id] })
	}
	for attempt := 0; len(fields) > 0 && attempt < 3; attempt++ {
		version := rand.Text()
		args := make([]any, 0, len(fields)*3)
		for _, f := range fields {
			raw, err := json.Marshal(struct {
				Version string `json:"_v"`
				*UserStats
			}{version, f.stats})
			if err != nil {
				return errors.Join(errs.take(), err)
			}
			args = append(args, f.key, f.stats.revision.base, raw)
		}
		conflicts, err := saveSharedUsage.Run(ctx, redis.client, []string{"XAI:Usage"}, args...).StringSlice()
		if err != nil {
			return errors.Join(errs.take(), err)
		}

		// Redis committed every account absent from the conflict list.
		// Rebase only the fields that actually changed on the other node.
		blocked := make(map[string]bool)
		for i := 0; i < len(conflicts); i += 2 {
			key, raw := conflicts[i], conflicts[i+1]
			id, _, _ := strings.Cut(key, ":")
			blocked[id] = true
			fresh, err := decodeUsageStats(raw)
			if err != nil {
				errs.add(fmt.Errorf("decode shared usage %s: %w", key, err))
				failed[id] = true
				continue
			}
			u.mu.RLock()
			stats := u.Data[key]
			u.mu.RUnlock()
			rev := stats.revision
			fresh.restore(rev.pending)
			for _, turn := range turns[key] {
				applyUsageUpdate(fresh, *turn)
			}
			rev.base = usageVersion(raw)
			fresh.dirty, fresh.revision = true, rev
			u.mu.Lock()
			*stats = *fresh
			u.mu.Unlock()
		}
		base := `{"_v":"` + version + `"`
		u.mu.Lock()
		fields = slices.DeleteFunc(fields, func(f sharedUsageField) bool {
			if blocked[f.id] {
				return failed[f.id]
			}
			f.stats.revision.base, f.stats.revision.pending, f.stats.dirty = base, nil, false
			return true
		})
		u.mu.Unlock()
	}
	if len(fields) > 0 {
		errs.add(errors.New("shared usage changed during all save attempts"))
	}
	return errs.take()
}
