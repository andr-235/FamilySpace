//go:build integration

package integration

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/migrate"
)

// SQLSTATE-коды, которые обязаны приходить от ограничений PostgreSQL, а не от
// прикладной логики.
const (
	sqlStateNotNullViolation      = "23502"
	sqlStateForeignKeyViolation   = "23503"
	sqlStateUniqueViolation       = "23505"
	sqlStateCheckViolation        = "23514"
	expectedMigrationVersionCount = 11
	// expectedAppliedOnEmptySchema включает baseline-миграцию: goose считает
	// применёнными версии 1–10.
	expectedAppliedOnEmptySchema = 10
)

// expectedDomainTables — полный набор таблиц после миграций разделов 1–6:
// служебная таблица goose и двенадцать доменных таблиц.
var expectedDomainTables = []string{
	"accounts", "audit_events", "export_artifacts", "goose_db_version",
	"invitations", "memberships", "notifications", "ownership_transfers",
	"purge_objects", "recovery_codes", "recovery_grants", "sessions", "spaces",
}

// migratedSchema — изолированная временная схема с применёнными production-
// миграциями Core API.
type migratedSchema struct {
	testSchema
	conn *pgx.Conn
}

// newMigratedSchema создаёт временную схему fs_it_*, применяет к ней
// production-каталог миграций и открывает соединение с search_path этой схемы.
func newMigratedSchema(t *testing.T) migratedSchema {
	t.Helper()
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("production-миграции не применились к тестовой схеме: %s", sanitized(err, schema.dsn))
	}

	return migratedSchema{testSchema: schema, conn: connect(t, schema.dsn)}
}

// testContext ограничивает один тест по времени и отменяет контекст при
// завершении.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// querier объединяет *pgx.Conn и pgx.Tx для фикстур внутри транзакции.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// hashOf возвращает детерминированный 32-байтный хеш для тестовых фикстур.
// Реальные секреты в тестах не используются.
func hashOf(label string) []byte {
	sum := sha256.Sum256([]byte("familyspace-integration-test:" + label))
	return sum[:]
}

// expectViolation проверяет, что ошибка пришла от PostgreSQL с ожидаемым
// SQLSTATE и именем ограничения. Пустое имя ограничения допустимо только для
// NOT NULL, где PostgreSQL 18 формирует имя автоматически.
func expectViolation(t *testing.T, err error, code, constraint, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: операция не отклонена, ожидался SQLSTATE %s (%s)", label, code, constraint)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: ошибка не является ошибкой PostgreSQL: %v", label, err)
	}
	if pgErr.Code != code {
		t.Fatalf("%s: SQLSTATE %s (%s), ожидался %s (%s)", label, pgErr.Code, pgErr.Message, code, constraint)
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		t.Fatalf("%s: нарушено ограничение %q, ожидалось %q", label, pgErr.ConstraintName, constraint)
	}
}

// expectExecViolation выполняет оператор, который обязан быть отклонён
// ограничением PostgreSQL.
func expectExecViolation(t *testing.T, ctx context.Context, conn *pgx.Conn,
	label, code, constraint, sql string, args ...any) {
	t.Helper()
	_, err := conn.Exec(ctx, sql, args...)
	expectViolation(t, err, code, constraint, label)
}

// insertAccount создаёт активный аккаунт с фиктивным хешем пароля.
func insertAccount(t *testing.T, ctx context.Context, q querier, login string) string {
	t.Helper()
	var id string
	err := q.QueryRow(ctx, `
		INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
		VALUES ($1, $2, $3, now(), 'active')
		RETURNING id`,
		login, "Тестовое имя", hashOf("password:"+login),
	).Scan(&id)
	if err != nil {
		t.Fatalf("не удалось создать тестовый аккаунт %q: %v", login, err)
	}
	return id
}

// insertSpace создаёт пространство в допустимом состоянии с корректными
// временными полями.
func insertSpace(t *testing.T, ctx context.Context, q querier, state string) string {
	t.Helper()
	var id string
	var err error
	switch state {
	case "purging":
		err = q.QueryRow(ctx,
			`INSERT INTO spaces (state, purge_started_at) VALUES ('purging', now()) RETURNING id`).Scan(&id)
	case "purged":
		err = q.QueryRow(ctx,
			`INSERT INTO spaces (state, purge_started_at, purged_at) VALUES ('purged', now(), now()) RETURNING id`).Scan(&id)
	default:
		err = q.QueryRow(ctx,
			`INSERT INTO spaces (state) VALUES ($1) RETURNING id`, state).Scan(&id)
	}
	if err != nil {
		t.Fatalf("не удалось создать тестовое пространство в состоянии %q: %v", state, err)
	}
	return id
}

// insertActiveMembership создаёт действующее членство.
func insertActiveMembership(t *testing.T, ctx context.Context, q querier,
	spaceID, accountID string, slot int) string {
	t.Helper()
	var id string
	err := q.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias, joined_at)
		VALUES ($1, $2, $3, 'active', $4, now())
		RETURNING id`,
		spaceID, accountID, slot, authorAlias(slot),
	).Scan(&id)
	if err != nil {
		t.Fatalf("не удалось создать активное членство слота %d: %v", slot, err)
	}
	return id
}

// insertEndedMembership создаёт завершённое членство с освобождённым слотом и
// сроком очистки.
func insertEndedMembership(t *testing.T, ctx context.Context, q querier,
	spaceID, accountID string, slot int) string {
	t.Helper()
	var id string
	err := q.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias, joined_at, ended_at, purge_due_at)
		VALUES ($1, $2, $3, 'ended', $4, now() - interval '1 hour', now(), now() + interval '720 hours')
		RETURNING id`,
		spaceID, accountID, slot, authorAlias(slot),
	).Scan(&id)
	if err != nil {
		t.Fatalf("не удалось создать завершённое членство слота %d: %v", slot, err)
	}
	return id
}

func authorAlias(slot int) string {
	if slot == 2 {
		return "Участник 2"
	}
	return "Участник 1"
}

// insertSpaceWithOwner создаёт пространство, аккаунт и членство слота 1 одной
// транзакцией и выставляет указатель владельца последним шагом. Это проверка
// согласованной модели для циклического внешнего ключа.
func insertSpaceWithOwner(t *testing.T, ctx context.Context, conn *pgx.Conn, login string) (string, string) {
	t.Helper()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("не удалось начать транзакцию создания пространства: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var spaceID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO spaces (state) VALUES ('active') RETURNING id`).Scan(&spaceID); err != nil {
		t.Fatalf("не удалось создать пространство в транзакции: %v", err)
	}

	accountID := insertAccount(t, ctx, tx, login)
	membershipID := insertActiveMembership(t, ctx, tx, spaceID, accountID, 1)

	if _, err := tx.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`, spaceID, membershipID); err != nil {
		t.Fatalf("не удалось выставить владельца пространства: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("не удалось зафиксировать создание пространства: %v", err)
	}
	return spaceID, membershipID
}

// columnSpec описывает ожидаемый столбец через pg_catalog.
type columnSpec struct {
	Name    string
	Type    string
	NotNull bool
}

// tableSpec — ожидаемое устройство таблицы.
type tableSpec struct {
	Columns     []columnSpec
	Constraints []string
	Indexes     []string
	FKDelete    map[string]string
}

func assertTableColumns(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string, want []columnSpec) {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull
		FROM pg_attribute a
		WHERE a.attrelid = $1::regclass
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		ORDER BY a.attnum`,
		pgx.Identifier{schema, table}.Sanitize())
	if err != nil {
		t.Fatalf("не удалось прочитать столбцы %s.%s: %v", schema, table, err)
	}
	defer rows.Close()

	got := make([]columnSpec, 0, len(want))
	for rows.Next() {
		var column columnSpec
		if err := rows.Scan(&column.Name, &column.Type, &column.NotNull); err != nil {
			t.Fatalf("не удалось прочитать столбец %s.%s: %v", schema, table, err)
		}
		got = append(got, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения столбцов %s.%s: %v", schema, table, err)
	}

	if len(got) != len(want) {
		t.Fatalf("%s: %d столбцов, ожидалось %d: %v", table, len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("%s: столбец %d = %+v, ожидался %+v", table, index+1, got[index], want[index])
		}
	}
}

// tableConstraints возвращает имена ограничений PRIMARY KEY, UNIQUE, CHECK и
// FOREIGN KEY. Автоматические NOT NULL-ограничения PostgreSQL 18 исключены:
// обязательность столбцов проверяется через pg_attribute.
func tableConstraints(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string) []string {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT con.conname
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = $1
		  AND rel.relname = $2
		  AND con.contype IN ('p', 'u', 'c', 'f')
		ORDER BY con.conname`, schema, table)
	if err != nil {
		t.Fatalf("не удалось прочитать ограничения %s.%s: %v", schema, table, err)
	}
	defer rows.Close()

	names := make([]string, 0, 8)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("не удалось прочитать ограничение %s.%s: %v", schema, table, err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения ограничений %s.%s: %v", schema, table, err)
	}
	return names
}

// tableForeignKeys возвращает действие ON DELETE для каждого внешнего ключа.
func tableForeignKeys(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string) map[string]string {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT con.conname, con.confdeltype::text
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = $1
		  AND rel.relname = $2
		  AND con.contype = 'f'
		ORDER BY con.conname`, schema, table)
	if err != nil {
		t.Fatalf("не удалось прочитать внешние ключи %s.%s: %v", schema, table, err)
	}
	defer rows.Close()

	keys := make(map[string]string, 8)
	for rows.Next() {
		var name, action string
		if err := rows.Scan(&name, &action); err != nil {
			t.Fatalf("не удалось прочитать внешний ключ %s.%s: %v", schema, table, err)
		}
		keys[name] = action
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения внешних ключей %s.%s: %v", schema, table, err)
	}
	return keys
}

// indexSpec — ожидаемый индекс.
type indexSpec struct {
	Unique    bool
	Predicate string
}

func tableIndexes(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string) map[string]indexSpec {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT idx.relname, i.indisunique, coalesce(pg_get_expr(i.indpred, i.indrelid), '')
		FROM pg_index i
		JOIN pg_class idx ON idx.oid = i.indexrelid
		JOIN pg_class tbl ON tbl.oid = i.indrelid
		JOIN pg_namespace ns ON ns.oid = tbl.relnamespace
		WHERE ns.nspname = $1
		  AND tbl.relname = $2
		ORDER BY idx.relname`, schema, table)
	if err != nil {
		t.Fatalf("не удалось прочитать индексы %s.%s: %v", schema, table, err)
	}
	defer rows.Close()

	indexes := make(map[string]indexSpec, 8)
	for rows.Next() {
		var name, predicate string
		var unique bool
		if err := rows.Scan(&name, &unique, &predicate); err != nil {
			t.Fatalf("не удалось прочитать индекс %s.%s: %v", schema, table, err)
		}
		indexes[name] = indexSpec{Unique: unique, Predicate: predicate}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения индексов %s.%s: %v", schema, table, err)
	}
	return indexes
}

// assertTableIndexes сравнивает полный набор индексов и проверяет частичные
// предикаты из design.
func assertTableIndexes(t *testing.T, ctx context.Context, conn *pgx.Conn,
	schema, table string, want []string, partial map[string]string) {
	t.Helper()
	indexes := tableIndexes(t, ctx, conn, schema, table)

	names := make([]string, 0, len(indexes))
	for name := range indexes {
		names = append(names, name)
	}
	if len(names) != len(want) {
		t.Fatalf("%s: индексы %v, ожидались %v", table, names, want)
	}
	for _, name := range want {
		if _, ok := indexes[name]; !ok {
			t.Fatalf("%s: отсутствует индекс %q, есть %v", table, name, names)
		}
	}
	for name, predicate := range partial {
		spec, ok := indexes[name]
		if !ok {
			t.Fatalf("%s: отсутствует частичный индекс %q", table, name)
		}
		if !spec.Unique {
			t.Fatalf("%s: индекс %q не является уникальным", table, name)
		}
		if spec.Predicate != predicate {
			t.Fatalf("%s: предикат индекса %q = %q, ожидался %q", table, name, spec.Predicate, predicate)
		}
	}
}

func assertConstraints(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string, want []string) {
	t.Helper()
	got := tableConstraints(t, ctx, conn, schema, table)
	if len(got) != len(want) {
		t.Fatalf("%s: ограничения %v, ожидались %v", table, got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("%s: ограничение %d = %q, ожидалось %q (полный список %v)",
				table, index+1, got[index], want[index], got)
		}
	}
}

func assertForeignKeys(t *testing.T, ctx context.Context, conn *pgx.Conn,
	schema, table string, want map[string]string) {
	t.Helper()
	got := tableForeignKeys(t, ctx, conn, schema, table)
	if len(got) != len(want) {
		t.Fatalf("%s: внешние ключи %v, ожидались %v", table, got, want)
	}
	for name, action := range want {
		if got[name] != action {
			t.Fatalf("%s: ON DELETE для %q = %q, ожидалось %q", table, name, got[name], action)
		}
	}
}

func countRows(t *testing.T, ctx context.Context, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()
	var count int
	if err := conn.QueryRow(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("не удалось выполнить подсчёт %q: %v", query, err)
	}
	return count
}
