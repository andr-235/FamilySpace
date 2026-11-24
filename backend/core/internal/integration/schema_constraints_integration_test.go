//go:build integration

package integration

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestOneActiveSpaceAndPurgedReuse проверяет частичный уникальный индекс
// единственного действующего пространства и возможность новой настройки
// после purged.
func TestOneActiveSpaceAndPurgedReuse(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	first := insertSpace(t, ctx, schema.conn, "active")

	expectExecViolation(t, ctx, schema.conn,
		"второе действующее пространство", sqlStateUniqueViolation, "spaces_one_active_key",
		`INSERT INTO spaces (state) VALUES ('active')`)
	expectExecViolation(t, ctx, schema.conn,
		"второе пространство в pending_deletion", sqlStateUniqueViolation, "spaces_one_active_key",
		`INSERT INTO spaces (state) VALUES ('pending_deletion')`)
	expectExecViolation(t, ctx, schema.conn,
		"второе пространство в purging", sqlStateUniqueViolation, "spaces_one_active_key",
		`INSERT INTO spaces (state, purge_started_at) VALUES ('purging', now())`)

	if _, err := schema.conn.Exec(ctx,
		`UPDATE spaces SET state = 'purged', purged_at = now() WHERE id = $1`, first); err != nil {
		t.Fatalf("не удалось перевести пространство в purged: %v", err)
	}

	second := insertSpace(t, ctx, schema.conn, "active")
	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM spaces WHERE state <> 'purged'`); got != 1 {
		t.Fatalf("действующих пространств %d, ожидалось 1", got)
	}
	if got := countRows(t, ctx, schema.conn, `SELECT count(*) FROM spaces`); got != 2 {
		t.Fatalf("всего пространств %d, ожидалось 2", got)
	}

	var firstState, secondState string
	if err := schema.conn.QueryRow(ctx, `
		SELECT (SELECT state FROM spaces WHERE id = $1), (SELECT state FROM spaces WHERE id = $2)`,
		first, second).Scan(&firstState, &secondState); err != nil {
		t.Fatalf("не удалось прочитать итоговые состояния пространств: %v", err)
	}
	if firstState != "purged" || secondState != "active" {
		t.Fatalf("состояния пространств %q и %q, ожидались purged и active", firstState, secondState)
	}
}

// TestMembershipLimits проверяет слоты 1 и 2, третье активное членство, одно
// активное членство на аккаунт и освобождение слота завершённым членством.
func TestMembershipLimits(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")
	first := insertAccount(t, ctx, schema.conn, "member-one")
	second := insertAccount(t, ctx, schema.conn, "member-two")
	third := insertAccount(t, ctx, schema.conn, "member-three")

	firstMembership := insertActiveMembership(t, ctx, schema.conn, space, first, 1)

	expectExecViolation(t, ctx, schema.conn,
		"второе активное членство одного аккаунта", sqlStateUniqueViolation, "memberships_account_active_key",
		`INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		 VALUES ($1, $2, 2, 'active', 'Участник 2')`, space, first)

	secondMembership := insertActiveMembership(t, ctx, schema.conn, space, second, 2)

	expectExecViolation(t, ctx, schema.conn,
		"третье активное членство в занятом слоте", sqlStateUniqueViolation, "memberships_space_slot_active_key",
		`INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		 VALUES ($1, $2, 1, 'active', 'Участник 3')`, space, third)
	expectExecViolation(t, ctx, schema.conn,
		"повторное занятие слота 2", sqlStateUniqueViolation, "memberships_space_slot_active_key",
		`INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		 VALUES ($1, $2, 2, 'active', 'Участник 3')`, space, third)

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM memberships WHERE state = 'active'`); got != 2 {
		t.Fatalf("активных членств %d, ожидалось 2", got)
	}

	if _, err := schema.conn.Exec(ctx, `
		UPDATE memberships
		SET state = 'ended', ended_at = now(), purge_due_at = now() + interval '720 hours'
		WHERE id = $1`, secondMembership); err != nil {
		t.Fatalf("не удалось завершить членство: %v", err)
	}

	thirdMembership := insertActiveMembership(t, ctx, schema.conn, space, third, 2)
	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM memberships WHERE state = 'active'`); got != 2 {
		t.Fatalf("после освобождения слота активных членств %d, ожидалось 2", got)
	}

	var endedState, purgeDue string
	if err := schema.conn.QueryRow(ctx, `
		SELECT state, (purge_due_at IS NOT NULL)::text
		FROM memberships WHERE id = $1`, secondMembership).Scan(&endedState, &purgeDue); err != nil {
		t.Fatalf("не удалось прочитать завершённое членство: %v", err)
	}
	if endedState != "ended" || purgeDue != "true" {
		t.Fatalf("завершённое членство state=%q purge_due_set=%q", endedState, purgeDue)
	}

	if firstMembership == thirdMembership {
		t.Fatal("фикстура членств некорректна: идентификаторы совпали")
	}
}

// TestInvalidStatesAndValues проверяет отказ PostgreSQL на недопустимые
// состояния, слоты, логины, длины хешей и NULL в обязательных полях.
func TestInvalidStatesAndValues(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")
	account := insertAccount(t, ctx, schema.conn, "alice")

	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
		VALUES ($1, $2, $3, 'full', now() + interval '7 days')`,
		account, hashOf("session-dup"), hashOf("csrf-dup")); err != nil {
		t.Fatalf("не удалось создать сессию для проверки уникальности: %v", err)
	}
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO recovery_codes (account_id, code_hash) VALUES ($1, $2)`,
		account, hashOf("code-dup")); err != nil {
		t.Fatalf("не удалось создать резервный код для проверки уникальности: %v", err)
	}

	cases := []struct {
		label      string
		sql        string
		args       []any
		code       string
		constraint string
	}{
		{
			label: "неизвестное состояние пространства",
			sql:   `INSERT INTO spaces (state) VALUES ('deleted')`,
			code:  sqlStateCheckViolation, constraint: "spaces_state_check",
		},
		{
			label: "purged без времени очистки",
			sql:   `INSERT INTO spaces (state) VALUES ('purged')`,
			code:  sqlStateCheckViolation, constraint: "spaces_purged_at_check",
		},
		{
			label: "active с началом очистки",
			sql:   `INSERT INTO spaces (state, purge_started_at) VALUES ('active', now())`,
			code:  sqlStateCheckViolation, constraint: "spaces_purge_started_state_check",
		},
		{
			label: "NULL в обязательном состоянии пространства",
			sql:   `INSERT INTO spaces (state) VALUES (NULL)`,
			code:  sqlStateNotNullViolation,
		},
		{
			label: "неизвестное состояние аккаунта",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state, purge_due_at)
			      VALUES ('disabled-user', 'Имя', $1, now(), 'disabled', now() + interval '720 hours')`,
			args: []any{hashOf("password:disabled")},
			code: sqlStateCheckViolation, constraint: "accounts_state_check",
		},
		{
			label: "логин в верхнем регистре",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
			      VALUES ('Alice', 'Имя', $1, now(), 'active')`,
			args: []any{hashOf("password:Alice")},
			code: sqlStateCheckViolation, constraint: "accounts_login_check",
		},
		{
			label: "слишком короткий логин",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
			      VALUES ('ab', 'Имя', $1, now(), 'active')`,
			args: []any{hashOf("password:ab")},
			code: sqlStateCheckViolation, constraint: "accounts_login_check",
		},
		{
			label: "логин вне латиницы",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
			      VALUES ('абв', 'Имя', $1, now(), 'active')`,
			args: []any{hashOf("password:абв")},
			code: sqlStateCheckViolation, constraint: "accounts_login_check",
		},
		{
			label: "повтор логина",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
			      VALUES ('alice', 'Имя', $1, now(), 'active')`,
			args: []any{hashOf("password:alice-dup")},
			code: sqlStateUniqueViolation, constraint: "accounts_login_key",
		},
		{
			label: "pending_deletion без срока очистки",
			sql: `INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
			      VALUES ('pending-user', 'Имя', $1, now(), 'pending_deletion')`,
			args: []any{hashOf("password:pending")},
			code: sqlStateCheckViolation, constraint: "accounts_purge_due_at_check",
		},
		{
			label: "слот 3",
			sql: `INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
			      VALUES ($1, $2, 3, 'active', 'Участник 1')`,
			args: []any{space, account},
			code: sqlStateCheckViolation, constraint: "memberships_slot_check",
		},
		{
			label: "неизвестное состояние членства",
			sql: `INSERT INTO memberships (space_id, account_id, slot, state, author_alias, ended_at, purge_due_at)
			      VALUES ($1, $2, 1, 'pending', 'Участник 1', now(), now() + interval '720 hours')`,
			args: []any{space, account},
			code: sqlStateCheckViolation, constraint: "memberships_state_check",
		},
		{
			label: "пустая неличная подпись",
			sql: `INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
			      VALUES ($1, $2, 1, 'active', '   ')`,
			args: []any{space, account},
			code: sqlStateCheckViolation, constraint: "memberships_author_alias_check",
		},
		{
			label: "active членство с временем завершения",
			sql: `INSERT INTO memberships (space_id, account_id, slot, state, author_alias, ended_at)
			      VALUES ($1, $2, 1, 'active', 'Участник 1', now())`,
			args: []any{space, account},
			code: sqlStateCheckViolation, constraint: "memberships_ended_at_check",
		},
		{
			label: "неизвестный scope сессии",
			sql: `INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
			      VALUES ($1, $2, $3, 'admin', now() + interval '7 days')`,
			args: []any{account, hashOf("session-scope"), hashOf("csrf-scope")},
			code: sqlStateCheckViolation, constraint: "sessions_scope_check",
		},
		{
			label: "хеш сессии не SHA-256",
			sql: `INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
			      VALUES ($1, $2, $3, 'full', now() + interval '7 days')`,
			args: []any{account, hashOf("session-short")[:31], hashOf("csrf-short")},
			code: sqlStateCheckViolation, constraint: "sessions_token_hash_check",
		},
		{
			label: "повтор хеша сессии",
			sql: `INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
			      VALUES ($1, $2, $3, 'full', now() + interval '7 days')`,
			args: []any{account, hashOf("session-dup"), hashOf("csrf-other")},
			code: sqlStateUniqueViolation, constraint: "sessions_token_hash_key",
		},
		{
			label: "повтор хеша резервного кода",
			sql:   `INSERT INTO recovery_codes (account_id, code_hash) VALUES ($1, $2)`,
			args:  []any{account, hashOf("code-dup")},
			code:  sqlStateUniqueViolation, constraint: "recovery_codes_code_hash_key",
		},
		{
			label: "хеш резервного кода не SHA-256",
			sql:   `INSERT INTO recovery_codes (account_id, code_hash) VALUES ($1, $2)`,
			args:  []any{account, hashOf("code-short")[:31]},
			code:  sqlStateCheckViolation, constraint: "recovery_codes_code_hash_check",
		},
		{
			label: "неизвестное состояние recovery grant",
			sql: `INSERT INTO recovery_grants (account_id, token_hash, expires_at, state)
			      VALUES ($1, $2, now() + interval '15 minutes', 'pending')`,
			args: []any{account, hashOf("grant-state")},
			code: sqlStateCheckViolation, constraint: "recovery_grants_state_check",
		},
		{
			label: "неизвестное состояние приглашения",
			sql: `INSERT INTO invitations (space_id, token_hash, expires_at, state)
			      VALUES ($1, $2, now() + interval '48 hours', 'pending')`,
			args: []any{space, hashOf("inv-state")},
			code: sqlStateCheckViolation, constraint: "invitations_state_check",
		},
		{
			label: "used приглашение без used_at",
			sql: `INSERT INTO invitations (space_id, token_hash, expires_at, state)
			      VALUES ($1, $2, now() + interval '48 hours', 'used')`,
			args: []any{space, hashOf("inv-used")},
			code: sqlStateCheckViolation, constraint: "invitations_state_timestamps_check",
		},
		{
			label: "неизвестное состояние артефакта экспорта",
			sql: `INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, state)
			      VALUES ($1, $2, 'exports/state.json', now() + interval '1 hour', 'pending')`,
			args: []any{account, hashOf("export-state")},
			code: sqlStateCheckViolation, constraint: "export_artifacts_state_check",
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.label, func(t *testing.T) {
			expectExecViolation(t, ctx, schema.conn, testCase.label, testCase.code, testCase.constraint,
				testCase.sql, testCase.args...)
		})
	}
}

// TestOwnerPointerIntegrity проверяет транзакционную модель циклического
// внешнего ключа: пространство и владелец создаются вместе, указатель не
// ссылается на чужое или отсутствующее членство, а удаление владельца без
// обнуления указателя отклоняется.
func TestOwnerPointerIntegrity(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space, ownerMembership := insertSpaceWithOwner(t, ctx, schema.conn, "owner-one")

	var pointerMatches bool
	if err := schema.conn.QueryRow(ctx, `
		SELECT s.owner_membership_id = m.id AND m.space_id = s.id
		FROM spaces s JOIN memberships m ON m.id = s.owner_membership_id
		WHERE s.id = $1`, space).Scan(&pointerMatches); err != nil {
		t.Fatalf("не удалось прочитать указатель владельца: %v", err)
	}
	if !pointerMatches {
		t.Fatal("после COMMIT указатель владельца не согласован с членством")
	}

	purgedSpace := insertSpace(t, ctx, schema.conn, "purged")
	foreignAccount := insertAccount(t, ctx, schema.conn, "owner-foreign")
	foreignMembership := insertActiveMembership(t, ctx, schema.conn, purgedSpace, foreignAccount, 1)

	expectExecViolation(t, ctx, schema.conn,
		"владелец из чужого пространства", sqlStateForeignKeyViolation, "spaces_owner_membership_fk",
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`, space, foreignMembership)
	expectExecViolation(t, ctx, schema.conn,
		"владелец с отсутствующим членством", sqlStateForeignKeyViolation, "spaces_owner_membership_fk",
		`UPDATE spaces SET owner_membership_id = gen_random_uuid() WHERE id = $1`, space)
	expectExecViolation(t, ctx, schema.conn,
		"удаление члена-владельца при установленном указателе", sqlStateForeignKeyViolation, "spaces_owner_membership_fk",
		`DELETE FROM memberships WHERE id = $1`, ownerMembership)

	// Передача указателя другому членству того же пространства разрешена и
	// выполняется одним UPDATE. Слот 2 свободен.
	secondAccount := insertAccount(t, ctx, schema.conn, "owner-two")
	secondMembership := insertActiveMembership(t, ctx, schema.conn, space, secondAccount, 2)
	if _, err := schema.conn.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`, space, secondMembership); err != nil {
		t.Fatalf("не удалось атомарно сменить указатель владельца: %v", err)
	}

	if _, err := schema.conn.Exec(ctx, `DELETE FROM memberships WHERE id = $1`, ownerMembership); err != nil {
		t.Fatalf("прежний владелец не удалился после смены указателя: %v", err)
	}

	t.Run("rollback не оставляет частичного пространства", func(t *testing.T) {
		before := countRows(t, ctx, schema.conn, `SELECT count(*) FROM spaces`)
		tx, err := schema.conn.Begin(ctx)
		if err != nil {
			t.Fatalf("не удалось начать транзакцию: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		var partialSpace string
		if err := tx.QueryRow(ctx,
			`INSERT INTO spaces (state, purge_started_at, purged_at)
			 VALUES ('purged', now(), now()) RETURNING id`).Scan(&partialSpace); err != nil {
			t.Fatalf("не удалось создать пространство в транзакции: %v", err)
		}
		partialAccount := insertAccount(t, ctx, tx, "rollback-user")
		insertActiveMembership(t, ctx, tx, partialSpace, partialAccount, 1)

		if _, err := tx.Exec(ctx, `SELECT 1 / 0`); err == nil {
			t.Fatal("заведомо ошибочный оператор выполнился")
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("не удалось откатить транзакцию: %v", err)
		}

		if after := countRows(t, ctx, schema.conn, `SELECT count(*) FROM spaces`); after != before {
			t.Fatalf("после rollback пространств %d, было %d", after, before)
		}
		if got := countRows(t, ctx, schema.conn,
			`SELECT count(*) FROM accounts WHERE login = 'rollback-user'`); got != 0 {
			t.Fatalf("после rollback остался аккаунт: %d", got)
		}
	})
}

// TestInvitationsConstraints проверяет единственное активное приглашение,
// повторную выдачу после отзыва, уникальность хеша, актуальность состояния,
// а не времени, и согласованность после rollback.
func TestInvitationsConstraints(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")

	var firstInvitation string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO invitations (space_id, token_hash, expires_at, state)
		VALUES ($1, $2, now() + interval '48 hours', 'active')
		RETURNING id`, space, hashOf("invitation-1")).Scan(&firstInvitation); err != nil {
		t.Fatalf("не удалось создать активное приглашение: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"второе активное приглашение", sqlStateUniqueViolation, "invitations_space_active_key",
		`INSERT INTO invitations (space_id, token_hash, expires_at, state)
		 VALUES ($1, $2, now() + interval '48 hours', 'active')`, space, hashOf("invitation-2"))

	if _, err := schema.conn.Exec(ctx,
		`UPDATE invitations SET state = 'revoked', revoked_at = now() WHERE id = $1`, firstInvitation); err != nil {
		t.Fatalf("не удалось отозвать приглашение: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"повтор хеша отозванного приглашения", sqlStateUniqueViolation, "invitations_token_hash_key",
		`INSERT INTO invitations (space_id, token_hash, expires_at, state)
		 VALUES ($1, $2, now() + interval '48 hours', 'active')`, space, hashOf("invitation-1"))

	var secondInvitation string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO invitations (space_id, token_hash, expires_at, state)
		VALUES ($1, $2, now() + interval '48 hours', 'active')
		RETURNING id`, space, hashOf("invitation-3")).Scan(&secondInvitation); err != nil {
		t.Fatalf("повторная выдача приглашения после отзыва не удалась: %v", err)
	}

	if _, err := schema.conn.Exec(ctx,
		`UPDATE invitations SET state = 'revoked', revoked_at = now() WHERE id = $1`, secondInvitation); err != nil {
		t.Fatalf("не удалось отозвать второе приглашение: %v", err)
	}

	// Активность определяется state, а не expires_at > now(): строка с уже
	// прошедшим сроком всё равно занимает единственное активное место.
	var expiredInvitation string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO invitations (space_id, token_hash, created_at, expires_at, state)
		VALUES ($1, $2, now() - interval '2 hours', now() - interval '1 hour', 'active')
		RETURNING id`, space, hashOf("invitation-expired-time")).Scan(&expiredInvitation); err != nil {
		t.Fatalf("не удалось создать активное приглашение с прошедшим expires_at: %v", err)
	}
	expectExecViolation(t, ctx, schema.conn,
		"второе активное приглашение при истёкшем по времени первом", sqlStateUniqueViolation,
		"invitations_space_active_key",
		`INSERT INTO invitations (space_id, token_hash, expires_at, state)
		 VALUES ($1, $2, now() + interval '48 hours', 'active')`, space, hashOf("invitation-4"))

	expectExecViolation(t, ctx, schema.conn,
		"приглашение с несуществующим пространством", sqlStateForeignKeyViolation, "invitations_space_id_fkey",
		`INSERT INTO invitations (space_id, token_hash, expires_at, state)
		 VALUES (gen_random_uuid(), $1, now() + interval '48 hours', 'active')`, hashOf("invitation-fk"))

	t.Run("rollback сохраняет прежнее активное приглашение", func(t *testing.T) {
		tx, err := schema.conn.Begin(ctx)
		if err != nil {
			t.Fatalf("не удалось начать транзакцию: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		if _, err := tx.Exec(ctx,
			`UPDATE invitations SET state = 'revoked', revoked_at = now() WHERE id = $1`, expiredInvitation); err != nil {
			t.Fatalf("не удалось отозвать приглашение в транзакции: %v", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO invitations (space_id, token_hash, expires_at, state)
			VALUES ($1, $2, now() + interval '48 hours', 'active')`,
			space, hashOf("invitation-rollback")); err != nil {
			t.Fatalf("не удалось создать приглашение в транзакции: %v", err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 / 0`); err == nil {
			t.Fatal("заведомо ошибочный оператор выполнился")
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("не удалось откатить транзакцию: %v", err)
		}

		var state string
		if err := schema.conn.QueryRow(ctx,
			`SELECT state FROM invitations WHERE id = $1`, expiredInvitation).Scan(&state); err != nil {
			t.Fatalf("не удалось прочитать приглашение после rollback: %v", err)
		}
		if state != "active" {
			t.Fatalf("после rollback состояние %q, ожидалось active", state)
		}
		if got := countRows(t, ctx, schema.conn,
			`SELECT count(*) FROM invitations WHERE state = 'active'`); got != 1 {
			t.Fatalf("после rollback активных приглашений %d, ожидалось 1", got)
		}
	})
}

// TestOwnershipTransfersConstraints проверяет единственную pending-передачу,
// повторную инициацию после отмены, принадлежность членств пространству и
// согласованность после rollback.
func TestOwnershipTransfersConstraints(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space, fromMembership := insertSpaceWithOwner(t, ctx, schema.conn, "transfer-owner")
	secondAccount := insertAccount(t, ctx, schema.conn, "transfer-participant")
	toMembership := insertActiveMembership(t, ctx, schema.conn, space, secondAccount, 2)

	var firstTransfer string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')
		RETURNING id`, space, fromMembership, toMembership).Scan(&firstTransfer); err != nil {
		t.Fatalf("не удалось создать pending-передачу: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"вторая pending-передача", sqlStateUniqueViolation, "ownership_transfers_space_pending_key",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		 VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')`,
		space, fromMembership, toMembership)

	if _, err := schema.conn.Exec(ctx,
		`UPDATE ownership_transfers SET state = 'cancelled' WHERE id = $1`, firstTransfer); err != nil {
		t.Fatalf("не удалось отменить передачу: %v", err)
	}

	var secondTransfer string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')
		RETURNING id`, space, fromMembership, toMembership).Scan(&secondTransfer); err != nil {
		t.Fatalf("повторная инициация после отмены не удалась: %v", err)
	}
	if _, err := schema.conn.Exec(ctx,
		`UPDATE ownership_transfers SET state = 'cancelled' WHERE id = $1`, secondTransfer); err != nil {
		t.Fatalf("не удалось отменить вторую передачу: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"передача самому себе", sqlStateCheckViolation, "ownership_transfers_members_check",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		 VALUES ($1, $2, $2, now() + interval '24 hours', 'pending')`, space, fromMembership)
	expectExecViolation(t, ctx, schema.conn,
		"неизвестное состояние передачи", sqlStateCheckViolation, "ownership_transfers_state_check",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		 VALUES ($1, $2, $3, now() + interval '24 hours', 'done')`, space, fromMembership, toMembership)
	expectExecViolation(t, ctx, schema.conn,
		"confirmed без confirmed_at", sqlStateCheckViolation, "ownership_transfers_confirmed_check",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		 VALUES ($1, $2, $3, now() + interval '24 hours', 'confirmed')`, space, fromMembership, toMembership)
	expectExecViolation(t, ctx, schema.conn,
		"истечение не позже начала", sqlStateCheckViolation, "ownership_transfers_expiry_check",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, initiated_at, expires_at, state)
		 VALUES ($1, $2, $3, now(), now(), 'pending')`, space, fromMembership, toMembership)

	purgedSpace := insertSpace(t, ctx, schema.conn, "purged")
	foreignAccount := insertAccount(t, ctx, schema.conn, "transfer-foreign")
	foreignMembership := insertActiveMembership(t, ctx, schema.conn, purgedSpace, foreignAccount, 1)
	expectExecViolation(t, ctx, schema.conn,
		"членство из чужого пространства", sqlStateForeignKeyViolation, "ownership_transfers_to_membership_fk",
		`INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		 VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')`,
		space, fromMembership, foreignMembership)

	t.Run("rollback сохраняет состояние передач", func(t *testing.T) {
		var pendingTransfer string
		if err := schema.conn.QueryRow(ctx, `
			INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
			VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')
			RETURNING id`, space, fromMembership, toMembership).Scan(&pendingTransfer); err != nil {
			t.Fatalf("не удалось создать передачу для rollback: %v", err)
		}

		tx, err := schema.conn.Begin(ctx)
		if err != nil {
			t.Fatalf("не удалось начать транзакцию: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		if _, err := tx.Exec(ctx,
			`UPDATE ownership_transfers SET state = 'confirmed', confirmed_at = now() WHERE id = $1`,
			pendingTransfer); err != nil {
			t.Fatalf("не удалось подтвердить передачу в транзакции: %v", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`, space, toMembership); err != nil {
			t.Fatalf("не удалось сменить владельца в транзакции: %v", err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 / 0`); err == nil {
			t.Fatal("заведомо ошибочный оператор выполнился")
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("не удалось откатить транзакцию: %v", err)
		}

		var state string
		var ownerIsFrom bool
		if err := schema.conn.QueryRow(ctx, `
			SELECT t.state, s.owner_membership_id = $3
			FROM ownership_transfers t JOIN spaces s ON s.id = t.space_id
			WHERE t.id = $1 AND s.id = $2`, pendingTransfer, space, fromMembership).Scan(&state, &ownerIsFrom); err != nil {
			t.Fatalf("не удалось прочитать состояние после rollback: %v", err)
		}
		if state != "pending" || !ownerIsFrom {
			t.Fatalf("после rollback state=%q owner_is_from=%t", state, ownerIsFrom)
		}
	})
}

// TestAccountCleanupCascades проверяет удаление дочерних записей доступа вместе
// с аккаунтом, защиту активного членства внешним ключом и обезличивание аудита.
func TestAccountCleanupCascades(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	account := insertAccount(t, ctx, schema.conn, "cleanup-user")
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
		VALUES ($1, $2, $3, 'full', now() + interval '7 days')`,
		account, hashOf("cleanup-session"), hashOf("cleanup-csrf")); err != nil {
		t.Fatalf("не удалось создать сессию: %v", err)
	}
	if _, err := schema.conn.Exec(ctx,
		`INSERT INTO recovery_codes (account_id, code_hash) VALUES ($1, $2)`,
		account, hashOf("cleanup-code")); err != nil {
		t.Fatalf("не удалось создать резервный код: %v", err)
	}
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO recovery_grants (account_id, token_hash, expires_at, state)
		VALUES ($1, $2, now() + interval '15 minutes', 'active')`,
		account, hashOf("cleanup-grant")); err != nil {
		t.Fatalf("не удалось создать recovery grant: %v", err)
	}
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, state)
		VALUES ($1, $2, 'exports/cleanup/one.zip', now() + interval '1 hour', 'ready')`,
		account, hashOf("cleanup-export")); err != nil {
		t.Fatalf("не удалось создать артефакт экспорта: %v", err)
	}

	if _, err := schema.conn.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, account); err != nil {
		t.Fatalf("не удалось удалить аккаунт без членства: %v", err)
	}
	for _, table := range []string{"sessions", "recovery_codes", "recovery_grants", "export_artifacts"} {
		if got := countRows(t, ctx, schema.conn,
			`SELECT count(*) FROM `+table+` WHERE account_id = $1`, account); got != 0 {
			t.Fatalf("после удаления аккаунта в %s осталось %d записей", table, got)
		}
	}

	// Активное членство защищено внешним ключом: аккаунт нельзя удалить, пока
	// членство не завершено и не удалено шагом очистки.
	space := insertSpace(t, ctx, schema.conn, "active")
	member := insertAccount(t, ctx, schema.conn, "member-cleanup")
	membership := insertActiveMembership(t, ctx, schema.conn, space, member, 1)

	expectExecViolation(t, ctx, schema.conn,
		"удаление аккаунта с активным членством", sqlStateForeignKeyViolation,
		"memberships_account_id_fkey",
		`DELETE FROM accounts WHERE id = $1`, member)

	if _, err := schema.conn.Exec(ctx,
		`UPDATE memberships SET state = 'ended', ended_at = now(), purge_due_at = now() + interval '720 hours'
		 WHERE id = $1`, membership); err != nil {
		t.Fatalf("не удалось завершить членство: %v", err)
	}

	var auditEvent string
	if err := schema.conn.QueryRow(ctx, `
		INSERT INTO audit_events (event, space_id, actor_membership_id, outcome, metadata)
		VALUES ('membership_ended', $1, $2, 'left', '{"reason":"left"}'::jsonb)
		RETURNING id`, space, membership).Scan(&auditEvent); err != nil {
		t.Fatalf("не удалось создать событие аудита: %v", err)
	}

	if _, err := schema.conn.Exec(ctx, `DELETE FROM memberships WHERE id = $1`, membership); err != nil {
		t.Fatalf("не удалось удалить завершённое членство: %v", err)
	}
	if _, err := schema.conn.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, member); err != nil {
		t.Fatalf("не удалось удалить аккаунт после удаления членства: %v", err)
	}

	var actorNull bool
	if err := schema.conn.QueryRow(ctx,
		`SELECT actor_membership_id IS NULL FROM audit_events WHERE id = $1`, auditEvent).Scan(&actorNull); err != nil {
		t.Fatalf("не удалось прочитать событие аудита: %v", err)
	}
	if !actorNull {
		t.Fatal("при удалении членства actor_membership_id не обнулился")
	}

	if _, err := schema.conn.Exec(ctx, `DELETE FROM spaces WHERE id = $1`, space); err != nil {
		t.Fatalf("не удалось удалить пространство: %v", err)
	}
	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM audit_events WHERE id = $1`, auditEvent); got != 0 {
		t.Fatal("событие аудита не удалилось вместе с пространством")
	}
}

// TestPurgeObjectsIdempotent проверяет составной первичный ключ манифеста S3:
// повторная запись не создаёт дубликат и не сбрасывает deleted_at.
func TestPurgeObjectsIdempotent(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")
	if _, err := schema.conn.Exec(ctx,
		`INSERT INTO purge_objects (space_id, object_key) VALUES ($1, 'shared/first.jpg')`, space); err != nil {
		t.Fatalf("не удалось создать запись манифеста: %v", err)
	}

	var deletedAt time.Time
	if _, err := schema.conn.Exec(ctx,
		`UPDATE purge_objects SET deleted_at = now() WHERE space_id = $1 AND object_key = 'shared/first.jpg'`,
		space); err != nil {
		t.Fatalf("не удалось отметить удаление объекта: %v", err)
	}
	if err := schema.conn.QueryRow(ctx, `
		SELECT deleted_at FROM purge_objects WHERE space_id = $1 AND object_key = 'shared/first.jpg'`,
		space).Scan(&deletedAt); err != nil {
		t.Fatalf("не удалось прочитать deleted_at: %v", err)
	}

	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO purge_objects (space_id, object_key) VALUES ($1, 'shared/first.jpg')
		ON CONFLICT (space_id, object_key)
		DO UPDATE SET deleted_at = coalesce(purge_objects.deleted_at, excluded.deleted_at)`, space); err != nil {
		t.Fatalf("повторная запись манифеста завершилась ошибкой: %v", err)
	}

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM purge_objects WHERE space_id = $1`, space); got != 1 {
		t.Fatalf("в манифесте %d записей, ожидалась 1", got)
	}
	var preserved time.Time
	if err := schema.conn.QueryRow(ctx, `
		SELECT deleted_at FROM purge_objects WHERE space_id = $1 AND object_key = 'shared/first.jpg'`,
		space).Scan(&preserved); err != nil {
		t.Fatalf("не удалось прочитать deleted_at после повторной записи: %v", err)
	}
	if !preserved.Equal(deletedAt) {
		t.Fatalf("deleted_at изменился при повторной записи: %s → %s", deletedAt, preserved)
	}

	expectExecViolation(t, ctx, schema.conn,
		"манифест с несуществующим пространством", sqlStateForeignKeyViolation, "purge_objects_space_id_fkey",
		`INSERT INTO purge_objects (space_id, object_key) VALUES (gen_random_uuid(), 'shared/orphan.jpg')`)

	if _, err := schema.conn.Exec(ctx, `DELETE FROM spaces WHERE id = $1`, space); err != nil {
		t.Fatalf("не удалось удалить пространство: %v", err)
	}
	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM purge_objects WHERE space_id = $1`, space); got != 0 {
		t.Fatal("манифест не удалился вместе с пространством")
	}
}

// TestSharedHistoryAuthorContract фиксирует контракт общей истории на
// временной таблице: удаление аккаунта обнуляет author_id и сохраняет строку с
// неличной подписью. Это не реализация публикаций этапа 3.
func TestSharedHistoryAuthorContract(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	if _, err := schema.conn.Exec(ctx, `
		CREATE TABLE fs_it_shared_entries (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			author_id uuid NULL REFERENCES accounts (id) ON DELETE SET NULL,
			author_alias text NOT NULL,
			body text NOT NULL
		)`); err != nil {
		t.Fatalf("не удалось создать временную таблицу контракта общей истории: %v", err)
	}

	var deleteAction string
	if err := schema.conn.QueryRow(ctx, `
		SELECT con.confdeltype::text
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = $1 AND rel.relname = 'fs_it_shared_entries' AND con.contype = 'f'`,
		schema.name).Scan(&deleteAction); err != nil {
		t.Fatalf("не удалось прочитать внешний ключ временной таблицы: %v", err)
	}
	if deleteAction != "n" {
		t.Fatalf("ON DELETE для author_id = %q, ожидался SET NULL", deleteAction)
	}

	account := insertAccount(t, ctx, schema.conn, "history-author")
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO fs_it_shared_entries (author_id, author_alias, body)
		VALUES ($1, 'Участник 1', 'общая запись без персональных данных')`, account); err != nil {
		t.Fatalf("не удалось создать запись общей истории: %v", err)
	}

	if _, err := schema.conn.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, account); err != nil {
		t.Fatalf("не удалось удалить аккаунт автора: %v", err)
	}

	var authorNull bool
	var alias, body string
	if err := schema.conn.QueryRow(ctx, `
		SELECT author_id IS NULL, author_alias, body FROM fs_it_shared_entries`).Scan(&authorNull, &alias, &body); err != nil {
		t.Fatalf("не удалось прочитать обезличенную запись: %v", err)
	}
	if !authorNull {
		t.Fatal("author_id не обнулился при удалении аккаунта")
	}
	if alias != "Участник 1" {
		t.Fatalf("author_alias изменился: %q", alias)
	}
	if body != "общая запись без персональных данных" {
		t.Fatalf("тело записи изменилось: %q", body)
	}
	if got := countRows(t, ctx, schema.conn, `SELECT count(*) FROM fs_it_shared_entries`); got != 1 {
		t.Fatalf("записей общей истории %d, ожидалась 1", got)
	}
}

// TestAuditEventContractAndMetadata проверяет отсутствие полей для секретов и
// минимальное структурное ограничение metadata.
func TestAuditEventContractAndMetadata(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	forbidden := regexp.MustCompile(`(?i)(password|passwd|hash|token|secret|code|cookie|session|login|e-?mail|phone|user[_-]?agent|(^|[_-])ip([_-]|$)|name)`)
	rows, err := schema.conn.Query(ctx, `
		SELECT a.attname
		FROM pg_attribute a
		WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, pgx.Identifier{schema.name, "audit_events"}.Sanitize())
	if err != nil {
		t.Fatalf("не удалось прочитать столбцы audit_events: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatalf("не удалось прочитать столбец audit_events: %v", err)
		}
		if forbidden.MatchString(column) {
			t.Fatalf("в audit_events есть столбец %q, запрещённый контрактом аудита", column)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения столбцов audit_events: %v", err)
	}

	validMetadata := []struct {
		event    string
		outcome  string
		metadata string
	}{
		{"membership_ended", "left", `{"reason":"left"}`},
		{"membership_ended", "excluded", `{"reason":"excluded"}`},
		{"ownership_transfer_initiated", "success", `{"target":"second_member"}`},
		{"ownership_transfer_confirmed", "success", `{"role":"owner"}`},
		{"ownership_transfer_expired", "success", `{"reason":"expired"}`},
		{"ownership_transfer_cancelled", "success", `{"reason":"cancelled"}`},
		{"ownership_transfer_cancelled", "success", `{"by":"owner"}`},
		{"space_deletion_started", "success", `{"purge_days":720}`},
		{"space_deletion_cancelled", "success", `{"reason":"cancelled"}`},
		{"space_purge_started", "success", `{}`},
		{"owner_recover", "success", `{"source":"local_cli","target":"current_owner"}`},
	}
	for _, event := range validMetadata {
		if _, err := schema.conn.Exec(ctx, `
			INSERT INTO audit_events (event, outcome, metadata) VALUES ($1, $2, $3::jsonb)`,
			event.event, event.outcome, event.metadata); err != nil {
			t.Fatalf("допустимое событие %s с metadata %s отклонено: %v",
				event.event, event.metadata, err)
		}
	}

	invalidMetadata := []struct {
		name     string
		event    string
		outcome  string
		metadata string
	}{
		{"старое значение reason", "membership_ended", "left", `{"reason":"manual"}`},
		{"лишний ключ", "membership_ended", "left", `{"reason":"left","count":2}`},
		{"неверный тип значения", "membership_ended", "left", `{"reason":1}`},
		{"неверная цель передачи", "ownership_transfer_initiated", "success", `{"target":"first_member"}`},
		{"неверный источник отмены", "ownership_transfer_cancelled", "success", `{"by":"admin"}`},
		{"неверный срок пространства", "space_deletion_started", "success", `{"purge_days":30}`},
		{"неполный owner_recover", "owner_recover", "success", `{"source":"local_cli"}`},
		{"секрет в значении", "membership_ended", "left", `{"reason":"password=not-a-column"}`},
		{"вложенный объект", "membership_ended", "left", `{"reason":{"value":"left"}}`},
		{"массив", "membership_ended", "left", `[]`},
		{"строка", "membership_ended", "left", `"scalar"`},
	}
	for _, event := range invalidMetadata {
		event := event
		t.Run(event.name, func(t *testing.T) {
			expectExecViolation(t, ctx, schema.conn,
				"небезопасный metadata аудита", sqlStateCheckViolation, "audit_events_metadata_check",
				`INSERT INTO audit_events (event, outcome, metadata) VALUES ($1, $2, $3::jsonb)`,
				event.event, event.outcome, event.metadata)
		})
	}

	// Неверный результат события отвергается отдельным ограничением.
	expectExecViolation(t, ctx, schema.conn,
		"неверный outcome события", sqlStateCheckViolation, "audit_events_outcome_check",
		`INSERT INTO audit_events (event, outcome, metadata)
		 VALUES ('membership_ended', 'success', '{"reason":"left"}'::jsonb)`)

	if got := countRows(t, ctx, schema.conn, `SELECT count(*) FROM audit_events`); got != len(validMetadata) {
		t.Fatalf("событий аудита %d, ожидалось %d", got, len(validMetadata))
	}
}

// TestExportArtifactDownloadedState проверяет структурный контракт одноразовой
// выдачи артефакта: ready без downloaded_at и downloaded с downloaded_at.
func TestExportArtifactDownloadedState(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	account := insertAccount(t, ctx, schema.conn, "export-user")
	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, state)
		VALUES ($1, $2, 'exports/ready.zip', now() + interval '1 hour', 'ready')`,
		account, hashOf("export-ready")); err != nil {
		t.Fatalf("не удалось создать готовый артефакт: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"ready с downloaded_at", sqlStateCheckViolation, "export_artifacts_downloaded_check",
		`INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, downloaded_at, state)
		 VALUES ($1, $2, 'exports/bad.zip', now() + interval '1 hour', now(), 'ready')`,
		account, hashOf("export-bad-ready"))
	expectExecViolation(t, ctx, schema.conn,
		"downloaded без downloaded_at", sqlStateCheckViolation, "export_artifacts_downloaded_check",
		`INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, state)
		 VALUES ($1, $2, 'exports/bad2.zip', now() + interval '1 hour', 'downloaded')`,
		account, hashOf("export-bad-downloaded"))

	if _, err := schema.conn.Exec(ctx, `
		INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, downloaded_at, state)
		VALUES ($1, $2, 'exports/done.zip', now() + interval '1 hour', now(), 'downloaded')`,
		account, hashOf("export-done")); err != nil {
		t.Fatalf("не удалось создать скачанный артефакт: %v", err)
	}

	expectExecViolation(t, ctx, schema.conn,
		"повтор хеша токена артефакта", sqlStateUniqueViolation, "export_artifacts_token_hash_key",
		`INSERT INTO export_artifacts (account_id, token_hash, object_key, expires_at, state)
		 VALUES ($1, $2, 'exports/dup.zip', now() + interval '1 hour', 'ready')`,
		account, hashOf("export-ready"))
}

// TestErrorMessagesDoNotContainSecrets проверяет безопасность текста ошибок
// PostgreSQL, которые попадают в отчёты тестов.
func TestErrorMessagesDoNotContainSecrets(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	_, err := schema.conn.Exec(ctx, `INSERT INTO spaces (state) VALUES ('deleted')`)
	if err == nil {
		t.Fatal("недопустимое состояние пространства не отклонено")
	}
	if strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("ошибка ограничения содержит строку подключения: %s", err)
	}
	assertNoSecrets(t, "ошибка ограничения PostgreSQL", err.Error(), schema.dsn)
}
