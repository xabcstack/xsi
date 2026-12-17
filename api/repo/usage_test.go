package repo

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func waitForUsageStat(t *testing.T, fn func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for usage stat")
}

func TestUsageTracksBusinessQuotaSeparately(t *testing.T) {
	u := NewUsage(true)
	go u.StartUpdater(nil)
	t.Cleanup(func() {
		close(u.Updates)
	})

	u.Updates <- UpdateUsage{
		UserID:             7,
		Requests:           1,
		CreditUsed:         5,
		TrackBusinessQuota: true,
		Month:              "2026-03",
		Date:               "2026-03-14",
		Model:              "gpt-4o",
	}
	u.Updates <- UpdateUsage{
		UserID:             7,
		Requests:           1,
		CreditUsed:         7,
		TrackBusinessQuota: false,
		Month:              "2026-03",
		Date:               "2026-03-14",
		Model:              "gpt-4o",
	}

	waitForUsageStat(t, func() bool {
		return u.GetUserUsage(nil, 7, "2026-03-14").CreditUsed == 12 &&
			u.GetUserQuotaUsage(nil, 7, "2026-03-14").CreditUsed == 5
	})
}

func TestGetUserQuotaUsageSeedsFromTotalUsage(t *testing.T) {
	u := NewUsage(true)
	u.Data["9:2026-03-14"] = &UserStats{
		ModelStats: ModelStats{
			Requests:   3,
			CreditUsed: 9,
		},
		ModelUsage: map[string]*ModelStats{},
	}

	quota := u.GetUserQuotaUsage(nil, 9, "2026-03-14")
	if quota.CreditUsed != 9 {
		t.Fatalf("expected quota usage to seed from total usage, got %.2f", quota.CreditUsed)
	}
	if quota.Requests != 3 {
		t.Fatalf("expected quota requests 3, got %d", quota.Requests)
	}
}

func TestGetUserQuotaUsageStrictDoesNotSeedFromTotalUsage(t *testing.T) {
	u := NewUsage(true)
	u.Data["9:2026-03-14"] = &UserStats{
		ModelStats: ModelStats{
			Requests:   3,
			CreditUsed: 9,
		},
		ModelUsage: map[string]*ModelStats{},
	}

	quota := u.GetUserQuotaUsageStrict(nil, 9, "2026-03-14")
	if quota.CreditUsed != 0 {
		t.Fatalf("expected strict quota usage to start empty, got %.2f", quota.CreditUsed)
	}
	if quota.Requests != 0 {
		t.Fatalf("expected strict quota requests 0, got %d", quota.Requests)
	}
}

func TestGetUserQuotaUsageStrictMissDoesNotCacheEmptyStats(t *testing.T) {
	u := NewUsage(true)
	key := quotaUsageKey("9:2026-03-14")

	quota := u.GetUserQuotaUsageStrict(nil, 9, "2026-03-14")
	if quota.CreditUsed != 0 || quota.Requests != 0 {
		t.Fatalf("expected empty strict quota usage on miss, got %+v", quota)
	}
	if _, exists := u.Data[key]; exists {
		t.Fatalf("expected strict quota miss not to populate cache for %q", key)
	}
}

func TestGetUserUsageReturnsDeepSnapshot(t *testing.T) {
	u := NewUsage(true)

	live := u.GetMutableUserUsage(nil, 9, "2026-03-14")
	live.Requests = 3
	live.CreditUsed = 9
	live.CachedDetails["cached_tokens"] = 4
	live.ModelUsage["gpt-4o"] = &ModelStats{
		Requests:          2,
		Prompt:            11,
		CachedDetails:     map[string]float64{"cached_tokens": 1},
		PromptDetails:     map[string]float64{"text_tokens": 10},
		CompletionDetails: map[string]float64{"reasoning_tokens": 5},
	}

	snapshot := u.GetUserUsage(nil, 9, "2026-03-14")

	live.CreditUsed = 12
	live.CachedDetails["cached_tokens"] = 7
	live.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"] = 8

	if snapshot.CreditUsed != 9 {
		t.Fatalf("expected snapshot credit used 9, got %.2f", snapshot.CreditUsed)
	}
	if snapshot.CachedDetails["cached_tokens"] != 4 {
		t.Fatalf("expected snapshot cached tokens 4, got %.2f", snapshot.CachedDetails["cached_tokens"])
	}
	if snapshot.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"] != 5 {
		t.Fatalf("expected snapshot model reasoning tokens 5, got %.2f", snapshot.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"])
	}

	snapshot.CreditUsed = 20
	snapshot.CachedDetails["cached_tokens"] = 30
	snapshot.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"] = 40

	if live.CreditUsed != 12 {
		t.Fatalf("expected live credit used 12 after snapshot mutation, got %.2f", live.CreditUsed)
	}
	if live.CachedDetails["cached_tokens"] != 7 {
		t.Fatalf("expected live cached tokens 7 after snapshot mutation, got %.2f", live.CachedDetails["cached_tokens"])
	}
	if live.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"] != 8 {
		t.Fatalf("expected live model reasoning tokens 8 after snapshot mutation, got %.2f", live.ModelUsage["gpt-4o"].CompletionDetails["reasoning_tokens"])
	}
}

func TestApplyUsageUpdateProjectsSnapshot(t *testing.T) {
	base := &UserStats{
		ModelStats: ModelStats{
			Requests:          2,
			Prompt:            10,
			Completion:        5,
			CreditUsed:        3,
			CachedDetails:     map[string]float64{"cached_tokens": 1},
			PromptDetails:     map[string]float64{"text_tokens": 10},
			CompletionDetails: map[string]float64{"text_tokens": 5},
		},
		ModelUsage: map[string]*ModelStats{
			"gpt-5.4": {
				Requests:          2,
				Prompt:            10,
				Completion:        5,
				CreditUsed:        3,
				CachedDetails:     map[string]float64{"cached_tokens": 1},
				PromptDetails:     map[string]float64{"text_tokens": 10},
				CompletionDetails: map[string]float64{"text_tokens": 5},
			},
		},
	}

	update := UpdateUsage{
		Requests:          1,
		Prompt:            7,
		Completion:        3,
		CreditUsed:        5,
		Model:             "gpt-5.4",
		CachedDetails:     map[string]float64{"cached_tokens": 2},
		PromptDetails:     map[string]float64{"text_tokens": 7},
		CompletionDetails: map[string]float64{"text_tokens": 3},
	}

	projected := ApplyUsageUpdate(cloneUserStats(base), update)

	if projected.Requests != 3 {
		t.Fatalf("expected projected requests 3, got %d", projected.Requests)
	}
	if projected.CreditUsed != 8 {
		t.Fatalf("expected projected credit used 8, got %.2f", projected.CreditUsed)
	}
	if projected.CachedDetails["cached_tokens"] != 3 {
		t.Fatalf("expected projected cached tokens 3, got %.2f", projected.CachedDetails["cached_tokens"])
	}
	if projected.ModelUsage["gpt-5.4"].CreditUsed != 8 {
		t.Fatalf("expected projected model credit used 8, got %.2f", projected.ModelUsage["gpt-5.4"].CreditUsed)
	}
	if projected.ModelUsage["gpt-5.4"].PromptDetails["text_tokens"] != 17 {
		t.Fatalf("expected projected model prompt text tokens 17, got %.2f", projected.ModelUsage["gpt-5.4"].PromptDetails["text_tokens"])
	}

	if base.Requests != 2 {
		t.Fatalf("expected base requests to stay 2, got %d", base.Requests)
	}
	if base.CreditUsed != 3 {
		t.Fatalf("expected base credit used to stay 3, got %.2f", base.CreditUsed)
	}
	if base.CachedDetails["cached_tokens"] != 1 {
		t.Fatalf("expected base cached tokens to stay 1, got %.2f", base.CachedDetails["cached_tokens"])
	}
}

func TestSingleModeZeroUpdateFlushesQuotaUsageToRedis(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := NewRedisClient(mini.Addr(), "", 0)

	u := NewUsage(true)
	go u.StartUpdater(redisClient)
	t.Cleanup(func() {
		close(u.Updates)
	})

	u.Updates <- UpdateUsage{
		UserID:             7,
		Requests:           1,
		CreditUsed:         5,
		TrackBusinessQuota: true,
		Month:              "2026-03",
		Date:               "2026-03-14",
		Model:              "gpt-4o",
	}
	u.Updates <- UpdateUsage{
		UserID:            7,
		Requests:          0,
		Month:             "2026-03",
		Date:              "2026-03-14",
		Model:             "XAPI",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	quotaKey := quotaUsageKey("7:2026-03-14")
	waitForUsageStat(t, func() bool {
		raw, err := redisClient.HGet("Usage", quotaKey)
		if err != nil || raw == "" {
			return false
		}
		stats := &UserStats{}
		if err := json.Unmarshal([]byte(raw), stats); err != nil {
			return false
		}
		return stats.CreditUsed == 5 && stats.Requests == 1
	})
}

func TestUsageLiveContinuationAddsDurationWithoutCountingAnotherRequest(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	u := NewUsage(true)
	update := UpdateUsage{
		UserID: 7, Month: "2026-03", Date: "2026-03-14", Model: "live",
		Requests: 1, TrackBusinessQuota: true, CreditUsed: 0.5,
		PromptDetails: map[string]float64{"duration_seconds": 30},
	}
	u.Updates <- update
	update.Requests = 0
	u.Updates <- update
	close(u.Updates)
	u.StartUpdater(client)

	cold := NewUsage(true)
	for _, stats := range []*UserStats{
		cold.GetUserUsage(client, 7, update.Date),
		cold.GetUserQuotaUsageStrict(client, 7, update.Month),
	} {
		if stats.Requests != 1 || stats.CreditUsed != 1 || stats.PromptDetails["duration_seconds"] != 60 {
			t.Fatalf("stored Live usage = %+v", stats)
		}
	}
}

func TestUsageReportsRefreshPeerWritesWithoutChangingSettlementState(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	const day, month = "2026-03-14", "2026-03"
	at := time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC)
	seed := func(raw string) {
		mini.HSet("XAI:Usage", "7:"+day, raw, "7:"+month, raw)
	}
	seed(`{"Requests":3}`)
	single, multi := NewUsage(true), NewUsage(false)
	single.GetUserReportUsage(client, 7, day, month)
	before := mini.CommandCount()
	daily, monthly := multi.GetUserReportUsage(client, 7, day, month)
	if daily.Requests != 3 || monthly.Requests != 3 || len(multi.Data) != 0 || mini.CommandCount()-before != 1 {
		t.Fatal("cold multi-node report must use one HMGET and leave the settlement cache empty")
	}
	// A previous local admission read cached the original three requests.
	multi.GetUserUsage(client, 7, day)
	multi.GetUserUsage(client, 7, month)
	seed(`{"Requests":5}`)
	before = mini.CommandCount()
	daily, monthly = single.GetUserReportUsage(client, 7, day, month)
	if daily.Requests != 3 || monthly.Requests != 3 || mini.CommandCount() != before {
		t.Fatal("single-node report bypassed hot memory")
	}
	daily, monthly = multi.GetUserReportUsage(client, 7, day, month)
	bill, err := multi.GetUserUsageRange(7, at, at, client)
	if err != nil || daily.Requests != 5 || monthly.Requests != 5 || bill[day].Requests != 5 {
		t.Fatalf("multi-node reports missed peer writes: %v, %v, %v, %v", daily, monthly, bill, err)
	}
	mini.SetError("ERR unavailable")
	daily, monthly = multi.GetUserReportUsage(client, 7, day, month)
	if daily.Requests != 3 || monthly.Requests != 3 {
		t.Fatal("dashboard fallback lost the unchanged local snapshot")
	}
	if _, err := multi.GetUserUsageRange(7, at, at, client); err == nil {
		t.Fatal("bill masked Redis failure with stale local data")
	}
	mini.SetError("")

	multi.updateUsage(nil, "7:"+day, UpdateUsage{Requests: 4, Model: "pending"})
	daily, monthly = multi.GetUserReportUsage(client, 7, day, month)
	bill, err = multi.GetUserUsageRange(7, at, at, client)
	if err != nil || daily.Requests != 7 || monthly.Requests != 5 || bill[day].Requests != 7 {
		t.Fatalf("dirty usage lost precedence: %v, %v, %v, %v", daily, monthly, bill, err)
	}
	daily.ModelUsage["pending"].Requests = 0
	bill[day].Requests = 0
	live := multi.Data["7:"+day]
	if live.Requests != 7 || live.ModelUsage["pending"].Requests != 4 {
		t.Fatal("report mutation leaked into settlement cache")
	}
}

func TestGetUsersUsageRangeOnlyReads(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := NewRedisClient(mini.Addr(), "", 0)
	// User 7's record has the shape of an old one: no detail maps and a null model.
	for key, data := range map[string]string{
		"7:2026-03-14": `{"Requests":10,"ModelUsage":{"gpt-4o":{"Requests":10},"retired":null}}`,
		"8:2026-03-14": `{"Requests":4,"ModelUsage":{"gpt-4o":{"Requests":4}}}`,
	} {
		if err := redisClient.HSet("Usage", key, data); err != nil {
			t.Fatalf("HSet() error = %v", err)
		}
	}

	u := NewUsage(true)
	// User 8 is live in memory, one request ahead of Redis. User 7 is only in Redis.
	u.updateUsage(redisClient, "8:2026-03-14", UpdateUsage{UserID: 8, Requests: 1, Model: "gpt-4o"})

	day := time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC)
	for range 2 {
		usage, err := u.GetUsersUsageRange([]uint{7, 8}, day, day, redisClient)
		if err != nil {
			t.Fatalf("GetUsersUsageRange() error = %v", err)
		}
		fromRedis, fromMemory := usage[7]["2026-03-14"], usage[8]["2026-03-14"]
		if fromRedis == nil || fromRedis.Requests != 10 || fromMemory == nil || fromMemory.Requests != 5 {
			t.Fatalf("usage = %+v and %+v, want 10 requests from Redis and 5 from memory", fromRedis, fromMemory)
		}
		// Callers range over the models and write into their detail maps.
		model := fromRedis.ModelUsage["gpt-4o"]
		if len(fromRedis.ModelUsage) != 1 || model == nil ||
			model.CachedDetails == nil || model.PromptDetails == nil || model.CompletionDetails == nil {
			t.Fatalf("models read from Redis = %+v, want gpt-4o alone, with its three detail maps", fromRedis.ModelUsage)
		}
		// The caller owns what it gets.
		fromMemory.ModelUsage["gpt-4o"].Requests = 99
	}

	live := u.Data["8:2026-03-14"]
	if len(u.Data) != 1 || live == nil || live.ModelUsage["gpt-4o"].Requests != 5 {
		t.Fatalf("usage in memory = %+v, want only user 8's live entry, untouched", u.Data)
	}
}

func TestGetUsersUsageRangeReturnsRedisError(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := NewRedisClient(mini.Addr(), "", 0)
	mini.SetError("ERR usage store unavailable")

	day := time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC)
	usage, err := NewUsage(true).GetUsersUsageRange([]uint{7}, day, day, redisClient)
	if err == nil {
		t.Fatalf("GetUsersUsageRange() = %v, want the Redis error rather than a bill that omits usage", usage)
	}
}

func TestGetUsersUsageRangeBatchesAcrossDates(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	u := NewUsage(true)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, usageRangeHMGetBatchSize/2)
	last := end.Format(time.DateOnly)
	mini.HSet("XAI:Usage", "7:2026-01-01", `{"Requests":1}`, "8:"+last, `{"Requests":5}`)
	u.updateUsage(nil, "7:"+last, UpdateUsage{Requests: 3})

	// Warm up the connection so setup commands don't affect the count.
	if _, err := client.HGet("Usage", "7:2026-01-01"); err != nil {
		t.Fatal(err)
	}
	before := mini.CommandCount()
	got, err := u.GetUsersUsageRange([]uint{7, 8}, start, end, client)
	if err != nil {
		t.Fatal(err)
	}
	if calls := mini.CommandCount() - before; calls != 2 {
		t.Fatalf("Redis commands = %d, want 2 for %d missing fields", calls, usageRangeHMGetBatchSize+1)
	}
	if len(got[7]) != 2 || len(got[8]) != 1 || got[7]["2026-01-01"].Requests != 1 ||
		got[7][last].Requests != 3 || got[8][last].Requests != 5 {
		t.Fatalf("wrong user/date attribution: %+v", got)
	}
}

func TestGetUsersUsageRangeRejectsCorruptBill(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	mini.HSet("XAI:Usage", "7:2026-03-14", `{"Requests":2}`, "7:2026-03-15", `{"Requests":`)
	day := time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC)
	got, err := NewUsage(true).GetUserUsageRange(7, day, day.AddDate(0, 0, 1), client)
	if err == nil || got != nil {
		t.Fatalf("got a partial bill for corrupt usage: %+v, err = %v", got, err)
	}
}

func BenchmarkGetUserUsageRangeMonth(b *testing.B) {
	mini := miniredis.RunT(b)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	u := NewUsage(true)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 30)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		mini.HSet("XAI:Usage", "7:"+d.Format(time.DateOnly), `{"Requests":4,"ModelUsage":{"gpt-4o":{"Requests":4,"PromptDetails":{"text":12}}}}`)
	}
	b.ReportAllocs()
	for b.Loop() {
		got, err := u.GetUserUsageRange(7, start, end, client)
		if err != nil || len(got) != 31 {
			b.Fatalf("got %d days, err = %v", len(got), err)
		}
	}
}
