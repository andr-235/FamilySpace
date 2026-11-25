//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/migrate"
)

// TestMigrationBackfillsAuthorAliasSeq проверяет реальный переход схемы 5 → 8
// на непустых данных: production-миграции 1–5, строки пространства, активного
// владельца, завершённых членств и очищенного пространства, затем миграции
// 00006–00008. Ограничения PostgreSQL не отключаются.
func TestMigrationBackfillsAuthorAliasSeq(t *testing.T) {
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	conn := connect(t, schema.dsn)
	requireCoreRole(t, conn)

	// 1. Схема доводится до версии 5 теми же файлами, что применяет migrate-core.
	if err := migrate.Run(ctx, schema.dsn, migrationsUpTo(t, 5), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("миграции до версии 5 не применились: %s", sanitized(err, schema.dsn))
	}
	if version := maxAppliedVersion(t, ctx, conn, schema.name); version != 5 {
		t.Fatalf("перед переходом версия схемы %d, ожидалась 5", version)
	}
	if authorAliasColumnExists(t, ctx, conn, schema.name) {
		t.Fatal("до миграции 00006 столбец spaces.author_alias_seq уже существует")
	}

	// 2. Непустые данные: активное пространство с владельцем и двумя
	// завершёнными членствами, а также очищенное пространство без членств.
	var spaceID string
	if err := conn.QueryRow(ctx,
		`INSERT INTO spaces (state) VALUES ('active') RETURNING id`).Scan(&spaceID); err != nil {
		t.Fatalf("не удалось создать активное пространство: %v", err)
	}

	ownerAccount := insertAccount(t, ctx, conn, "migration-owner")
	var ownerMembership string
	if err := conn.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		VALUES ($1, $2, 1, 'active', 'Участник 1')
		RETURNING id`, spaceID, ownerAccount).Scan(&ownerMembership); err != nil {
		t.Fatalf("не удалось создать активное членство владельца: %v", err)
	}
	if _, err := conn.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`, spaceID, ownerMembership); err != nil {
		t.Fatalf("не удалось назначить владельца пространства: %v", err)
	}

	for index, alias := range []string{"Участник 2", "Участник 3"} {
		account := insertAccount(t, ctx, conn, "migration-ended-"+strconv.Itoa(index))
		if _, err := conn.Exec(ctx, `
			INSERT INTO memberships
				(space_id, account_id, slot, state, author_alias, ended_at, purge_due_at)
			VALUES ($1, $2, 2, 'ended', $3, now() - interval '1 hour', now() + interval '719 hours')`,
			spaceID, account, alias); err != nil {
			t.Fatalf("не удалось создать завершённое членство %q: %v", alias, err)
		}
	}

	var purgedSpace string
	if err := conn.QueryRow(ctx, `
		INSERT INTO spaces (state, purge_started_at, purged_at)
		VALUES ('purged', now(), now())
		RETURNING id`).Scan(&purgedSpace); err != nil {
		t.Fatalf("не удалось создать очищенное пространство: %v", err)
	}

	// 3. Применяются недостающие миграции 00006–00010.
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("миграции 00006–00010 не применились к непустым данным: %s", sanitized(err, schema.dsn))
	}
	if version := maxAppliedVersion(t, ctx, conn, schema.name); version != 10 {
		t.Fatalf("после перехода версия схемы %d, ожидалась 10", version)
	}
	if !authorAliasColumnExists(t, ctx, conn, schema.name) {
		t.Fatal("после миграции 00006 нет столбца spaces.author_alias_seq")
	}

	// Счётчик продолжает нумерацию с максимальной выданной подписи, включая
	// завершённые членства, а не с количества оставшихся строк.
	var activeSeq, purgedSeq int
	if err := conn.QueryRow(ctx,
		`SELECT author_alias_seq FROM spaces WHERE id = $1`, spaceID).Scan(&activeSeq); err != nil {
		t.Fatalf("не удалось прочитать счётчик активного пространства: %v", err)
	}
	if activeSeq != 3 {
		t.Fatalf("author_alias_seq активного пространства = %d, ожидалось 3", activeSeq)
	}
	if err := conn.QueryRow(ctx,
		`SELECT author_alias_seq FROM spaces WHERE id = $1`, purgedSpace).Scan(&purgedSeq); err != nil {
		t.Fatalf("не удалось прочитать счётчик очищенного пространства: %v", err)
	}
	if purgedSeq != 1 {
		t.Fatalf("author_alias_seq пространства без членств = %d, ожидалось 1", purgedSeq)
	}

	// Ограничение БД остаётся включённым и не допускает нулевой номер.
	expectExecViolation(t, ctx, conn, "author_alias_seq < 1",
		sqlStateCheckViolation, "spaces_author_alias_seq_check",
		`UPDATE spaces SET author_alias_seq = 0 WHERE id = $1`, spaceID)

	// 4. Следующий номер выдаёт реальная активация приглашения, а не запрос
	// теста: «Участник 2» и «Участник 3» уже израсходованы завершёнными
	// членствами.
	token := unknownToken(t)
	tokenHash, ok := invitation.HashToken(token)
	if !ok {
		t.Fatal("тестовый токен приглашения не прошёл проверку формата")
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO invitations (space_id, token_hash, created_at, expires_at, state)
		VALUES ($1, $2, now(), now() + interval '48 hours', 'active')`, spaceID, tokenHash); err != nil {
		t.Fatalf("не удалось создать активное приглашение: %v", err)
	}

	pool, err := pgxpool.New(ctx, schema.dsn)
	if err != nil {
		t.Fatalf("не удалось создать пул тестовой схемы: %s", sanitized(err, schema.dsn))
	}
	t.Cleanup(pool.Close)

	activation, err := invitation.Normalize(token, "migration-member", "Новый участник",
		"correct horse battery staple")
	if err != nil {
		t.Fatalf("Normalize() вернул ошибку: %v", err)
	}
	activated, err := invitation.NewWithClock(pool, func() time.Time {
		return time.Now().UTC()
	}).Activate(ctx, activation)
	if err != nil {
		t.Fatalf("активация после миграции завершилась ошибкой: %v", err)
	}
	if activated.AuthorAlias != "Участник 4" {
		t.Fatalf("подпись нового участника = %q, ожидался Участник 4", activated.AuthorAlias)
	}
	if err := conn.QueryRow(ctx,
		`SELECT author_alias_seq FROM spaces WHERE id = $1`, spaceID).Scan(&activeSeq); err != nil {
		t.Fatalf("не удалось перечитать счётчик после активации: %v", err)
	}
	if activeSeq != 4 {
		t.Fatalf("author_alias_seq после активации = %d, ожидалось 4", activeSeq)
	}

	// Завершённые членства не изменились: миграция и активация не переписывают
	// историю подписей.
	var ended, active int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'ended'),
		       count(*) FILTER (WHERE state = 'active')
		FROM memberships WHERE space_id = $1`, spaceID).Scan(&ended, &active); err != nil {
		t.Fatalf("не удалось перечитать членства: %v", err)
	}
	if ended != 2 || active != 2 {
		t.Fatalf("членств после перехода: завершённых %d, активных %d; ожидалось 2 и 2", ended, active)
	}
}

// migrationsUpTo копирует production-миграции с версиями 1..version во
// временный каталог, чтобы воспроизвести состояние схемы до следующей миграции.
func migrationsUpTo(t *testing.T, version int) string {
	t.Helper()

	source := migrationsDir(t)
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatalf("не удалось прочитать каталог миграций: %v", err)
	}

	target := t.TempDir()
	copied := make(map[int]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, found := strings.Cut(entry.Name(), "_")
		if !found {
			t.Fatalf("миграция %q не содержит номера версии", entry.Name())
		}
		number, err := strconv.Atoi(prefix)
		if err != nil {
			t.Fatalf("номер версии миграции %q не является числом: %v", entry.Name(), err)
		}
		if number > version {
			continue
		}
		content, err := os.ReadFile(filepath.Join(source, entry.Name()))
		if err != nil {
			t.Fatalf("не удалось прочитать миграцию %q: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(target, entry.Name()), content, 0o600); err != nil {
			t.Fatalf("не удалось скопировать миграцию %q: %v", entry.Name(), err)
		}
		copied[number] = true
	}

	for number := 1; number <= version; number++ {
		if !copied[number] {
			t.Fatalf("в каталоге миграций нет версии %d", number)
		}
	}
	return target
}

// authorAliasColumnExists проверяет наличие столбца spaces.author_alias_seq в
// изолированной схеме до и после миграции.
func authorAliasColumnExists(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) bool {
	t.Helper()
	var exists bool
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_attribute a
			JOIN pg_class rel ON rel.oid = a.attrelid
			JOIN pg_namespace ns ON ns.oid = rel.relnamespace
			WHERE ns.nspname = $1
			  AND rel.relname = 'spaces'
			  AND a.attname = 'author_alias_seq'
			  AND a.attnum > 0
			  AND NOT a.attisdropped
		)`, schema).Scan(&exists); err != nil {
		t.Fatalf("не удалось проверить столбец spaces.author_alias_seq: %v", err)
	}
	return exists
}

// maxAppliedVersion возвращает максимальную применённую версию схемы.
func maxAppliedVersion(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) int64 {
	t.Helper()
	var version int64
	qualified := pgx.Identifier{schema, "goose_db_version"}.Sanitize()
	if err := conn.QueryRow(ctx,
		"SELECT coalesce(max(version_id), 0) FROM "+qualified+" WHERE is_applied").Scan(&version); err != nil {
		t.Fatalf("не удалось прочитать версию схемы %s: %v", schema, err)
	}
	return version
}
