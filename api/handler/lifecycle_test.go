package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func startLifecyclePersistenceWorkers(t *testing.T, p *ProxyHandler) {
	t.Helper()
	usageWorkerDone := make(chan struct{})
	userWorkerDone := make(chan struct{})
	usageUpdaterDone := make(chan struct{})
	go func() {
		p.handleUsage()
		close(usageWorkerDone)
	}()
	go func() {
		p.userUpdateWorker()
		close(userWorkerDone)
	}()
	go func() {
		p.usage.StartUpdater(conf.Redis)
		close(usageUpdaterDone)
	}()

	waitForWorker := func(done <-chan struct{}, name string) {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Errorf("%s did not stop", name)
		}
	}
	t.Cleanup(func() {
		close(p.usageChan)
		waitForWorker(usageWorkerDone, "usage worker")
		close(p.userChan)
		waitForWorker(userWorkerDone, "user worker")
		close(p.usage.Updates)
		waitForWorker(usageUpdaterDone, "usage updater")
	})
}

func waitForLifecycleClosing(t *testing.T, p *ProxyHandler) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !p.closing.Load() {
		if time.Now().After(deadline) {
			t.Fatal("handler did not enter closing state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHandlerQueueBarriersAreAcknowledgedByWorkers(t *testing.T) {
	p := &ProxyHandler{
		usageChan: make(chan Usage, 1),
		userChan:  make(chan userItem, 1),
	}
	usageWorkerDone := make(chan struct{})
	userWorkerDone := make(chan struct{})
	go func() {
		p.handleUsage()
		close(usageWorkerDone)
	}()
	go func() {
		p.userUpdateWorker()
		close(userWorkerDone)
	}()
	t.Cleanup(func() {
		close(p.usageChan)
		close(p.userChan)
		select {
		case <-usageWorkerDone:
		case <-time.After(time.Second):
			t.Fatal("usage worker did not stop")
		}
		select {
		case <-userWorkerDone:
		case <-time.After(time.Second):
			t.Fatal("user worker did not stop")
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.flushUsageQueue(ctx); err != nil {
		t.Fatalf("flushUsageQueue() error = %v", err)
	}
	if err := p.flushUserQueue(ctx); err != nil {
		t.Fatalf("flushUserQueue() error = %v", err)
	}
}

func TestWaitForGroupWaitsForDetachedWork(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	if err := waitForGroup(ctx, &wg); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForGroup() error = %v, want deadline exceeded", err)
	}
	wg.Done()
	if err := waitForGroup(context.Background(), &wg); err != nil {
		t.Fatalf("waitForGroup() error = %v", err)
	}
}

func TestWaitForGroupHonorsContext(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := waitForGroup(ctx, &wg); err != context.Canceled {
		t.Fatalf("waitForGroup() error = %v, want context canceled", err)
	}
	wg.Done()
}

func TestCheckpointWithCanceledContextDoesNotStartSaving(t *testing.T) {
	p := &ProxyHandler{
		usage:     repo.NewUsage(true),
		usageChan: make(chan Usage, 1),
		userChan:  make(chan userItem, 1),
	}
	user := &models.User{ID: 77, OID: 1, Level: 3, VirtualLevel: 9}
	cacheKey := user.ID
	p.userCache.Store(cacheKey, user)
	p.userTime.Store(cacheKey, time.Now())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Checkpoint(ctx, "2026-07-12", "2026-07"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Checkpoint() error = %v, want context canceled", err)
	}
	if user.VirtualLevel != 9 {
		t.Fatalf("canceled Checkpoint() mutated user VirtualLevel to %d", user.VirtualLevel)
	}
}

func TestCheckpointDrainsUsageThroughPersistence(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:          "checkpoint-user",
		email:         "checkpoint-user@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		factor:        1,
		level:         1,
		gear:          1,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now(),
	})
	cachedUser := env.cacheUser(user)

	usageWorkerDone := make(chan struct{})
	userWorkerDone := make(chan struct{})
	usageUpdaterDone := make(chan struct{})
	go func() {
		env.p.handleUsage()
		close(usageWorkerDone)
	}()
	go func() {
		env.p.userUpdateWorker()
		close(userWorkerDone)
	}()
	go func() {
		env.p.usage.StartUpdater(conf.Redis)
		close(usageUpdaterDone)
	}()
	defer func() {
		close(env.p.usageChan)
		<-usageWorkerDone
		close(env.p.userChan)
		<-userWorkerDone
		close(env.p.usage.Updates)
		<-usageUpdaterDone
	}()

	env.p.usageChan <- Usage{
		XModel:        "unit-unknown-model",
		YModel:        "unit-unknown-model",
		User:          cloneUserState(cachedUser),
		RequestN:      2,
		StatusCode:    http.StatusInternalServerError,
		FundingSource: models.FundingSourceAuto,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := env.p.Checkpoint(ctx, env.p.date, env.p.month); err != nil {
		t.Fatalf("Checkpoint() error = %v", err)
	}

	stats := env.p.usage.GetUserUsage(conf.Redis, cachedUser.ID, env.p.date)
	if stats == nil || stats.Requests != 1 || stats.CreditUsed <= 0 {
		t.Fatalf("usage stats after Checkpoint() = %#v", stats)
	}
	redisUser, err := conf.Redis.GetUserByID(cachedUser.ID)
	if err != nil {
		t.Fatalf("GetUserByID() after Checkpoint() error = %v", err)
	}
	if redisUser.CreditUsed <= 0 {
		t.Fatalf("Redis CreditUsed after Checkpoint() = %g", redisUser.CreditUsed)
	}
}

func TestFinalCheckpointWaitDetachedTrueWaitsForDetachedUsageWork(t *testing.T) {
	env := newHandlerTestEnv(t)
	startLifecyclePersistenceWorkers(t, env.p)

	env.p.asyncUsageWG.Add(1)
	var releaseOnce sync.Once
	releaseDetached := func() { releaseOnce.Do(env.p.asyncUsageWG.Done) }
	t.Cleanup(releaseDetached)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- env.p.FinalCheckpoint(ctx, env.p.date, env.p.month, true)
	}()

	waitForLifecycleClosing(t, env.p)
	select {
	case err := <-result:
		t.Fatalf("FinalCheckpoint(..., true) returned before detached work completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseDetached()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("FinalCheckpoint(..., true) error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("FinalCheckpoint(..., true) did not return after detached work completed")
	}
}

func TestFinalCheckpointWaitDetachedFalseDoesNotWaitForDetachedUsageWork(t *testing.T) {
	env := newHandlerTestEnv(t)
	startLifecyclePersistenceWorkers(t, env.p)

	env.p.asyncUsageWG.Add(1)
	var releaseOnce sync.Once
	releaseDetached := func() { releaseOnce.Do(env.p.asyncUsageWG.Done) }
	t.Cleanup(releaseDetached)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- env.p.FinalCheckpoint(ctx, env.p.date, env.p.month, false)
	}()

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("FinalCheckpoint(..., false) error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("FinalCheckpoint(..., false) waited for detached work")
	}
	if !env.p.closing.Load() {
		t.Fatal("FinalCheckpoint() did not put the handler into closing state")
	}
	releaseDetached()
}

func TestUserQueueBarrierReturnsWorkerPersistenceError(t *testing.T) {
	env := newHandlerTestEnv(t)
	workerDone := make(chan struct{})
	go func() {
		env.p.userUpdateWorker()
		close(workerDone)
	}()
	defer func() {
		close(env.p.userChan)
		<-workerDone
	}()

	if err := env.redis.Set("UserUpdated", "wrong-type"); err != nil {
		t.Fatalf("failed to prepare wrong-type user index: %v", err)
	}
	for _, id := range []uint{901, 902} {
		env.cacheUser(&models.User{
			ID:            id,
			OID:           1,
			Level:         1,
			Requests:      1,
			CreditBalance: models.CreditBalance{{Amount: 10, Balance: 10, ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		})
		env.p.userChan <- userItem{ID: id}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := env.p.flushUserQueue(ctx)
	if err == nil {
		t.Fatal("flushUserQueue() returned nil after Redis persistence failed")
	}
	if !strings.Contains(err.Error(), "1 additional persistence errors") {
		t.Fatalf("flushUserQueue() error = %v, want bounded two-error summary", err)
	}
	if err := env.p.flushUserQueue(ctx); err != nil {
		t.Fatalf("second flushUserQueue() retained an old error: %v", err)
	}
}
