package repo

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"
)

// The addresses an account's key has been used from are one small Redis hash
// per account: at most CallerIPCap addresses, each with the day it was first
// and last seen and the user agent it was last seen with, forgotten after
// callerIPRetentionDays without a sighting. The
// hash also carries what deciding on a notice needs, in fields that start with
// an underscore and so can never be an address.
const (
	CallerIPCap           = 8
	callerIPRetentionDays = 32
	// An account's first days only build its record: the places it normally
	// calls from are learned, not announced.
	callerIPLearningDays = 7
	// Notices on this many days in a row mean the account's addresses are not
	// stable, and the notices stop.
	callerIPNoticeStreak = 3
)

// What NoteCallerIP found.
const (
	CallerIPKnown    = "known"    // seen before
	CallerIPLearning = "learning" // new, inside the account's first days
	CallerIPNoted    = "noted"    // new, recorded without a notice
	CallerIPMuted    = "muted"    // new, after the notices stopped
	CallerIPNotice   = "notice"   // new: send a notice
	CallerIPLast     = "last"     // new: send the notice that says they stop
)

// CallerIP is one address of an account's record. Days count from the Unix
// epoch in the server's time zone.
type CallerIP struct {
	IP        string
	UserAgent string // the most recent sighting's
	FirstDay  int64
	LastDay   int64
}

// CallerIPRecord is an account's record as the account is shown it.
type CallerIPRecord struct {
	IPs      []CallerIP // most recently seen first
	Learning bool
	Muted    bool
}

// noteCallerIPScript records one sighting atomically, so that instances seeing
// the same new address at once agree on which of them announces it.
//
// An address is stored as "first:last:told:agent", agent being the user agent
// of its most recent sighting (a record written before agents were kept ends
// at told). told is 0 while a notice still owes the account this address, and
// 1 once it was sent or will never be; _owed is set while any address is owed.
// Days only move forward: a sighting that arrives late from another instance
// changes nothing.
var noteCallerIPScript = redis.NewScript(`
	local key, ip, day = KEYS[1], ARGV[1], ARGV[2]
	local today = tonumber(day)
	local cap, keep = tonumber(ARGV[3]), tonumber(ARGV[4])
	local learn, limit, quiet = tonumber(ARGV[5]), tonumber(ARGV[6]), ARGV[7] == '1'
	local agent = ARGV[8]
	local pattern = '^(%d+):(%d+):(%d):?(.*)$'

	-- An address unseen for the retention is new again.
	local known = false
	local seen = redis.call('HGET', key, ip)
	if seen then
		local first, last, told, was = string.match(seen, pattern)
		last = tonumber(last)
		if first and today - last < keep then
			known = true
			-- The record's life is extended once a day, as before agents
			-- were kept; a new agent the same day is only written down.
			if last < today then
				redis.call('HSET', key, ip, first .. ':' .. day .. ':' .. told .. ':' .. agent)
				redis.call('EXPIRE', key, keep * 86400)
			elseif last == today and was ~= agent then
				redis.call('HSET', key, ip, first .. ':' .. day .. ':' .. told .. ':' .. agent)
			end
		end
	end

	local since = tonumber(redis.call('HGET', key, '_since') or '')
	if not since then
		since = today
		redis.call('HSET', key, '_since', day)
	end
	local learning = today - since < learn
	local muted = redis.call('HEXISTS', key, '_muted') == 1
	local silent = learning or quiet or muted

	if not known then
		redis.call('HSET', key, ip, day .. ':' .. day .. ':' .. (silent and '1' or '0') .. ':' .. agent)
		redis.call('EXPIRE', key, keep * 86400)
		if not silent then
			redis.call('HSET', key, '_owed', '1')
		end

		-- Forget what was not seen for the retention, then the least recently
		-- seen beyond the cap; the address just recorded always stays.
		local all, held = redis.call('HGETALL', key), {}
		for i = 1, #all, 2 do
			local first, last = string.match(all[i + 1], pattern)
			if string.sub(all[i], 1, 1) ~= '_' and first then
				if today - tonumber(last) >= keep then
					redis.call('HDEL', key, all[i])
				else
					held[#held + 1] = {ip = all[i], last = tonumber(last)}
				end
			end
		end
		table.sort(held, function(a, b)
			if a.last ~= b.last then return a.last < b.last end
			return a.ip < b.ip
		end)
		local extra = #held - cap
		for _, entry in ipairs(held) do
			if extra <= 0 then break end
			if entry.ip ~= ip then
				redis.call('HDEL', key, entry.ip)
				extra = extra - 1
			end
		end
	end

	if learning then return {known and 'known' or 'learning'} end
	if muted then return {known and 'known' or 'muted'} end
	local status = known and 'known' or 'noted'
	if quiet or redis.call('HEXISTS', key, '_owed') == 0 then return {status} end
	local sent = tonumber(redis.call('HGET', key, '_sent') or '') or 0
	if sent >= today then return {status} end

	-- One notice a day, naming every address the account is still owed, with
	-- its user agent: the one just seen, and any that turned up after an
	-- earlier day's notice.
	local all, owed = redis.call('HGETALL', key), {}
	for i = 1, #all, 2 do
		local first, last, told, was = string.match(all[i + 1], pattern)
		if string.sub(all[i], 1, 1) ~= '_' and told == '0' then
			redis.call('HSET', key, all[i], first .. ':' .. last .. ':1:' .. was)
			owed[#owed + 1] = {all[i], was}
		end
	end
	redis.call('HDEL', key, '_owed')
	if #owed == 0 then return {status} end
	table.sort(owed, function(a, b) return a[1] < b[1] end)

	local streak = 1
	if sent == today - 1 then
		streak = (tonumber(redis.call('HGET', key, '_streak') or '') or 0) + 1
	end
	redis.call('HSET', key, '_sent', day, '_streak', tostring(streak))
	local out = {'notice'}
	if streak >= limit then
		redis.call('HSET', key, '_muted', day)
		out[1] = 'last'
	end
	for _, address in ipairs(owed) do
		out[#out + 1] = address[1]
		out[#out + 1] = address[2]
	end
	return out
`)

func callerIPKey(userID uint) string {
	return buildKey("callers", userID)
}

// NoteCallerIP records that the account's key was used from ip by agent on
// day, and says what that was. CallerIPNotice and CallerIPLast come with the
// addresses a notice should name, each with its user agent, and may answer a
// sighting of a known address when an earlier day left some unannounced. quiet
// records without ever asking for a notice, for an account whose allow-list
// already decides where it is used.
func (r *RedisClient) NoteCallerIP(userID uint, ip, agent string, day int64, quiet bool) (string, []CallerIP, error) {
	quietArg := "0"
	if quiet {
		quietArg = "1"
	}
	reply, err := noteCallerIPScript.Run(ctx, r.client, []string{callerIPKey(userID)},
		ip, strconv.FormatInt(day, 10), CallerIPCap, callerIPRetentionDays,
		callerIPLearningDays, callerIPNoticeStreak, quietArg, agent).StringSlice()
	if err != nil {
		return "", nil, err
	}
	if len(reply) == 0 || len(reply)%2 == 0 {
		return "", nil, fmt.Errorf("caller address script returned %d values", len(reply))
	}
	var fresh []CallerIP
	for i := 1; i < len(reply); i += 2 {
		fresh = append(fresh, CallerIP{IP: reply[i], UserAgent: reply[i+1]})
	}
	return reply[0], fresh, nil
}

// CallerIPs reads an account's record as of day.
func (r *RedisClient) CallerIPs(userID uint, day int64) (CallerIPRecord, error) {
	fields, err := r.client.HGetAll(ctx, callerIPKey(userID)).Result()
	if err != nil {
		return CallerIPRecord{}, err
	}
	record := CallerIPRecord{IPs: make([]CallerIP, 0, len(fields))}
	if since, err := strconv.ParseInt(fields["_since"], 10, 64); err == nil {
		record.Learning = day-since < callerIPLearningDays
	}
	_, record.Muted = fields["_muted"]
	for field, value := range fields {
		if strings.HasPrefix(field, "_") {
			continue
		}
		parts := strings.SplitN(value, ":", 4)
		if len(parts) < 3 {
			continue
		}
		first, firstErr := strconv.ParseInt(parts[0], 10, 64)
		last, lastErr := strconv.ParseInt(parts[1], 10, 64)
		if firstErr != nil || lastErr != nil || day-last >= callerIPRetentionDays {
			continue
		}
		entry := CallerIP{IP: field, FirstDay: first, LastDay: last}
		if len(parts) == 4 {
			entry.UserAgent = parts[3]
		}
		record.IPs = append(record.IPs, entry)
	}
	sort.Slice(record.IPs, func(i, j int) bool {
		a, b := record.IPs[i], record.IPs[j]
		if a.LastDay != b.LastDay {
			return a.LastDay > b.LastDay
		}
		if a.FirstDay != b.FirstDay {
			return a.FirstDay > b.FirstDay
		}
		return a.IP < b.IP
	})
	return record, nil
}
