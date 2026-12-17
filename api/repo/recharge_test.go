package repo

import (
	"errors"
	"testing"

	"xsi/models"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newRechargeRepositoryTestDB(t *testing.T) (*gorm.DB, *User) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&models.RechargeLedger{}, &models.NotificationOutbox{}); err != nil {
		t.Fatalf("migrate recharge ledger: %v", err)
	}
	return db, NewUserRepository(db)
}

func testRechargeLedger(orderRef, requestHash string) *models.RechargeLedger {
	return &models.RechargeLedger{
		OrderRef:      orderRef,
		ParentUserID:  1,
		TargetUserID:  2,
		CreditGranted: 50,
		RequestHash:   requestHash,
	}
}

func TestClaimRechargeInTxReturnsCommittedWinner(t *testing.T) {
	db, users := newRechargeRepositoryTestDB(t)
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, claimed, err := users.ClaimRechargeInTx(tx, testRechargeLedger("ORDER-1", "hash-1"))
		if err != nil {
			return err
		}
		if !claimed {
			t.Fatal("first transaction did not claim order")
		}
		return nil
	}); err != nil {
		t.Fatalf("first transaction: %v", err)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		existing, claimed, err := users.ClaimRechargeInTx(tx, testRechargeLedger("ORDER-1", "hash-2"))
		if err != nil {
			return err
		}
		if claimed {
			t.Fatal("duplicate transaction unexpectedly claimed order")
		}
		if existing.RequestHash != "hash-1" {
			t.Fatalf("existing request hash = %q, want hash-1", existing.RequestHash)
		}
		return nil
	}); err != nil {
		t.Fatalf("duplicate transaction: %v", err)
	}
}

func TestClaimRechargeInTxRollsBackWithBalanceTransaction(t *testing.T) {
	db, users := newRechargeRepositoryTestDB(t)
	errRollback := errors.New("force rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		_, claimed, claimErr := users.ClaimRechargeInTx(tx, testRechargeLedger("ORDER-ROLLBACK", "hash-1"))
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			t.Fatal("first transaction did not claim order")
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction error = %v, want rollback sentinel", err)
	}

	var count int64
	if err := db.Model(&models.RechargeLedger{}).Where("order_ref = ?", "ORDER-ROLLBACK").Count(&count).Error; err != nil {
		t.Fatalf("count rolled-back ledger: %v", err)
	}
	if count != 0 {
		t.Fatalf("rolled-back transaction left %d ledger rows", count)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, claimed, claimErr := users.ClaimRechargeInTx(tx, testRechargeLedger("ORDER-ROLLBACK", "hash-2"))
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			t.Fatal("retry could not claim rolled-back order")
		}
		return nil
	}); err != nil {
		t.Fatalf("retry transaction: %v", err)
	}
}
