package repo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"
	"xsi/internal/xcrypto"
	"xsi/internal/xstring"
	"xsi/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type PostgreSQL struct {
	db   *gorm.DB
	User *User
	Key  *Key
}

// Large-table indexes are deliberately absent from the GORM model tags. GORM
// creates tagged indexes with a regular CREATE INDEX during AutoMigrate, which
// can block writes while an existing users/keys table is scanned.
type concurrentIndexSpec struct {
	name          string
	table         string
	method        string
	keyDefinition string
	createSQL     string
}

var postgresConcurrentIndexes = []concurrentIndexSpec{
	{
		name:          "idx_users_updated_at",
		table:         "users",
		method:        "btree",
		keyDefinition: "updated_at",
		createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_updated_at ON users (updated_at)",
	},
	{
		name:          "idx_keys_partial_key",
		table:         "keys",
		method:        "btree",
		keyDefinition: "partial_key",
		createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_keys_partial_key ON keys (partial_key)",
	},
	{
		name:          "idx_users_dna_pattern",
		table:         "users",
		method:        "btree",
		keyDefinition: "dna text_pattern_ops",
		createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_dna_pattern ON users (dna text_pattern_ops)",
	},
}

const (
	// 0x594149494e445831 spells "YAIINDX1". A session advisory lock prevents
	// concurrent application startups from running the same non-transactional
	// DDL. Contenders do not wait: the instance holding the lock owns this pass.
	concurrentIndexMigrationLockID int64 = 0x594149494e445831

	// A concurrent build may legitimately take minutes on an existing table,
	// but application startup must never wait forever. Cancellation can leave an
	// INVALID index, which the next migration pass detects and repairs.
	concurrentIndexMigrationTimeout = 30 * time.Minute
	concurrentIndexLockTimeout      = 5 * time.Second
	concurrentIndexUnlockTimeout    = 5 * time.Second

	concurrentIndexTryLockSQL  = "SELECT pg_try_advisory_lock($1)"
	concurrentIndexUnlockSQL   = "SELECT pg_advisory_unlock($1)"
	concurrentIndexMetadataSQL = `
WITH target_table AS (
	SELECT table_rel.oid, table_rel.relnamespace
	FROM pg_catalog.pg_class AS table_rel
	WHERE table_rel.oid = to_regclass($2)
)
SELECT i.indisvalid,
       i.indrelid = target_table.oid,
       index_namespace.nspname,
       access_method.amname,
       i.indnkeyatts,
       i.indnatts,
       i.indisunique,
       i.indisexclusion,
       i.indpred IS NOT NULL,
       pg_catalog.pg_get_indexdef(i.indexrelid, 1, false)
FROM target_table
	JOIN pg_catalog.pg_class AS index_rel
		ON index_rel.relnamespace = target_table.relnamespace
		AND index_rel.relname = $1
	JOIN pg_catalog.pg_namespace AS index_namespace
		ON index_namespace.oid = index_rel.relnamespace
	JOIN pg_catalog.pg_index AS i ON i.indexrelid = index_rel.oid
	JOIN pg_catalog.pg_am AS access_method ON access_method.oid = index_rel.relam
`
)

type concurrentIndexMetadata struct {
	valid           bool
	onExpectedTable bool
	indexSchema     string
	method          string
	keyColumns      int
	totalColumns    int
	unique          bool
	exclusion       bool
	partial         bool
	keyDefinition   string
}

type concurrentIndexAction uint8

const (
	concurrentIndexKeep concurrentIndexAction = iota
	concurrentIndexCreate
	concurrentIndexRebuild
)

type rowScanner interface {
	Scan(dest ...any) error
}

type concurrentIndexConnection interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) rowScanner
}

type sqlConcurrentIndexConnection struct {
	*sql.Conn
}

func (c sqlConcurrentIndexConnection) QueryRowContext(
	ctx context.Context,
	query string,
	args ...any,
) rowScanner {
	return c.Conn.QueryRowContext(ctx, query, args...)
}

// NewPostgreSQL 创建PostgreSQL数据库
func NewPostgreSQL(dsn string, users []models.User) (*PostgreSQL, error) {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		PrepareStmt: true,
		Logger:      logger.Default.LogMode(logger.Silent),
	})

	if err != nil {
		return nil, err
	}

	repo := PostgreSQL{
		db:   db,
		User: newUser(db),
		Key:  newKey(db),
	}

	if err := repo.AutoMigrate(); err != nil {
		return nil, err
	}
	if err := repo.initializeUsers(users); err != nil {
		if conn, connErr := db.DB(); connErr == nil {
			_ = conn.Close()
		}
		return nil, err
	}
	return &repo, nil
}

// Signup and account ancestry both use ID 1 as the parent of top-level users.
// Validate before the first insert, including when INIT_USERS was omitted.
func (repo *PostgreSQL) initializeUsers(users []models.User) error {
	var first models.User
	err := repo.db.Select("id", "name", "oid", "dna").First(&first).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if len(users) == 0 || users[0].Name != "root" {
			return errors.New("empty database: set root as the first INIT_USERS entry")
		}
	case err != nil:
		return fmt.Errorf("check root account: %w", err)
	case first.ID != 1 || first.OID != 1 || first.DNA != "." || first.Name != "root":
		return errors.New("invalid account hierarchy: expected root at ID 1 with OID 1 and DNA '.'")
	}
	for i, user := range users {
		if err := syncUser(repo, &user); err != nil {
			return fmt.Errorf("initialize INIT_USERS entry %d: %w", i+1, err)
		}
	}
	return nil
}

// INIT_USERS seeds missing accounts. A restart must never replace credentials.
func syncUser(repo *PostgreSQL, user *models.User) error {
	_, err := repo.User.GetByName(user.Name)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrUserNotFound) {
		return fmt.Errorf("look up account: %w", err)
	}
	if !xstring.IsValidKey(user.SecretKey, "sk-Xvs") {
		return errors.New("expected a 51-character sk-Xvs key")
	}
	user.EncryptionKey, err = xcrypto.Encrypt(xcrypto.GenerateEncryptionKey(), user.SecretKey)
	if err != nil {
		return fmt.Errorf("encrypt account key: %w", err)
	}
	user.PublicKey = xcrypto.GenerateKey("pk-Xvs", 32)
	user.CreditBalance = models.CreditBalance{getInitialCredit()}
	user.ChargeAmount = 99999999999999999999
	user.UserLimit = 99999999999999999
	user.HardLimit = 99999999999999999999
	user.SoftLimit = user.HardLimit
	user.DailyLimit = user.HardLimit
	user.Gear = 1
	user.Tier = 10
	user.Alias = user.Name
	user.BillingEmail = user.Email
	if user.Name == "root" {
		user.DNA = "."
	} else {
		user.DNA = ".1."
	}
	if user.Name == "root" {
		// An empty table can have a non-empty sequence after a restore.
		err = repo.db.Transaction(func(tx *gorm.DB) error {
			if err := repo.User.AddInTx(tx, user); err != nil {
				return err
			}
			if user.ID != 1 {
				return errors.New("expected root ID 1: check the users ID sequence before retrying")
			}
			return nil
		})
	} else {
		err = repo.User.Add(user)
	}
	if err != nil {
		// A second instance may have created this account after our lookup.
		if _, lookupErr := repo.User.GetByName(user.Name); lookupErr == nil {
			return nil
		}
		return fmt.Errorf("create account: %w", err)
	}
	return nil
}

// getInitialCredit 获取初始信用额度
func getInitialCredit() models.Credit {
	return models.Credit{
		Amount:    99999999999999999999,
		Balance:   99999999999999999999,
		Reference: "InitialFunding from system",
		GrantedAt: time.Now(),
		ExpiresAt: time.Now().AddDate(360, 0, 0),
	}
}

// AutoMigrate 创建用户表
func (r *PostgreSQL) AutoMigrate() error {
	if err := r.db.AutoMigrate(
		&models.User{},
		&models.Key{},
		&models.RechargeLedger{},
		&models.NotificationOutbox{},
	); err != nil {
		return err
	}

	return ensurePostgresConcurrentIndexes(r.db)
}

// ensurePostgresConcurrentIndexes creates indexes added to existing, potentially
// large tables without taking the write-blocking lock used by CREATE INDEX.
// CREATE INDEX CONCURRENTLY must run outside a transaction, so this intentionally
// uses one dedicated database/sql connection rather than a GORM transaction.
func ensurePostgresConcurrentIndexes(db *gorm.DB) (retErr error) {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return nil
	}

	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("get database handle for concurrent indexes: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), concurrentIndexMigrationTimeout)
	defer cancel()

	lockCtx, lockCancel := context.WithTimeout(ctx, concurrentIndexLockTimeout)
	defer lockCancel()

	conn, err := sqlDB.Conn(lockCtx)
	if err != nil {
		return fmt.Errorf("get dedicated connection for concurrent indexes: %w", err)
	}
	defer conn.Close()
	indexConn := sqlConcurrentIndexConnection{Conn: conn}

	locked, err := tryPostgresConcurrentIndexMigrationLock(lockCtx, indexConn)
	lockCancel()
	if err != nil {
		return err
	}
	if !locked {
		// Another application instance owns this migration pass. The indexes are
		// performance optimizations, so this instance can safely finish startup.
		return nil
	}
	defer func() {
		unlockCtx, unlockCancel := newConcurrentIndexUnlockContext()
		defer unlockCancel()

		unlocked, unlockErr := unlockPostgresConcurrentIndexMigration(unlockCtx, indexConn)
		if unlockErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("unlock concurrent index migration: %w", unlockErr))
		} else if !unlocked {
			retErr = errors.Join(retErr, errors.New("unlock concurrent index migration: lock was not held"))
		}
		if unlockErr != nil || !unlocked {
			// Returning a connection with an unknown session-lock state to the pool
			// could permanently suppress future migrations. ErrBadConn makes
			// database/sql discard the physical connection and PostgreSQL releases
			// all of its session locks.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()

	for _, index := range postgresConcurrentIndexes {
		if err := ensurePostgresConcurrentIndex(ctx, indexConn, index); err != nil {
			return err
		}
	}
	return nil
}

func newConcurrentIndexUnlockContext() (context.Context, context.CancelFunc) {
	// The migration context may already have expired while PostgreSQL was
	// cancelling a long-running build. Unlock gets its own short, bounded window.
	return context.WithTimeout(context.Background(), concurrentIndexUnlockTimeout)
}

func tryPostgresConcurrentIndexMigrationLock(
	ctx context.Context,
	conn concurrentIndexConnection,
) (bool, error) {
	var locked bool
	if err := conn.QueryRowContext(
		ctx,
		concurrentIndexTryLockSQL,
		concurrentIndexMigrationLockID,
	).Scan(&locked); err != nil {
		return false, fmt.Errorf("try lock concurrent index migration: %w", err)
	}
	return locked, nil
}

func unlockPostgresConcurrentIndexMigration(
	ctx context.Context,
	conn concurrentIndexConnection,
) (bool, error) {
	var unlocked bool
	err := conn.QueryRowContext(
		ctx,
		concurrentIndexUnlockSQL,
		concurrentIndexMigrationLockID,
	).Scan(&unlocked)
	return unlocked, err
}

func ensurePostgresConcurrentIndex(
	ctx context.Context,
	conn concurrentIndexConnection,
	index concurrentIndexSpec,
) error {
	metadata, err := inspectPostgresConcurrentIndex(ctx, conn, index)
	if err != nil {
		return err
	}

	switch planPostgresConcurrentIndex(index, metadata) {
	case concurrentIndexKeep:
		return nil
	case concurrentIndexRebuild:
		// This covers both an interrupted INVALID build and a valid index whose
		// same name points at the wrong table, key, method, or operator class.
		dropSQL := postgresConcurrentIndexDropSQL(metadata.indexSchema, index.name)
		if _, err := conn.ExecContext(ctx, dropSQL); err != nil {
			return fmt.Errorf("drop mismatched PostgreSQL index %s: %w", index.name, err)
		}
	case concurrentIndexCreate:
		// No existing index needs removal.
	default:
		return fmt.Errorf("plan PostgreSQL index %s: unknown action", index.name)
	}

	if _, err := conn.ExecContext(ctx, index.createSQL); err != nil {
		return fmt.Errorf("create PostgreSQL index %s concurrently: %w", index.name, err)
	}
	return nil
}

func inspectPostgresConcurrentIndex(
	ctx context.Context,
	conn concurrentIndexConnection,
	index concurrentIndexSpec,
) (*concurrentIndexMetadata, error) {
	metadata := &concurrentIndexMetadata{}
	err := conn.QueryRowContext(ctx, concurrentIndexMetadataSQL, index.name, index.table).Scan(
		&metadata.valid,
		&metadata.onExpectedTable,
		&metadata.indexSchema,
		&metadata.method,
		&metadata.keyColumns,
		&metadata.totalColumns,
		&metadata.unique,
		&metadata.exclusion,
		&metadata.partial,
		&metadata.keyDefinition,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect PostgreSQL index %s: %w", index.name, err)
	}
	return metadata, nil
}

func planPostgresConcurrentIndex(
	index concurrentIndexSpec,
	metadata *concurrentIndexMetadata,
) concurrentIndexAction {
	if metadata == nil {
		return concurrentIndexCreate
	}
	if postgresConcurrentIndexMatches(index, *metadata) {
		return concurrentIndexKeep
	}
	return concurrentIndexRebuild
}

func postgresConcurrentIndexMatches(
	index concurrentIndexSpec,
	metadata concurrentIndexMetadata,
) bool {
	return metadata.valid &&
		metadata.onExpectedTable &&
		metadata.method == index.method &&
		metadata.keyColumns == 1 &&
		metadata.totalColumns == 1 &&
		!metadata.unique &&
		!metadata.exclusion &&
		!metadata.partial &&
		normalizePostgresIndexKeyDefinition(metadata.keyDefinition) == index.keyDefinition
}

func normalizePostgresIndexKeyDefinition(definition string) string {
	definition = strings.ReplaceAll(definition, `"`, "")
	definition = strings.ReplaceAll(definition, "pg_catalog.", "")
	return strings.Join(strings.Fields(definition), " ")
}

func postgresConcurrentIndexDropSQL(schema, name string) string {
	return "DROP INDEX CONCURRENTLY IF EXISTS " +
		quotePostgresIdentifier(schema) + "." + quotePostgresIdentifier(name)
}

func quotePostgresIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}
