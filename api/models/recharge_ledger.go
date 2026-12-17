package models

import "time"

// RechargeLedger is the durable idempotency record for a balance mutation
// carrying ReferralOrderRef. OrderRef is globally unique across actors and
// targets; callers operating multiple gateways must namespace their business
// references. The row is committed in the same transaction as the balances.
//
// User IDs are intentionally not foreign keys: deleting an account must not
// erase the financial idempotency history and make an old order reusable.
type RechargeLedger struct {
	ID            uint64    `gorm:"primaryKey"`
	OrderRef      string    `gorm:"size:255;not null;uniqueIndex:uk_recharge_ledgers_order_ref"`
	ParentUserID  uint      `gorm:"not null;index:idx_recharge_ledgers_parent_user_id"`
	TargetUserID  uint      `gorm:"not null;index:idx_recharge_ledgers_target_user_id"`
	CreditGranted float64   `gorm:"not null"`
	RequestHash   string    `gorm:"size:64;not null"`
	CreatedAt     time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
}
