package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"xsi/models"
	"xsi/repo"
)

const (
	defaultResetNotificationPollInterval = 60 * time.Second
	defaultResetNotificationLease        = 60 * time.Second
	defaultResetNotificationRetryBase    = 5 * time.Second
	defaultResetNotificationRetryMax     = time.Hour
	resetNotificationDBTimeout           = 10 * time.Second
)

func (p *ProxyHandler) resetNotificationTime() time.Time {
	if p != nil && p.resetNotifyNow != nil {
		return p.resetNotifyNow().UTC()
	}
	return time.Now().UTC()
}

func (p *ProxyHandler) resetNotificationLeaseDuration() time.Duration {
	if p != nil && p.resetNotifyLease > 0 {
		return p.resetNotifyLease
	}
	return defaultResetNotificationLease
}

func (p *ProxyHandler) resetNotificationRetryDelay(attempt uint64) time.Duration {
	if p != nil && p.resetNotifyBackoff != nil {
		delay := p.resetNotifyBackoff(attempt)
		if delay > 0 {
			return delay
		}
	}
	if attempt == 0 {
		attempt = 1
	}
	delay := defaultResetNotificationRetryBase
	// Capping the number of doublings avoids duration overflow even if a
	// notification remains pending for years.
	for step := uint64(1); step < attempt && delay < defaultResetNotificationRetryMax; step++ {
		if delay >= defaultResetNotificationRetryMax/2 {
			return defaultResetNotificationRetryMax
		}
		delay *= 2
	}
	if delay > defaultResetNotificationRetryMax {
		return defaultResetNotificationRetryMax
	}
	return delay
}

func (p *ProxyHandler) resetNotificationPollInterval() time.Duration {
	if p != nil && p.resetNotifyPollInterval > 0 {
		return p.resetNotifyPollInterval
	}
	return defaultResetNotificationPollInterval
}

func (p *ProxyHandler) startSubscriptionLevelResetNotificationWorker() {
	if p == nil || p.user == nil {
		return
	}
	p.resetNotifyMu.Lock()
	defer p.resetNotifyMu.Unlock()
	if p.resetNotifyStarted || p.closing.Load() {
		return
	}
	p.resetNotifyStop = make(chan struct{})
	p.resetNotifyWake = make(chan struct{}, 1)
	p.resetNotifyStarted = true
	p.resetNotifyWG.Add(1)
	go p.subscriptionLevelResetNotificationWorker(p.resetNotifyStop, p.resetNotifyWake)
}

func (p *ProxyHandler) stopSubscriptionLevelResetNotificationWorker() {
	if p == nil {
		return
	}
	p.resetNotifyMu.Lock()
	defer p.resetNotifyMu.Unlock()
	if !p.resetNotifyStarted || p.resetNotifyStop == nil {
		return
	}
	select {
	case <-p.resetNotifyStop:
	default:
		close(p.resetNotifyStop)
	}
}

func (p *ProxyHandler) waitForSubscriptionLevelResetNotificationWorker(ctx context.Context) error {
	if p == nil {
		return nil
	}
	// Synchronize with the only place that can Add to the WaitGroup. Once
	// shutdown sets closing, no later worker can start.
	p.resetNotifyMu.Lock()
	p.resetNotifyMu.Unlock()
	return waitForGroup(ctx, &p.resetNotifyWG)
}

func (p *ProxyHandler) wakeSubscriptionLevelResetNotificationWorker() {
	if p == nil {
		return
	}
	p.resetNotifyMu.Lock()
	wake := p.resetNotifyWake
	started := p.resetNotifyStarted
	p.resetNotifyMu.Unlock()
	if !started || wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (p *ProxyHandler) subscriptionLevelResetNotificationWorker(stop, wake <-chan struct{}) {
	defer p.resetNotifyWG.Done()
	ticker := time.NewTicker(p.resetNotificationPollInterval())
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		default:
		}
		// One lease per loop bounds shutdown latency to one queue/DB attempt while
		// still draining continuously when a backlog exists.
		processed, err := p.processSubscriptionLevelResetNotifications(1)
		if err != nil {
			log.Printf("Subscription level reset notification scan failed: %v", err)
		}
		if processed == 1 {
			// Continue draining promptly while still returning to the stop select.
			continue
		}

		select {
		case <-stop:
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

// triggerSubscriptionLevelResetNotification only wakes the durable worker.
// The balance transaction has already committed, so an unavailable mail queue
// must neither delay the payment response nor be reported as a payment failure.
// If this process exits before observing the wake-up, the persisted due row is
// reclaimed by the next poll or another instance.
func (p *ProxyHandler) triggerSubscriptionLevelResetNotification() {
	p.wakeSubscriptionLevelResetNotificationWorker()
}

func (p *ProxyHandler) processSubscriptionLevelResetNotifications(limit int) (int, error) {
	if p == nil || p.user == nil || limit <= 0 {
		return 0, nil
	}
	processed := 0
	for processed < limit {
		claimCtx, cancelClaim := context.WithTimeout(context.Background(), resetNotificationDBTimeout)
		claimed, err := p.user.ClaimNotificationOutbox(
			claimCtx,
			models.NotificationEventTypeSubscriptionLevelReset,
			p.resetNotificationTime(),
			p.resetNotificationLeaseDuration(),
		)
		cancelClaim()
		if err != nil {
			return processed, err
		}
		if claimed == nil {
			return processed, nil
		}
		processed++

		sendErr := p.enqueueClaimedSubscriptionLevelResetNotification(claimed)
		transitionCtx, cancelTransition := context.WithTimeout(context.Background(), resetNotificationDBTimeout)
		if sendErr == nil {
			err = p.user.MarkNotificationOutboxEnqueued(
				transitionCtx,
				claimed.ID,
				claimed.LeaseToken,
				p.resetNotificationTime(),
			)
		} else {
			nextAttempt := p.resetNotificationTime().Add(
				p.resetNotificationRetryDelay(claimed.Attempts),
			)
			err = p.user.RetryNotificationOutbox(
				transitionCtx,
				claimed.ID,
				claimed.LeaseToken,
				nextAttempt,
				sendErr,
			)
		}
		cancelTransition()
		if err != nil {
			if errors.Is(err, repo.ErrNotificationOutboxLeaseLost) {
				log.Printf("Subscription level reset notification lease lost: outbox=%d event=%s", claimed.ID, claimed.EventKey)
				continue
			}
			return processed, err
		}
		if sendErr != nil {
			log.Printf(
				"Subscription level reset notification scheduled for retry: outbox=%d event=%s attempt=%d err=%v",
				claimed.ID,
				claimed.EventKey,
				claimed.Attempts,
				sendErr,
			)
		}
	}
	return processed, nil
}

func (p *ProxyHandler) enqueueClaimedSubscriptionLevelResetNotification(claimed *models.NotificationOutbox) error {
	if claimed == nil {
		return fmt.Errorf("claimed notification outbox entry is nil")
	}
	if claimed.EventType != models.NotificationEventTypeSubscriptionLevelReset {
		return fmt.Errorf("unexpected notification event type %q", claimed.EventType)
	}
	var event subscriptionLevelResetEvent
	if err := json.Unmarshal([]byte(claimed.Payload), &event); err != nil {
		return fmt.Errorf("decode persisted subscription level reset event: %w", err)
	}
	if claimed.EventKey != event.EventKey ||
		!validSubscriptionLevelResetEvent(&event, event.UserID, event.OrderRef) {
		return fmt.Errorf("persisted subscription level reset event is invalid")
	}
	if p.resetNotifyEmailSender != nil {
		return p.resetNotifyEmailSender(&event)
	}
	return sendSubscriptionLevelResetEmail(p, &event)
}
