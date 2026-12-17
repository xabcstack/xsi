package models

import "time"

const NotificationEventTypeSubscriptionLevelReset = "subscription_level_reset"

// NotificationOutbox is a generic transactional hand-off from PostgreSQL to
// an external notification queue. Business mutations insert an immutable
// payload in the same transaction; workers only update delivery state.
type NotificationOutbox struct {
	ID            uint64     `gorm:"primaryKey;index:idx_notification_outbox_pending_due,priority:3,where:enqueued_at IS NULL AND next_attempt_at IS NOT NULL"`
	EventKey      string     `gorm:"size:512;not null;uniqueIndex:uk_notification_outbox_type_event_key,priority:2"`
	EventType     string     `gorm:"size:64;not null;uniqueIndex:uk_notification_outbox_type_event_key,priority:1;index:idx_notification_outbox_pending_due,priority:1,where:enqueued_at IS NULL AND next_attempt_at IS NOT NULL"`
	Payload       string     `gorm:"type:jsonb;not null" json:"-"`
	NextAttemptAt *time.Time `gorm:"index:idx_notification_outbox_pending_due,priority:2,where:enqueued_at IS NULL AND next_attempt_at IS NOT NULL" json:"-"`
	EnqueuedAt    *time.Time `json:"-"`
	LeaseUntil    *time.Time `json:"-"`
	LeaseToken    string     `gorm:"size:64;not null;default:''" json:"-"`
	Attempts      uint64     `gorm:"not null;default:0" json:"-"`
	LastError     string     `gorm:"type:text;not null;default:''" json:"-"`
	CreatedAt     time.Time  `gorm:"not null;default:CURRENT_TIMESTAMP"`
}

func (NotificationOutbox) TableName() string {
	return "notification_outbox"
}
