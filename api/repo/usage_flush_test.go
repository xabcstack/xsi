package repo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUsageFlushWaitsForPriorUpdates(t *testing.T) {
	usage := NewUsage(true)
	usage.Updates = make(chan UpdateUsage)
	workerDone := make(chan struct{})
	go func() {
		usage.StartUpdater(nil)
		close(workerDone)
	}()
	t.Cleanup(func() {
		close(usage.Updates)
		select {
		case <-workerDone:
		case <-time.After(time.Second):
			t.Fatal("usage updater did not stop")
		}
	})

	usage.mu.Lock()
	updateAccepted := make(chan struct{})
	go func() {
		usage.Updates <- UpdateUsage{
			UserID:     42,
			Requests:   1,
			Prompt:     10,
			Completion: 5,
			CreditUsed: 0.25,
			Month:      "2026-07",
			Date:       "2026-07-12",
			Model:      "unit-model",
		}
		close(updateAccepted)
	}()
	select {
	case <-updateAccepted:
	case <-time.After(time.Second):
		usage.mu.Unlock()
		t.Fatal("usage updater did not accept the update")
	}

	blockedCtx, cancelBlocked := context.WithTimeout(context.Background(), 20*time.Millisecond)
	blockedErr := usage.Flush(blockedCtx)
	cancelBlocked()
	usage.mu.Unlock()
	if !errors.Is(blockedErr, context.DeadlineExceeded) {
		t.Fatalf("Flush() while a prior update was in-flight = %v, want deadline exceeded", blockedErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := usage.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	stats := usage.GetUserUsage(nil, 42, "2026-07-12")
	if stats == nil || stats.Requests != 1 || stats.Prompt != 10 || stats.Completion != 5 || stats.CreditUsed != 0.25 {
		t.Fatalf("stats after Flush() = %#v", stats)
	}
}

func TestUsageFlushHonorsCanceledContextWithoutWorker(t *testing.T) {
	usage := NewUsage(true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := usage.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush() error = %v, want context canceled", err)
	}
}

func TestUsageFlushReturnsUpdaterPersistenceError(t *testing.T) {
	redisClient := NewRedisClient("127.0.0.1:1", "", 0)
	if err := redisClient.client.Close(); err != nil {
		t.Fatalf("failed to close Redis test client: %v", err)
	}
	usage := NewUsage(false)
	workerDone := make(chan struct{})
	go func() {
		usage.StartUpdater(redisClient)
		close(workerDone)
	}()
	defer func() {
		close(usage.Updates)
		<-workerDone
	}()

	for _, userID := range []uint{7, 8} {
		usage.Updates <- UpdateUsage{
			UserID:     userID,
			Requests:   1,
			CreditUsed: 0.5,
			Month:      "2026-07",
			Date:       "2026-07-12",
			Model:      "unit-model",
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := usage.Flush(ctx)
	if err == nil {
		t.Fatal("Flush() returned nil after updater persistence failed")
	}
	if !strings.Contains(err.Error(), "1 additional persistence errors") {
		t.Fatalf("Flush() error = %v, want bounded two-error summary", err)
	}
	if err := usage.Flush(ctx); err != nil {
		t.Fatalf("second Flush() retained an old error: %v", err)
	}
}
