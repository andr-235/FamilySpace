//go:build integration

package integration

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// relationOID возвращает OID отношения в указанной схеме или 0, если его нет.
// Проверка идёт по каталогу, поэтому не зависит от search_path подключения.
func relationOID(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, name string) int64 {
	t.Helper()
	var oid int64
	err := conn.QueryRow(ctx, `
		SELECT c.oid::bigint
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2`, schema, name).Scan(&oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0
	}
	if err != nil {
		t.Fatalf("не удалось прочитать отношение %s.%s: %v", schema, name, err)
	}
	return oid
}

// indexOIDOnTable возвращает OID индекса и подтверждает, что он принадлежит
// указанной таблице и схеме. Ноль означает отсутствие индекса.
func indexOIDOnTable(t *testing.T, ctx context.Context, conn *pgx.Conn,
	schema, table, index string,
) int64 {
	t.Helper()
	var oid int64
	err := conn.QueryRow(ctx, `
		SELECT idx.oid::bigint
		FROM pg_index i
		JOIN pg_class idx ON idx.oid = i.indexrelid
		JOIN pg_class tbl ON tbl.oid = i.indrelid
		JOIN pg_namespace ns ON ns.oid = tbl.relnamespace
		WHERE ns.nspname = $1 AND tbl.relname = $2 AND idx.relname = $3`,
		schema, table, index).Scan(&oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0
	}
	if err != nil {
		t.Fatalf("не удалось прочитать индекс %s.%s: %v", schema, index, err)
	}
	return oid
}

// indexOIDsByName возвращает OID индексов с заданным именем по схемам.
// Сравнение до и после удаления доказывает, что фикстура затронула только
// собственную схему, даже если public в текущем запуске не мигрирована.
// Пакеты интеграционных тестов делят одну базу и работают параллельно,
// поэтому сравнение не должно зависеть от появления или исчезновения чужих
// схем между двумя чтениями.
func indexOIDsByName(t *testing.T, ctx context.Context, conn *pgx.Conn,
	name string,
) map[string]int64 {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT n.nspname, c.oid::bigint
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = $1 AND c.relkind = 'i'`, name)
	if err != nil {
		t.Fatalf("не удалось прочитать индексы %s: %v", name, err)
	}
	defer rows.Close()

	found := make(map[string]int64)
	for rows.Next() {
		var schemaName string
		var oid int64
		if err := rows.Scan(&schemaName, &oid); err != nil {
			t.Fatalf("не удалось прочитать индекс %s: %v", name, err)
		}
		found[schemaName] = oid
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("не удалось прочитать индексы %s: %v", name, err)
	}
	return found
}

// newMultiSpaceSchema создаёт изолированную схему с production-миграциями и
// удаляет spaces_one_active_key только в ней: это test-only фикстура
// агрегации двух пространств, а не поддержка многопространственной установки.
// Индекс удаляется с явной квалификацией, public и production-миграции не
// меняются.
func newMultiSpaceSchema(t *testing.T) migratedSchema {
	t.Helper()
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	if relationOID(t, ctx, schema.conn, schema.name, "spaces") == 0 {
		t.Fatalf("таблица spaces не принадлежит тестовой схеме %s", schema.name)
	}
	if indexOIDOnTable(t, ctx, schema.conn, schema.name, "spaces", "spaces_one_active_key") == 0 {
		t.Fatalf("в тестовой схеме %s нет индекса spaces_one_active_key на spaces", schema.name)
	}

	// Индексы с тем же именем в других схемах должны остаться нетронутыми:
	// DROP INDEX квалифицирован именем тестовой схемы.
	before := indexOIDsByName(t, ctx, schema.conn, "spaces_one_active_key")
	if _, ok := before[schema.name]; !ok {
		t.Fatalf("индекс spaces_one_active_key не найден в схеме %s", schema.name)
	}

	qualified := pgx.Identifier{schema.name, "spaces_one_active_key"}.Sanitize()
	if _, err := schema.conn.Exec(ctx, "DROP INDEX "+qualified); err != nil {
		t.Fatalf("не удалось удалить индекс %s: %v", qualified, err)
	}

	if indexOIDOnTable(t, ctx, schema.conn, schema.name, "spaces", "spaces_one_active_key") != 0 {
		t.Fatalf("индекс spaces_one_active_key остался в тестовой схеме %s", schema.name)
	}
	after := indexOIDsByName(t, ctx, schema.conn, "spaces_one_active_key")
	delete(before, schema.name)
	delete(after, schema.name)
	// Имена схем, появившихся или исчезнувших между чтениями, принадлежат
	// параллельным тестам. Проверяются только индексы, существовавшие в обеих
	// выборках: их OID не должен измениться.
	for schemaName, oid := range after {
		if was, ok := before[schemaName]; ok && was != oid {
			t.Fatalf("индекс spaces_one_active_key в схеме %s изменился: OID %d -> %d",
				schemaName, was, oid)
		}
	}
	return schema
}

// newMultiSpaceEnvironment поднимает окружение экспорта на схеме без
// spaces_one_active_key, чтобы два пространства могли одновременно находиться
// в purging.
func newMultiSpaceEnvironment(t *testing.T,
	wrap func(*storage.Client) export.ObjectStore,
) *setupEnvironment {
	t.Helper()
	schema := newMultiSpaceSchema(t)
	return newExportEnvironmentOnSchema(t, schema, export.DefaultOptions(), wrap,
		export.CreateAttemptLimit)
}

// insertPurgingSpaceWithOwner создаёт независимое пространство в purging с
// собственным аккаунтом и активным членством владельца. Это тестовая фикстура,
// а не путь приложения: HTTP-настройка допускает только одно пространство.
// Отметка purge_started_at намеренно в прошлом: часы сервиса в тестах
// зафиксированы раньше выполнения SQL, и терминальный purged_at обязан быть
// не раньше purge_started_at по CHECK spaces_purge_timeline_check.
func insertPurgingSpaceWithOwner(t *testing.T, ctx context.Context, conn *pgx.Conn,
	login string,
) (spaceID, accountID string) {
	t.Helper()
	spaceID, membershipID := insertSpaceWithOwner(t, ctx, conn, login)
	if _, err := conn.Exec(ctx, `
		UPDATE spaces SET state = 'purging', purge_started_at = now() - interval '1 hour'
		WHERE id = $1`,
		spaceID); err != nil {
		t.Fatalf("не удалось перевести тестовое пространство в purging: %v", err)
	}
	if err := conn.QueryRow(ctx,
		`SELECT account_id FROM memberships WHERE id = $1`, membershipID).
		Scan(&accountID); err != nil {
		t.Fatalf("не удалось прочитать аккаунт владельца тестового пространства: %v", err)
	}
	return spaceID, accountID
}

// assertOnePurgedOnePurging проверяет, что проход завершил ровно одно из двух
// независимых пространств, не скрывая прогресс за успехом.
func assertOnePurgedOnePurging(t *testing.T, env *setupEnvironment, first, second string) (
	purgedID, purgingID string,
) {
	t.Helper()
	firstState := env.readSpaceDeletionByID(t, first).State
	secondState := env.readSpaceDeletionByID(t, second).State
	switch {
	case firstState == "purged" && secondState == "purging":
		return first, second
	case secondState == "purged" && firstState == "purging":
		return second, first
	default:
		t.Fatalf("состояния пространств %q и %q, ожидалось одно purged и одно purging",
			firstState, secondState)
		return "", ""
	}
}

// TestSpacePurgePartialSuccessWithTwoSpaces проверяет задачу 7.5: одно
// пространство очищено, второе завершилось временной ошибкой S3, результат —
// partial с сохранённой ошибкой, повтор дочищает второе.
func TestSpacePurgePartialSuccessWithTwoSpaces(t *testing.T) {
	var faults *faultStore
	env := newMultiSpaceEnvironment(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client}
		return faults
	})

	ctx := testContext(t)
	firstSpace, firstAccount := insertPurgingSpaceWithOwner(t, ctx, env.schema.conn,
		"multi-first-"+randomSuffix(t))
	secondSpace, secondAccount := insertPurgingSpaceWithOwner(t, ctx, env.schema.conn,
		"multi-second-"+randomSuffix(t))

	firstKey := env.exportPrefix + firstAccount + "/" + randomSuffix(t)
	secondKey := env.exportPrefix + secondAccount + "/" + randomSuffix(t)
	env.putObject(t, firstKey, []byte("first space object"))
	env.putObject(t, secondKey, []byte("second space object"))

	// Отказ привязан к конкретному объекту второго пространства: первое
	// очищается тем же проходом, поэтому результат обязан быть partial.
	faults.setFailDeleteFor(secondKey)

	result := env.deletions.ProcessPass(ctx)
	if result.Outcome != spacedeletion.OutcomePartial {
		t.Fatalf("исход %q, ожидался partial (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 1 || result.Failed != 1 {
		t.Fatalf("частичный успех: purged=%d failed=%d", result.Purged, result.Failed)
	}
	var storageErr *storage.Error
	if !errors.As(result.Err, &storageErr) || storageErr.Kind != storage.FailureUnavailable {
		t.Fatalf("временная ошибка S3 потеряна: %v", result.Err)
	}
	if !result.Retryable() {
		t.Fatal("partial ошибочно запрещает ускоренный повтор")
	}

	purgedSpace, purgingSpace := assertOnePurgedOnePurging(t, env, firstSpace, secondSpace)
	purgedAccount, purgedKey, purgingKey := firstAccount, firstKey, secondKey
	if purgedSpace == secondSpace {
		purgedAccount, purgedKey, purgingKey = secondAccount, secondKey, firstKey
	}
	assertPurgedRows(t, env, purgedSpace, purgedAccount)
	if total, _ := env.countPurgeObjects(t, purgingSpace); total == 0 {
		t.Fatal("манифест второго пространства потерян после частичного успеха")
	}
	if env.objectExists(t, purgedKey) {
		t.Fatal("объект очищенного пространства остался в S3")
	}
	if !env.objectExists(t, purgingKey) {
		t.Fatal("объект второго пространства удалён несмотря на отказ")
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после частичного успеха аккаунтов %d, ожидался 1", count)
	}

	// Повтор после устранения отказа дочищает второе пространство.
	faults.setFailDeleteFor("")
	result = env.deletions.ProcessPass(ctx)
	if result.Outcome != spacedeletion.OutcomeSucceeded || result.Purged != 1 {
		t.Fatalf("повтор: outcome=%q purged=%d err=%v",
			result.Outcome, result.Purged, result.Err)
	}

	assertPurgedRows(t, env, firstSpace, firstAccount)
	assertPurgedRows(t, env, secondSpace, secondAccount)
	if got := env.objectCountUnder(t, env.exportPrefix); got != 0 {
		t.Fatalf("после повтора осталось %d объектов S3", got)
	}
}

// TestSpacePurgePartialSuccessWithPermanentFailure проверяет задачу 7.11:
// постоянная ошибка на втором пространстве даёт permanent_failure при
// сохранённом Purged = 1; следующий проход после устранения нарушения данных
// завершает очистку.
func TestSpacePurgePartialSuccessWithPermanentFailure(t *testing.T) {
	env := newMultiSpaceEnvironment(t, nil)
	ctx := testContext(t)

	firstSpace, firstAccount := insertPurgingSpaceWithOwner(t, ctx, env.schema.conn,
		"multi-perm-first-"+randomSuffix(t))
	secondSpace, secondAccount := insertPurgingSpaceWithOwner(t, ctx, env.schema.conn,
		"multi-perm-second-"+randomSuffix(t))

	env.putObject(t, env.exportPrefix+firstAccount+"/"+randomSuffix(t), []byte("first"))
	env.putObject(t, env.exportPrefix+secondAccount+"/"+randomSuffix(t), []byte("second"))

	// Ключ чужого аккаунта в манифесте — постоянное нарушение данных.
	foreignKey := env.exportPrefix + "00000000-0000-4000-8000-000000000000/" + randomSuffix(t)
	if _, err := env.schema.conn.Exec(ctx, `
		INSERT INTO purge_objects (space_id, object_key) VALUES ($1, $2)`,
		secondSpace, foreignKey); err != nil {
		t.Fatalf("не удалось записать чужой ключ в манифест: %v", err)
	}

	result := env.deletions.ProcessPass(ctx)
	if result.Outcome != spacedeletion.OutcomePermanentFailure {
		t.Fatalf("исход %q, ожидался permanent_failure (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 1 || result.Failed != 1 {
		t.Fatalf("счётчики purged=%d failed=%d, ожидалось 1/1", result.Purged, result.Failed)
	}
	if result.Retryable() {
		t.Fatal("permanent_failure ошибочно разрешает ускоренный повтор")
	}
	if result.Err == nil {
		t.Fatal("постоянная ошибка потеряна в результате")
	}

	purgedSpace, purgingSpace := assertOnePurgedOnePurging(t, env, firstSpace, secondSpace)
	purgedAccount := firstAccount
	if purgedSpace == secondSpace {
		purgedAccount = secondAccount
	}
	assertPurgedRows(t, env, purgedSpace, purgedAccount)
	if state := env.readSpaceDeletionByID(t, purgingSpace).State; state != "purging" {
		t.Fatalf("пространство с постоянной ошибкой в состоянии %q", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после permanent_failure аккаунтов %d, ожидался 1", count)
	}

	// Устранение нарушения данных: следующий обычный проход дочищает второе
	// пространство. permanent_failure не останавливает штатную работу.
	if _, err := env.schema.conn.Exec(ctx, `
		DELETE FROM purge_objects WHERE space_id = $1 AND object_key = $2`,
		secondSpace, foreignKey); err != nil {
		t.Fatalf("не удалось устранить нарушение манифеста: %v", err)
	}
	result = env.deletions.ProcessPass(ctx)
	if result.Outcome != spacedeletion.OutcomeSucceeded || result.Purged != 1 {
		t.Fatalf("повтор после устранения: outcome=%q purged=%d err=%v",
			result.Outcome, result.Purged, result.Err)
	}

	assertPurgedRows(t, env, firstSpace, firstAccount)
	assertPurgedRows(t, env, secondSpace, secondAccount)
	if got := env.objectCountUnder(t, env.exportPrefix); got != 0 {
		t.Fatalf("после очистки осталось %d объектов S3", got)
	}
}

// TestStandardSchemaRejectsSecondUnpurgedSpace доказывает, что фикстура не
// ослабляет продуктовый инвариант: в стандартной схеме определение
// spaces_one_active_key не изменилось и второе неочищенное пространство
// по-прежнему запрещено.
func TestStandardSchemaRejectsSecondUnpurgedSpace(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	indexOID := indexOIDOnTable(t, ctx, schema.conn, schema.name, "spaces", "spaces_one_active_key")
	if indexOID == 0 {
		t.Fatal("в стандартной схеме отсутствует spaces_one_active_key")
	}
	var unique bool
	var predicate string
	if err := schema.conn.QueryRow(ctx, `
		SELECT i.indisunique, pg_get_expr(i.indpred, i.indrelid)
		FROM pg_index i
		JOIN pg_class idx ON idx.oid = i.indexrelid
		WHERE idx.oid = $1`, indexOID).Scan(&unique, &predicate); err != nil {
		t.Fatalf("не удалось прочитать определение spaces_one_active_key: %v", err)
	}
	if !unique || !strings.Contains(predicate, "state <> 'purged'") {
		t.Fatalf("spaces_one_active_key изменён: unique=%t predicate=%q", unique, predicate)
	}

	insertSpace(t, ctx, schema.conn, "purging")

	expectExecViolation(t, ctx, schema.conn,
		"второе неочищенное пространство в стандартной схеме",
		sqlStateUniqueViolation, "spaces_one_active_key",
		`INSERT INTO spaces (state, purge_started_at) VALUES ('purging', now())`)
}
