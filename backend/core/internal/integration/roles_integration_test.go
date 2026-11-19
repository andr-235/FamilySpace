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

// TestRoleIsolationBetweenCoreAndChatDatabases проверяет реальные права
// PostgreSQL: роль Core API подключается к своей базе и получает отказ при
// подключении к базе Chat.
func TestRoleIsolationBetweenCoreAndChatDatabases(t *testing.T) {
	base := coreDSN(t)

	// Положительный сценарий: своя база и реальный запрос.
	own := connect(t, base)
	requireCoreRole(t, own)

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
	if ownDatabase != coreDatabase {
		t.Fatalf("роль %s подключена к базе %q, ожидалась %q", coreRole, ownDatabase, coreDatabase)
	}

	// Право CONNECT не выдано роли PUBLIC: изоляция не зависит от имён ролей.
	var publicConnectGrants int
	err := own.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_database d,
		     aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a
		WHERE d.datname = $1
		  AND a.grantee = 0
		  AND a.privilege_type = 'CONNECT'`, foreignDatabase).Scan(&publicConnectGrants)
	if err != nil {
		t.Fatalf("не удалось проверить права PUBLIC на базу %s: %s", foreignDatabase, sanitized(err, base))
	}
	if publicConnectGrants != 0 {
		t.Fatalf("PUBLIC имеет %d право(а) CONNECT на базу %s", publicConnectGrants, foreignDatabase)
	}

	// Отрицательный сценарий: та же роль и пароль, другое имя базы.
	foreignDSN := dsnWithDatabase(t, base, foreignDatabase)
	connectCtx, connectCancel := context.WithTimeout(context.Background(), connectTimeout)
	defer connectCancel()

	foreign, err := pgx.Connect(connectCtx, foreignDSN)
	if err == nil {
		_ = foreign.Close(connectCtx)
		t.Fatalf("роль %s подключилась к чужой базе %s", coreRole, foreignDatabase)
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		// Сетевая ошибка, DNS или отказ аутентификации не доказывают изоляцию.
		t.Fatalf("отказ не является ошибкой PostgreSQL, изоляция не подтверждена: %s", sanitized(err, foreignDSN))
	}
	if pgErr.Code != "42501" {
		t.Fatalf("отказ имеет SQLSTATE %s (%s), ожидался 42501 insufficient_privilege",
			pgErr.Code, pgErr.Message)
	}
	if !strings.Contains(strings.ToLower(pgErr.Message), "permission denied for database") {
		t.Fatalf("сообщение отказа не подтверждает запрет на базу: %s", pgErr.Message)
	}
	t.Logf("отказ PostgreSQL: SQLSTATE %s, сообщение: %s", pgErr.Code, pgErr.Message)
	assertNoSecrets(t, "ошибка отказа в доступе к чужой базе", err.Error(), base)
}
