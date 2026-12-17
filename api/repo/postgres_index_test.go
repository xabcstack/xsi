package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"xsi/models"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestPostgresConcurrentIndexSQL(t *testing.T) {
	type expectedIndex struct {
		table         string
		method        string
		keyDefinition string
		createSQL     string
	}
	want := map[string]expectedIndex{
		"idx_users_updated_at": {
			table:         "users",
			method:        "btree",
			keyDefinition: "updated_at",
			createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_updated_at ON users (updated_at)",
		},
		"idx_keys_partial_key": {
			table:         "keys",
			method:        "btree",
			keyDefinition: "partial_key",
			createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_keys_partial_key ON keys (partial_key)",
		},
		"idx_users_dna_pattern": {
			table:         "users",
			method:        "btree",
			keyDefinition: "dna text_pattern_ops",
			createSQL:     "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_dna_pattern ON users (dna text_pattern_ops)",
		},
	}

	if len(postgresConcurrentIndexes) != len(want) {
		t.Fatalf("concurrent index count = %d, want %d", len(postgresConcurrentIndexes), len(want))
	}
	for _, index := range postgresConcurrentIndexes {
		expected, ok := want[index.name]
		if !ok {
			t.Fatalf("unexpected concurrent index %q", index.name)
		}
		if index.table != expected.table ||
			index.method != expected.method ||
			index.keyDefinition != expected.keyDefinition {
			t.Errorf(
				"metadata for %s = table:%q method:%q key:%q, want table:%q method:%q key:%q",
				index.name,
				index.table,
				index.method,
				index.keyDefinition,
				expected.table,
				expected.method,
				expected.keyDefinition,
			)
		}
		if index.createSQL != expected.createSQL {
			t.Errorf("create SQL for %s = %q, want %q", index.name, index.createSQL, expected.createSQL)
		}
		wantDrop := `DROP INDEX CONCURRENTLY IF EXISTS "public"."` + index.name + `"`
		if got := postgresConcurrentIndexDropSQL("public", index.name); got != wantDrop {
			t.Errorf("drop SQL for %s = %q, want %q", index.name, got, wantDrop)
		}
	}
	if got := postgresConcurrentIndexDropSQL(`tenant"blue`, `index"name`); got !=
		`DROP INDEX CONCURRENTLY IF EXISTS "tenant""blue"."index""name"` {
		t.Fatalf("quoted drop SQL = %q", got)
	}

	if !strings.Contains(concurrentIndexMetadataSQL, "indisvalid") ||
		!strings.Contains(concurrentIndexMetadataSQL, "pg_get_indexdef") ||
		!strings.Contains(concurrentIndexMetadataSQL, "i.indrelid = target_table.oid") ||
		!strings.Contains(concurrentIndexMetadataSQL, "index_rel.relnamespace = target_table.relnamespace") {
		t.Fatalf("metadata query must validate index state and definition: %q", concurrentIndexMetadataSQL)
	}
	if concurrentIndexTryLockSQL != "SELECT pg_try_advisory_lock($1)" {
		t.Fatalf("migration lock must be non-blocking, got %q", concurrentIndexTryLockSQL)
	}
}

func TestPlanPostgresConcurrentIndex(t *testing.T) {
	index := postgresConcurrentIndexes[2]
	matching := concurrentIndexMetadata{
		valid:           true,
		onExpectedTable: true,
		indexSchema:     "public",
		method:          "btree",
		keyColumns:      1,
		totalColumns:    1,
		keyDefinition:   `"dna" pg_catalog.text_pattern_ops`,
	}

	tests := []struct {
		name     string
		metadata *concurrentIndexMetadata
		want     concurrentIndexAction
	}{
		{name: "missing", metadata: nil, want: concurrentIndexCreate},
		{name: "same name only in another schema", metadata: nil, want: concurrentIndexCreate},
		{name: "valid match", metadata: cloneIndexMetadata(matching), want: concurrentIndexKeep},
		{name: "invalid", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.valid = false }), want: concurrentIndexRebuild},
		{name: "same schema name bound to wrong table", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.onExpectedTable = false }), want: concurrentIndexRebuild},
		{name: "missing pattern opclass", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.keyDefinition = "dna" }), want: concurrentIndexRebuild},
		{name: "wrong key", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.keyDefinition = "updated_at" }), want: concurrentIndexRebuild},
		{name: "wrong method", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.method = "hash" }), want: concurrentIndexRebuild},
		{name: "extra included column", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.totalColumns = 2 }), want: concurrentIndexRebuild},
		{name: "unique", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.unique = true }), want: concurrentIndexRebuild},
		{name: "exclusion", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.exclusion = true }), want: concurrentIndexRebuild},
		{name: "partial", metadata: mutateIndexMetadata(matching, func(m *concurrentIndexMetadata) { m.partial = true }), want: concurrentIndexRebuild},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := planPostgresConcurrentIndex(index, tt.metadata); got != tt.want {
				t.Fatalf("action = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestInspectPostgresConcurrentIndexBindsResolvedTable(t *testing.T) {
	index := postgresConcurrentIndexes[0]
	conn := &fakeConcurrentIndexConnection{
		queryRow: func(_ context.Context, query string, args ...any) rowScanner {
			if query != concurrentIndexMetadataSQL {
				t.Errorf("query = %q, want metadata query", query)
			}
			if len(args) != 2 || args[0] != index.name || args[1] != index.table {
				t.Errorf("metadata args = %#v, want index name and resolved table", args)
			}
			return fakeRow{values: []any{
				true,
				true,
				"public",
				"btree",
				1,
				1,
				false,
				false,
				false,
				"updated_at",
			}}
		},
	}

	metadata, err := inspectPostgresConcurrentIndex(context.Background(), conn, index)
	if err != nil {
		t.Fatalf("inspect index: %v", err)
	}
	if action := planPostgresConcurrentIndex(index, metadata); action != concurrentIndexKeep {
		t.Fatalf("action = %d, want keep", action)
	}
}

func TestEnsurePostgresConcurrentIndexDoesNotDropAnotherSchemaName(t *testing.T) {
	index := postgresConcurrentIndexes[0]
	var executed []string
	conn := &fakeConcurrentIndexConnection{
		queryRow: func(_ context.Context, query string, _ ...any) rowScanner {
			if query != concurrentIndexMetadataSQL {
				t.Errorf("query = %q, want metadata query", query)
			}
			// The metadata query filters by the target table's namespace. An index
			// with the same name only in another schema therefore produces no row.
			return fakeRow{err: sql.ErrNoRows}
		},
		exec: func(_ context.Context, query string, _ ...any) (sql.Result, error) {
			executed = append(executed, query)
			return nil, nil
		},
	}

	if err := ensurePostgresConcurrentIndex(context.Background(), conn, index); err != nil {
		t.Fatalf("ensure index: %v", err)
	}
	if len(executed) != 1 || executed[0] != index.createSQL {
		t.Fatalf("executed SQL = %#v, want only target-schema CREATE", executed)
	}
}

func TestEnsurePostgresConcurrentIndexUsesSchemaQualifiedDrop(t *testing.T) {
	index := postgresConcurrentIndexes[2]
	var executed []string
	conn := &fakeConcurrentIndexConnection{
		queryRow: func(_ context.Context, _ string, _ ...any) rowScanner {
			return fakeRow{values: []any{
				false, // INVALID builds must be rebuilt even if their definition matches.
				true,
				`tenant"blue`,
				"btree",
				1,
				1,
				false,
				false,
				false,
				"dna text_pattern_ops",
			}}
		},
		exec: func(_ context.Context, query string, _ ...any) (sql.Result, error) {
			executed = append(executed, query)
			return nil, nil
		},
	}

	if err := ensurePostgresConcurrentIndex(context.Background(), conn, index); err != nil {
		t.Fatalf("ensure index: %v", err)
	}
	want := []string{
		`DROP INDEX CONCURRENTLY IF EXISTS "tenant""blue"."idx_users_dna_pattern"`,
		index.createSQL,
	}
	if len(executed) != len(want) {
		t.Fatalf("executed SQL = %#v, want %#v", executed, want)
	}
	for i := range want {
		if executed[i] != want[i] {
			t.Fatalf("executed SQL = %#v, want %#v", executed, want)
		}
	}
}

func TestTryPostgresConcurrentIndexMigrationLock(t *testing.T) {
	t.Run("not acquired skips without error", func(t *testing.T) {
		conn := &fakeConcurrentIndexConnection{
			queryRow: func(_ context.Context, query string, args ...any) rowScanner {
				if query != concurrentIndexTryLockSQL {
					t.Errorf("query = %q, want %q", query, concurrentIndexTryLockSQL)
				}
				if len(args) != 1 || args[0] != concurrentIndexMigrationLockID {
					t.Errorf("lock args = %#v", args)
				}
				return fakeRow{values: []any{false}}
			},
		}
		locked, err := tryPostgresConcurrentIndexMigrationLock(context.Background(), conn)
		if err != nil {
			t.Fatalf("try lock: %v", err)
		}
		if locked {
			t.Fatal("lock unexpectedly acquired")
		}
	})

	t.Run("deadline is returned", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer cancel()
		<-ctx.Done()

		conn := &fakeConcurrentIndexConnection{
			queryRow: func(ctx context.Context, _ string, _ ...any) rowScanner {
				return fakeRow{err: ctx.Err()}
			},
		}
		_, err := tryPostgresConcurrentIndexMigrationLock(ctx, conn)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context deadline exceeded", err)
		}
	})
}

func TestConcurrentIndexMigrationTimeoutsAreBounded(t *testing.T) {
	if concurrentIndexMigrationTimeout <= 0 {
		t.Fatalf("migration timeout must be positive: %s", concurrentIndexMigrationTimeout)
	}
	if concurrentIndexLockTimeout <= 0 ||
		concurrentIndexLockTimeout >= concurrentIndexMigrationTimeout {
		t.Fatalf(
			"lock timeout must be positive and shorter than migration timeout: lock=%s migration=%s",
			concurrentIndexLockTimeout,
			concurrentIndexMigrationTimeout,
		)
	}
	if concurrentIndexUnlockTimeout <= 0 ||
		concurrentIndexUnlockTimeout >= concurrentIndexMigrationTimeout {
		t.Fatalf(
			"unlock timeout must be positive and shorter than migration timeout: unlock=%s migration=%s",
			concurrentIndexUnlockTimeout,
			concurrentIndexMigrationTimeout,
		)
	}

	unlockCtx, unlockCancel := newConcurrentIndexUnlockContext()
	defer unlockCancel()
	if err := unlockCtx.Err(); err != nil {
		t.Fatalf("fresh unlock context is already invalid: %v", err)
	}
	deadline, ok := unlockCtx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > concurrentIndexUnlockTimeout {
		t.Fatalf("unlock context has an invalid deadline: deadline=%v present=%v", deadline, ok)
	}
}

func TestLargeTableConcurrentIndexesAreNotDeclaredToGORM(t *testing.T) {
	tests := []struct {
		name      string
		model     any
		indexName string
	}{
		{name: "user updated at", model: &models.User{}, indexName: "idx_users_updated_at"},
		{name: "key partial key", model: &models.Key{}, indexName: "idx_keys_partial_key"},
		{name: "user dna pattern", model: &models.User{}, indexName: "idx_users_dna_pattern"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed := parseModelSchema(t, tt.model)
			if index := parsed.LookIndex(tt.indexName); index != nil {
				t.Fatalf("%s is declared in a GORM tag and would be created non-concurrently", tt.indexName)
			}
		})
	}
}

func TestRechargeLedgerUniqueIndexRemainsManagedByGORM(t *testing.T) {
	parsed := parseModelSchema(t, &models.RechargeLedger{})
	index := parsed.LookIndex("uk_recharge_ledgers_order_ref")
	if index == nil {
		t.Fatal("missing recharge ledger order_ref unique index")
	}
	if index.Class != "UNIQUE" {
		t.Fatalf("recharge ledger order_ref index class = %q, want UNIQUE", index.Class)
	}
}

func TestRechargeLedgerRemainsNotificationAgnostic(t *testing.T) {
	parsed := parseModelSchema(t, &models.RechargeLedger{})
	for _, required := range []string{
		"ID", "OrderRef", "ParentUserID", "TargetUserID", "CreditGranted", "RequestHash", "CreatedAt",
	} {
		if parsed.LookUpField(required) == nil {
			t.Fatalf("minimal recharge ledger is missing %s", required)
		}
	}
	for _, forbidden := range []string{
		"SubscriptionLevelResetEvent",
		"SubscriptionLevelResetNotifyRequiredAt",
		"SubscriptionLevelResetNotifyNextAttemptAt",
		"SubscriptionLevelResetNotifyEnqueuedAt",
		"SubscriptionLevelResetNotifyLeaseUntil",
		"SubscriptionLevelResetNotifyLeaseToken",
		"SubscriptionLevelResetNotifyAttempts",
		"SubscriptionLevelResetNotifyLastError",
	} {
		if parsed.LookUpField(forbidden) != nil {
			t.Fatalf("recharge ledger unexpectedly contains notification field %s", forbidden)
		}
	}
}

func TestNotificationOutboxIndexesRemainManagedByGORM(t *testing.T) {
	parsed := parseModelSchema(t, &models.NotificationOutbox{})
	unique := parsed.LookIndex("uk_notification_outbox_type_event_key")
	if unique == nil || unique.Class != "UNIQUE" {
		t.Fatalf("notification event key index = %#v, want UNIQUE", unique)
	}
	if len(unique.Fields) != 2 || unique.Fields[0].Name != "EventType" || unique.Fields[1].Name != "EventKey" {
		t.Fatalf("notification event key fields = %#v", unique.Fields)
	}
	pending := parsed.LookIndex("idx_notification_outbox_pending_due")
	if pending == nil {
		t.Fatal("missing notification outbox pending index")
	}
	if len(pending.Fields) != 3 || pending.Fields[0].Name != "EventType" ||
		pending.Fields[1].Name != "NextAttemptAt" || pending.Fields[2].Name != "ID" {
		t.Fatalf("notification pending index fields = %#v", pending.Fields)
	}
	if got := normalizePostgresIndexKeyDefinition(pending.Where); got !=
		"enqueued_at IS NULL AND next_attempt_at IS NOT NULL" {
		t.Fatalf("notification pending predicate = %q", pending.Where)
	}
}

func TestConcurrentIndexMigrationSkipsNonPostgresDialect(t *testing.T) {
	db, err := gorm.Open(
		sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"),
		&gorm.Config{},
	)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := ensurePostgresConcurrentIndexes(db); err != nil {
		t.Fatalf("non-PostgreSQL dialect should be skipped: %v", err)
	}
}

func parseModelSchema(t *testing.T, model any) *schema.Schema {
	t.Helper()
	parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("parse model schema: %v", err)
	}
	return parsed
}

func cloneIndexMetadata(metadata concurrentIndexMetadata) *concurrentIndexMetadata {
	return &metadata
}

func mutateIndexMetadata(
	metadata concurrentIndexMetadata,
	mutate func(*concurrentIndexMetadata),
) *concurrentIndexMetadata {
	mutate(&metadata)
	return &metadata
}

type fakeConcurrentIndexConnection struct {
	queryRow func(context.Context, string, ...any) rowScanner
	exec     func(context.Context, string, ...any) (sql.Result, error)
}

func (f *fakeConcurrentIndexConnection) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	if f.exec != nil {
		return f.exec(ctx, query, args...)
	}
	return nil, errors.New("unexpected ExecContext")
}

func (f *fakeConcurrentIndexConnection) QueryRowContext(
	ctx context.Context,
	query string,
	args ...any,
) rowScanner {
	return f.queryRow(ctx, query, args...)
}

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(r.values))
	}
	for i, value := range r.values {
		switch target := dest[i].(type) {
		case *bool:
			*target = value.(bool)
		case *int:
			*target = value.(int)
		case *string:
			*target = value.(string)
		default:
			return fmt.Errorf("unsupported scan destination %T", dest[i])
		}
	}
	return nil
}
