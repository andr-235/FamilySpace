//go:build integration

package integration

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestRoleIsolationBetweenChatAndCoreDatabases проверяет реальные права
// PostgreSQL: роль Chat подключается к собственной базе, получает отказ при
// подключении к базе Core API, а роль Core API не имеет права CONNECT на базу
// Chat. Ответы о правах даёт сам сервер PostgreSQL, а не сравнение строк в коде.
func TestRoleIsolationBetweenChatAndCoreDatabases(t *testing.T) {
	base := chatDSN(t)

	own := connect(t, base)
	requireChatRole(t, own)

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	var result int
	if err := own.QueryRow(ctx, "SELECT 1").Scan(&result); err != nil {
		t.Fatalf("запрос к своей базе не выполнился: %s", sanitized(err, base))
	}
	if result != 1 {
		t.Fatalf("SELECT 1 вернул %d", result)
	}

	var ownDatabase string
	if err := own.QueryRow(ctx, "SELECT current_database()").Scan(&ownDatabase); err != nil {
		t.Fatalf("не удалось прочитать имя своей базы: %s", sanitized(err, base))
	}
	if ownDatabase != chatDatabase {
		t.Fatalf("роль %s подключена к базе %q, ожидалась %q", chatRole, ownDatabase, chatDatabase)
	}

	// Права CONNECT проверяются функцией PostgreSQL has_database_privilege:
	// сервер сам вычисляет ACL для указанной роли и базы.
	privileges := []struct {
		role     string
		database string
		want     bool
	}{
		{chatRole, chatDatabase, true},
		{chatRole, coreDatabase, false},
		{coreRole, coreDatabase, true},
		{coreRole, chatDatabase, false},
	}
	for _, item := range privileges {
		var granted bool
		err := own.QueryRow(ctx,
			`SELECT has_database_privilege($1::name, $2::name, 'CONNECT')`,
			item.role, item.database,
		).Scan(&granted)
		if err != nil {
			t.Fatalf("не удалось проверить CONNECT роли %s на базу %s: %s", item.role, item.database, sanitized(err, base))
		}
		if granted != item.want {
			t.Fatalf("PostgreSQL сообщает CONNECT=%t для роли %s на базу %s, ожидалось %t",
				granted, item.role, item.database, item.want)
		}
		t.Logf("CONNECT роли %s на базу %s: %t", item.role, item.database, granted)
	}

	// Право CONNECT не выдано роли PUBLIC: изоляция не зависит от имён ролей.
	for _, database := range []string{chatDatabase, coreDatabase} {
		var publicConnectGrants int
		err := own.QueryRow(ctx, `
			SELECT count(*)
			FROM pg_database d,
			     aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a
			WHERE d.datname = $1
			  AND a.grantee = 0
			  AND a.privilege_type = 'CONNECT'`, database).Scan(&publicConnectGrants)
		if err != nil {
			t.Fatalf("не удалось проверить права PUBLIC на базу %s: %s", database, sanitized(err, base))
		}
		if publicConnectGrants != 0 {
			t.Fatalf("PUBLIC имеет %d право(а) CONNECT на базу %s", publicConnectGrants, database)
		}
		t.Logf("PUBLIC CONNECT на базу %s: 0", database)
	}

	// Отрицательный сценарий: та же роль и пароль, база Core API.
	foreignDSN := dsnWithDatabase(t, base, coreDatabase)
	connectCtx, connectCancel := context.WithTimeout(context.Background(), connectTimeout)
	defer connectCancel()

	foreign, err := pgx.Connect(connectCtx, foreignDSN)
	if err == nil {
		_ = foreign.Close(connectCtx)
		t.Fatalf("роль %s подключилась к чужой базе %s", chatRole, coreDatabase)
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		// Сетевая ошибка, DNS или отказ аутентификации не доказывают изоляцию.
		t.Fatalf("отказ не является ошибкой PostgreSQL, изоляция не подтверждена: %s", sanitized(err, foreignDSN))
	}
	if pgErr.Code != "42501" {
		t.Fatalf("отказ имеет SQLSTATE %s (%s), ожидался 42501 insufficient_privilege", pgErr.Code, pgErr.Message)
	}
	if !strings.Contains(strings.ToLower(pgErr.Message), "permission denied for database") {
		t.Fatalf("сообщение отказа не подтверждает запрет на базу: %s", pgErr.Message)
	}
	t.Logf("отказ PostgreSQL: SQLSTATE %s, сообщение: %s", pgErr.Code, pgErr.Message)
	assertNoSecrets(t, "ошибка отказа в доступе к чужой базе", err.Error(), base)
}
