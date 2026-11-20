//go:build integration

package integration

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/chat/internal/migrate"
)

const migrationLockTimeout = 20 * time.Second

// snapshotPublicVersions снимает состояние production-таблицы версий, если она
// уже создана сервисом migrate-chat.
func snapshotPublicVersions(t *testing.T, ctx context.Context, conn *pgx.Conn) ([]versionRow, bool) {
	t.Helper()
	if !schemaTableExists(t, ctx, conn, "public", "goose_db_version") {
		return nil, false
	}
	return versionRows(t, ctx, conn, "public"), true
}

// TestMigrationsApplyOnEmptySchema проверяет применение production-миграций Chat
// к пустому изолированному пространству и фактическое состояние goose_db_version.
func TestMigrationsApplyOnEmptySchema(t *testing.T) {
	base := chatDSN(t)
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireChatRole(t, conn)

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
	t.Logf("baseline-миграция применена за %s", time.Since(started))

	if !schemaTableExists(t, ctx, conn, schema.name, "goose_db_version") {
		t.Fatal("после миграции в тестовой схеме нет goose_db_version")
	}

	// Доменных таблиц в Chat пока нет: baseline создаёт только служебную.
	tables := schemaTables(t, ctx, conn, schema.name)
	if want := []string{"goose_db_version"}; !reflect.DeepEqual(tables, want) {
		t.Fatalf("в тестовой схеме таблицы %v, ожидалась только служебная %v", tables, want)
	}

	versions := versionRows(t, ctx, conn, schema.name)
	if len(versions) != 2 {
		t.Fatalf("в goose_db_version %d записей, ожидались baseline и версия 1: %s",
			len(versions), describeVersions(versions))
	}
	if versions[0].VersionID != 0 || !versions[0].IsApplied {
		t.Fatalf("первая запись не является baseline: %s", describeVersions(versions))
	}
	if versions[1].VersionID != 1 || !versions[1].IsApplied {
		t.Fatalf("версия 1 не отмечена применённой: %s", describeVersions(versions))
	}
	t.Logf("после миграции: таблицы %v, goose_db_version: %s", tables, describeVersions(versions))

	if after := publicRelations(t, ctx, conn); !reflect.DeepEqual(publicBefore, after) {
		t.Fatalf("миграции изменили объекты public: %v → %v", publicBefore, after)
	}
	if publicHasVersions {
		after, _ := snapshotPublicVersions(t, ctx, conn)
		if !reflect.DeepEqual(publicVersionsBefore, after) {
			t.Fatalf("миграции изменили рабочую public.goose_db_version: %s → %s",
				describeVersions(publicVersionsBefore), describeVersions(after))
		}
	}

	logText := logs.String()
	if !strings.Contains(logText, `"applied":1`) {
		t.Fatalf("журнал не подтверждает применение одной миграции: %s", logText)
	}
	assertNoSecrets(t, "журнал миграций", logText, schema.dsn)
}

// TestMigrationsRerunDoNotReapply проверяет идемпотентность: повторный запуск
// завершается успешно и не меняет ни одной записи служебной таблицы.
func TestMigrationsRerunDoNotReapply(t *testing.T) {
	base := chatDSN(t)
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, base)
	requireChatRole(t, conn)

	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("подготовительный запуск миграций завершился ошибкой: %s", sanitized(err, schema.dsn))
	}

	versionsBefore := versionRows(t, ctx, conn, schema.name)
	if len(versionsBefore) != 2 {
		t.Fatalf("подготовительное применение оставило %d записей вместо двух: %s",
			len(versionsBefore), describeVersions(versionsBefore))
	}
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
	if after := publicRelations(t, ctx, conn); !reflect.DeepEqual(relationsBefore, after) {
		t.Fatalf("повторный запуск изменил объекты public: %v → %v", relationsBefore, after)
	}
	if publicHasVersions {
		after, _ := snapshotPublicVersions(t, ctx, conn)
		if !reflect.DeepEqual(publicVersionsBefore, after) {
			t.Fatal("повторный запуск изменил рабочую public.goose_db_version")
		}
	}

	logText := logs.String()
	if !strings.Contains(logText, `"applied":0`) {
		t.Fatalf("журнал не подтверждает отсутствие повторно применённых миграций: %s", logText)
	}
	assertNoSecrets(t, "журнал повторных миграций", logText, schema.dsn)
}
