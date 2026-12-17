package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	miniredisserver "github.com/alicebob/miniredis/v2/server"
)

func newBlockingUsageRedisServer(t *testing.T, value string) (*RedisClient, <-chan struct{}, func(), *atomic.Int32) {
	t.Helper()
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	hgetStarted := make(chan struct{})
	releaseHGet := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	hgetCalls := &atomic.Int32{}
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "HGET") {
			hgetCalls.Add(1)
			startOnce.Do(func() { close(hgetStarted) })
			<-releaseHGet
			if value == "" {
				peer.WriteNull()
			} else {
				peer.WriteBulk(value)
			}
			return true
		}
		peer.WriteError("ERR unsupported in test server")
		return true
	})
	release := func() { releaseOnce.Do(func() { close(releaseHGet) }) }
	t.Cleanup(func() {
		release()
		srv.Close()
	})
	return NewRedisClient(srv.Addr().String(), "", 0), hgetStarted, release, hgetCalls
}

func TestUsageMaintenanceBatchesWithoutSplittingUsers(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	u := NewUsage(true)
	day, month := "2026-07-12", "2026-07"
	// Two fields for the first user, then four per user. A hard split at
	// 256 would write the two halves of one account in separate commands.
	for id := 1000; id <= 1000+usageWriteBatchSize/4+1; id++ {
		prefix := strconv.Itoa(id) + ":"
		for _, period := range []string{day, month} {
			update := UpdateUsage{Model: "live", Requests: 1}
			u.updateUsage(nil, prefix+period, update)
			if id != 1000 {
				u.updateUsage(nil, prefix+"quota:"+period, update)
			}
		}
	}
	var writes atomic.Int32
	mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if !strings.EqualFold(cmd, "HMSET") {
			return false
		}
		writes.Add(1)
		counts := make(map[string]int)
		for i := 1; i < len(args); i += 2 {
			id, _, _ := strings.Cut(args[i], ":")
			counts[id]++
		}
		for id, count := range counts {
			if (id == "1000" && count != 2) || (id != "1000" && count != 4) {
				peer.WriteError("ERR account split across HMSET commands")
				return true
			}
		}
		return false
	})
	u.Updates <- UsageMaintenance(day, month)
	u.Updates <- UsageMaintenance(day, month) // No new usage, no second write.
	close(u.Updates)
	u.StartUpdater(client)
	if got := writes.Load(); got != 2 {
		t.Fatalf("HMSET calls = %d, want 2", got)
	}
	keys, err := mini.HKeys("XAI:Usage")
	if err != nil || len(keys) != len(u.Data) {
		t.Fatalf("persisted fields = %d, want %d, err = %v", len(keys), len(u.Data), err)
	}
}

func TestUsageDeleteUserClearsQueuedAndHistoricalUsage(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	const day, month = "2026-07-12", "2026-07"
	const key = "XAI:Usage"
	mini.HSet(key, day, "12", "7:"+day, `{"Requests":3}`, "7:quota:"+month, `{"Requests":2}`)
	for i := range usageWriteBatchSize + 1 {
		mini.HSet(key, "7:history:"+strconv.Itoa(i), "{}")
	}
	u := NewUsage(true)
	u.GetUserUsage(client, 7, "2026-06") // A clean entry also needs eviction.
	for _, id := range []uint{7, 70} {
		u.Updates <- UpdateUsage{UserID: id, Month: month, Date: day, Requests: 1, TrackBusinessQuota: true}
	}
	u.DeleteUser(7)
	var deleted atomic.Bool
	deleted.Store(true)
	u.Updates <- UpdateUsage{UserID: 7, UserDeleted: &deleted, Month: month, Date: day, Requests: 1}
	u.Updates <- UsageMaintenance(day, month)
	done := make(chan struct{})
	go func() {
		defer close(done)
		u.StartUpdater(client)
	}()
	defer func() { close(u.Updates); <-done }()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := u.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	fields, err := mini.HKeys(key)
	if err != nil || len(fields) != 5 || mini.HGet(key, day) != "12" || len(u.Data) != 4 {
		t.Fatalf("after deletion: Redis fields = %d, local = %d, err = %v", len(fields), len(u.Data), err)
	}
	for _, period := range []string{day, month, "quota:" + day, "quota:" + month} {
		field := "70:" + period
		if u.Data[field] == nil || mini.HGet(key, field) == "" {
			t.Errorf("missing surviving user's field %s", field)
		}
	}
}

func TestUsageCorruptRecordLogsFieldAndPreservesHistory(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	const day, month = "2026-07-12", "2026-07"
	const field = "7:" + day
	mini.HSet("XAI:Usage", field, "{")
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	u := NewUsage(true)
	u.Updates <- UpdateUsage{UserID: 7, Month: month, Date: day, Requests: 1}
	u.Updates <- UsageMaintenance(day, month)
	close(u.Updates)
	u.StartUpdater(client)
	if !strings.Contains(logs.String(), field) {
		t.Fatalf("missing field in decode warning: %s", logs.String())
	}
	if mini.HGet("XAI:Usage", field) != "{" || !u.Data[field].dirty || u.Data[field].loadErr == nil {
		t.Fatal("corrupt history overwritten or pending usage discarded")
	}
}

func TestEnsureQuotaUsageSeededDoesNotHoldUsageLockDuringRedisIO(t *testing.T) {
	redisClient, hgetStarted, releaseHGet, _ := newBlockingUsageRedisServer(t, "")
	u := NewUsage(true)
	seedDone := make(chan struct{})
	go func() {
		u.ensureQuotaUsageSeeded(redisClient, "7:2026-07-28")
		close(seedDone)
	}()

	select {
	case <-hgetStarted:
	case <-time.After(time.Second):
		t.Fatal("quota seed HGET did not start")
	}

	// The Redis request is deliberately stalled. Any local usage read/write
	// must still be able to acquire the subsystem lock immediately.
	lockAcquired := make(chan struct{})
	go func() {
		u.mu.Lock()
		close(lockAcquired)
		u.mu.Unlock()
	}()
	select {
	case <-lockAcquired:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Usage.mu was held across Redis HGET")
	}

	releaseHGet()
	select {
	case <-seedDone:
	case <-time.After(time.Second):
		t.Fatal("ensureQuotaUsageSeeded did not finish")
	}
}

func TestUsageRedisLoadCoalescesConcurrentSameKeyMisses(t *testing.T) {
	want := &UserStats{
		ModelStats: ModelStats{Requests: 3, CreditUsed: 9},
		ModelUsage: map[string]*ModelStats{},
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	redisClient, hgetStarted, releaseHGet, hgetCalls := newBlockingUsageRedisServer(t, string(encoded))
	u := NewUsage(true)
	key := "9:2026-07-28"

	const callers = 16
	results := make(chan *UserStats, callers)
	start := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(callers)
	for range callers {
		go func() {
			ready.Done()
			<-start
			results <- u.loadStatsFromRedis(redisClient, key)
		}()
	}
	ready.Wait()
	close(start)

	select {
	case <-hgetStarted:
	case <-time.After(time.Second):
		t.Fatal("usage HGET did not start")
	}

	// Keep the leader stalled long enough for every already-released caller to
	// join its singleflight entry. The server hook makes the overlap explicit.
	deadline := time.Now().Add(time.Second)
	for hgetCalls.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	releaseHGet()

	seen := make([]*UserStats, 0, callers)
	for range callers {
		select {
		case stats := <-results:
			if stats == nil || stats.Requests != 3 || stats.CreditUsed != 9 {
				t.Fatalf("loaded stats = %#v", stats)
			}
			seen = append(seen, stats)
		case <-time.After(time.Second):
			t.Fatal("concurrent usage load did not finish")
		}
	}
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("HGET calls = %d, want 1", got)
	}

	// Callers receive independent pre-publication clones rather than sharing a
	// mutable pointer returned by singleflight.
	seen[0].CreditUsed = 100
	if seen[1].CreditUsed != 9 {
		t.Fatalf("singleflight callers shared mutable stats: second CreditUsed = %g", seen[1].CreditUsed)
	}
}

// The first read can fail even when the next write succeeds. Exercise both
// existing quotas and the legacy rule that seeds a missing quota from totals.
func TestUsageColdReadRecovery(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	const day, month = "2026-01-02", "2026-01"
	for _, period := range []string{day, month} {
		mini.HSet("XAI:Usage", "7:"+period, `{"Requests":8,"Prompt":80,"ModelUsage":{"old":{"Requests":8,"PromptDetails":{"text":80}}}}`)
	}
	mini.HSet("XAI:Usage", "7:quota:"+day, `{"Requests":4,"Prompt":40}`)
	u := NewUsage(true)
	mini.SetError("ERR temporary outage")
	u.GetUserUsageTopLevel(client, 7, day)
	u.GetUserUsageTotals(client, 7, month)
	u.GetUserQuotaUsageStrict(client, 7, day)
	if len(u.Data) != 0 {
		t.Fatal("read error published as empty history")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		u.StartUpdater(client)
	}()
	defer func() { close(u.Updates); <-done }()
	run := func(update UpdateUsage) error {
		u.Updates <- update
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		return u.Flush(ctx)
	}
	turn := UpdateUsage{UserID: 7, Month: month, Date: day, Model: "new", Requests: 1, Prompt: 5, TrackBusinessQuota: true}
	if err := run(turn); err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.DateOnly, day)
	if _, err := u.GetUserUsageRange(7, at, at, client); err == nil {
		t.Fatal("bill returned a partial history")
	}
	if err := run(UsageMaintenance(day, month)); err == nil {
		t.Fatal("failed reload acknowledged")
	}
	mini.SetError("")
	var failWrite atomic.Bool
	failWrite.Store(true)
	mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "HMSET") && failWrite.Swap(false) {
			peer.WriteError("ERR write failure")
			return true
		}
		return false
	})
	if err := run(UsageMaintenance(day, month)); err == nil {
		t.Fatal("failed save acknowledged")
	}
	turn.TrackBusinessQuota = false
	turn.Model = "old"
	if err := run(turn); err != nil {
		t.Fatal(err)
	}
	if err := run(UsageMaintenance(day, month)); err != nil {
		t.Fatal(err)
	}
	reloaded := NewUsage(true)
	for _, period := range []string{day, month} {
		total := reloaded.GetUserUsage(client, 7, period)
		if total.Requests != 10 || total.Prompt != 90 || total.ModelUsage["old"].Requests != 9 || total.ModelUsage["old"].PromptDetails["text"] != 80 || total.ModelUsage["new"].Requests != 1 {
			t.Fatalf("%s lost or duplicated history: %+v", period, total)
		}
	}
	if q := reloaded.GetUserQuotaUsageStrict(client, 7, day); q.Requests != 5 || q.Prompt != 45 {
		t.Fatalf("existing quota %+v", q)
	}
	if q := reloaded.GetUserQuotaUsageStrict(client, 7, month); q.Requests != 9 || q.Prompt != 85 || q.ModelUsage["old"].Requests != 8 {
		t.Fatalf("seeded quota %+v", q)
	}
}

func TestSharedUsageAlternatingGateways(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	const day, month = "2026-12-14", "2026-12"
	mini.HSet("XAI:Usage", "7:"+day, `{"Requests":1,"CreditUsed":1}`, "7:"+month, `{"Requests":1,"CreditUsed":1}`)
	a, b := NewUsage(false), NewUsage(false)
	var wg sync.WaitGroup
	for _, u := range []*Usage{a, b} {
		wg.Go(func() { u.StartUpdater(client) })
		u.GetUserUsage(client, 7, day)
		u.GetUserUsage(client, 7, month)
	}
	defer func() { close(a.Updates); close(b.Updates); wg.Wait() }()
	settle := func(u *Usage, model string) error {
		u.Updates <- UpdateUsage{UserID: 7, Month: month, Date: day, Model: model, Requests: 1, TrackBusinessQuota: true, CreditUsed: .25, PromptDetails: map[string]float64{"text": 2}}
		return u.Flush(t.Context())
	}
	for _, u := range []*Usage{a, b, a, b} {
		if err := settle(u, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	// A failed writer must retain only its own deltas across another peer's save.
	mini.SetError("ERR temporary outage")
	for range 2 {
		if err := settle(a, "late"); err == nil {
			t.Fatal("expected write failure")
		}
	}
	mini.SetError("")
	if err := settle(b, "ok"); err != nil {
		t.Fatal(err)
	}
	a.Updates <- UsageMaintenance(day, month)
	if err := a.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{day, month, "quota:" + day, "quota:" + month} {
		s := NewUsage(true).GetUserUsage(client, 7, key)
		if s.Requests != 8 || s.CreditUsed != 2.75 || s.ModelUsage["ok"].Requests != 5 || s.ModelUsage["late"].Requests != 2 || s.PromptDetails["text"] != 14 {
			t.Fatalf("%s lost or doubled a turn: %+v", key, s)
		}
	}
}

func TestUsageRejectsNullHistory(t *testing.T) {
	if _, err := decodeUsageStats("null"); err == nil {
		t.Fatal("decoded null history as zero use")
	}
}

func TestSharedUsageBatchIsolatesBrokenAccount(t *testing.T) {
	for _, warm := range []bool{false, true} {
		mini := miniredis.RunT(t)
		client := NewRedisClient(mini.Addr(), "", 0)
		defer client.client.Close()
		const day, month = "2026-12-14", "2026-12"
		u := NewUsage(false)
		if warm {
			u.GetUserUsage(client, 7, day)
		}
		mini.HSet("XAI:Usage", "7:"+day, "null")
		for _, id := range []uint{7, 8, 7, 8} {
			u.Updates <- UpdateUsage{UserID: id, Date: day, Month: month, Requests: 1, TrackBusinessQuota: true}
		}
		done := make(chan error, 1)
		u.Updates <- UpdateUsage{flush: done}
		close(u.Updates)
		u.StartUpdater(client)
		if err := <-done; err == nil || !strings.Contains(err.Error(), "7:"+day) {
			t.Fatalf("warm=%v: expected field error, got %v", warm, err)
		}
		if mini.HGet("XAI:Usage", "7:"+day) != "null" || mini.HGet("XAI:Usage", "7:"+month) != "" {
			t.Fatal("partially saved a broken account")
		}
		if got := NewUsage(true).GetUserUsage(client, 8, day).Requests; got != 2 {
			t.Fatalf("unrelated account had %d requests before recovery, want 2", got)
		}
		mini.HSet("XAI:Usage", "7:"+day, `{"Requests":5}`, "7:quota:"+day, `{"Requests":5}`)
		if err := u.saveAndCleanup(client, day, month); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{day, month, "quota:" + day, "quota:" + month} {
			for _, id := range []uint{7, 8} {
				want := 2
				if id == 7 && strings.HasSuffix(key, day) {
					want += 5
				}
				if got := NewUsage(true).GetUserUsage(client, id, key).Requests; got != want {
					t.Fatalf("warm=%v id=%d %s: got %d requests, want %d", warm, id, key, got, want)
				}
			}
		}
	}
}
