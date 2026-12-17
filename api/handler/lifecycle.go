package handler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"xsi/repo"
)

func (p *ProxyHandler) beginShutdown() {
	if p == nil || !p.closing.CompareAndSwap(false, true) {
		return
	}
	p.stopDailyUsageBaselineRetries()
	p.stopSubscriptionLevelResetNotificationWorker()
	p.stopRedisSubscriptions()

	p.timersMu.Lock()
	for _, timers := range p.timers {
		for _, timer := range timers {
			if timer != nil {
				timer.Stop()
			}
		}
	}
	p.timers = make(map[string]map[uint]*time.Timer)
	p.timersMu.Unlock()

	p.modelFailoverMu.Lock()
	for _, failovers := range p.modelFailovers {
		for _, failover := range failovers {
			if failover != nil && failover.Timer != nil {
				failover.Timer.Stop()
			}
		}
	}
	p.modelFailoverMu.Unlock()

	MuK.Lock()
	for _, stack := range modelSwitchStacks {
		if stack == nil {
			continue
		}
		for _, session := range stack.sessions {
			if session != nil && session.timer != nil {
				session.timer.Stop()
			}
		}
	}
	MuK.Unlock()
}

func (p *ProxyHandler) redisSubscriptionStopSignal() chan struct{} {
	p.redisSubscriptionStopOnce.Do(func() {
		p.redisSubscriptionStop = make(chan struct{})
	})
	return p.redisSubscriptionStop
}

// stopRedisSubscriptions wakes every Pub/Sub consumer: one blocked in its
// reconnect backoff returns immediately, one blocked on an idle channel has its
// subscription closed. Idempotent.
func (p *ProxyHandler) stopRedisSubscriptions() {
	if p == nil {
		return
	}
	p.redisSubscriptionStopClose.Do(func() {
		close(p.redisSubscriptionStopSignal())
	})
}

func (p *ProxyHandler) dailyUsageBaselineRetryStopSignal() chan struct{} {
	p.dailyUsageBaselineRetryOnce.Do(func() {
		p.dailyUsageBaselineRetryStop = make(chan struct{})
	})
	return p.dailyUsageBaselineRetryStop
}

// stopDailyUsageBaselineRetries wakes backoff timers immediately. Registration
// shares the baseline worker gate, so shutdown cannot start waiting between a
// timer's WaitGroup Add and goroutine creation.
func (p *ProxyHandler) stopDailyUsageBaselineRetries() {
	if p == nil {
		return
	}
	p.dailyUsageBaselineWorkersMu.Lock()
	stop := p.dailyUsageBaselineRetryStopSignal()
	select {
	case <-stop:
	default:
		close(stop)
	}
	p.dailyUsageBaselineWorkersMu.Unlock()
}

func waitForGroup(ctx context.Context, wg *sync.WaitGroup) error {
	if wg == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func (p *ProxyHandler) waitForDailyUsageBaselineWorkers(ctx context.Context) error {
	if p == nil {
		return nil
	}
	// beginShutdown sets closing before this gate is acquired. A trigger that
	// observed the old value either adds itself while holding this mutex, or it
	// observes closing and declines to start. Wait therefore cannot race a new
	// positive Add on an otherwise empty WaitGroup.
	p.dailyUsageBaselineWorkersMu.Lock()
	p.dailyUsageBaselineWorkersMu.Unlock()
	return waitForGroup(ctx, &p.dailyUsageBaselineWorkers)
}

func (p *ProxyHandler) acquireCheckpoint(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.checkpointOnce.Do(func() {
		p.checkpointGate = make(chan struct{}, 1)
		p.checkpointGate <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.checkpointGate:
		return nil
	}
}

func (p *ProxyHandler) acquireSaveUserCache(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.saveUserCacheOnce.Do(func() {
		p.saveUserCacheGate = make(chan struct{}, 1)
		p.saveUserCacheGate <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.saveUserCacheGate:
		return nil
	}
}

func (p *ProxyHandler) releaseSaveUserCache() {
	p.saveUserCacheGate <- struct{}{}
}

func (p *ProxyHandler) enqueueMaintenanceUsage(ctx context.Context, update repo.UpdateUsage) error {
	if p == nil || p.usage == nil || p.usage.Updates == nil {
		return fmt.Errorf("usage persistence queue is not initialized")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.usage.Updates <- update:
		return nil
	}
}

func (p *ProxyHandler) enqueueUserUpdate(ctx context.Context, item userItem) error {
	if p == nil || p.userChan == nil {
		return fmt.Errorf("user queue is not initialized")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.userChan <- item:
		return nil
	}
}

func (p *ProxyHandler) releaseCheckpoint() {
	p.checkpointGate <- struct{}{}
}

func (p *ProxyHandler) flushUsageQueue(ctx context.Context) error {
	if p == nil || p.usageChan == nil {
		return fmt.Errorf("usage queue is not initialized")
	}
	done := make(chan struct{})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.usageChan <- Usage{flush: done, flushCancel: ctx.Done()}:
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

func (p *ProxyHandler) flushUserQueue(ctx context.Context) error {
	if p == nil || p.userChan == nil {
		return fmt.Errorf("user queue is not initialized")
	}
	done := make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.userChan <- userItem{flush: done}:
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func (p *ProxyHandler) flushPersistenceQueues(ctx context.Context) error {
	if p == nil || p.usage == nil {
		return fmt.Errorf("usage persistence queue is not initialized")
	}
	errChan := make(chan error, 2)
	go func() { errChan <- p.usage.Flush(ctx) }()
	go func() { errChan <- p.flushUserQueue(ctx) }()
	return errors.Join(<-errChan, <-errChan)
}

// Checkpoint drains all usage accepted before the barrier, snapshots the live
// in-memory users, and waits until the resulting persistence work completes.
// Producers may remain active; work accepted after a barrier belongs to the
// next checkpoint.
func (p *ProxyHandler) Checkpoint(ctx context.Context, date, month string) error {
	if p == nil {
		return nil
	}
	if err := p.acquireCheckpoint(ctx); err != nil {
		return err
	}
	defer p.releaseCheckpoint()

	usageErr := p.flushUsageQueue(ctx)
	if usageErr != nil {
		return usageErr
	}
	saveErr := p.SaveUserCacheContext(ctx, date, month)
	persistenceErr := p.flushPersistenceQueues(ctx)
	return errors.Join(saveErr, persistenceErr)
}

// FinalCheckpoint closes tracked WebSockets and, after a graceful HTTP stop,
// waits for detached per-request usage calculations before the final drain.
// waitDetached must only be true after all ordinary HTTP handlers returned.
func (p *ProxyHandler) FinalCheckpoint(ctx context.Context, date, month string, waitDetached bool) error {
	if p == nil {
		return nil
	}
	p.beginShutdown()
	p.closeWebSocketSessions()
	webSocketErr := waitForGroup(ctx, &p.wsSessionsWG)
	var waitErr error
	if waitDetached {
		waitErr = waitForGroup(ctx, &p.asyncUsageWG)
	}
	baselineErr := p.waitForDailyUsageBaselineWorkers(ctx)
	resetNotificationErr := p.waitForSubscriptionLevelResetNotificationWorker(ctx)
	subscriptionErr := waitForGroup(ctx, &p.redisSubscriptionsWG)
	checkpointErr := p.Checkpoint(ctx, date, month)
	return errors.Join(webSocketErr, waitErr, baselineErr, resetNotificationErr, subscriptionErr, checkpointErr)
}
