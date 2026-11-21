//go:build integration

package integration

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/ownerrecover"
	"github.com/andr-235/familyspace/core/internal/password"
)

// TestOwnerRecoverResetsCurrentOwner проверяет сброс только текущего владельца:
// пароль, сессии, коды, grants, pending-передача и аудит.
func TestOwnerRecoverResetsCurrentOwner(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)
	env.loginOK(t, env.newClient(t))

	owner := env.readOwner(t)
	memberAccountID, memberMembershipID := env.insertSecondActiveMember(t, "second-member")
	ctx := testContext(t)

	if _, err := env.schema.conn.Exec(ctx, `
		INSERT INTO ownership_transfers
			(space_id, from_membership_id, to_membership_id, expires_at, state)
		VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')`,
		owner.SpaceID, owner.MembershipID, memberMembershipID,
	); err != nil {
		t.Fatalf("не удалось создать pending-передачу: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		INSERT INTO recovery_grants (account_id, token_hash, expires_at, state)
		VALUES ($1, $2, now() + interval '15 minutes', 'active')`,
		owner.AccountID, hashOf("owner-recover-grant"),
	); err != nil {
		t.Fatalf("не удалось создать grant: %v", err)
	}

	beforeOwner := env.readOwner(t)
	var beforeMemberHash []byte
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, memberAccountID,
	).Scan(&beforeMemberHash); err != nil {
		t.Fatalf("не удалось прочитать пароль участника: %v", err)
	}
	spacesBefore, accountsBefore, membershipsBefore, _ := env.counts(t)

	const nextPassword = "аварийный пароль текущего владельца"
	if _, err := ownerrecover.New(env.pool).Recover(ctx, nextPassword); err != nil {
		t.Fatalf("owner-recover вернул ошибку: %v", err)
	}

	afterOwner := env.readOwner(t)
	if string(afterOwner.PasswordHash) == string(beforeOwner.PasswordHash) {
		t.Fatal("пароль владельца не изменён")
	}
	ok, err := password.Verify(nextPassword, afterOwner.PasswordHash)
	if err != nil || !ok {
		t.Fatalf("новый пароль владельца не подтверждается: %v", err)
	}
	if afterOwner.OwnerMembership != owner.OwnerMembership {
		t.Fatal("owner-recover изменил указатель владельца")
	}
	if afterOwner.Slot != owner.Slot {
		t.Fatal("owner-recover изменил роль владельца")
	}

	var memberHash []byte
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, memberAccountID,
	).Scan(&memberHash); err != nil {
		t.Fatalf("не удалось прочитать пароль участника: %v", err)
	}
	if string(memberHash) != string(beforeMemberHash) {
		t.Fatal("owner-recover изменил пароль участника")
	}

	spacesAfter, accountsAfter, membershipsAfter, _ := env.counts(t)
	if spacesBefore != spacesAfter || accountsBefore != accountsAfter || membershipsBefore != membershipsAfter {
		t.Fatalf("owner-recover изменил состав: spaces %d→%d accounts %d→%d memberships %d→%d",
			spacesBefore, spacesAfter, accountsBefore, accountsAfter, membershipsBefore, membershipsAfter)
	}

	var activeSessions int
	if err := env.schema.conn.QueryRow(ctx, `
		SELECT count(*) FROM sessions WHERE account_id = $1 AND revoked_at IS NULL`,
		owner.AccountID).Scan(&activeSessions); err != nil {
		t.Fatalf("не удалось проверить сессии: %v", err)
	}
	if activeSessions != 0 {
		t.Fatalf("после owner-recover осталось %d активных сессий", activeSessions)
	}
	if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", setupToken, "", ""); reply.Status != http.StatusUnauthorized {
		t.Fatalf("прежняя сессия вернула %d, ожидался 401", reply.Status)
	}

	if count := env.count(t, "recovery_codes"); count != 0 {
		t.Fatalf("после owner-recover осталось %d резервных кодов", count)
	}
	var activeGrants int
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT count(*) FROM recovery_grants WHERE state = 'active'`).Scan(&activeGrants); err != nil {
		t.Fatalf("не удалось проверить grants: %v", err)
	}
	if activeGrants != 0 {
		t.Fatalf("после owner-recover осталось %d активных grants", activeGrants)
	}

	var transferState string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT state FROM ownership_transfers`).Scan(&transferState); err != nil {
		t.Fatalf("не удалось прочитать передачу: %v", err)
	}
	if transferState != "cancelled" {
		t.Fatalf("pending-передача state = %q, ожидался cancelled", transferState)
	}

	var (
		event, outcome, metadata, eventSpace, actor string
	)
	if err := env.schema.conn.QueryRow(ctx, `
		SELECT event, outcome, metadata::text, space_id, actor_membership_id
		FROM audit_events`).Scan(&event, &outcome, &metadata, &eventSpace, &actor); err != nil {
		t.Fatalf("не удалось прочитать аудит: %v", err)
	}
	if event != "owner_recover" || outcome != "success" {
		t.Fatalf("аудит: event=%q outcome=%q", event, outcome)
	}
	if eventSpace != owner.SpaceID || actor != owner.MembershipID {
		t.Fatalf("аудит ссылается на другие строки: space=%q actor=%q", eventSpace, actor)
	}
	if !strings.Contains(metadata, `"source"`) || !strings.Contains(metadata, `"target"`) {
		t.Fatalf("metadata не содержит закрытого набора полей: %s", metadata)
	}
	for _, secret := range []string{nextPassword, setupTestPassword, "$argon2id$", setupTestName, "127.0.0.1"} {
		if strings.Contains(metadata, secret) {
			t.Fatal("metadata аудита содержит секрет или личные данные")
		}
	}
	// Логин не должен попадать в metadata как значение поля.
	if strings.Contains(metadata, `"login"`) {
		t.Fatal("metadata аудита содержит поле логина")
	}

	// Старый пароль не работает, новый работает.
	if old := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword); old.Status != http.StatusUnauthorized {
		t.Fatalf("вход старым паролем вернул %d, ожидался 401", old.Status)
	}
	if fresh := env.login(t, env.newClient(t), setupTestLogin, nextPassword); fresh.Status != http.StatusOK {
		t.Fatalf("вход новым паролем вернул %d: %s", fresh.Status, fresh.string(t))
	}

	// HTTP-маршрута owner-recover нет.
	if route := env.post(t, "/v1/owner-recover", "{}"); route.Status != http.StatusNotFound {
		t.Fatalf("POST /v1/owner-recover вернул %d, ожидался 404", route.Status)
	}
}

// TestOwnerRecoverUsesCurrentOwnerPointer проверяет, что после смены
// owner_membership_id команда выбирает нового владельца, а не первый аккаунт.
func TestOwnerRecoverUsesCurrentOwnerPointer(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	owner := env.readOwner(t)
	memberAccountID, memberMembershipID := env.insertSecondActiveMember(t, "new-owner")
	ctx := testContext(t)

	if _, err := env.schema.conn.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`,
		owner.SpaceID, memberMembershipID); err != nil {
		t.Fatalf("не удалось сменить указатель владельца: %v", err)
	}

	oldOwnerAccountID := env.accountIDByLogin(t, setupTestLogin)
	var beforeOldHash, beforeNewHash []byte
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, oldOwnerAccountID,
	).Scan(&beforeOldHash); err != nil {
		t.Fatalf("не удалось прочитать старый пароль: %v", err)
	}
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, memberAccountID,
	).Scan(&beforeNewHash); err != nil {
		t.Fatalf("не удалось прочитать пароль нового владельца: %v", err)
	}

	const nextPassword = "пароль нового владельца после смены указателя"
	if _, err := ownerrecover.New(env.pool).Recover(ctx, nextPassword); err != nil {
		t.Fatalf("owner-recover вернул ошибку: %v", err)
	}

	var afterOldHash, afterNewHash []byte
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, owner.AccountID,
	).Scan(&afterOldHash); err != nil {
		t.Fatalf("не удалось прочитать старый пароль: %v", err)
	}
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, memberAccountID,
	).Scan(&afterNewHash); err != nil {
		t.Fatalf("не удалось прочитать пароль нового владельца: %v", err)
	}
	if string(afterOldHash) != string(beforeOldHash) {
		t.Fatal("owner-recover изменил пароль прежнего владельца")
	}
	if string(afterNewHash) == string(beforeNewHash) {
		t.Fatal("owner-recover не изменил пароль нового владельца")
	}
	ok, err := password.Verify(nextPassword, afterNewHash)
	if err != nil || !ok {
		t.Fatalf("новый пароль не подтверждается: %v", err)
	}

	var pointer string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT owner_membership_id FROM spaces WHERE id = $1`, owner.SpaceID).Scan(&pointer); err != nil {
		t.Fatalf("не удалось прочитать указатель: %v", err)
	}
	if pointer != memberMembershipID {
		t.Fatalf("owner-recover изменил указатель владельца: %q", pointer)
	}
	var actor string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT actor_membership_id FROM audit_events`).Scan(&actor); err != nil {
		t.Fatalf("не удалось прочитать аудит: %v", err)
	}
	if actor != memberMembershipID {
		t.Fatalf("аудит указывает на %q, ожидался новый владелец %q", actor, memberMembershipID)
	}

	// Коды прежнего владельца не аннулируются: команда нацелена только на
	// текущего владельца.
	if count := env.count(t, "recovery_codes"); count != 10 {
		t.Fatalf("коды прежнего владельца изменились: %d", count)
	}
}

// TestOwnerRecoverRejectsInvalidState проверяет безопасные отказы без
// разрушительных изменений.
func TestOwnerRecoverRejectsInvalidState(t *testing.T) {
	t.Run("нет пространства", func(t *testing.T) {
		env := newSetupEnvironment(t)
		if _, err := ownerrecover.New(env.pool).Recover(testContext(t), "пароль без пространства"); !errors.Is(err, ownerrecover.ErrNoOwner) {
			t.Fatalf("ошибка = %v, ожидался ErrNoOwner", err)
		}
	})

	t.Run("указатель владельца пуст", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
		before := env.readOwner(t)
		if _, err := env.schema.conn.Exec(testContext(t),
			`UPDATE spaces SET owner_membership_id = NULL`); err != nil {
			t.Fatalf("не удалось снять указатель: %v", err)
		}
		if _, err := ownerrecover.New(env.pool).Recover(testContext(t), "пароль при пустом указателе"); !errors.Is(err, ownerrecover.ErrInvalidState) {
			t.Fatalf("ошибка = %v, ожидался ErrInvalidState", err)
		}
		after := env.readOwnerWithoutPointer(t)
		if string(after.PasswordHash) != string(before.PasswordHash) {
			t.Fatal("пароль изменён при некорректном состоянии")
		}
	})

	t.Run("членство владельца завершено", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
		before := env.readOwner(t)
		if _, err := env.schema.conn.Exec(testContext(t), `
			UPDATE memberships
			SET state = 'ended', ended_at = now(), purge_due_at = now() + interval '720 hours'
			WHERE id = $1`, before.MembershipID); err != nil {
			t.Fatalf("не удалось завершить членство: %v", err)
		}
		if _, err := ownerrecover.New(env.pool).Recover(testContext(t), "пароль при завершённом членстве"); !errors.Is(err, ownerrecover.ErrInvalidState) {
			t.Fatalf("ошибка = %v, ожидался ErrInvalidState", err)
		}
		var hash []byte
		if err := env.schema.conn.QueryRow(testContext(t),
			`SELECT password_hash FROM accounts WHERE id = $1`, before.AccountID).Scan(&hash); err != nil {
			t.Fatalf("не удалось прочитать пароль: %v", err)
		}
		if string(hash) != string(before.PasswordHash) {
			t.Fatal("пароль изменён при завершённом членстве")
		}
	})

	t.Run("откат при ошибке аудита", func(t *testing.T) {
		env := newSetupEnvironment(t)
		setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
		setupToken := sessionCookie(t, setupResponse)
		before := env.readOwner(t)
		ctx := testContext(t)
		if _, err := env.schema.conn.Exec(ctx, `
			CREATE FUNCTION fs_test_fail_audit() RETURNS trigger AS $$
			BEGIN
				RAISE EXCEPTION 'audit insert blocked';
			END;
			$$ LANGUAGE plpgsql;
			CREATE TRIGGER fs_test_fail_audit
			BEFORE INSERT ON audit_events
			FOR EACH ROW EXECUTE FUNCTION fs_test_fail_audit();`); err != nil {
			t.Fatalf("не удалось создать тестовый триггер: %v", err)
		}
		if _, err := ownerrecover.New(env.pool).Recover(ctx, "пароль при ошибке аудита"); !errors.Is(err, ownerrecover.ErrUnavailable) {
			t.Fatalf("ошибка = %v, ожидался ErrUnavailable", err)
		}
		after := env.readOwner(t)
		if string(after.PasswordHash) != string(before.PasswordHash) {
			t.Fatal("пароль изменён при откате")
		}
		if count := env.count(t, "recovery_codes"); count != 10 {
			t.Fatalf("коды изменены при откате: %d", count)
		}
		if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", setupToken, "", ""); reply.Status != http.StatusOK {
			t.Fatalf("сессия отозвана при откате: %d", reply.Status)
		}
		var accounts, memberships int
		if err := env.schema.conn.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM accounts), (SELECT count(*) FROM memberships)`).Scan(&accounts, &memberships); err != nil {
			t.Fatalf("не удалось проверить состав: %v", err)
		}
		if accounts != 1 || memberships != 1 {
			t.Fatalf("откат изменил состав: accounts=%d memberships=%d", accounts, memberships)
		}
	})
}

// readOwnerWithoutPointer читает аккаунт владельца, когда указатель снят.
func (e *setupEnvironment) readOwnerWithoutPointer(t *testing.T) ownerRow {
	t.Helper()
	var row ownerRow
	if err := e.schema.conn.QueryRow(testContext(t), `
		SELECT a.login, a.display_name, a.state, a.password_hash, a.password_changed_at
		FROM accounts a
		WHERE a.state = 'active'`).Scan(
		&row.AccountLogin, &row.AccountName, &row.AccountState,
		&row.PasswordHash, &row.PasswordChanged,
	); err != nil {
		t.Fatalf("не удалось прочитать аккаунт: %v", err)
	}
	return row
}

// TestOwnerRecoverTimeIsRecorded проверяет, что событие аудита содержит время.
func TestOwnerRecoverTimeIsRecorded(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	started := time.Now().Add(-time.Minute)
	if _, err := ownerrecover.New(env.pool).Recover(testContext(t), "пароль с проверкой времени"); err != nil {
		t.Fatalf("owner-recover вернул ошибку: %v", err)
	}
	var at time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT at FROM audit_events`).Scan(&at); err != nil {
		t.Fatalf("не удалось прочитать время аудита: %v", err)
	}
	if at.Before(started) || at.After(time.Now().Add(time.Minute)) {
		t.Fatalf("время аудита %s вне ожидаемого окна", at)
	}
}
