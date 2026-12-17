package handler

import (
	"context"
	"errors"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	miniredisserver "github.com/alicebob/miniredis/v2/server"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func useUsageRedisForTest(t *testing.T, redisClient *repo.RedisClient) {
	t.Helper()
	oldRedis := conf.Redis
	oldDailyUsage := usersDailyUsage.Load()
	conf.Redis = redisClient
	usersDailyUsage.Store(0)
	t.Cleanup(func() {
		conf.Redis = oldRedis
		usersDailyUsage.Store(oldDailyUsage)
	})
}

func requireFloatClose(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %.12g, want %.12g", got, want)
	}
}

func stopDailyUsageBaselineWorkersForTest(p *ProxyHandler) {
	if p == nil {
		return
	}
	p.closing.Store(true)
	p.stopDailyUsageBaselineRetries()
	// Match the production shutdown gate so Wait cannot race a worker Add.
	p.dailyUsageBaselineWorkersMu.Lock()
	p.dailyUsageBaselineWorkersMu.Unlock()
	p.dailyUsageBaselineWorkers.Wait()
}

func TestBeginShutdownCancelsScheduledDailyUsageBaselineRetry(t *testing.T) {
	mini := miniredis.RunT(t)
	useUsageRedisForTest(t, repo.NewRedisClient(mini.Addr(), "", 0))

	p := &ProxyHandler{}
	state := &dailyUsageBaselineState{
		err:     errDailyUsageBaselineUnconfirmed,
		retryAt: time.Now().Add(time.Hour),
	}
	p.scheduleDailyUsageBaselineRetry("2026-07-28", state)
	if !state.retryScheduled.Load() {
		t.Fatal("baseline retry timer was not scheduled")
	}

	p.beginShutdown()
	done := make(chan struct{})
	go func() {
		p.dailyUsageBaselineWorkers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for the one-hour baseline retry timer")
	}
	if state.retryScheduled.Load() {
		t.Fatal("canceled baseline retry remained marked as scheduled")
	}
}

func TestDailyUsageBaselineAddsAroundConcurrentChargeAndLoadsOnce(t *testing.T) {
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	hgetStarted := make(chan struct{})
	releaseHGet := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	var hgetCalls atomic.Int32
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "HGET") {
			hgetCalls.Add(1)
			startOnce.Do(func() { close(hgetStarted) })
			<-releaseHGet
			peer.WriteBulk("5")
			return true
		}
		// Make go-redis fall back to RESP2 for HELLO and tolerate optional
		// CLIENT SETINFO commands during connection setup.
		peer.WriteError("ERR unsupported in test server")
		return true
	})
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseHGet) })
		srv.Close()
	})

	redisClient := repo.NewRedisClient(srv.Addr().String(), "", 0)
	useUsageRedisForTest(t, redisClient)

	date := "2026-07-28"
	p := &ProxyHandler{}
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))

	const callers = 12
	var callersDone sync.WaitGroup
	callersDone.Add(callers)
	for range callers {
		go func() {
			defer callersDone.Done()
			p.mergeDailyUsageBaseline(date)
		}()
	}

	select {
	case <-hgetStarted:
	case <-time.After(time.Second):
		t.Fatal("baseline HGET did not start")
	}

	// This charge lands while the Redis baseline is still in flight. The
	// baseline must be added to it, never Store over it.
	p.addDailyUsageForDate(date, 2)
	releaseOnce.Do(func() { close(releaseHGet) })
	callersDone.Wait()

	requireFloatClose(t, usersDailyUsage.Load(), 7)
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("HGET calls = %d, want 1", got)
	}
}

func TestDailyUsageBaselineBackoffCoalescesRetryAndAppliesLocalDeltaOnce(t *testing.T) {
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	secondHGetStarted := make(chan struct{})
	releaseSecondHGet := make(chan struct{})
	var secondOnce sync.Once
	var releaseOnce sync.Once
	var hgetCalls atomic.Int32
	var writesMu sync.Mutex
	var hsetTotals []float64
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		switch {
		case strings.EqualFold(cmd, "HGET"):
			call := hgetCalls.Add(1)
			if call == 1 {
				peer.WriteError("ERR transient baseline failure")
				return true
			}
			secondOnce.Do(func() { close(secondHGetStarted) })
			<-releaseSecondHGet
			peer.WriteBulk("100")
			return true
		case strings.EqualFold(cmd, "HSET"):
			if len(args) != 3 {
				peer.WriteError("ERR unexpected HSET arguments")
				return true
			}
			total, parseErr := strconv.ParseFloat(args[2], 64)
			if parseErr != nil {
				peer.WriteError("ERR invalid HSET total")
				return true
			}
			writesMu.Lock()
			hsetTotals = append(hsetTotals, total)
			writesMu.Unlock()
			peer.WriteInt(1)
			return true
		default:
			peer.WriteError("ERR unsupported in test server")
			return true
		}
	})
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseSecondHGet) })
		srv.Close()
	})

	redisClient := repo.NewRedisClient(srv.Addr().String(), "", 0)
	useUsageRedisForTest(t, redisClient)
	date := "2026-07-28"
	p := &ProxyHandler{
		// Keep the first failure in backoff until the test explicitly expires it.
		dailyUsageBaselineBackoff: func(int) time.Duration { return time.Second },
	}
	t.Cleanup(func() { stopDailyUsageBaselineWorkersForTest(p) })
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
	usersDailyUsage.Store(2)

	if err := p.persistCurrentDailyUsage(context.Background()); !errors.Is(err, errDailyUsageBaselineUnconfirmed) {
		t.Fatalf("first persist error = %v, want baseline-unconfirmed", err)
	}
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("initial HGET calls = %d, want 1", got)
	}

	const waiters = 12
	waiterResults := make(chan error, waiters)
	start := make(chan struct{})
	for range waiters {
		go func() {
			<-start
			waiterResults <- p.mergeDailyUsageBaseline(date)
		}()
	}
	close(start)
	for range waiters {
		select {
		case err := <-waiterResults:
			if !errors.Is(err, errDailyUsageBaselineUnconfirmed) {
				t.Fatalf("backoff waiter error = %v, want baseline-unconfirmed", err)
			}
		case <-time.After(time.Second):
			t.Fatal("baseline backoff waiter did not finish")
		}
	}
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("HGET calls during backoff wave = %d, want 1", got)
	}
	writesMu.Lock()
	firstWaveWrites := len(hsetTotals)
	writesMu.Unlock()
	if firstWaveWrites != 0 {
		t.Fatalf("absolute HSET occurred before baseline confirmation")
	}
	requireFloatClose(t, usersDailyUsage.Load(), 2)

	// Local charges continue during the outage. Expire the retained state only
	// after the backoff wave is fully quiescent, then race a retry wave.
	p.addDailyUsageForDate(date, 3)
	value, ok := p.dailyUsageBaselines.Load(date)
	if !ok {
		t.Fatal("failed baseline state was not retained during backoff")
	}
	failedState, ok := value.(*dailyUsageBaselineState)
	if !ok {
		t.Fatalf("baseline state type = %T", value)
	}
	failedState.retryAt = time.Now().Add(-time.Second)

	retryResults := make(chan error, waiters)
	retryStart := make(chan struct{})
	for range waiters {
		go func() {
			<-retryStart
			retryResults <- p.mergeDailyUsageBaseline(date)
		}()
	}
	close(retryStart)

	select {
	case <-secondHGetStarted:
	case <-time.After(time.Second):
		t.Fatal("post-backoff baseline HGET did not start")
	}
	if got := hgetCalls.Load(); got != 2 {
		t.Fatalf("HGET calls while retry leader is blocked = %d, want 2", got)
	}
	releaseOnce.Do(func() { close(releaseSecondHGet) })
	for range waiters {
		select {
		case err := <-retryResults:
			if err != nil {
				t.Fatalf("retry waiter error = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("baseline retry waiter did not finish")
		}
	}
	requireFloatClose(t, usersDailyUsage.Load(), 105)

	// A warm hit neither reloads nor reapplies the recovered Redis baseline.
	if err := p.mergeDailyUsageBaseline(date); err != nil {
		t.Fatalf("warm baseline merge error = %v", err)
	}
	requireFloatClose(t, usersDailyUsage.Load(), 105)
	if got := hgetCalls.Load(); got != 2 {
		t.Fatalf("HGET calls after warm hit = %d, want 2", got)
	}
	if err := p.persistCurrentDailyUsage(context.Background()); err != nil {
		t.Fatalf("post-recovery persist error = %v", err)
	}
	writesMu.Lock()
	gotWrites := append([]float64(nil), hsetTotals...)
	writesMu.Unlock()
	if len(gotWrites) != 1 || gotWrites[0] != 105 {
		t.Fatalf("HSET totals = %v, want [105]", gotWrites)
	}
}

func TestDailyUsageRequestPathsDoNotWaitForBlockedBaselineLoad(t *testing.T) {
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	hgetStarted := make(chan struct{})
	releaseHGet := make(chan struct{})
	var startedOnce sync.Once
	var releaseOnce sync.Once
	var hgetCalls atomic.Int32
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "HGET") {
			hgetCalls.Add(1)
			startedOnce.Do(func() { close(hgetStarted) })
			<-releaseHGet
			peer.WriteBulk("100")
			return true
		}
		peer.WriteError("ERR unsupported in test server")
		return true
	})
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseHGet) })
		srv.Close()
	})

	redisClient := repo.NewRedisClient(srv.Addr().String(), "", 0)
	useUsageRedisForTest(t, redisClient)
	oldUserFilter := conf.UserFilter
	conf.UserFilter = true
	t.Cleanup(func() { conf.UserFilter = oldUserFilter })

	now := time.Now()
	date := now.Format(conf.DateFormat)
	p := &ProxyHandler{usage: repo.NewUsage(true)}
	t.Cleanup(func() { stopDailyUsageBaselineWorkersForTest(p) })
	p.initializeUsagePeriod(now)
	usersDailyUsage.Store(0)

	baselineDone := make(chan error, 1)
	go func() { baselineDone <- p.mergeDailyUsageBaseline(date) }()
	select {
	case <-hgetStarted:
	case <-time.After(time.Second):
		t.Fatal("baseline HGET did not start")
	}

	user := &models.User{
		ID:     912,
		OID:    912,
		Status: true,
		CreditBalance: models.CreditBalance{{
			Amount:    20,
			Balance:   20,
			ExpiresAt: now.Add(time.Hour),
		}},
	}
	p.userCache.Store(uint(912), user)

	deductDone := make(chan struct{})
	go func() {
		p.deductUserCreditWithFunding(user, 2, models.FundingSourceAuto, false)
		close(deductDone)
	}()
	select {
	case <-deductDone:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("deduct request path waited for the blocked baseline HGET")
	}

	stagedDone := make(chan struct{})
	go func() {
		flushStagedUsageUpdates(p, []stagedUsageUpdate{{
			update:          buildUsageUpdate(p, user.ID, 1, 3),
			dailyUsageDelta: 3,
		}})
		close(stagedDone)
	}()
	select {
	case <-stagedDone:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("staged request path waited for the blocked baseline HGET")
	}
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("HGET calls while request paths ran = %d, want the one existing load", got)
	}
	requireFloatClose(t, usersDailyUsage.Load(), 5)

	for i, wantCredit := range []float64{2, 3} {
		select {
		case update := <-p.usage.Updates:
			if update.Date != date || update.CreditUsed != wantCredit {
				t.Fatalf("usage update %d = date %q credit %g, want %q/%g", i, update.Date, update.CreditUsed, date, wantCredit)
			}
		case <-time.After(time.Second):
			t.Fatalf("usage update %d was not enqueued", i)
		}
	}

	releaseOnce.Do(func() { close(releaseHGet) })
	select {
	case err := <-baselineDone:
		if err != nil {
			t.Fatalf("baseline merge error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("baseline merge did not finish after Redis was released")
	}
	// The two non-blocking local deltas survive the later baseline merge.
	requireFloatClose(t, usersDailyUsage.Load(), 105)
}

func TestHistoricalBaselineIsNotReappliedAsLateDelta(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	useUsageRedisForTest(t, redisClient)

	oldDate := "2026-07-27"
	currentDate := "2026-07-28"
	mini.HSet("XAI:Usage", oldDate, "100")

	p := &ProxyHandler{}
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
	usersDailyUsage.Store(4)

	// A late request is the process's first observation of oldDate. Redis's
	// 100 is already persisted; only the new 2.5 may be incremented.
	p.mergeDailyUsageBaseline(oldDate)
	p.addDailyUsageForDate(oldDate, 2.5)
	p.flushPastDailyUsageDeltas()

	stored, err := redisClient.HGet("Usage", oldDate)
	if err != nil {
		t.Fatalf("HGet(%q) error = %v", oldDate, err)
	}
	got, err := strconv.ParseFloat(stored, 64)
	if err != nil {
		t.Fatalf("ParseFloat(%q) error = %v", stored, err)
	}
	requireFloatClose(t, got, 102.5)
	requireFloatClose(t, usersDailyUsage.Load(), 4)
	if date, _ := p.currentUsagePeriod(); date != currentDate {
		t.Fatalf("current date = %q, want %q", date, currentDate)
	}
}

func TestDailyUsageRolloverTransfersOnlyNextDayBucket(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	useUsageRedisForTest(t, redisClient)

	oldDate := "2026-07-31"
	newDate := "2026-08-01"
	mini.HSet("XAI:Usage", newDate, "7")

	p := &ProxyHandler{}
	p.initializeUsagePeriod(time.Date(2026, 7, 31, 23, 59, 0, 0, time.UTC))
	usersDailyUsage.Store(10)

	// A request stamped just after midnight can reach the worker before the
	// reset goroutine flips p.date. Its baseline and charge wait together.
	p.mergeDailyUsageBaseline(newDate)
	p.addDailyUsageForDate(newDate, 2)
	oldField, oldTotal, _, changed := p.rolloverUsagePeriod(time.Date(2026, 8, 1, 0, 0, 1, 0, time.UTC))
	if !changed {
		t.Fatal("rolloverUsagePeriod() did not report a rollover")
	}
	if oldField != oldDate {
		t.Fatalf("old date = %q, want %q", oldField, oldDate)
	}
	requireFloatClose(t, oldTotal, 10)
	requireFloatClose(t, usersDailyUsage.Load(), 9)
	date, month := p.currentUsagePeriod()
	if date != newDate || month != "2026-08" {
		t.Fatalf("period = %q/%q, want %q/%q", date, month, newDate, "2026-08")
	}

	// A request that finishes late for the old day cannot enter today's total.
	p.addDailyUsageForDate(oldDate, 3)
	requireFloatClose(t, usersDailyUsage.Load(), 9)
	p.usagePeriodMu.RLock()
	lateOld := p.dailyUsageOther[oldDate]
	p.usagePeriodMu.RUnlock()
	requireFloatClose(t, lateOld, 3)
}

func TestDailyUsageRolloverRetainsDeltaWhileRedisUnavailable(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	oldDate := "2026-07-31"
	mini.HSet("XAI:Usage", oldDate, "100")
	oldRedis := conf.Redis
	oldDailyUsage := usersDailyUsage.Load()
	conf.Redis = nil
	usersDailyUsage.Store(5)
	t.Cleanup(func() {
		conf.Redis = oldRedis
		usersDailyUsage.Store(oldDailyUsage)
	})

	p := &ProxyHandler{}
	p.initializeUsagePeriod(time.Date(2026, 7, 31, 23, 59, 0, 0, time.UTC))
	if err := p.resetCountsWithBarrierTimeout(time.Date(2026, 8, 1, 0, 0, 1, 0, time.UTC), time.Millisecond); err != nil {
		t.Fatalf("resetCountsWithBarrierTimeout() error = %v", err)
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)
	p.dailyUsagePendingMu.Lock()
	pending, ok := p.dailyUsagePending[oldDate]
	p.dailyUsagePendingMu.Unlock()
	if !ok || pending.absolute || pending.amount != 5 {
		t.Fatalf("pending old-day write = %#v, exists=%v; want relative delta 5", pending, ok)
	}

	conf.Redis = redisClient
	p.retryPendingDailyUsage()
	stored, err := redisClient.HGet("Usage", oldDate)
	if err != nil {
		t.Fatalf("HGet(%q) after Redis recovery error = %v", oldDate, err)
	}
	storedTotal, err := strconv.ParseFloat(stored, 64)
	if err != nil {
		t.Fatalf("ParseFloat(%q) error = %v", stored, err)
	}
	// The unconfirmed detached write must recover with HINCRBYFLOAT. An
	// absolute HSET here would erase the pre-existing Redis baseline of 100.
	requireFloatClose(t, storedTotal, 105)
	p.dailyUsagePendingMu.Lock()
	_, stillPending := p.dailyUsagePending[oldDate]
	p.dailyUsagePendingMu.Unlock()
	if stillPending {
		t.Fatal("relative old-day delta remained pending after successful retry")
	}
}

func TestDailyUsageBaselineRejectsNonFiniteValues(t *testing.T) {
	for _, malformed := range []string{"NaN", "+Inf", "-Inf"} {
		t.Run(malformed, func(t *testing.T) {
			mini := miniredis.RunT(t)
			redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
			useUsageRedisForTest(t, redisClient)
			date := "2026-07-28"
			mini.HSet("XAI:Usage", date, malformed)
			p := &ProxyHandler{
				dailyUsageBaselineBackoff: func(int) time.Duration { return time.Second },
			}
			t.Cleanup(func() { stopDailyUsageBaselineWorkersForTest(p) })
			p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
			usersDailyUsage.Store(2)

			err := p.persistCurrentDailyUsage(context.Background())
			if !errors.Is(err, errDailyUsageBaselineUnconfirmed) {
				t.Fatalf("persist error = %v, want baseline-unconfirmed", err)
			}
			requireFloatClose(t, usersDailyUsage.Load(), 2)
			if got := mini.HGet("XAI:Usage", date); got != malformed {
				t.Fatalf("malformed baseline was overwritten: got %q, want %q", got, malformed)
			}

			mini.HSet("XAI:Usage", date, "100")
			value, ok := p.dailyUsageBaselines.Load(date)
			if !ok {
				t.Fatal("failed non-finite baseline state was not retained")
			}
			state, ok := value.(*dailyUsageBaselineState)
			if !ok {
				t.Fatalf("baseline state type = %T", value)
			}
			state.retryAt = time.Now().Add(-time.Second)
			if err := p.persistCurrentDailyUsage(context.Background()); err != nil {
				t.Fatalf("retry persist error = %v", err)
			}
			requireFloatClose(t, usersDailyUsage.Load(), 102)
			if got := mini.HGet("XAI:Usage", date); got != "102" {
				t.Fatalf("retried HSET total = %q, want 102", got)
			}
		})
	}
}

func TestDailyUsageAtomicSwapPreservesAllConcurrentAdds(t *testing.T) {
	var counter atomicFloat64
	const adders = 8
	const addsPerWorker = 1000
	start := make(chan struct{})
	addsDone := make(chan struct{})
	var addWG sync.WaitGroup
	addWG.Add(adders)
	for range adders {
		go func() {
			defer addWG.Done()
			<-start
			for range addsPerWorker {
				counter.Add(1)
			}
		}()
	}

	swappedTotal := make(chan float64, 1)
	go func() {
		total := 0.0
		for {
			select {
			case <-addsDone:
				total += counter.Swap(0)
				swappedTotal <- total
				return
			default:
				total += counter.Swap(0)
				runtime.Gosched()
			}
		}
	}()

	close(start)
	addWG.Wait()
	close(addsDone)
	requireFloatClose(t, <-swappedTotal, adders*addsPerWorker)
}

func TestDailyUsageRedisWritesStayOrderedAcrossRollover(t *testing.T) {
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	firstHSetStarted := make(chan struct{})
	releaseFirstHSet := make(chan struct{})
	var firstOnce sync.Once
	var releaseOnce sync.Once
	type dailyWrite struct {
		date  string
		total float64
	}
	var writesMu sync.Mutex
	var writes []dailyWrite
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "HGET") {
			peer.WriteNull()
			return true
		}
		if strings.EqualFold(cmd, "HSET") {
			if len(args) != 3 {
				peer.WriteError("ERR unexpected HSET arguments")
				return true
			}
			total, parseErr := strconv.ParseFloat(args[2], 64)
			if parseErr != nil {
				peer.WriteError("ERR invalid test total")
				return true
			}
			writesMu.Lock()
			writes = append(writes, dailyWrite{date: args[1], total: total})
			writeN := len(writes)
			writesMu.Unlock()
			if writeN == 1 {
				firstOnce.Do(func() { close(firstHSetStarted) })
				<-releaseFirstHSet
			}
			peer.WriteInt(1)
			return true
		}
		peer.WriteError("ERR unsupported in test server")
		return true
	})
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseFirstHSet) })
		srv.Close()
	})

	redisClient := repo.NewRedisClient(srv.Addr().String(), "", 0)
	useUsageRedisForTest(t, redisClient)
	p := &ProxyHandler{}
	oldDate := "2026-07-31"
	newDate := "2026-08-01"
	p.initializeUsagePeriod(time.Date(2026, 7, 31, 23, 59, 0, 0, time.UTC))
	usersDailyUsage.Store(10)

	saveDone := make(chan error, 1)
	go func() { saveDone <- p.persistCurrentDailyUsage(context.Background()) }()
	select {
	case <-firstHSetStarted:
	case <-time.After(time.Second):
		t.Fatal("periodic daily HSET did not start")
	}

	// The save has captured 10 and is blocked on Redis. A concurrent charge is
	// included by rollover, whose HSET must run after the older save write.
	p.addDailyUsageForDate(oldDate, 2)
	resetDone := make(chan struct{})
	go func() {
		p.resetCounts(time.Date(2026, 8, 1, 0, 0, 1, 0, time.UTC))
		close(resetDone)
	}()
	select {
	case <-resetDone:
		t.Fatal("rollover bypassed the in-flight daily Redis write")
	case <-time.After(25 * time.Millisecond):
	}

	releaseOnce.Do(func() { close(releaseFirstHSet) })
	select {
	case err := <-saveDone:
		if err != nil {
			t.Fatalf("persistCurrentDailyUsage() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("periodic daily HSET did not finish")
	}
	select {
	case <-resetDone:
	case <-time.After(time.Second):
		t.Fatal("rollover did not finish")
	}

	writesMu.Lock()
	gotWrites := append([]dailyWrite(nil), writes...)
	writesMu.Unlock()
	if len(gotWrites) != 2 {
		t.Fatalf("daily HSET writes = %#v, want two ordered writes", gotWrites)
	}
	if gotWrites[0].date != oldDate || gotWrites[0].total != 10 {
		t.Fatalf("first daily HSET = %#v, want %s=10", gotWrites[0], oldDate)
	}
	if gotWrites[1].date != oldDate || gotWrites[1].total != 12 {
		t.Fatalf("second daily HSET = %#v, want %s=12", gotWrites[1], oldDate)
	}
	date, month := p.currentUsagePeriod()
	if date != newDate || month != "2026-08" {
		t.Fatalf("period = %q/%q, want %q/%q", date, month, newDate, "2026-08")
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)
}

func TestFinalDailyUsagePersistsUnknownBaselineAsSingleRelativeDelta(t *testing.T) {
	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	var hgetCalls atomic.Int32
	var hincrCalls atomic.Int32
	var hsetCalls atomic.Int32
	var increment float64
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		switch {
		case strings.EqualFold(cmd, "HGET"):
			hgetCalls.Add(1)
			peer.WriteError("ERR baseline temporarily unavailable")
			return true
		case strings.EqualFold(cmd, "HINCRBYFLOAT"):
			if len(args) != 3 {
				peer.WriteError("ERR unexpected HINCRBYFLOAT arguments")
				return true
			}
			parsed, parseErr := strconv.ParseFloat(args[2], 64)
			if parseErr != nil {
				peer.WriteError("ERR invalid increment")
				return true
			}
			increment = parsed
			hincrCalls.Add(1)
			peer.WriteBulk(strconv.FormatFloat(parsed, 'f', -1, 64))
			return true
		case strings.EqualFold(cmd, "HSET"):
			hsetCalls.Add(1)
			peer.WriteInt(1)
			return true
		default:
			// go-redis may probe HELLO / CLIENT SETINFO while opening its first
			// connection; an error makes it use the compatible RESP2 path.
			peer.WriteError("ERR unsupported in test server")
			return true
		}
	})
	t.Cleanup(srv.Close)

	redisClient := repo.NewRedisClient(srv.Addr().String(), "", 0)
	useUsageRedisForTest(t, redisClient)
	date := "2026-07-28"
	p := &ProxyHandler{
		dailyUsageBaselineBackoff: func(int) time.Duration { return time.Hour },
	}
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
	p.closing.Store(true) // mirrors FinalCheckpoint: no retry worker may start.
	usersDailyUsage.Store(2.5)

	if err := p.persistCurrentDailyUsage(context.Background()); !errors.Is(err, errDailyUsageBaselineUnconfirmed) {
		t.Fatalf("ordinary persist error = %v, want baseline-unconfirmed", err)
	}
	if got := hgetCalls.Load(); got != 1 {
		t.Fatalf("ordinary HGET calls = %d, want 1", got)
	}

	// Final persistence must bypass the retained one-hour retry delay, but it
	// must not HSET a value whose remote baseline could not be read.
	if err := p.persistFinalDailyUsage(context.Background()); err != nil {
		t.Fatalf("final relative persist error = %v", err)
	}
	if got := hgetCalls.Load(); got != 2 {
		t.Fatalf("final HGET calls = %d, want 2 (forced retry)", got)
	}
	if got := hincrCalls.Load(); got != 1 {
		t.Fatalf("HINCRBYFLOAT calls = %d, want 1", got)
	}
	requireFloatClose(t, increment, 2.5)
	if got := hsetCalls.Load(); got != 0 {
		t.Fatalf("HSET calls = %d, want 0 while baseline is unknown", got)
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)

	// The first call detached the delta. A repeated FinalCheckpoint can retry
	// its baseline read, but it cannot add the same local amount a second time.
	if err := p.persistFinalDailyUsage(context.Background()); err != nil {
		t.Fatalf("repeated final relative persist error = %v", err)
	}
	if got := hincrCalls.Load(); got != 1 {
		t.Fatalf("repeated final HINCRBYFLOAT calls = %d, want 1", got)
	}
	p.dailyUsagePendingMu.Lock()
	_, pending := p.dailyUsagePending[date]
	p.dailyUsagePendingMu.Unlock()
	if pending {
		t.Fatal("successful final relative write remained pending")
	}
}

func TestFinalDailyUsageKeepsFailedRelativeWritePending(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	useUsageRedisForTest(t, redisClient)
	date := "2026-07-28"
	mini.HSet("XAI:Usage", date, "NaN") // HGET parses as an invalid baseline; HINCR also fails.
	p := &ProxyHandler{
		dailyUsageBaselineBackoff: func(int) time.Duration { return time.Hour },
	}
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
	p.closing.Store(true)
	usersDailyUsage.Store(3)

	if err := p.persistFinalDailyUsage(context.Background()); err == nil {
		t.Fatal("final persist unexpectedly succeeded with non-numeric Redis value")
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)
	p.dailyUsagePendingMu.Lock()
	pending, ok := p.dailyUsagePending[date]
	p.dailyUsagePendingMu.Unlock()
	if !ok || pending.absolute || pending.amount != 3 {
		t.Fatalf("pending final delta = %#v, exists=%v; want relative 3", pending, ok)
	}

	mini.HSet("XAI:Usage", date, "100")
	p.retryPendingDailyUsage()
	stored, err := redisClient.HGet("Usage", date)
	if err != nil {
		t.Fatalf("HGet after pending retry error = %v", err)
	}
	parsed, err := strconv.ParseFloat(stored, 64)
	if err != nil {
		t.Fatalf("ParseFloat(%q) error = %v", stored, err)
	}
	requireFloatClose(t, parsed, 103)
	p.dailyUsagePendingMu.Lock()
	_, stillPending := p.dailyUsagePending[date]
	p.dailyUsagePendingMu.Unlock()
	if stillPending {
		t.Fatal("successful retry left final delta pending")
	}
}

func TestFinalDailyUsageKeepsDeltaPendingWithoutRedisClient(t *testing.T) {
	oldRedis := conf.Redis
	oldDailyUsage := usersDailyUsage.Load()
	conf.Redis = nil
	usersDailyUsage.Store(4)
	t.Cleanup(func() {
		conf.Redis = oldRedis
		usersDailyUsage.Store(oldDailyUsage)
	})

	date := "2026-07-28"
	p := &ProxyHandler{}
	p.initializeUsagePeriod(time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC))
	p.closing.Store(true)
	if err := p.persistFinalDailyUsage(context.Background()); !errors.Is(err, errDailyUsagePersistenceUnavailable) {
		t.Fatalf("final persist without Redis error = %v, want persistence-unavailable", err)
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)
	p.dailyUsagePendingMu.Lock()
	pending, ok := p.dailyUsagePending[date]
	p.dailyUsagePendingMu.Unlock()
	if !ok || pending.absolute || pending.amount != 4 {
		t.Fatalf("pending no-Redis final delta = %#v, exists=%v; want relative 4", pending, ok)
	}
}

func TestUsageShardWorkerDropsRecordWithoutUser(t *testing.T) {
	usages := make(chan Usage, 1)
	usages <- Usage{}
	close(usages)

	(&ProxyHandler{}).usageShardWorker(usages)
}

func TestDailyUsageResetCompletesWhenUsageShardIsBlocked(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	useUsageRedisForTest(t, redisClient)

	oldUserFilter := conf.UserFilter
	oldSingleMode := conf.SingleMode
	oldSyncEnable := conf.SyncEnable
	oldStatsInterval := conf.StatsInterval
	oldBalanceLimit := conf.BalanceLimit
	oldUserMinBalance := conf.UserMinBalance
	conf.UserFilter = false
	conf.SingleMode = true
	conf.SyncEnable = false
	conf.StatsInterval = 1000
	conf.BalanceLimit = -1
	conf.UserMinBalance = -1
	t.Cleanup(func() {
		conf.UserFilter = oldUserFilter
		conf.SingleMode = oldSingleMode
		conf.SyncEnable = oldSyncEnable
		conf.StatsInterval = oldStatsInterval
		conf.BalanceLimit = oldBalanceLimit
		conf.UserMinBalance = oldUserMinBalance
	})

	p := &ProxyHandler{
		usage:     repo.NewUsage(true),
		usageChan: make(chan Usage, 2),
		userChan:  make(chan userItem, 1),
	}
	t.Cleanup(func() { stopDailyUsageBaselineWorkersForTest(p) })
	p.usage.Updates = make(chan repo.UpdateUsage)
	oldDate, oldMonth := "2026-07-31", "2026-07"
	newDate := "2026-08-01"
	p.initializeUsagePeriod(time.Date(2026, 7, 31, 23, 59, 0, 0, time.UTC))

	runtimeUser := &models.User{
		ID:       43,
		Requests: 1,
		Rates:    1,
		Factor:   1,
		CreditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   100,
			ExpiresAt: time.Now().Add(time.Hour),
		}},
	}
	p.userCache.Store(uint(43), runtimeUser)
	handleDone := make(chan struct{})
	go func() {
		p.handleUsage()
		close(handleDone)
	}()

	drainUpdate := func() (repo.UpdateUsage, bool) {
		select {
		case update := <-p.usage.Updates:
			return update, true
		case <-time.After(time.Second):
			return repo.UpdateUsage{}, false
		}
	}
	var closeUsageOnce sync.Once
	closeUsage := func() { closeUsageOnce.Do(func() { close(p.usageChan) }) }
	t.Cleanup(func() {
		closeUsage()
		// A failed assertion may have queued only one update. Drain until all
		// shard workers exit before restoring the shared configuration.
		for {
			select {
			case <-p.usage.Updates:
			case <-handleDone:
				return
			}
		}
	})

	p.usageChan <- Usage{
		Date:          oldDate,
		Month:         oldMonth,
		XModel:        "test-unknown-model",
		YModel:        "test-unknown-model",
		User:          cloneUserState(runtimeUser),
		RequestN:      4,
		StatusCode:    http.StatusInternalServerError,
		FundingSource: models.FundingSourceAuto,
	}

	deadline := time.Now().Add(time.Second)
	for {
		userMu := p.getUserLock(runtimeUser.ID)
		userMu.RLock()
		charged := runtimeUser.CreditUsed > 0
		userMu.RUnlock()
		if charged {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("usage shard did not reach the blocked persistence send")
		}
		time.Sleep(time.Millisecond)
	}

	type resetResult struct {
		err     error
		elapsed time.Duration
	}
	resetDone := make(chan resetResult, 1)
	resetFinished := make(chan struct{})
	// Cleanup runs in reverse order: join the reset before closing usageChan
	// or restoring conf.Redis, including when a pre-barrier assertion fails.
	t.Cleanup(func() { <-resetFinished })
	resetStarted := time.Now()
	go func() {
		defer close(resetFinished)
		err := p.resetCountsWithBarrierTimeout(
			time.Date(2026, 8, 1, 0, 0, 1, 0, time.UTC),
			300*time.Millisecond,
		)
		resetDone <- resetResult{err: err, elapsed: time.Since(resetStarted)}
	}()

	// Rollover publishes the date before persisting the old total. Wait for
	// both changes before checking the pre-barrier state.
	rolloverDeadline := time.Now().Add(200 * time.Millisecond)
	for {
		date, month := p.currentUsagePeriod()
		_, persistErr := redisClient.HGet("Usage", oldDate)
		if date == newDate && month == "2026-08" && persistErr == nil {
			break
		}
		if time.Now().After(rolloverDeadline) {
			t.Fatalf("period = %q/%q, old-day persist error = %v while usage shard was blocked; want %q/%q and persisted", date, month, persistErr, newDate, "2026-08")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-resetFinished:
		t.Fatal("daily reset completed before the pre-barrier checks")
	default:
	}
	requireFloatClose(t, usersDailyUsage.Load(), 0)
	stored, err := redisClient.HGet("Usage", oldDate)
	if err != nil {
		t.Fatalf("old-day HGet error = %v", err)
	}
	storedTotal, err := strconv.ParseFloat(stored, 64)
	if err != nil {
		t.Fatalf("ParseFloat(%q) error = %v", stored, err)
	}
	requireFloatClose(t, storedTotal, 0.24)

	select {
	case result := <-resetDone:
		if !errors.Is(result.err, context.DeadlineExceeded) {
			t.Fatalf("reset barrier error = %v, want deadline exceeded", result.err)
		}
		if result.elapsed > time.Second {
			t.Fatalf("bounded reset took %v", result.elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("daily reset did not honor its barrier timeout")
	}

	// The canceled marker must release the dispatcher. A different shard must
	// be able to process new-day usage before the original shard is unblocked.
	runtimeUser2 := &models.User{
		ID:       44,
		Requests: 1,
		Rates:    1,
		Factor:   1,
		CreditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   100,
			ExpiresAt: time.Now().Add(time.Hour),
		}},
	}
	p.userCache.Store(uint(44), runtimeUser2)
	p.usageChan <- Usage{
		Date:          newDate,
		Month:         "2026-08",
		XModel:        "test-unknown-model",
		YModel:        "test-unknown-model",
		User:          cloneUserState(runtimeUser2),
		RequestN:      5,
		StatusCode:    http.StatusInternalServerError,
		FundingSource: models.FundingSourceAuto,
	}
	newUsageDeadline := time.Now().Add(time.Second)
	for {
		userMu := p.getUserLock(runtimeUser2.ID)
		userMu.RLock()
		charged := runtimeUser2.CreditUsed > 0
		userMu.RUnlock()
		if charged {
			break
		}
		if time.Now().After(newUsageDeadline) {
			t.Fatal("dispatcher did not route new-day usage after barrier timeout")
		}
		time.Sleep(time.Millisecond)
	}

	seenDates := make(map[string]bool)
	for range 2 {
		update, ok := drainUpdate()
		if !ok {
			t.Fatal("blocked usage update did not resume")
		}
		seenDates[update.Date] = true
	}
	if !seenDates[oldDate] || !seenDates[newDate] {
		t.Fatalf("drained update dates = %v, want old and new dates", seenDates)
	}
	closeUsage()
	select {
	case <-handleDone:
	case <-time.After(time.Second):
		t.Fatal("usage handler did not finish after downstream unblocked")
	}
}

func TestRequestUsageUpdateKeepsEnqueuePeriod(t *testing.T) {
	usage := &Usage{
		Date:  "2026-07-31",
		Month: "2026-07",
		User:  &models.User{ID: 77},
	}
	update := buildRequestUsageUpdate(usage, "test-model", 1.25)
	if update.Date != usage.Date || update.Month != usage.Month {
		t.Fatalf("update period = %q/%q, want %q/%q", update.Date, update.Month, usage.Date, usage.Month)
	}
}

func TestHandleUsageWaitsForShardWorkersAfterInputClose(t *testing.T) {
	oldRedis := conf.Redis
	oldUserFilter := conf.UserFilter
	oldSingleMode := conf.SingleMode
	oldSyncEnable := conf.SyncEnable
	oldStatsInterval := conf.StatsInterval
	oldBalanceLimit := conf.BalanceLimit
	oldUserMinBalance := conf.UserMinBalance
	oldDailyUsage := usersDailyUsage.Load()
	conf.Redis = nil
	conf.UserFilter = false
	conf.SingleMode = true
	conf.SyncEnable = false
	conf.StatsInterval = 1000
	conf.BalanceLimit = -1
	conf.UserMinBalance = -1
	usersDailyUsage.Store(0)
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.UserFilter = oldUserFilter
		conf.SingleMode = oldSingleMode
		conf.SyncEnable = oldSyncEnable
		conf.StatsInterval = oldStatsInterval
		conf.BalanceLimit = oldBalanceLimit
		conf.UserMinBalance = oldUserMinBalance
		usersDailyUsage.Store(oldDailyUsage)
	})

	p := &ProxyHandler{
		usage:     repo.NewUsage(true),
		usageChan: make(chan Usage, 2),
		userChan:  make(chan userItem, 1),
	}
	t.Cleanup(func() { stopDailyUsageBaselineWorkersForTest(p) })
	p.usage.Updates = make(chan repo.UpdateUsage)
	p.initializeUsagePeriod(time.Date(2026, 8, 1, 0, 0, 1, 0, time.UTC))
	oldDate, oldMonth := "2026-07-31", "2026-07"
	newDate, newMonth := "2026-08-01", "2026-08"

	runtimeUser := &models.User{
		ID:       42,
		Requests: 1,
		Rates:    1,
		Factor:   1,
		CreditBalance: models.CreditBalance{{
			Amount:    100,
			Balance:   100,
			ExpiresAt: time.Now().Add(time.Hour),
		}},
	}
	p.userCache.Store(uint(42), runtimeUser)

	handleDone := make(chan struct{})
	go func() {
		p.handleUsage()
		close(handleDone)
	}()
	p.usageChan <- Usage{
		Date:          oldDate,
		Month:         oldMonth,
		XModel:        "test-unknown-model",
		YModel:        "test-unknown-model",
		User:          cloneUserState(runtimeUser),
		RequestN:      2,
		StatusCode:    http.StatusInternalServerError,
		FundingSource: models.FundingSourceAuto,
	}
	p.usageChan <- Usage{
		Date:          newDate,
		Month:         newMonth,
		XModel:        "test-unknown-model",
		YModel:        "test-unknown-model",
		User:          cloneUserState(runtimeUser),
		RequestN:      3,
		StatusCode:    http.StatusInternalServerError,
		FundingSource: models.FundingSourceAuto,
	}
	close(p.usageChan)

	// CreditUsed is updated immediately before the deliberately unbuffered
	// persistence send, giving the test a deterministic blocked-worker point.
	deadline := time.Now().Add(time.Second)
	for {
		userMu := p.getUserLock(runtimeUser.ID)
		userMu.RLock()
		charged := runtimeUser.CreditUsed > 0
		userMu.RUnlock()
		if charged {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("usage worker did not reach persistence send")
		}
		time.Sleep(time.Millisecond)
	}

	select {
	case <-handleDone:
		t.Fatal("handleUsage returned while a shard worker was still blocked")
	case <-time.After(25 * time.Millisecond):
	}

	select {
	case update := <-p.usage.Updates:
		if update.Date != oldDate || update.Month != oldMonth {
			t.Fatalf("first persisted period = %q/%q, want %q/%q", update.Date, update.Month, oldDate, oldMonth)
		}
	case <-time.After(time.Second):
		t.Fatal("usage worker did not publish old-period persistence update")
	}
	select {
	case update := <-p.usage.Updates:
		if update.Date != newDate || update.Month != newMonth {
			t.Fatalf("second persisted period = %q/%q, want %q/%q", update.Date, update.Month, newDate, newMonth)
		}
	case <-time.After(time.Second):
		t.Fatal("usage worker did not publish new-period persistence update")
	}
	select {
	case <-handleDone:
	case <-time.After(time.Second):
		t.Fatal("handleUsage did not join shard workers after they drained")
	}
}

func TestDailyUsageCleanupPersistsLateSettlementsAndRetriesOldPeriods(t *testing.T) {
	env := newHandlerTestEnv(t)
	p := env.p
	p.date, p.month = "2026-07-31", "2026-07"
	startLifecyclePersistenceWorkers(t, p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// User 1 is absent from the account cache. Checkpoint must still write
	// every pending day/month and quota field before evicting old periods.
	old := repo.UpdateUsage{
		UserID: 1, Month: "2026-07", Date: "2026-07-30", Model: "test",
		Requests: 1, CreditUsed: 3, TrackBusinessQuota: true,
	}
	today := old
	today.Date = p.date
	p.usage.Updates <- old
	p.usage.Updates <- today
	if err := p.Checkpoint(ctx, old.Date, old.Month); err != nil {
		t.Fatal(err)
	}
	live := p.usage.GetUserIDStats(1)
	if len(live) != 4 || live["1:"+old.Date] != nil || live["1:quota:"+old.Date] != nil {
		t.Fatalf("expected only current daily and monthly entries, got %v", live)
	}
	checkStored := func(period string, want int) {
		t.Helper()
		cold := repo.NewUsage(true)
		if got := cold.GetUserUsage(env.redis, 1, period).Requests; got != want {
			t.Fatalf("Redis total for %s = %d, want %d", period, got, want)
		}
		if got := cold.GetUserQuotaUsageStrict(env.redis, 1, period).Requests; got != want {
			t.Fatalf("Redis quota for %s = %d, want %d", period, got, want)
		}
	}
	checkStored(old.Date, 1)
	checkStored(today.Date, 1)
	checkStored(today.Month, 2)

	// A settlement for the evicted day loads its saved baseline. A failed
	// month-end save must keep this delta for the next ordinary checkpoint.
	p.usage.Updates <- old
	if err := p.usage.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	p.initializeUsagePeriod(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	if err := p.mergeDailyUsageBaseline(p.date); err != nil {
		t.Fatal(err)
	}
	env.mini.SetError("ERR temporarily offline")
	if err := p.Checkpoint(ctx, today.Date, today.Month); err == nil {
		t.Fatal("checkpoint did not report Redis failure")
	}
	env.mini.SetError("")
	// Today's two unchanged fields were already persisted and can be evicted.
	if got := p.usage.GetUserIDStats(1); len(got) != 4 || got["1:"+today.Date] != nil || got["1:quota:"+today.Date] != nil {
		t.Fatalf("expected only the four unsaved fields after failure: %v", got)
	}
	if err := p.Checkpoint(ctx, p.date, p.month); err != nil {
		t.Fatal(err)
	}
	if got := p.usage.GetUserIDStats(1); len(got) != 0 {
		t.Fatalf("old usage still resident after retry: %v", got)
	}
	checkStored(old.Date, 2)
	checkStored(today.Date, 1)
	checkStored(today.Month, 3)
}
