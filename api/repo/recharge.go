package repo

import (
	"fmt"

	"xsi/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ClaimRechargeInTx inserts the durable order record in the caller's balance
// transaction. A concurrent insert for the same order waits for the winning
// transaction and then returns its committed record. If the winner rolls back,
// the waiting transaction can insert and continue normally.
func (u *User) ClaimRechargeInTx(tx *gorm.DB, entry *models.RechargeLedger) (*models.RechargeLedger, bool, error) {
	if tx == nil {
		return nil, false, fmt.Errorf("transaction cannot be nil")
	}
	if entry == nil || entry.OrderRef == "" || entry.ParentUserID == 0 || entry.TargetUserID == 0 || entry.RequestHash == "" {
		return nil, false, fmt.Errorf("invalid recharge ledger entry")
	}

	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "order_ref"}},
		DoNothing: true,
	}).Create(entry)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 1 {
		return entry, true, nil
	}

	var existing models.RechargeLedger
	if err := tx.Where("order_ref = ?", entry.OrderRef).First(&existing).Error; err != nil {
		return nil, false, err
	}
	return &existing, false, nil
}
