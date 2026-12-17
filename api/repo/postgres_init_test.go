package repo

import (
	"errors"
	"strings"
	"testing"

	"xsi/internal/xcrypto"
	"xsi/models"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newBootstrapStore(t *testing.T) *PostgreSQL {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	return &PostgreSQL{db: db, User: newUser(db)}
}

func TestSyncUserOnlySeedsMissingAccounts(t *testing.T) {
	store := newBootstrapStore(t)
	db := store.db
	key := xcrypto.GenerateKey("sk-Xvs")
	root := models.User{Name: "root", Email: "admin@example.test", SecretKey: key}

	// With a missing table, a failed lookup must stop before the insert path.
	if err := syncUser(store, &root); err == nil || root.SecretKey != key {
		t.Fatal("lookup failure was ignored or triggered an insert")
	}
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatal(err)
	}
	invalid := root
	invalid.SecretKey = "CHANGE_ME_ROOT_KEY"
	if err := syncUser(store, &invalid); err == nil || strings.Contains(err.Error(), invalid.SecretKey) {
		t.Fatal("invalid initial key was accepted or disclosed")
	}
	if err := syncUser(store, &root); err != nil {
		t.Fatal(err)
	}
	if root.ID != 1 || root.OID != 1 || root.DNA != "." {
		t.Fatal("incorrect initial root account")
	}
	restart := models.User{Name: "root", Email: "changed@example.test", SecretKey: xcrypto.GenerateKey("sk-Xvs")}
	if err := syncUser(store, &restart); err != nil {
		t.Fatal(err)
	}
	existing, err := store.User.GetUserByKey(key)
	if err != nil || existing.ID != root.ID || existing.Email != root.Email {
		t.Fatal("restart replaced original account credentials")
	}
	conflict := models.User{Name: "demo", Email: root.Email, SecretKey: xcrypto.GenerateKey("sk-Xvs")}
	if err := syncUser(store, &conflict); err == nil {
		t.Fatal("duplicate email did not fail initialization")
	}
	if _, err := store.User.GetByName("demo"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected no partial account, got %v", err)
	}
}

func TestInitialAccountsRequireRootBeforeOtherUsers(t *testing.T) {
	store := newBootstrapStore(t)
	if err := store.db.AutoMigrate(&models.User{}); err != nil {
		t.Fatal(err)
	}
	root := models.User{Name: "root", Email: "root@example.org", SecretKey: xcrypto.GenerateKey("sk-Xvs")}
	other := models.User{Name: "other", Email: "other@example.org", SecretKey: xcrypto.GenerateKey("sk-Xvs")}
	for _, entries := range [][]models.User{nil, {other}, {other, root}} {
		if err := store.initializeUsers(entries); err == nil {
			t.Fatal("accepted a missing or misplaced root")
		}
		if _, err := store.User.Get(1); !errors.Is(err, ErrUserNotFound) {
			t.Fatal("unexpected account before root")
		}
	}
	if err := store.initializeUsers([]models.User{root, other}); err != nil {
		t.Fatal(err)
	}
	if err := store.initializeUsers(nil); err != nil {
		t.Fatalf("restart without initial credentials: %v", err)
	}
	if err := store.initializeUsers([]models.User{other}); err != nil {
		t.Fatalf("restart with an existing account: %v", err)
	}
	if err := store.db.Model(&models.User{}).Where("id = ?", 1).Update("dna", ".1.").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.initializeUsers(nil); err == nil {
		t.Fatal("accepted a corrupt root")
	}
}

func TestRootWithWrongSequenceIsRolledBack(t *testing.T) {
	store := newBootstrapStore(t)
	if err := store.db.AutoMigrate(&models.User{}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("INSERT INTO sqlite_sequence(name, seq) VALUES ('users', 7)").Error; err != nil {
		t.Fatal(err)
	}
	err := store.initializeUsers([]models.User{{Name: "root", Email: "admin@example.org", SecretKey: xcrypto.GenerateKey("sk-Xvs")}})
	if err == nil || !strings.Contains(err.Error(), "sequence") {
		t.Fatalf("expected sequence error, got %v", err)
	}
	if _, err := store.User.GetByName("root"); !errors.Is(err, ErrUserNotFound) {
		t.Fatal("root inserted at wrong ID")
	}
}
