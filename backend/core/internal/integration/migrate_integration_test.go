//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/migrate"
)

const migrationLockTimeout = 20 * time.Second

// snapshotPublicVersions снимает состояние production-таблицы версий, если она
// уже создана сервисом migrate-core.
func snapshotPublicVersions(t *testing.T, ctx context.Context, conn *pgx.Conn) ([]versionRow, bool) {
	t.Helper()
	if !schemaTableExists(t, ctx, conn, "public", "goose_db_version") {
		return nil, false
	}
	return versionRows(t, ctx, conn, "public"), true
}

// TestMigrationsApplyOnEmptySchema проверяет применение production-миграций к
// пустому изолированному пространству и фактическое состояние goose_db_version.
func TestMigrationsApplyOnEmptySchema(t *testing.T) {
	base := coreDSN(t)
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireCoreRole(t, conn)

	if schemaTableExists(t, ctx, conn, schema.name, "goose_db_version") {
		t.Fatal("в новой тестовой схеме уже существует goose_db_version")
	}
	t.Logf("до миграции: goose_db_version в схеме %s отсутствует", schema.name)
	publicBefore := publicRelations(t, ctx, conn)
	publicVersionsBefore, publicHasVersions := snapshotPublicVersions(t, ctx, conn)

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	started := time.Now()
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, logger); err != nil {
		t.Fatalf("миграции не применились к пустой схеме: %s", sanitized(err, schema.dsn))
	}
	t.Logf("production-миграции применены за %s", time.Since(started))

	if !schemaTableExists(t, ctx, conn, schema.name, "goose_db_version") {
		t.Fatal("после миграции в тестовой схеме нет goose_db_version")
	}

	tables := schemaTables(t, ctx, conn, schema.name)
	if !reflect.DeepEqual(tables, expectedDomainTables) {
		t.Fatalf("в тестовой схеме таблицы %v, ожидался полный набор %v", tables, expectedDomainTables)
	}

	versions := versionRows(t, ctx, conn, schema.name)
	if len(versions) != expectedMigrationVersionCount {
		t.Fatalf("в goose_db_version %d записей, ожидались baseline и 10 применённых версий: %s",
			len(versions), describeVersions(versions))
	}
	for index, version := range versions {
		if version.VersionID != int64(index) || !version.IsApplied {
			t.Fatalf("версия %d не отмечена применённой: %s", index, describeVersions(versions))
		}
	}
	t.Logf("после миграции: таблицы %v, goose_db_version: %s", tables, describeVersions(versions))

	if after := publicRelations(t, ctx, conn); !reflect.DeepEqual(publicBefore, after) {
		t.Fatalf("миграции изменили объекты public: %v → %v", publicBefore, after)
	}
	if publicHasVersions {
		after, _ := snapshotPublicVersions(t, ctx, conn)
		if !reflect.DeepEqual(publicVersionsBefore, after) {
			t.Fatalf("миграции изменили public.goose_db_version: %s → %s",
				describeVersions(publicVersionsBefore), describeVersions(after))
		}
	}

	logText := logs.String()
	if !strings.Contains(logText, fmt.Sprintf(`"applied":%d`, expectedAppliedOnEmptySchema)) {
		t.Fatalf("журнал не подтверждает применение %d миграций на пустой схеме: %s", expectedAppliedOnEmptySchema, logText)
	}
	assertNoSecrets(t, "журнал миграций", logText, schema.dsn)
}

// TestMigrationsRerunDoNotReapply проверяет идемпотентность: повторный запуск
// завершается успешно и не меняет ни одной записи служебной таблицы.
func TestMigrationsRerunDoNotReapply(t *testing.T) {
	base := coreDSN(t)
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireCoreRole(t, conn)

	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("подготовительный запуск миграций завершился ошибкой: %s", sanitized(err, schema.dsn))
	}

	// Данные, созданные после первого применения, обязаны пережить повторный
	// запуск миграций.
	data := connect(t, schema.dsn)
	var preservedSpace string
	if err := data.QueryRow(ctx,
		`INSERT INTO spaces (state) VALUES ('active') RETURNING id`).Scan(&preservedSpace); err != nil {
		t.Fatalf("не удалось создать данные до повторного запуска: %v", err)
	}

	versionsBefore := versionRows(t, ctx, conn, schema.name)
	tablesBefore := schemaTables(t, ctx, conn, schema.name)
	relationsBefore := publicRelations(t, ctx, conn)
	publicVersionsBefore, publicHasVersions := snapshotPublicVersions(t, ctx, conn)

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, logger); err != nil {
		t.Fatalf("повторный запуск миграций завершился ошибкой: %s", sanitized(err, schema.dsn))
	}

	versionsAfter := versionRows(t, ctx, conn, schema.name)
	if !reflect.DeepEqual(versionsBefore, versionsAfter) {
		t.Fatalf("состав goose_db_version изменился после повторного запуска: %s → %s",
			describeVersions(versionsBefore), describeVersions(versionsAfter))
	}
	if tablesAfter := schemaTables(t, ctx, conn, schema.name); !reflect.DeepEqual(tablesBefore, tablesAfter) {
		t.Fatalf("состав объектов схемы изменился после повторного запуска: %v → %v", tablesBefore, tablesAfter)
	}
	t.Logf("goose_db_version до и после повторного запуска одинакова: %s", describeVersions(versionsAfter))

	var preservedState string
	if err := data.QueryRow(ctx,
		`SELECT state FROM spaces WHERE id = $1`, preservedSpace).Scan(&preservedState); err != nil {
		t.Fatalf("данные до повторного запуска не сохранились: %v", err)
	}
	if preservedState != "active" {
		t.Fatalf("состояние сохранённого пространства %q, ожидалось active", preservedState)
	}
	if got := countRows(t, ctx, data, `SELECT count(*) FROM spaces`); got != 1 {
		t.Fatalf("после повторного запуска пространств %d, ожидалось 1", got)
	}
	if after := publicRelations(t, ctx, conn); !reflect.DeepEqual(relationsBefore, after) {
		t.Fatalf("повторный запуск изменил объекты public: %v → %v", relationsBefore, after)
	}
	if publicHasVersions {
		after, _ := snapshotPublicVersions(t, ctx, conn)
		if !reflect.DeepEqual(publicVersionsBefore, after) {
			t.Fatalf("повторный запуск изменил public.goose_db_version")
		}
	}

	logText := logs.String()
	if !strings.Contains(logText, `"applied":0`) {
		t.Fatalf("журнал не подтверждает отсутствие повторно применённых миграций: %s", logText)
	}
	assertNoSecrets(t, "журнал повторных миграций", logText, schema.dsn)
}

// TestConcurrentMigrationsApplyOnce проверяет advisory-блокировку: два
// независимых запуска одновременно проходят критическую секцию, миграция
// применяется ровно один раз.
func TestConcurrentMigrationsApplyOnce(t *testing.T) {
	base := coreDSN(t)
	schema := newTestSchema(t)

	dir := writeMigration(t, "00001_concurrent.sql", `-- +goose Up
CREATE TABLE fs_it_concurrent_marker (id integer PRIMARY KEY);
SELECT pg_sleep(1);
INSERT INTO fs_it_concurrent_marker (id) VALUES (1);

-- +goose Down
DROP TABLE fs_it_concurrent_marker;
`)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireCoreRole(t, conn)

	if schemaTableExists(t, ctx, conn, schema.name, "goose_db_version") {
		t.Fatal("в новой тестовой схеме уже существует goose_db_version")
	}

	type runResult struct {
		err        error
		startedAt  time.Time
		finishedAt time.Time
	}

	results := make([]runResult, 2)
	gate := make(chan struct{})
	var wait sync.WaitGroup
	for index := range results {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			<-gate
			started := time.Now()
			err := migrate.Run(ctx, schema.dsn, dir, migrationLockTimeout, discardLogger())
			results[index] = runResult{err: err, startedAt: started, finishedAt: time.Now()}
		}(index)
	}
	close(gate)
	wait.Wait()

	for index, result := range results {
		if result.err != nil {
			t.Fatalf("параллельный запуск %d завершился ошибкой: %s", index+1, sanitized(result.err, schema.dsn))
		}
	}

	overlapStart := later(results[0].startedAt, results[1].startedAt)
	overlapEnd := earlier(results[0].finishedAt, results[1].finishedAt)
	if !overlapStart.Before(overlapEnd) {
		t.Fatalf("запуски миграций не пересекались по времени: %s → %s и %s → %s",
			results[0].startedAt.Format(time.RFC3339Nano), results[0].finishedAt.Format(time.RFC3339Nano),
			results[1].startedAt.Format(time.RFC3339Nano), results[1].finishedAt.Format(time.RFC3339Nano))
	}
	t.Logf("оба запуска выполнялись одновременно %s", overlapEnd.Sub(overlapStart))

	marker := pgx.Identifier{schema.name, "fs_it_concurrent_marker"}.Sanitize()
	var markerRows int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM "+marker).Scan(&markerRows); err != nil {
		t.Fatalf("не удалось прочитать %s: %v", marker, err)
	}
	if markerRows != 1 {
		t.Fatalf("тестовая таблица содержит %d записей, ожидалась одна", markerRows)
	}

	versions := versionRows(t, ctx, conn, schema.name)
	if len(versions) != 2 {
		t.Fatalf("в goose_db_version %d записей, ожидались baseline и одна версия 1: %s",
			len(versions), describeVersions(versions))
	}
	appliedVersionOne := 0
	for _, version := range versions {
		if version.VersionID == 1 && version.IsApplied {
			appliedVersionOne++
		}
	}
	if appliedVersionOne != 1 {
		t.Fatalf("версия 1 записана %d раз: %s", appliedVersionOne, describeVersions(versions))
	}

	tables := schemaTables(t, ctx, conn, schema.name)
	want := []string{"fs_it_concurrent_marker", "goose_db_version"}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("в тестовой схеме таблицы %v, ожидались %v", tables, want)
	}
}

// TestFailedMigrationRollsBack проверяет откат неуспешной миграции и отсутствие
// записи о её применении, а также безопасность текста ошибки.
func TestFailedMigrationRollsBack(t *testing.T) {
	base := coreDSN(t)
	schema := newTestSchema(t)

	dir := writeMigration(t, "00001_broken.sql", `-- +goose Up
CREATE TABLE fs_it_broken (id integer);
SELECT 1 / 0;

-- +goose Down
DROP TABLE fs_it_broken;
`)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireCoreRole(t, conn)

	publicBefore := publicRelations(t, ctx, conn)
	publicVersionsBefore, publicHasVersions := snapshotPublicVersions(t, ctx, conn)

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	err := migrate.Run(ctx, schema.dsn, dir, migrationLockTimeout, logger)
	if err == nil {
		t.Fatal("заведомо ошибочная миграция завершилась успешно")
	}
	if !errors.Is(err, migrate.ErrMigrationFailed) {
		t.Fatalf("ошибка не является ErrMigrationFailed: %s", sanitized(err, schema.dsn))
	}
	message := err.Error()
	for _, want := range []string{"миграция 1", "00001_broken.sql"} {
		if !strings.Contains(message, want) {
			t.Fatalf("ошибка не содержит %q: %s", want, message)
		}
	}
	assertNoSecrets(t, "ошибка неуспешной миграции", message, schema.dsn)
	assertNoSecrets(t, "журнал неуспешной миграции", logs.String(), schema.dsn)

	versions := versionRows(t, ctx, conn, schema.name)
	if len(versions) != 1 || versions[0].VersionID != 0 || !versions[0].IsApplied {
		t.Fatalf("после неуспешной миграции ожидалась только baseline-запись: %s", describeVersions(versions))
	}

	var brokenExists bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`,
		pgx.Identifier{schema.name, "fs_it_broken"}.Sanitize()).Scan(&brokenExists); err != nil {
		t.Fatalf("не удалось проверить откат таблицы неуспешной миграции: %v", err)
	}
	if brokenExists {
		t.Fatal("таблица неуспешной миграции не откатилась")
	}

	if after := publicRelations(t, ctx, conn); !reflect.DeepEqual(publicBefore, after) {
		t.Fatalf("неуспешная миграция изменила объекты public: %v → %v", publicBefore, after)
	}
	if publicHasVersions {
		after, _ := snapshotPublicVersions(t, ctx, conn)
		if !reflect.DeepEqual(publicVersionsBefore, after) {
			t.Fatal("неуспешная миграция изменила public.goose_db_version")
		}
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// TestMigrationAuditRetentionDropsLegacyRows проверяет переход 8 → 9 на непустой
// базе: допустимое событие сохраняется, а исторические строки, которые не
// проходят закрытый allowlist, удаляются до добавления ограничений. Без этого
// блок очистки миграция остановилась бы на нарушающей строке.
func TestMigrationAuditRetentionDropsLegacyRows(t *testing.T) {
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	conn := connect(t, schema.dsn)
	requireCoreRole(t, conn)

	if err := migrate.Run(ctx, schema.dsn, migrationsUpTo(t, 8), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("миграции до версии 8 не применились: %s", sanitized(err, schema.dsn))
	}

	insert := func(event, outcome string, metadata any) string {
		t.Helper()
		var id string
		if err := conn.QueryRow(ctx, `
			INSERT INTO audit_events (event, outcome, metadata)
			VALUES ($1, $2, $3::jsonb)
			RETURNING id::text`, event, outcome, metadata).Scan(&id); err != nil {
			t.Fatalf("не удалось создать историческое событие %q: %v", event, err)
		}
		return id
	}

	valid := insert("membership_ended", "left", `{"reason":"left"}`)
	unknownEvent := insert("test.event", "success", `{}`)
	unknownReason := insert("membership_ended", "left", `{"reason":"manual"}`)
	nullMetadata := insert("membership_ended", "left", nil)
	extraKey := insert("ownership_transfer_initiated", "success", `{"target":"second_member","extra":1}`)
	wrongOutcome := insert("membership_ended", "success", `{"reason":"left"}`)

	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("миграции 00009–00010 на непустой базе завершились ошибкой: %s", sanitized(err, schema.dsn))
	}
	if version := maxAppliedVersion(t, ctx, conn, schema.name); version != 10 {
		t.Fatalf("после перехода версия схемы %d, ожидалась 10", version)
	}

	remaining := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT id::text FROM audit_events`)
	if err != nil {
		t.Fatalf("не удалось прочитать события аудита: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("не удалось прочитать событие аудита: %v", err)
		}
		remaining[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения событий аудита: %v", err)
	}

	if !remaining[valid] {
		t.Fatal("допустимое событие удалено миграцией")
	}
	for name, id := range map[string]string{
		"неизвестное событие":   unknownEvent,
		"недопустимое значение": unknownReason,
		"NULL metadata":    nullMetadata,
		"лишний ключ":      extraKey,
		"неверный outcome": wrongOutcome,
	} {
		if remaining[id] {
			t.Fatalf("историческое событие (%s) не удалено", name)
		}
	}
	if len(remaining) != 1 {
		t.Fatalf("осталось %d событий, ожидалось 1", len(remaining))
	}

	// Ограничения вступили в силу: новое недопустимое событие отклоняется.
	if _, err := conn.Exec(ctx,
		`INSERT INTO audit_events (event, outcome, metadata) VALUES ('test.event', 'success', '{}'::jsonb)`); err == nil {
		t.Fatal("после миграции неизвестное событие принято схемой")
	}
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
