package repo

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/models"

	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func testNotificationOutbox(eventKey string, dueAt time.Time) *models.NotificationOutbox {
	return &models.NotificationOutbox{
		EventKey:      eventKey,
		EventType:     models.NotificationEventTypeSubscriptionLevelReset,
		Payload:       `{"EventKey":"` + eventKey + `"}`,
		NextAttemptAt: &dueAt,
		CreatedAt:     dueAt,
	}
}

func createNotificationOutbox(t *testing.T, dbUser *User, entry *models.NotificationOutbox) {
	t.Helper()
	if err := dbUser.db.Transaction(func(tx *gorm.DB) error {
		return dbUser.CreateNotificationOutboxInTx(tx, entry)
	}); err != nil {
		t.Fatalf("create notification outbox: %v", err)
	}
}

func TestPostgresNotificationOutboxClaimSkipsLockedRow(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("YAI_RESET_OUTBOX_TEST_DSN"))
	if dsn == "" {
		t.Skip("requires a dedicated PostgreSQL database named yai_reset_outbox_test")
	}
	if !strings.Contains(dsn, "/yai_reset_outbox_test") &&
		!strings.Contains(dsn, "dbname=yai_reset_outbox_test") {
		t.Fatal("YAI_RESET_OUTBOX_TEST_DSN must target the dedicated yai_reset_outbox_test database")
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{PrepareStmt: true})
	if err != nil {
		t.Fatalf("open PostgreSQL outbox test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get PostgreSQL handle: %v", err)
	}
	sqlDB.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&models.NotificationOutbox{}); err != nil {
		t.Fatalf("migrate notification outbox: %v", err)
	}

	prefix := "subscription-level-reset:OUTBOX-SKIP-LOCKED-" +
		time.Now().UTC().Format("20060102150405.000000000")
	t.Cleanup(func() {
		_ = db.Where("event_key LIKE ?", prefix+"%").Delete(&models.NotificationOutbox{}).Error
	})
	now := time.Now().UTC().Truncate(time.Millisecond)
	dueAt := now.Add(-time.Second)
	users := NewUserRepository(db)
	for _, suffix := range []string{"A", "B"} {
		createNotificationOutbox(t, users, testNotificationOutbox(prefix+suffix, dueAt))
	}

	lockTx := db.Begin()
	if lockTx.Error != nil {
		t.Fatalf("begin row-lock transaction: %v", lockTx.Error)
	}
	defer lockTx.Rollback()
	var firstID uint64
	if err := lockTx.Raw(
		"SELECT id FROM notification_outbox WHERE event_key = ? FOR UPDATE",
		prefix+"A",
	).Scan(&firstID).Error; err != nil {
		t.Fatalf("lock first due row: %v", err)
	}
	if firstID == 0 {
		t.Fatal("first fixture row was not locked")
	}

	claimed, err := users.ClaimNotificationOutbox(
		context.Background(),
		models.NotificationEventTypeSubscriptionLevelReset,
		now,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("claim while first row is locked: %v", err)
	}
	if claimed == nil || claimed.EventKey != prefix+"B" {
		t.Fatalf("SKIP LOCKED claim = %#v, want second row", claimed)
	}
}

type legacyRechargeLedgerWithResetEvent struct {
	ID                          uint64    `gorm:"primaryKey"`
	OrderRef                    string    `gorm:"size:255;not null;uniqueIndex:uk_recharge_ledgers_order_ref"`
	ParentUserID                uint      `gorm:"not null;index:idx_recharge_ledgers_parent_user_id"`
	TargetUserID                uint      `gorm:"not null;index:idx_recharge_ledgers_target_user_id"`
	CreditGranted               float64   `gorm:"not null"`
	RequestHash                 string    `gorm:"size:64;not null"`
	SubscriptionLevelResetEvent string    `gorm:"type:jsonb;not null;default:'{}'"`
	CreatedAt                   time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
}

func (legacyRechargeLedgerWithResetEvent) TableName() string {
	return "recharge_ledgers"
}

func TestNotificationOutboxAutoMigrationDoesNotReplayHistoricalLedgerEvents(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open migration database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get migration database: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&legacyRechargeLedgerWithResetEvent{}); err != nil {
		t.Fatalf("create legacy recharge ledger schema: %v", err)
	}
	legacy := &legacyRechargeLedgerWithResetEvent{
		OrderRef:                    "LEGACY-AFTER-MIGRATION",
		ParentUserID:                1,
		TargetUserID:                2,
		CreditGranted:               80,
		RequestHash:                 "legacy-migration-hash",
		SubscriptionLevelResetEvent: `{"EventKey":"possibly-already-sent"}`,
	}
	if err := db.Create(legacy).Error; err != nil {
		t.Fatalf("create legacy event: %v", err)
	}
	if err := db.AutoMigrate(&models.RechargeLedger{}, &models.NotificationOutbox{}); err != nil {
		t.Fatalf("migrate current ledger and notification outbox: %v", err)
	}
	if err := db.AutoMigrate(&models.RechargeLedger{}, &models.NotificationOutbox{}); err != nil {
		t.Fatalf("repeat current ledger and notification outbox migration: %v", err)
	}
	if !db.Migrator().HasColumn(&legacyRechargeLedgerWithResetEvent{}, "SubscriptionLevelResetEvent") {
		t.Fatal("AutoMigrate dropped the legacy reset event column")
	}
	var preserved legacyRechargeLedgerWithResetEvent
	if err := db.First(&preserved, legacy.ID).Error; err != nil {
		t.Fatalf("load preserved legacy ledger: %v", err)
	}
	if preserved.ID != legacy.ID || preserved.OrderRef != legacy.OrderRef ||
		preserved.ParentUserID != legacy.ParentUserID ||
		preserved.TargetUserID != legacy.TargetUserID || preserved.CreditGranted != legacy.CreditGranted ||
		preserved.RequestHash != legacy.RequestHash ||
		preserved.SubscriptionLevelResetEvent != legacy.SubscriptionLevelResetEvent ||
		!preserved.CreatedAt.Equal(legacy.CreatedAt) {
		t.Fatalf("legacy ledger changed during migration: before=%#v after=%#v", legacy, preserved)
	}

	var outboxCount int64
	if err := db.Model(&models.NotificationOutbox{}).Count(&outboxCount).Error; err != nil {
		t.Fatalf("count migrated outbox rows: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("historical ledger events produced %d outbox rows, want 0", outboxCount)
	}
	var ledgerCount int64
	if err := db.Model(&legacyRechargeLedgerWithResetEvent{}).Count(&ledgerCount).Error; err != nil {
		t.Fatalf("count preserved legacy ledger rows: %v", err)
	}
	if ledgerCount != 1 {
		t.Fatalf("legacy ledger row count = %d, want 1", ledgerCount)
	}
}

func TestCreateNotificationOutboxRollsBackWithBusinessTransaction(t *testing.T) {
	db, users := newRechargeRepositoryTestDB(t)
	dueAt := time.Now().UTC()
	wantErr := errors.New("rollback business mutation")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := users.CreateNotificationOutboxInTx(
			tx,
			testNotificationOutbox("subscription-level-reset:ROLLBACK", dueAt),
		); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("transaction error = %v, want rollback marker", err)
	}
	var count int64
	if err := db.Model(&models.NotificationOutbox{}).Count(&count).Error; err != nil {
		t.Fatalf("count rolled-back outbox rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("rolled-back transaction left %d outbox rows", count)
	}
}

func TestCreateNotificationOutboxRejectsNonInitialDeliveryState(t *testing.T) {
	_, users := newRechargeRepositoryTestDB(t)
	dueAt := time.Now().UTC()
	tests := map[string]func(*models.NotificationOutbox){
		"preassigned id":   func(entry *models.NotificationOutbox) { entry.ID = 42 },
		"already enqueued": func(entry *models.NotificationOutbox) { entry.EnqueuedAt = &dueAt },
		"leased":           func(entry *models.NotificationOutbox) { entry.LeaseUntil = &dueAt },
		"lease token":      func(entry *models.NotificationOutbox) { entry.LeaseToken = "preclaimed" },
		"attempted":        func(entry *models.NotificationOutbox) { entry.Attempts = 1 },
		"last error":       func(entry *models.NotificationOutbox) { entry.LastError = "preexisting" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			entry := testNotificationOutbox("subscription-level-reset:INVALID-"+name, dueAt)
			mutate(entry)
			err := users.db.Transaction(func(tx *gorm.DB) error {
				return users.CreateNotificationOutboxInTx(tx, entry)
			})
			if err == nil || !strings.Contains(err.Error(), "invalid notification outbox entry") {
				t.Fatalf("non-initial entry error = %v, want validation failure", err)
			}
		})
	}

	var count int64
	if err := users.db.Model(&models.NotificationOutbox{}).Count(&count).Error; err != nil {
		t.Fatalf("count rejected notification outbox entries: %v", err)
	}
	if count != 0 {
		t.Fatalf("non-initial validation persisted %d outbox rows", count)
	}
}

func TestNotificationOutboxClaimFiltersEventType(t *testing.T) {
	_, users := newRechargeRepositoryTestDB(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	other := testNotificationOutbox("other-event", now.Add(-time.Second))
	other.EventType = "other"
	createNotificationOutbox(t, users, other)

	claimed, err := users.ClaimNotificationOutbox(
		context.Background(),
		models.NotificationEventTypeSubscriptionLevelReset,
		now,
		time.Minute,
	)
	if err != nil {
		t.Fatalf("claim notification outbox: %v", err)
	}
	if claimed != nil {
		t.Fatalf("claimed another event type: %#v", claimed)
	}
}

func TestNotificationOutboxLeaseRecoveryAndCAS(t *testing.T) {
	_, users := newRechargeRepositoryTestDB(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	entry := testNotificationOutbox("subscription-level-reset:LEASE-RECOVERY", now.Add(-time.Second))
	createNotificationOutbox(t, users, entry)

	first, err := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset, now, time.Minute,
	)
	if err != nil || first == nil {
		t.Fatalf("first claim = %#v, err=%v", first, err)
	}
	if first.Attempts != 1 || first.LeaseToken == "" {
		t.Fatalf("unexpected first lease: %#v", first)
	}
	if duplicate, claimErr := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset,
		now.Add(30*time.Second), time.Minute,
	); claimErr != nil || duplicate != nil {
		t.Fatalf("active lease was reclaimed: claim=%#v err=%v", duplicate, claimErr)
	}

	second, err := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset,
		now.Add(61*time.Second), time.Minute,
	)
	if err != nil || second == nil {
		t.Fatalf("expired lease recovery = %#v, err=%v", second, err)
	}
	if second.Attempts != 2 || second.LeaseToken == first.LeaseToken {
		t.Fatalf("unexpected recovered lease: first=%#v second=%#v", first, second)
	}
	if err := users.MarkNotificationOutboxEnqueued(
		context.Background(), first.ID, first.LeaseToken, now,
	); !errors.Is(err, ErrNotificationOutboxLeaseLost) {
		t.Fatalf("stale lease completion error = %v, want lease lost", err)
	}

	nextRetry := now.Add(2 * time.Minute)
	if err := users.RetryNotificationOutbox(
		context.Background(), second.ID, second.LeaseToken, nextRetry,
		errors.New("redis unavailable"),
	); err != nil {
		t.Fatalf("schedule retry: %v", err)
	}
	if early, claimErr := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset,
		nextRetry.Add(-time.Millisecond), time.Minute,
	); claimErr != nil || early != nil {
		t.Fatalf("notification retried early: claim=%#v err=%v", early, claimErr)
	}
	third, err := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset,
		nextRetry, time.Minute,
	)
	if err != nil || third == nil {
		t.Fatalf("due retry claim = %#v, err=%v", third, err)
	}
	if err := users.MarkNotificationOutboxEnqueued(
		context.Background(), third.ID, third.LeaseToken, nextRetry,
	); err != nil {
		t.Fatalf("mark enqueued: %v", err)
	}
	if again, claimErr := users.ClaimNotificationOutbox(
		context.Background(), models.NotificationEventTypeSubscriptionLevelReset,
		nextRetry.Add(time.Hour), time.Minute,
	); claimErr != nil || again != nil {
		t.Fatalf("completed notification was reclaimed: claim=%#v err=%v", again, claimErr)
	}
}

func TestConcurrentNotificationOutboxClaimHasSingleWinner(t *testing.T) {
	_, users := newRechargeRepositoryTestDB(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	createNotificationOutbox(
		t,
		users,
		testNotificationOutbox("subscription-level-reset:CONCURRENT-CLAIM", now.Add(-time.Second)),
	)

	start := make(chan struct{})
	results := make(chan *models.NotificationOutbox, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			claim, err := users.ClaimNotificationOutbox(
				context.Background(),
				models.NotificationEventTypeSubscriptionLevelReset,
				now,
				time.Minute,
			)
			results <- claim
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent claim error: %v", err)
		}
	}
	winners := 0
	for claim := range results {
		if claim != nil {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent claim winners = %d, want 1", winners)
	}
}
