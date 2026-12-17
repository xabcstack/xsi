package queue

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestEnqueueWritesEmailPayloadToStream(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)

	payload := SendEmailPayload{
		OID:     7,
		To:      []string{"user@example.com"},
		Subject: "Welcome",
		HTML:    "<html>Hello</html>",
	}

	if err := client.Enqueue(context.Background(), payload, PriorityImportant); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	entries, err := client.redis.XRange(context.Background(), PriorityImportant.streamKey(), "-", "+").Result()
	if err != nil {
		t.Fatalf("xrange failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 stream entry, got %d", len(entries))
	}

	gotPayload, ok := entries[0].Values["payload"].(string)
	if !ok || gotPayload == "" {
		t.Fatalf("expected payload field in stream entry, got %#v", entries[0].Values["payload"])
	}
	if gotSchema, ok := entries[0].Values["schema"].(string); !ok || gotSchema != "v1" {
		t.Fatalf("expected schema=v1, got %#v", entries[0].Values["schema"])
	}
}

func TestGetQueueLengthsUsesStreamBacklog(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)
	ctx := context.Background()

	if err := client.Enqueue(ctx, SendEmailPayload{
		OID:     1,
		To:      []string{"stream@example.com"},
		Subject: "s",
		HTML:    "h",
	}, PriorityCritical); err != nil {
		t.Fatalf("stream enqueue failed: %v", err)
	}

	lengths, err := client.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("get queue lengths failed: %v", err)
	}

	if lengths[PriorityCritical] != 1 {
		t.Fatalf("expected critical length 1, got %d", lengths[PriorityCritical])
	}
}

func TestEnqueueIdempotentWritesExactlyOneStreamEntry(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)
	ctx := context.Background()
	payload := SendEmailPayload{
		OID:     9,
		To:      []string{"ops@example.com"},
		Subject: "critical alert",
		HTML:    "<html>alert</html>",
	}

	enqueued, err := client.EnqueueIdempotent(
		ctx,
		payload,
		PriorityCritical,
		"fulfillment-dead:tenant:42",
		"digest-a",
		30*24*time.Hour,
	)
	if err != nil {
		t.Fatalf("first idempotent enqueue failed: %v", err)
	}
	if !enqueued {
		t.Fatal("expected first idempotent enqueue to create a stream entry")
	}

	enqueued, err = client.EnqueueIdempotent(
		ctx,
		payload,
		PriorityCritical,
		"fulfillment-dead:tenant:42",
		"digest-a",
		30*24*time.Hour,
	)
	if err != nil {
		t.Fatalf("duplicate idempotent enqueue failed: %v", err)
	}
	if enqueued {
		t.Fatal("expected duplicate idempotent enqueue to be a no-op")
	}

	entries, err := client.redis.XRange(ctx, PriorityCritical.streamKey(), "-", "+").Result()
	if err != nil {
		t.Fatalf("xrange failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one stream entry, got %d", len(entries))
	}
	if got := entries[0].Values["idempotency_key"]; got != "fulfillment-dead:tenant:42" {
		t.Fatalf("unexpected stream idempotency key: %#v", got)
	}

	markerHash := sha256.Sum256([]byte("fulfillment-dead:tenant:42"))
	markerKey := fmt.Sprintf("email:idempotency:%x", markerHash)
	got, err := mini.Get(markerKey)
	if err != nil {
		t.Fatalf("failed to read idempotency marker: %v", err)
	}
	if got != "digest-a" {
		t.Fatalf("unexpected idempotency marker value %q", got)
	}
	if ttl := mini.TTL(markerKey); ttl <= 0 {
		t.Fatalf("expected positive marker TTL, got %s", ttl)
	}
}

func TestEnqueueIdempotentRejectsPayloadConflict(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)
	ctx := context.Background()
	payload := SendEmailPayload{
		OID:     9,
		To:      []string{"ops@example.com"},
		Subject: "critical alert",
		HTML:    "<html>alert</html>",
	}

	if _, err := client.EnqueueIdempotent(
		ctx,
		payload,
		PriorityCritical,
		"refund-stale:tenant:77",
		"digest-a",
		30*24*time.Hour,
	); err != nil {
		t.Fatalf("first idempotent enqueue failed: %v", err)
	}

	enqueued, err := client.EnqueueIdempotent(
		ctx,
		payload,
		PriorityCritical,
		"refund-stale:tenant:77",
		"digest-b",
		30*24*time.Hour,
	)
	if enqueued {
		t.Fatal("conflicting payload must not create a stream entry")
	}
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	entries, rangeErr := client.redis.XRange(ctx, PriorityCritical.streamKey(), "-", "+").Result()
	if rangeErr != nil {
		t.Fatalf("xrange failed: %v", rangeErr)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one stream entry after conflict, got %d", len(entries))
	}
}

func TestEnqueueIdempotentConcurrentRequestsCreateOneEntry(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)
	ctx := context.Background()
	payload := SendEmailPayload{
		OID:     9,
		To:      []string{"ops@example.com"},
		Subject: "critical alert",
		HTML:    "<html>alert</html>",
	}

	const callers = 32
	var wg sync.WaitGroup
	results := make(chan bool, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			enqueued, err := client.EnqueueIdempotent(
				ctx,
				payload,
				PriorityCritical,
				"fulfillment-dead:tenant:concurrent",
				"digest-concurrent",
				30*24*time.Hour,
			)
			if err != nil {
				errs <- err
				return
			}
			results <- enqueued
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Errorf("concurrent enqueue failed: %v", err)
	}
	created := 0
	for enqueued := range results {
		if enqueued {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("expected exactly one caller to enqueue, got %d", created)
	}
	entries, err := client.redis.XRange(ctx, PriorityCritical.streamKey(), "-", "+").Result()
	if err != nil {
		t.Fatalf("xrange failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one stream entry, got %d", len(entries))
	}
}

func TestEnqueueIdempotentXAddFailureDoesNotCreateMarker(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewEmailClient(mini.Addr(), "", 0)
	ctx := context.Background()
	if err := client.redis.Set(ctx, PriorityCritical.streamKey(), "wrong-type", 0).Err(); err != nil {
		t.Fatalf("failed to prepare wrong-type stream key: %v", err)
	}
	idempotencyKey := "fulfillment-dead:tenant:xadd-failure"
	enqueued, err := client.EnqueueIdempotent(
		ctx,
		SendEmailPayload{OID: 9, To: []string{"ops@example.com"}, Subject: "alert", HTML: "body"},
		PriorityCritical,
		idempotencyKey,
		"digest-xadd-failure",
		30*24*time.Hour,
	)
	if err == nil {
		t.Fatal("expected XADD failure")
	}
	if enqueued {
		t.Fatal("failed XADD must not report a created email")
	}
	markerHash := sha256.Sum256([]byte(idempotencyKey))
	markerKey := fmt.Sprintf("email:idempotency:%x", markerHash)
	if mini.Exists(markerKey) {
		t.Fatal("failed XADD must not create an idempotency marker")
	}
}
