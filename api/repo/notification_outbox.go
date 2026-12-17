package repo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"xsi/models"

	"gorm.io/gorm"
)

var ErrNotificationOutboxLeaseLost = errors.New("notification outbox lease lost")

const notificationOutboxCandidateLimit = 32

// CreateNotificationOutboxInTx inserts an immutable notification payload in
// the caller's business transaction. PostgreSQL receives an explicit jsonb
// cast so a bookkeeping write cannot fail because of driver parameter typing.
func (u *User) CreateNotificationOutboxInTx(tx *gorm.DB, entry *models.NotificationOutbox) error {
	if tx == nil {
		return fmt.Errorf("transaction cannot be nil")
	}
	if entry == nil || entry.ID != 0 || strings.TrimSpace(entry.EventKey) == "" ||
		strings.TrimSpace(entry.EventType) == "" || !json.Valid([]byte(entry.Payload)) ||
		entry.NextAttemptAt == nil || entry.EnqueuedAt != nil || entry.LeaseUntil != nil ||
		entry.LeaseToken != "" || entry.Attempts != 0 || entry.LastError != "" {
		return fmt.Errorf("invalid notification outbox entry")
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}

	if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		var created struct {
			ID uint64
		}
		result := tx.Raw(
			`INSERT INTO notification_outbox (
				event_key, event_type, payload, next_attempt_at, enqueued_at,
				lease_until, lease_token, attempts, last_error, created_at
			) VALUES (?, ?, CAST(? AS jsonb), ?, ?, ?, ?, ?, ?, ?)
			RETURNING id`,
			entry.EventKey,
			entry.EventType,
			entry.Payload,
			entry.NextAttemptAt,
			entry.EnqueuedAt,
			entry.LeaseUntil,
			entry.LeaseToken,
			entry.Attempts,
			entry.LastError,
			entry.CreatedAt,
		).Scan(&created)
		if result.Error != nil {
			return fmt.Errorf("create notification outbox entry: %w", result.Error)
		}
		if result.RowsAffected != 1 || created.ID == 0 {
			return fmt.Errorf("create notification outbox entry: no row returned")
		}
		entry.ID = created.ID
		return nil
	}

	if err := tx.Create(entry).Error; err != nil {
		return fmt.Errorf("create notification outbox entry: %w", err)
	}
	return nil
}

// ClaimNotificationOutbox atomically leases one due row of the requested
// event type. Expired leases are reclaimable after a process crash.
func (u *User) ClaimNotificationOutbox(
	ctx context.Context,
	eventType string,
	now time.Time,
	leaseDuration time.Duration,
) (*models.NotificationOutbox, error) {
	if u == nil || u.db == nil {
		return nil, fmt.Errorf("user repository is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return nil, fmt.Errorf("notification event type is required")
	}
	if leaseDuration <= 0 {
		return nil, fmt.Errorf("notification lease duration must be positive")
	}
	now = now.UTC()
	if u.db.Dialector != nil && u.db.Dialector.Name() == "postgres" {
		return u.claimNotificationOutboxPostgres(ctx, eventType, now, leaseDuration)
	}

	query := u.db.WithContext(ctx).
		Model(&models.NotificationOutbox{}).
		Where("event_type = ?", eventType).
		Where("enqueued_at IS NULL").
		Where("next_attempt_at IS NOT NULL AND next_attempt_at <= ?", now).
		Where("lease_until IS NULL OR lease_until <= ?", now)

	var candidateIDs []uint64
	if err := query.
		Order("next_attempt_at ASC").
		Order("id ASC").
		Limit(notificationOutboxCandidateLimit).
		Pluck("id", &candidateIDs).Error; err != nil {
		return nil, fmt.Errorf("find due notification outbox entry: %w", err)
	}

	for _, id := range candidateIDs {
		token, err := newNotificationOutboxLeaseToken()
		if err != nil {
			return nil, err
		}
		leaseUntil := now.Add(leaseDuration)
		result := u.db.WithContext(ctx).
			Model(&models.NotificationOutbox{}).
			Where("id = ? AND event_type = ?", id, eventType).
			Where("enqueued_at IS NULL").
			Where("next_attempt_at IS NOT NULL AND next_attempt_at <= ?", now).
			Where("lease_until IS NULL OR lease_until <= ?", now).
			Updates(map[string]interface{}{
				"lease_token": token,
				"lease_until": leaseUntil,
				"attempts":    gorm.Expr("attempts + 1"),
			})
		if result.Error != nil {
			return nil, fmt.Errorf("claim notification outbox entry: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			continue
		}

		var claimed models.NotificationOutbox
		if err := u.db.WithContext(ctx).
			Where("id = ? AND lease_token = ?", id, token).
			First(&claimed).Error; err != nil {
			return nil, fmt.Errorf("load claimed notification outbox entry: %w", err)
		}
		return &claimed, nil
	}

	return nil, nil
}

// PostgreSQL can select and update one due row atomically. SKIP LOCKED keeps
// multiple instances from contending for the same backlog prefix; the lease
// token remains the completion CAS after the statement releases its row lock.
func (u *User) claimNotificationOutboxPostgres(
	ctx context.Context,
	eventType string,
	now time.Time,
	leaseDuration time.Duration,
) (*models.NotificationOutbox, error) {
	token, err := newNotificationOutboxLeaseToken()
	if err != nil {
		return nil, err
	}
	leaseUntil := now.Add(leaseDuration)
	var claimed models.NotificationOutbox
	result := u.db.WithContext(ctx).Raw(
		`WITH candidate AS (
			SELECT id
			FROM notification_outbox
			WHERE event_type = ?
			  AND enqueued_at IS NULL
			  AND next_attempt_at IS NOT NULL
			  AND next_attempt_at <= ?
			  AND (lease_until IS NULL OR lease_until <= ?)
			ORDER BY next_attempt_at ASC, id ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		UPDATE notification_outbox AS outbox
		SET lease_token = ?,
			lease_until = ?,
			attempts = outbox.attempts + 1
		FROM candidate
		WHERE outbox.id = candidate.id
		RETURNING outbox.*`,
		eventType,
		now,
		now,
		token,
		leaseUntil,
	).Scan(&claimed)
	if result.Error != nil {
		return nil, fmt.Errorf("claim notification outbox entry: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &claimed, nil
}

// MarkNotificationOutboxEnqueued completes a claimed row. Both a newly
// enqueued notification and an idempotent queue dedupe are successful.
func (u *User) MarkNotificationOutboxEnqueued(
	ctx context.Context,
	outboxID uint64,
	leaseToken string,
	enqueuedAt time.Time,
) error {
	if u == nil || u.db == nil {
		return fmt.Errorf("user repository is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if outboxID == 0 || strings.TrimSpace(leaseToken) == "" {
		return fmt.Errorf("invalid notification outbox lease")
	}
	result := u.db.WithContext(ctx).
		Model(&models.NotificationOutbox{}).
		Where("id = ? AND lease_token = ?", outboxID, leaseToken).
		Where("enqueued_at IS NULL").
		Updates(map[string]interface{}{
			"enqueued_at":     enqueuedAt.UTC(),
			"next_attempt_at": nil,
			"lease_until":     nil,
			"lease_token":     "",
			"last_error":      "",
		})
	if result.Error != nil {
		return fmt.Errorf("complete notification outbox entry: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return ErrNotificationOutboxLeaseLost
	}
	return nil
}

// RetryNotificationOutbox releases a failed claim and records its next
// durable retry. There is intentionally no terminal state for mandatory
// administrative alerts.
func (u *User) RetryNotificationOutbox(
	ctx context.Context,
	outboxID uint64,
	leaseToken string,
	nextAttemptAt time.Time,
	cause error,
) error {
	if u == nil || u.db == nil {
		return fmt.Errorf("user repository is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if outboxID == 0 || strings.TrimSpace(leaseToken) == "" {
		return fmt.Errorf("invalid notification outbox lease")
	}
	lastError := "notification enqueue failed"
	if cause != nil {
		lastError = cause.Error()
	}
	lastError = truncateNotificationOutboxError(lastError, 4000)
	result := u.db.WithContext(ctx).
		Model(&models.NotificationOutbox{}).
		Where("id = ? AND lease_token = ?", outboxID, leaseToken).
		Where("enqueued_at IS NULL").
		Updates(map[string]interface{}{
			"next_attempt_at": nextAttemptAt.UTC(),
			"lease_until":     nil,
			"lease_token":     "",
			"last_error":      lastError,
		})
	if result.Error != nil {
		return fmt.Errorf("schedule notification outbox retry: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return ErrNotificationOutboxLeaseLost
	}
	return nil
}

func newNotificationOutboxLeaseToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate notification outbox lease token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func truncateNotificationOutboxError(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}
