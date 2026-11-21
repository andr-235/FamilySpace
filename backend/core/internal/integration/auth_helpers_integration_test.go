//go:build integration

package integration

import (
	"crypto/sha256"
	"testing"
	"time"
)

// storedSession — проверенное состояние строки sessions.
type storedSession struct {
	ID                string
	AccountID         string
	Scope             string
	TokenHash         []byte
	CSRFTokenHash     []byte
	CreatedAt         time.Time
	LastSeenAt        time.Time
	AbsoluteExpiresAt time.Time
	Revoked           bool
	RevokedReason     string
}

func (e *setupEnvironment) readSession(t *testing.T, token string) storedSession {
	t.Helper()
	sum := sha256.Sum256([]byte(token))
	var row storedSession
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT id, account_id, scope, token_hash, csrf_token_hash,
		       created_at, last_seen_at, absolute_expires_at,
		       revoked_at IS NOT NULL, coalesce(revoked_reason, '')
		FROM sessions
		WHERE token_hash = $1`,
		sum[:],
	).Scan(
		&row.ID, &row.AccountID, &row.Scope, &row.TokenHash, &row.CSRFTokenHash,
		&row.CreatedAt, &row.LastSeenAt, &row.AbsoluteExpiresAt,
		&row.Revoked, &row.RevokedReason,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать сессию по хешу токена: %v", err)
	}
	return row
}

func (e *setupEnvironment) sessionCount(t *testing.T) int {
	t.Helper()
	return e.count(t, "sessions")
}

func (e *setupEnvironment) activeSessionCount(t *testing.T) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM sessions WHERE revoked_at IS NULL`)
}

// setAccountPendingDeletion переводит аккаунт в pending_deletion с корректным
// сроком очистки.
func (e *setupEnvironment) setAccountPendingDeletion(t *testing.T, login string) {
	t.Helper()
	tag, err := e.schema.conn.Exec(testContext(t), `
		UPDATE accounts
		SET state = 'pending_deletion', purge_due_at = now() + interval '720 hours'
		WHERE login = $1`, login)
	if err != nil {
		t.Fatalf("не удалось перевести аккаунт в pending_deletion: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("pending_deletion затронул %d аккаунтов", tag.RowsAffected())
	}
}

// endMembershipByLogin завершает членство, сохраняя аккаунт активным.
func (e *setupEnvironment) endMembershipByLogin(t *testing.T, login string) {
	t.Helper()
	tag, err := e.schema.conn.Exec(testContext(t), `
		UPDATE memberships
		SET state = 'ended', ended_at = now(), purge_due_at = now() + interval '720 hours'
		WHERE account_id = (SELECT id FROM accounts WHERE login = $1)
		  AND state = 'active'`, login)
	if err != nil {
		t.Fatalf("не удалось завершить членство %q: %v", login, err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("завершение членства %q затронуло %d строк", login, tag.RowsAffected())
	}
}

// deleteAccountByLogin имитирует фактическую очистку: строки аккаунта больше
// нет. Сессии удаляются каскадом.
func (e *setupEnvironment) deleteAccountByLogin(t *testing.T, login string) {
	t.Helper()
	ctx := testContext(t)
	if _, err := e.schema.conn.Exec(ctx,
		`DELETE FROM memberships WHERE account_id = (SELECT id FROM accounts WHERE login = $1)`,
		login); err != nil {
		t.Fatalf("не удалось удалить членства тестового аккаунта: %v", err)
	}
	tag, err := e.schema.conn.Exec(ctx, `DELETE FROM accounts WHERE login = $1`, login)
	if err != nil {
		t.Fatalf("не удалось удалить тестовый аккаунт: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("удаление аккаунта затронуло %d строк", tag.RowsAffected())
	}
}

func (e *setupEnvironment) accountIDByLogin(t *testing.T, login string) string {
	t.Helper()
	var id string
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT id FROM accounts WHERE login = $1`, login).Scan(&id); err != nil {
		t.Fatalf("не удалось прочитать аккаунт %q: %v", login, err)
	}
	return id
}

func (e *setupEnvironment) spaceID(t *testing.T) string {
	t.Helper()
	var id string
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT id FROM spaces WHERE state <> 'purged'`).Scan(&id); err != nil {
		t.Fatalf("не удалось прочитать пространство: %v", err)
	}
	return id
}

func (e *setupEnvironment) insertSecondActiveMember(t *testing.T, login string) (accountID, membershipID string) {
	t.Helper()
	ctx := testContext(t)
	accountID = insertAccount(t, ctx, e.schema.conn, login)
	membershipID = insertActiveMembership(t, ctx, e.schema.conn, e.spaceID(t), accountID, 2)
	return accountID, membershipID
}
