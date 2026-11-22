//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

// twoMemberState — владелец, второй участник и их актуальные идентификаторы.
type twoMemberState struct {
	SpaceID string

	OwnerClient  *http.Client
	OwnerCSRF    string
	OwnerAccount string
	OwnerMember  string

	MemberClient  *http.Client
	MemberCSRF    string
	MemberAccount string
	MemberMember  string
}

// setupTwoMembers выполняет настройку и активацию приглашения, затем читает
// идентификаторы из PostgreSQL. Это реальный flow приложения, а не фикстура.
func (e *setupEnvironment) setupTwoMembers(t *testing.T) twoMemberState {
	t.Helper()

	ownerCSRF := e.setUpOwner(t)
	memberClient, memberCSRF, _ := e.activateParticipant(t)

	var state twoMemberState
	state.OwnerClient = e.client
	state.OwnerCSRF = ownerCSRF
	state.MemberClient = memberClient
	state.MemberCSRF = memberCSRF

	ctx := testContext(t)
	rows, err := e.schema.conn.Query(ctx, `
		SELECT m.space_id::text, a.login, m.account_id::text, m.id::text
		FROM memberships m
		JOIN accounts a ON a.id = m.account_id
		WHERE m.state = 'active'
		ORDER BY m.slot`)
	if err != nil {
		t.Fatalf("не удалось прочитать участников: %v", err)
	}
	defer rows.Close()

	for rows.Next() {
		var spaceID, login, accountID, membershipID string
		if err := rows.Scan(&spaceID, &login, &accountID, &membershipID); err != nil {
			t.Fatalf("не удалось прочитать участника: %v", err)
		}
		state.SpaceID = spaceID
		switch login {
		case setupTestLogin:
			state.OwnerAccount = accountID
			state.OwnerMember = membershipID
		case participantLogin:
			state.MemberAccount = accountID
			state.MemberMember = membershipID
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения участников: %v", err)
	}
	if state.SpaceID == "" || state.OwnerMember == "" || state.MemberMember == "" {
		t.Fatal("не удалось определить пространство и оба активных членства")
	}
	return state
}

func (e *setupEnvironment) initiateTransferAs(t *testing.T, client *http.Client,
	csrfToken, password string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": password})
	if err != nil {
		t.Fatalf("тело инициации передачи не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/ownership-transfer", string(body), csrfToken)
}

func (e *setupEnvironment) confirmTransferAs(t *testing.T, client *http.Client,
	csrfToken, password string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": password})
	if err != nil {
		t.Fatalf("тело подтверждения передачи не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/ownership-transfer/confirm", string(body), csrfToken)
}

func (e *setupEnvironment) cancelTransferAs(t *testing.T, client *http.Client,
	csrfToken string,
) setupResponse {
	t.Helper()
	return e.deleteAs(t, client, "/v1/ownership-transfer", csrfToken)
}

func (e *setupEnvironment) leaveAs(t *testing.T, client *http.Client, csrfToken string) setupResponse {
	t.Helper()
	return e.postAs(t, client, "/v1/membership/leave", "{}", csrfToken)
}

func (e *setupEnvironment) removeMemberAs(t *testing.T, client *http.Client,
	csrfToken, membershipID string,
) setupResponse {
	t.Helper()
	return e.deleteAs(t, client, "/v1/members/"+membershipID, csrfToken)
}

func (e *setupEnvironment) notificationsAs(t *testing.T, client *http.Client) setupResponse {
	t.Helper()
	return e.getAs(t, client, "/v1/notifications")
}

func (e *setupEnvironment) deleteAs(t *testing.T, client *http.Client,
	path, csrfToken string,
) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodDelete, e.server.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("запрос DELETE не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfToken != "" {
		request.Header.Set(session.CSRFHeader, csrfToken)
	}
	return e.do(t, client, request)
}

// ownershipRow — сохранённая передача владения.
type ownershipRow struct {
	ID               string
	SpaceID          string
	FromMembershipID string
	ToMembershipID   string
	InitiatedAt      time.Time
	ExpiresAt        time.Time
	ConfirmedAt      *time.Time
	State            string
}

func (e *setupEnvironment) latestTransfer(t *testing.T) ownershipRow {
	t.Helper()
	var row ownershipRow
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT id::text, space_id::text, from_membership_id::text, to_membership_id::text,
		       initiated_at, expires_at, confirmed_at, state
		FROM ownership_transfers
		ORDER BY initiated_at DESC, id DESC
		LIMIT 1`).Scan(
		&row.ID, &row.SpaceID, &row.FromMembershipID, &row.ToMembershipID,
		&row.InitiatedAt, &row.ExpiresAt, &row.ConfirmedAt, &row.State,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать передачу владения: %v", err)
	}
	return row
}

func (e *setupEnvironment) transferCount(t *testing.T, state string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM ownership_transfers WHERE state = $1`, state)
}

type membershipRow struct {
	ID          string
	SpaceID     string
	AccountID   string
	Slot        int
	State       string
	AuthorAlias string
	EndedAt     *time.Time
	PurgeDueAt  *time.Time
}

func (e *setupEnvironment) readMembership(t *testing.T, membershipID string) membershipRow {
	t.Helper()
	var row membershipRow
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT id::text, space_id::text, account_id::text, slot, state,
		       author_alias, ended_at, purge_due_at
		FROM memberships WHERE id = $1`, membershipID).Scan(
		&row.ID, &row.SpaceID, &row.AccountID, &row.Slot, &row.State,
		&row.AuthorAlias, &row.EndedAt, &row.PurgeDueAt,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать членство: %v", err)
	}
	return row
}

type accountRow struct {
	ID          string
	Login       string
	State       string
	PurgeDueAt  *time.Time
	Password    []byte
	ChangedAt   time.Time
	DisplayName string
}

func (e *setupEnvironment) readAccount(t *testing.T, accountID string) accountRow {
	t.Helper()
	var row accountRow
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT id::text, login, state, purge_due_at, password_hash, password_changed_at, display_name
		FROM accounts WHERE id = $1`, accountID).Scan(
		&row.ID, &row.Login, &row.State, &row.PurgeDueAt,
		&row.Password, &row.ChangedAt, &row.DisplayName,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать аккаунт: %v", err)
	}
	return row
}

func (e *setupEnvironment) spaceOwnerMembership(t *testing.T, spaceID string) string {
	t.Helper()
	var owner string
	err := e.schema.conn.QueryRow(testContext(t),
		`SELECT coalesce(owner_membership_id::text, '') FROM spaces WHERE id = $1`, spaceID,
	).Scan(&owner)
	if err != nil {
		t.Fatalf("не удалось прочитать владельца пространства: %v", err)
	}
	return owner
}

func (e *setupEnvironment) activeSessionsFor(t *testing.T, accountID string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM sessions WHERE account_id = $1 AND revoked_at IS NULL`, accountID)
}

// loginParticipant входит вторым участником и возвращает новый CSRF сессии.
func (e *setupEnvironment) loginParticipant(t *testing.T, client *http.Client) string {
	t.Helper()
	response := e.login(t, client, participantLogin, participantPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("вход участника вернул %d: %s", response.Status, response.string(t))
	}
	csrfToken, _ := response.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("ответ входа участника не содержит CSRF: %s", response.string(t))
	}
	return csrfToken
}

// loginOwner входит владельцем с указанным паролем и возвращает новый CSRF.
func (e *setupEnvironment) loginOwner(t *testing.T, client *http.Client, secret string) string {
	t.Helper()
	response := e.login(t, client, setupTestLogin, secret)
	if response.Status != http.StatusOK {
		t.Fatalf("вход владельца вернул %d: %s", response.Status, response.string(t))
	}
	csrfToken, _ := response.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("ответ входа владельца не содержит CSRF: %s", response.string(t))
	}
	return csrfToken
}

// notificationsOf читает уведомления из PostgreSQL для проверки содержимого
// без зависимости от HTTP-форматирования.
func (e *setupEnvironment) notificationsOf(t *testing.T, accountID string) []map[string]any {
	t.Helper()
	rows, err := e.schema.conn.Query(testContext(t), `
		SELECT kind, payload
		FROM notifications
		WHERE account_id = $1
		ORDER BY created_at, id`, accountID)
	if err != nil {
		t.Fatalf("не удалось прочитать уведомления: %v", err)
	}
	defer rows.Close()

	items := make([]map[string]any, 0, 4)
	for rows.Next() {
		var kind string
		var payload []byte
		if err := rows.Scan(&kind, &payload); err != nil {
			t.Fatalf("не удалось прочитать уведомление: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("payload уведомления не JSON: %v", err)
		}
		decoded["kind"] = kind
		items = append(items, decoded)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения уведомлений: %v", err)
	}
	return items
}

// sessionRevocationReasons возвращает причины отзыва сессий аккаунта.
func (e *setupEnvironment) sessionRevocationReasons(t *testing.T, accountID string) []string {
	t.Helper()
	rows, err := e.schema.conn.Query(testContext(t), `
		SELECT coalesce(revoked_reason, '')
		FROM sessions
		WHERE account_id = $1
		ORDER BY created_at, id`, accountID)
	if err != nil {
		t.Fatalf("не удалось прочитать причины отзыва: %v", err)
	}
	defer rows.Close()

	reasons := make([]string, 0, 2)
	for rows.Next() {
		var reason string
		if err := rows.Scan(&reason); err != nil {
			t.Fatalf("не удалось прочитать причину отзыва: %v", err)
		}
		reasons = append(reasons, reason)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения причин отзыва: %v", err)
	}
	return reasons
}

// countByState считает строки таблицы в указанном состоянии. Имя таблицы
// задаётся только литералом теста.
func (e *setupEnvironment) countByState(t *testing.T, table, state string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		"SELECT count(*) FROM "+table+" WHERE state = $1", state)
}

// countRowsKind считает уведомления указанного типа.
func (e *setupEnvironment) countRowsKind(t *testing.T, kind string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM notifications WHERE kind = $1`, kind)
}

// insertActiveInvitation создаёт активное приглашение напрямую. Через API его
// нельзя выпустить при двух активных участниках, поэтому защитный путь отзыва
// при инициации передачи проверяется на валидной по ограничениям строке.
func (e *setupEnvironment) insertActiveInvitation(t *testing.T, spaceID string) string {
	t.Helper()
	now := e.clock.Now().UTC()
	var id string
	err := e.schema.conn.QueryRow(testContext(t), `
		INSERT INTO invitations (space_id, token_hash, created_at, expires_at, state)
		VALUES ($1, decode(repeat('ab', 32), 'hex'), $2, $3, 'active')
		RETURNING id::text`, spaceID, now, now.Add(24*time.Hour)).Scan(&id)
	if err != nil {
		t.Fatalf("не удалось создать активное приглашение: %v", err)
	}
	return id
}

// invitationState читает состояние приглашения по идентификатору.
func (e *setupEnvironment) invitationState(t *testing.T, invitationID string) string {
	t.Helper()
	var state string
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT state FROM invitations WHERE id = $1`, invitationID).Scan(&state); err != nil {
		t.Fatalf("не удалось прочитать приглашение: %v", err)
	}
	return state
}

// insertForeignMembership создаёт членство в другом пространстве. Схема
// допускает несколько очищенных пространств, поэтому проверяется именно
// фильтр space_id, а не отсутствие объекта.
func (e *setupEnvironment) insertForeignMembership(t *testing.T) string {
	t.Helper()
	ctx := testContext(t)

	var spaceID, accountID, membershipID string
	if err := e.schema.conn.QueryRow(ctx, `
		INSERT INTO spaces (state, purged_at)
		VALUES ('purged', now())
		RETURNING id::text`).Scan(&spaceID); err != nil {
		t.Fatalf("не удалось создать чужое пространство: %v", err)
	}
	if err := e.schema.conn.QueryRow(ctx, `
		INSERT INTO accounts
			(login, display_name, password_hash, password_changed_at, state)
		VALUES ('foreign', 'Чужой', decode('00', 'hex'), now(), 'active')
		RETURNING id::text`).Scan(&accountID); err != nil {
		t.Fatalf("не удалось создать чужой аккаунт: %v", err)
	}
	if err := e.schema.conn.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		VALUES ($1, $2, 1, 'active', 'Чужой')
		RETURNING id::text`, spaceID, accountID).Scan(&membershipID); err != nil {
		t.Fatalf("не удалось создать чужое членство: %v", err)
	}
	return membershipID
}
