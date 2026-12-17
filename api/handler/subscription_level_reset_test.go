package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

func newLevelResetTestChild(t *testing.T, env *handlerTestEnv, root *models.User, name string, credits models.CreditBalance) *models.User {
	t.Helper()
	child := env.createUser(t, testUserSeed{
		name:          name,
		email:         name + "@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: credits,
	})
	child.CreditUsed = 7
	child.Tier = 4
	child.ChargeAmount = 900
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("failed to persist level reset test child: %v", err)
	}
	env.cacheUser(child)
	return child
}

func levelResetTestCredits() models.CreditBalance {
	return models.CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] legacy subscription", ExpiresAt: integrationTestFutureTime(2, 0)},
		{Amount: 50, Balance: 50, Reference: "manual credit", ExpiresAt: integrationTestFutureTime(2, 0)},
	}
}

func assertNoLevelResetOutbox(t *testing.T, env *handlerTestEnv) {
	t.Helper()
	var count int64
	if err := env.db.Model(&models.NotificationOutbox{}).
		Where("event_type = ?", models.NotificationEventTypeSubscriptionLevelReset).
		Count(&count).Error; err != nil {
		t.Fatalf("count level reset notification outbox: %v", err)
	}
	if count != 0 {
		t.Fatalf("unexpected level reset notification outbox rows: %d", count)
	}
}

func waitForCompletedLevelResetOutbox(t *testing.T, env *handlerTestEnv, eventKey string) models.NotificationOutbox {
	t.Helper()
	// The broad handler test fixture is intentionally constructed without
	// production background goroutines. Start only this worker for tests that
	// verify the asynchronous post-commit hand-off, then stop it before the
	// fixture tears down Redis and SQLite.
	env.p.startSubscriptionLevelResetNotificationWorker()
	t.Cleanup(func() {
		env.p.stopSubscriptionLevelResetNotificationWorker()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := env.p.waitForSubscriptionLevelResetNotificationWorker(ctx); err != nil {
			t.Errorf("wait for reset notification worker: %v", err)
		}
	})
	env.p.wakeSubscriptionLevelResetNotificationWorker()

	deadline := time.Now().Add(3 * time.Second)
	for {
		var outbox models.NotificationOutbox
		result := env.db.Where(
			"event_type = ? AND event_key = ?",
			models.NotificationEventTypeSubscriptionLevelReset,
			eventKey,
		).Find(&outbox)
		if result.Error != nil {
			t.Fatalf("load reset notification outbox: %v", result.Error)
		}
		if result.RowsAffected == 1 && outbox.EnqueuedAt != nil {
			return outbox
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for completed reset notification outbox %q", eventKey)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUpdateUserSystemSubscriptionLevelChangeResetsAllCreditsAndAlerts(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "system-level-reset", levelResetTestCredits())
	oldCreditUsed := child.CreditUsed

	body := `{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-RESET-1","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`
	first := env.performUpdate(t, root.SecretKey, child.ID, body)
	if first.Code != http.StatusOK || isDuplicateRechargeResponse(first) {
		t.Fatalf("first system subscription fulfillment: got %d %s", first.Code, first.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 2 {
		t.Fatalf("level = %d, want 2", updated.Level)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 80) {
		t.Fatalf("total balance = %.6f, want 80", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 80) {
		t.Fatalf("subscription balance = %.6f, want 80", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 0) {
		t.Fatalf("PAYG balance = %.6f, want 0", got)
	}
	if len(updated.CreditBalance) != 1 || !models.IsSubscriptionCreditReference(updated.CreditBalance[0].Reference) {
		t.Fatalf("expected only the new subscription bucket, got %#v", updated.CreditBalance)
	}
	if updated.CreditUsed != oldCreditUsed {
		t.Fatalf("CreditUsed changed from %.2f to %.2f", oldCreditUsed, updated.CreditUsed)
	}

	var ledger models.RechargeLedger
	if err := env.db.Where("order_ref = ?", "ORDER-RESET-1").First(&ledger).Error; err != nil {
		t.Fatalf("load recharge ledger: %v", err)
	}
	if ledger.TargetUserID != child.ID || ledger.CreditGranted != 80 {
		t.Fatalf("unexpected minimal recharge ledger: %#v", ledger)
	}
	outbox := waitForCompletedLevelResetOutbox(
		t,
		env,
		"subscription-level-reset:"+fmt.Sprint(child.ID)+":ORDER-RESET-1",
	)
	if outbox.EnqueuedAt == nil || outbox.NextAttemptAt != nil || outbox.Attempts != 1 {
		t.Fatalf("reset notification outbox was not completed: %#v", outbox)
	}
	var persistedEvent subscriptionLevelResetEvent
	if err := json.Unmarshal([]byte(outbox.Payload), &persistedEvent); err != nil {
		t.Fatalf("decode persisted reset event: %v", err)
	}
	if persistedEvent.OldLevel != 1 || persistedEvent.NewLevel != 2 ||
		!floatEquals(persistedEvent.BeforeTotal, 150) || !floatEquals(persistedEvent.AfterTotal, 80) ||
		!floatEquals(persistedEvent.OldChargeAmount, 900) || !floatEquals(persistedEvent.NewChargeAmount, 980) {
		t.Fatalf("unexpected persisted reset event: %#v", persistedEvent)
	}

	entries, err := env.mini.Stream("email:stream:critical")
	if err != nil {
		t.Fatalf("read critical email stream: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("critical email count = %d, want 1", len(entries))
	}
	payload := emailPayloadFromStreamEntry(t, entries[0].Values)
	if payload.OID != root.OID || len(payload.To) != 1 || payload.To[0] != "ops@example.com" {
		t.Fatalf("unexpected alert destination: %#v", payload)
	}
	for _, want := range []string{"1 → 2", "150.00", "80.00", "900.00", "980.00", "ORDER-RESET-1", "system-level-reset"} {
		if !strings.Contains(payload.HTML, want) {
			t.Fatalf("expected alert HTML to contain %q, got %s", want, payload.HTML)
		}
	}

	second := env.performUpdate(t, root.SecretKey, child.ID, body)
	if second.Code != http.StatusOK || !isDuplicateRechargeResponse(second) {
		t.Fatalf("duplicate system subscription fulfillment: got %d %s", second.Code, second.Body.String())
	}
	entries, err = env.mini.Stream("email:stream:critical")
	if err != nil {
		t.Fatalf("read critical email stream after duplicate: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("duplicate created %d critical emails, want 1", len(entries))
	}

	conflict := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":2,"ReferralOrderRef":"ORDER-RESET-1","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("same order with different ExpectedCurrentLevel: got %d, want 409: %s", conflict.Code, conflict.Body.String())
	}
	if got := models.CalculateBalance(env.mustGetUser(t, child.ID).CreditBalance); !floatEquals(got, 80) {
		t.Fatalf("conflicting retry changed balance to %.6f", got)
	}
	var ledgerCount int64
	if err := env.db.Model(&models.RechargeLedger{}).Where("order_ref = ?", "ORDER-RESET-1").Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count recharge ledgers after conflict: %v", err)
	}
	if ledgerCount != 1 {
		t.Fatalf("recharge ledger count after conflict = %d, want 1", ledgerCount)
	}
	var outboxCount int64
	if err := env.db.Model(&models.NotificationOutbox{}).
		Where("event_type = ?", models.NotificationEventTypeSubscriptionLevelReset).
		Count(&outboxCount).Error; err != nil {
		t.Fatalf("count notification outbox after conflict: %v", err)
	}
	if outboxCount != 1 {
		t.Fatalf("notification outbox count after conflict = %d, want 1", outboxCount)
	}
	assertCriticalEmailCount(t, env, 1)
}

func TestSystemSubscriptionOutboxConflictRollsBackLedgerAndBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "outbox-conflict", levelResetTestCredits())
	before := cloneUserState(env.mustGetUser(t, child.ID))
	eventKey := fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-OUTBOX-CONFLICT")
	nextAttemptAt := time.Now().UTC().Add(time.Hour)
	preexisting := &models.NotificationOutbox{
		EventKey:      eventKey,
		EventType:     models.NotificationEventTypeSubscriptionLevelReset,
		Payload:       `{"preexisting":true}`,
		NextAttemptAt: &nextAttemptAt,
		CreatedAt:     time.Now().UTC(),
	}
	if err := env.db.Create(preexisting).Error; err != nil {
		t.Fatalf("create conflicting outbox row: %v", err)
	}

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-OUTBOX-CONFLICT","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("outbox conflict status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	persisted := env.mustGetUser(t, child.ID)
	if persisted.Level != before.Level ||
		!floatEquals(persisted.CreditGranted, before.CreditGranted) ||
		!floatEquals(persisted.ChargeAmount, before.ChargeAmount) ||
		!reflect.DeepEqual(persisted.CreditBalance, before.CreditBalance) {
		t.Fatalf("outbox conflict partially committed user: before=%#v after=%#v", before, persisted)
	}
	var ledgerCount int64
	if err := env.db.Model(&models.RechargeLedger{}).
		Where("order_ref = ?", "ORDER-OUTBOX-CONFLICT").
		Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count rolled-back ledger: %v", err)
	}
	if ledgerCount != 0 {
		t.Fatalf("outbox conflict left %d recharge ledger rows", ledgerCount)
	}
	var outboxCount int64
	if err := env.db.Model(&models.NotificationOutbox{}).
		Where("event_type = ? AND event_key = ?", models.NotificationEventTypeSubscriptionLevelReset, eventKey).
		Count(&outboxCount).Error; err != nil {
		t.Fatalf("count conflicting outbox rows: %v", err)
	}
	if outboxCount != 1 {
		t.Fatalf("outbox conflict row count = %d, want only preexisting row", outboxCount)
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestSystemSubscriptionResponseDoesNotWaitForNotificationDelivery(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "nonblocking-reset-notification", levelResetTestCredits())

	senderStarted := make(chan struct{})
	releaseSender := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	env.p.resetNotifyEmailSender = func(*subscriptionLevelResetEvent) error {
		startOnce.Do(func() { close(senderStarted) })
		<-releaseSender
		return nil
	}
	env.p.startSubscriptionLevelResetNotificationWorker()
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseSender) })
		env.p.stopSubscriptionLevelResetNotificationWorker()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := env.p.waitForSubscriptionLevelResetNotificationWorker(ctx); err != nil {
			t.Errorf("wait for reset notification worker: %v", err)
		}
	})

	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- performConcurrentRecharge(
			env.p,
			root.SecretKey,
			child.ID,
			`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-NONBLOCKING-NOTIFY","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`,
		)
	}()

	select {
	case <-senderStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("notification worker did not begin delivery")
	}
	select {
	case rec := <-response:
		if rec.Code != http.StatusOK {
			t.Fatalf("system subscription response: got %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("payment response waited for blocked notification delivery")
	}

	releaseOnce.Do(func() { close(releaseSender) })
	waitForCompletedLevelResetOutbox(
		t,
		env,
		fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-NONBLOCKING-NOTIFY"),
	)
}

func createPendingLevelResetNotification(t *testing.T, env *handlerTestEnv, orderRef string, dueAt time.Time) *models.NotificationOutbox {
	t.Helper()
	before := &models.User{
		ID:            200,
		OID:           1,
		Name:          "pending-reset",
		Email:         "pending-reset@example.com",
		Level:         1,
		Factor:        1,
		CreditBalance: levelResetTestCredits(),
	}
	after := &models.User{
		ID:            before.ID,
		OID:           before.OID,
		Name:          before.Name,
		Email:         before.Email,
		Level:         2,
		Factor:        1,
		CreditGranted: 80,
		CreditBalance: models.CreditBalance{
			{Amount: 80, Balance: 80, Reference: "[SUB] new subscription", ExpiresAt: integrationTestFutureTime(1, 0)},
		},
	}
	event := newSubscriptionLevelResetEvent(before, after, orderRef, dueAt)
	rawEvent, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal pending reset event: %v", err)
	}
	outbox := &models.NotificationOutbox{
		EventKey:      event.EventKey,
		EventType:     models.NotificationEventTypeSubscriptionLevelReset,
		Payload:       string(rawEvent),
		NextAttemptAt: &dueAt,
		CreatedAt:     dueAt,
	}
	if err := env.db.Create(outbox).Error; err != nil {
		t.Fatalf("create pending reset notification: %v", err)
	}
	return outbox
}

func TestSubscriptionLevelResetNotificationRetriesPersistently(t *testing.T) {
	env := newHandlerTestEnv(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	outbox := createPendingLevelResetNotification(t, env, "OUTBOX-RETRY", now)
	currentTime := now
	env.p.resetNotifyNow = func() time.Time { return currentTime }
	env.p.resetNotifyBackoff = func(uint64) time.Duration { return 10 * time.Second }
	var attempts int
	env.p.resetNotifyEmailSender = func(*subscriptionLevelResetEvent) error {
		attempts++
		if attempts == 1 {
			return errors.New("redis unavailable")
		}
		return nil
	}

	processed, err := env.p.processSubscriptionLevelResetNotifications(1)
	if err != nil || processed != 1 {
		t.Fatalf("first outbox pass processed=%d err=%v", processed, err)
	}
	var failed models.NotificationOutbox
	if err := env.db.First(&failed, outbox.ID).Error; err != nil {
		t.Fatalf("load failed notification: %v", err)
	}
	if failed.Attempts != 1 || failed.EnqueuedAt != nil || failed.NextAttemptAt == nil ||
		!failed.NextAttemptAt.Equal(now.Add(10*time.Second)) ||
		!strings.Contains(failed.LastError, "redis unavailable") {
		t.Fatalf("failed notification state = %#v", failed)
	}
	if early, earlyErr := env.p.processSubscriptionLevelResetNotifications(1); earlyErr != nil || early != 0 {
		t.Fatalf("notification retried before backoff: processed=%d err=%v", early, earlyErr)
	}

	currentTime = now.Add(10 * time.Second)
	processed, err = env.p.processSubscriptionLevelResetNotifications(1)
	if err != nil || processed != 1 {
		t.Fatalf("retry outbox pass processed=%d err=%v", processed, err)
	}
	var completed models.NotificationOutbox
	if err := env.db.First(&completed, outbox.ID).Error; err != nil {
		t.Fatalf("load completed notification: %v", err)
	}
	if attempts != 2 || completed.Attempts != 2 || completed.EnqueuedAt == nil ||
		completed.NextAttemptAt != nil || completed.LeaseUntil != nil || completed.LeaseToken != "" {
		t.Fatalf("completed notification state = %#v, sender attempts=%d", completed, attempts)
	}
}

func TestConcurrentSubscriptionLevelResetNotificationDeliveryUsesOneLease(t *testing.T) {
	env := newHandlerTestEnv(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	createPendingLevelResetNotification(t, env, "OUTBOX-CONCURRENT", now)
	env.p.resetNotifyNow = func() time.Time { return now }

	entered := make(chan struct{})
	release := make(chan struct{})
	var callsMu sync.Mutex
	calls := 0
	env.p.resetNotifyEmailSender = func(*subscriptionLevelResetEvent) error {
		callsMu.Lock()
		calls++
		callsMu.Unlock()
		close(entered)
		<-release
		return nil
	}

	firstDone := make(chan error, 1)
	go func() {
		processed, err := env.p.processSubscriptionLevelResetNotifications(1)
		if err == nil && processed != 1 {
			err = errors.New("first worker did not process the claimed notification")
		}
		firstDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first notification sender did not start")
	}
	processed, err := env.p.processSubscriptionLevelResetNotifications(1)
	if err != nil || processed != 0 {
		t.Fatalf("second worker bypassed active lease: processed=%d err=%v", processed, err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first worker: %v", err)
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls != 1 {
		t.Fatalf("notification sender calls = %d, want 1", calls)
	}
}

func TestSubscriptionLevelResetNotificationWorkerStopsWithHandler(t *testing.T) {
	env := newHandlerTestEnv(t)
	env.p.resetNotifyPollInterval = time.Hour
	env.p.startSubscriptionLevelResetNotificationWorker()
	env.p.beginShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := env.p.waitForSubscriptionLevelResetNotificationWorker(ctx); err != nil {
		t.Fatalf("notification worker did not stop: %v", err)
	}
}

func TestUpdateUserWithoutSystemMarkerPreservesCreditsOnLevelChange(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "manual-level-change", levelResetTestCredits())

	// This represents the ordinary administrator path: even an explicitly
	// subscription-shaped Level edit/recharge, without the payment-worker
	// source marker or order ref, must retain the existing buckets.
	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":25,"PlanType":"subscription","Level":2,"SubscriptionUnitCredit":25,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual level/recharge update: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 2 {
		t.Fatalf("level = %d, want 2", updated.Level)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 125) {
		t.Fatalf("manual update removed subscription balance: %.6f", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 50) {
		t.Fatalf("manual update PAYG balance = %.6f, want 50", got)
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestUpdateUserManualLevelThenSameSystemLevelKeepsCredits(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "manual-then-system-same-level", levelResetTestCredits())

	// A legitimate administrator edit is deliberately outside the marker path.
	// It changes the persisted Level and grants subscription credit without
	// deleting the existing buckets.
	manual := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":25,"PlanType":"subscription","Level":2,"SubscriptionUnitCredit":25,"SubscriptionDurationDays":31}`)
	if manual.Code != http.StatusOK {
		t.Fatalf("manual level change: got %d %s", manual.Code, manual.Body.String())
	}

	// The subsequent paid fulfillment targets the already-persisted Level 2.
	// Because there is no Level transition at fulfillment time, the new rule
	// must preserve both old buckets and must not emit a reset alert.
	marked := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":2,"ReferralOrderRef":"ORDER-MANUAL-SAME-LEVEL","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if marked.Code != http.StatusOK || isDuplicateRechargeResponse(marked) {
		t.Fatalf("marked same-level fulfillment: got %d %s", marked.Code, marked.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 205) {
		t.Fatalf("same-level fulfillment subscription balance = %.6f, want 205", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 50) {
		t.Fatalf("same-level fulfillment PAYG balance = %.6f, want 50", got)
	}
	assertCriticalEmailCount(t, env, 0)

	var ledger models.RechargeLedger
	if err := env.db.Where("order_ref = ?", "ORDER-MANUAL-SAME-LEVEL").First(&ledger).Error; err != nil {
		t.Fatalf("load same-level ledger after manual edit: %v", err)
	}
	var outboxCount int64
	if err := env.db.Model(&models.NotificationOutbox{}).
		Where("event_type = ? AND event_key = ?", models.NotificationEventTypeSubscriptionLevelReset,
			fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-MANUAL-SAME-LEVEL")).
		Count(&outboxCount).Error; err != nil {
		t.Fatalf("count same-level notification outbox: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("same-level fulfillment created %d notification outbox rows", outboxCount)
	}
}

func TestUpdateUserSystemSubscriptionSameLevelDoesNotResetOrAlert(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "same-level-subscription", levelResetTestCredits())

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":80,"PlanType":"subscription","Level":1,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-SAME-LEVEL","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-level fulfillment: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 50) {
		t.Fatalf("same-level fulfillment removed PAYG balance: %.6f", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 180) {
		t.Fatalf("same-level subscription balance = %.6f, want 180", got)
	}
	assertCriticalEmailCount(t, env, 0)

	var ledger models.RechargeLedger
	if err := env.db.Where("order_ref = ?", "ORDER-SAME-LEVEL").First(&ledger).Error; err != nil {
		t.Fatalf("load same-level ledger: %v", err)
	}
	var outboxCount int64
	if err := env.db.Model(&models.NotificationOutbox{}).
		Where("event_type = ? AND event_key = ?", models.NotificationEventTypeSubscriptionLevelReset,
			fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-SAME-LEVEL")).
		Count(&outboxCount).Error; err != nil {
		t.Fatalf("count same-level notification outbox: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("same-level fulfillment created %d notification outbox rows", outboxCount)
	}
}

func TestUpdateUserSystemSubscriptionUpgradeFundingTypeResetsCredits(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "funding-type-upgrade", levelResetTestCredits())

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":90,"FundingType":"subscription","Level":2,"ExpectedCurrentLevel":1,"Days":31,"ReferralOrderRef":"ORDER-UPGRADE-1","FulfillmentSource":"system_subscription"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscription upgrade fulfillment: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 90) {
		t.Fatalf("upgrade balance = %.6f, want 90", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 0) {
		t.Fatalf("upgrade retained PAYG balance %.6f", got)
	}
	waitForCompletedLevelResetOutbox(
		t,
		env,
		fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-UPGRADE-1"),
	)
	assertCriticalEmailCount(t, env, 1)
}

func TestUpdateUserSystemSubscriptionDowngradeResetsAllCredits(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "system-level-downgrade", levelResetTestCredits())
	child.Level = 3
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("persist high-Level test user: %v", err)
	}
	env.cacheUser(child)

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":70,"PlanType":"subscription","Level":1,"ExpectedCurrentLevel":3,"ReferralOrderRef":"ORDER-DOWNGRADE-1","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":70,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK || isDuplicateRechargeResponse(rec) {
		t.Fatalf("subscription downgrade fulfillment: got %d %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if updated.Level != 1 {
		t.Fatalf("downgrade Level = %d, want 1", updated.Level)
	}
	if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 70) {
		t.Fatalf("downgrade balance = %.6f, want only the new 70 credit", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 0) {
		t.Fatalf("downgrade retained PAYG balance %.6f", got)
	}

	outbox := waitForCompletedLevelResetOutbox(
		t,
		env,
		fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-DOWNGRADE-1"),
	)
	var event subscriptionLevelResetEvent
	if err := json.Unmarshal([]byte(outbox.Payload), &event); err != nil {
		t.Fatalf("decode downgrade notification event: %v", err)
	}
	if event.OldLevel != 3 || event.NewLevel != 1 ||
		!floatEquals(event.BeforeTotal, 150) || !floatEquals(event.AfterTotal, 70) {
		t.Fatalf("unexpected downgrade event: %#v", event)
	}
	assertCriticalEmailCount(t, env, 1)
}

func TestUpdateUserRefundRestoreWithoutMarkerDoesNotResetCredits(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "refund-restore-policy", levelResetTestCredits())

	// Refund/restore may carry a business order reference, but it deliberately
	// has no system fulfillment marker and therefore cannot clear old credits.
	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":90,"PlanType":"subscription","Level":2,"ReferralOrderRef":"refund-restore-plan:REF-1","SubscriptionUnitCredit":90,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("refund restore policy update: got %d %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 50) {
		t.Fatalf("refund restore removed PAYG balance: %.6f", got)
	}
	if got := models.CalculateFundingBalance(updated.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 190) {
		t.Fatalf("refund restore subscription balance = %.6f, want 190", got)
	}
	assertCriticalEmailCount(t, env, 0)
}

func TestUpdateUserSystemSubscriptionRejectsInvalidLevelAndManualCorrection(t *testing.T) {
	t.Run("zero level", func(t *testing.T) {
		env := newHandlerTestEnv(t)
		conf.XAIMail = "ops@example.com"
		root := cacheRootForAuthenticatedUpdate(t, env)
		child := newLevelResetTestChild(t, env, root, "invalid-system-level", levelResetTestCredits())

		rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":80,"PlanType":"subscription","Level":0,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-INVALID-LEVEL","FulfillmentSource":"system_subscription"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("zero-level fulfillment status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		updated := env.mustGetUser(t, child.ID)
		if got := models.CalculateBalance(updated.CreditBalance); !floatEquals(got, 150) {
			t.Fatalf("zero-level rejection changed balance to %.2f", got)
		}
		assertCriticalEmailCount(t, env, 0)
	})

	t.Run("manual correction fields", func(t *testing.T) {
		env := newHandlerTestEnv(t)
		conf.XAIMail = "ops@example.com"
		root := cacheRootForAuthenticatedUpdate(t, env)
		child := newLevelResetTestChild(t, env, root, "invalid-system-correction", levelResetTestCredits())

		rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":1,"CreditUsed":1,"ReferralOrderRef":"ORDER-INVALID-CORRECTION","FulfillmentSource":"system_subscription"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("mixed correction fulfillment status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		updated := env.mustGetUser(t, child.ID)
		if updated.Level != 1 || !floatEquals(models.CalculateBalance(updated.CreditBalance), 150) {
			t.Fatalf("mixed correction rejection changed user: level=%d balance=%.2f", updated.Level, models.CalculateBalance(updated.CreditBalance))
		}
		assertCriticalEmailCount(t, env, 0)
	})
}

func TestParseSystemSubscriptionFulfillmentIsStrict(t *testing.T) {
	root := &models.User{ID: 1, DNA: "."}
	if ok, err := parseSystemSubscriptionFulfillment(map[string]interface{}{}, root); err != nil || ok {
		t.Fatalf("missing marker: ok=%v err=%v", ok, err)
	}
	for _, value := range []interface{}{" system_subscription", "system_subscription ", "manual", 3.0, nil} {
		if ok, err := parseSystemSubscriptionFulfillment(map[string]interface{}{"FulfillmentSource": value}, root); err == nil || ok {
			t.Fatalf("marker value %v: ok=%v err=%v, want strict rejection", value, ok, err)
		}
	}
	if ok, err := parseSystemSubscriptionFulfillment(map[string]interface{}{"FulfillmentSource": systemSubscriptionFulfillmentSource}, &models.User{ID: 2, DNA: ".1."}); err == nil || ok {
		t.Fatalf("non-root marker: ok=%v err=%v, want rejection", ok, err)
	}
	if level, provided, err := parseExplicitSubscriptionLevel(map[string]interface{}{"Level": 2.0}); err != nil || !provided || level != 2 {
		t.Fatalf("valid explicit level: level=%d provided=%v err=%v", level, provided, err)
	}
	if _, _, err := parseExplicitSubscriptionLevel(map[string]interface{}{"Level": 2.5}); err == nil {
		t.Fatal("fractional explicit level should be rejected")
	}
	if err := rejectSystemSubscriptionSensitiveUpdates(map[string]interface{}{"CreditUsed": 1.0}); err == nil {
		t.Fatal("CreditUsed must not be combined with a system fulfillment marker")
	}
	if err := rejectSystemSubscriptionSensitiveUpdates(map[string]interface{}{"XCredit": "bucket"}); err == nil {
		t.Fatal("XCredit must not be combined with a system fulfillment marker")
	}
	if err := rejectSystemSubscriptionSensitiveUpdates(map[string]interface{}{"CreditGranted": 80.0}); err != nil {
		t.Fatalf("ordinary fulfillment fields were rejected: %v", err)
	}
	expectedUpdates := map[string]interface{}{"ExpectedCurrentLevel": 2.0}
	if level, provided, err := parseExpectedCurrentLevel(expectedUpdates); err != nil || !provided || level != 2 {
		t.Fatalf("valid expected current level: level=%d provided=%v err=%v", level, provided, err)
	}
	if _, remains := expectedUpdates["ExpectedCurrentLevel"]; remains {
		t.Fatal("ExpectedCurrentLevel must be consumed before generic user updates")
	}
	for _, invalid := range []map[string]interface{}{
		{"expectedcurrentlevel": 2.0},
		{"ExpectedCurrentLevel": 2.5},
		{"ExpectedCurrentLevel": -1.0},
		{"ExpectedCurrentLevel": "2"},
	} {
		if _, _, err := parseExpectedCurrentLevel(invalid); err == nil {
			t.Fatalf("invalid ExpectedCurrentLevel unexpectedly accepted: %#v", invalid)
		}
	}
}

func TestSystemSubscriptionLegacyWithoutExpectedLevelStillResetsAtomically(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "system-level-missing-cas", levelResetTestCredits())

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ReferralOrderRef":"ORDER-MISSING-LEVEL-CAS","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK || isDuplicateRechargeResponse(rec) {
		t.Fatalf("legacy marker without ExpectedCurrentLevel: got %d %q, want first-apply 200", rec.Code, rec.Body.String())
	}

	persisted := env.mustGetUser(t, child.ID)
	if persisted.Level != 2 || !floatEquals(models.CalculateBalance(persisted.CreditBalance), 80) {
		t.Fatalf("legacy fulfillment did not atomically reset to the new plan: %#v", persisted)
	}
	if got := models.CalculateFundingBalance(persisted.CreditBalance, models.FundingSourcePayg); !floatEquals(got, 0) {
		t.Fatalf("legacy fulfillment retained PAYG balance %.6f", got)
	}
	var ledgerCount int64
	if err := env.db.Model(&models.RechargeLedger{}).
		Where("order_ref = ?", "ORDER-MISSING-LEVEL-CAS").
		Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count recharge ledger: %v", err)
	}
	if ledgerCount != 1 {
		t.Fatalf("legacy fulfillment committed %d recharge ledger rows, want 1", ledgerCount)
	}
	waitForCompletedLevelResetOutbox(
		t,
		env,
		fmt.Sprintf("subscription-level-reset:%d:%s", child.ID, "ORDER-MISSING-LEVEL-CAS"),
	)
	assertCriticalEmailCount(t, env, 1)
}

func TestSystemSubscriptionExpectedCurrentLevelFailsAtomically(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "system-level-cas", levelResetTestCredits())
	beforeLevel := child.Level
	beforeBalance := models.CalculateBalance(child.CreditBalance)

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":2,"ExpectedCurrentLevel":9,"ReferralOrderRef":"ORDER-LEVEL-CAS-1","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale Level precondition status = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	persisted := env.mustGetUser(t, child.ID)
	if persisted.Level != beforeLevel || !floatEquals(models.CalculateBalance(persisted.CreditBalance), beforeBalance) {
		t.Fatalf(
			"stale precondition mutated user: before level=%d balance=%.2f after level=%d balance=%.2f",
			beforeLevel,
			beforeBalance,
			persisted.Level,
			models.CalculateBalance(persisted.CreditBalance),
		)
	}
	var ledgerCount int64
	if err := env.db.Model(&models.RechargeLedger{}).
		Where("order_ref = ?", "ORDER-LEVEL-CAS-1").
		Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count recharge ledger: %v", err)
	}
	if ledgerCount != 0 {
		t.Fatalf("stale precondition committed %d recharge ledger rows", ledgerCount)
	}
	assertNoLevelResetOutbox(t, env)
	assertCriticalEmailCount(t, env, 0)
}

func TestSystemSubscriptionUsesCommittedLevelAcrossHandlerInstances(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "ops@example.com"
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := newLevelResetTestChild(t, env, root, "system-level-committed-cas", levelResetTestCredits())

	// Model the payment worker's GET-before-PUT window. This handler retains the
	// Level 1 snapshot while a separate administrator handler commits Level 2.
	// SQLite cannot exercise PostgreSQL FOR UPDATE semantics directly, but two
	// independent handler caches verify that the transaction compares the
	// committed database row rather than the payment handler's stale snapshot.
	admin := newRechargePeerHandler(env)
	cacheRechargePeerUser(admin, root)
	cacheRechargePeerUser(admin, child)
	adminUpdate := performConcurrentRecharge(admin, root.SecretKey, child.ID, `{"Level":2}`)
	if adminUpdate.Code != http.StatusOK {
		t.Fatalf("administrator Level update: got %d %s", adminUpdate.Code, adminUpdate.Body.String())
	}
	staleCached, ok := env.p.userCache.Load(child.ID)
	staleCachedUser, validCachedUser := staleCached.(*models.User)
	if !ok || !validCachedUser || staleCachedUser.Level != 1 {
		t.Fatalf("payment handler did not retain the intended stale Level 1 snapshot: %#v", staleCached)
	}
	beforeFulfillment := cloneUserState(env.mustGetUser(t, child.ID))
	if beforeFulfillment.Level != 2 {
		t.Fatalf("committed administrator Level = %d, want 2", beforeFulfillment.Level)
	}

	rec := env.performUpdate(t, root.SecretKey, child.ID,
		`{"CreditGranted":80,"PlanType":"subscription","Level":3,"ExpectedCurrentLevel":1,"ReferralOrderRef":"ORDER-COMMITTED-LEVEL-CAS","FulfillmentSource":"system_subscription","SubscriptionUnitCredit":80,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("fulfillment after committed Level change: got %d, want 409: %s", rec.Code, rec.Body.String())
	}
	persisted := env.mustGetUser(t, child.ID)
	if persisted.Level != 2 || !reflect.DeepEqual(persisted.CreditBalance, beforeFulfillment.CreditBalance) {
		t.Fatalf("stale fulfillment changed committed administrator state: before=%#v after=%#v", beforeFulfillment, persisted)
	}
	var ledgerCount int64
	if err := env.db.Model(&models.RechargeLedger{}).
		Where("order_ref = ?", "ORDER-COMMITTED-LEVEL-CAS").
		Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count recharge ledger: %v", err)
	}
	if ledgerCount != 0 {
		t.Fatalf("stale fulfillment committed %d recharge ledger rows", ledgerCount)
	}
	assertNoLevelResetOutbox(t, env)
	assertCriticalEmailCount(t, env, 0)
}
