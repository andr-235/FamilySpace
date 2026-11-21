//go:build integration

package integration

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	participantLogin    = "member"
	participantName     = "Участник"
	participantPassword = "another correct horse battery"
)

// setUpOwner выполняет настройку через общий клиент окружения и возвращает
// CSRF-токен сессии владельца. Cookie fs_session остаётся в cookie jar клиента.
func (e *setupEnvironment) setUpOwner(t *testing.T) string {
	t.Helper()

	response := e.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}
	csrfToken, _ := response.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("ответ настройки не содержит CSRF сессии: %s", response.string(t))
	}
	e.ownerCSRF = csrfToken
	return csrfToken
}

func (e *setupEnvironment) createInvitationAs(t *testing.T, client *http.Client, csrfToken string) setupResponse {
	t.Helper()
	return e.postAs(t, client, "/v1/invitations", "{}", csrfToken)
}

func (e *setupEnvironment) revokeInvitationAs(t *testing.T, client *http.Client, csrfToken string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodDelete, e.server.URL+"/v1/invitations/current", nil)
	if err != nil {
		t.Fatalf("запрос отзыва не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfToken != "" {
		request.Header.Set("X-CSRF-Token", csrfToken)
	}
	return e.do(t, client, request)
}

func (e *setupEnvironment) activateInvitationAs(t *testing.T, client *http.Client,
	csrfToken, token, login, displayName, secret string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"token":        token,
		"login":        login,
		"display_name": displayName,
		"password":     secret,
	})
	if err != nil {
		t.Fatalf("тело активации не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/invitations/activate", string(body), "")
}

// createInvitation выполняет успешный выпуск и возвращает токен и сроки.
func (e *setupEnvironment) createInvitation(t *testing.T, ownerCSRF string) (string, time.Time, time.Time) {
	t.Helper()
	response := e.createInvitationAs(t, e.client, ownerCSRF)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/invitations вернул %d: %s", response.Status, response.string(t))
	}
	body := response.json(t)
	token, _ := body["token"].(string)
	if token == "" {
		t.Fatalf("ответ не содержит токен приглашения: %s", response.string(t))
	}
	createdAt := readTime(t, body, "created_at")
	expiresAt := readTime(t, body, "expires_at")
	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	return token, createdAt, expiresAt
}

func readTime(t *testing.T, body map[string]any, field string) time.Time {
	t.Helper()
	value, _ := body[field].(string)
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("поле %s не является временем: %q", field, value)
	}
	return parsed
}

// invitationRow — сохранённое приглашение.
type invitationRow struct {
	ID        string
	SpaceID   string
	State     string
	TokenHash []byte
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	RevokedAt *time.Time
}

func (e *setupEnvironment) invitationByToken(t *testing.T, token string) invitationRow {
	t.Helper()
	return e.invitationByHash(t, tokenHash(token))
}

func (e *setupEnvironment) invitationByHash(t *testing.T, hash []byte) invitationRow {
	t.Helper()
	ctx := testContext(t)
	var row invitationRow
	err := e.schema.conn.QueryRow(ctx, `
		SELECT id::text, space_id::text, state, token_hash, created_at, expires_at, used_at, revoked_at
		FROM invitations
		WHERE token_hash = $1`, hash).Scan(
		&row.ID, &row.SpaceID, &row.State, &row.TokenHash,
		&row.CreatedAt, &row.ExpiresAt, &row.UsedAt, &row.RevokedAt,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать приглашение: %v", err)
	}
	return row
}

func (e *setupEnvironment) invitationCount(t *testing.T, state string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM invitations WHERE state = $1`, state)
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (e *setupEnvironment) activateParticipant(t *testing.T) (*http.Client, string, string) {
	t.Helper()

	// Настройка выполняется один раз на схему: пространство уже создано —
	// повторный мастер вернул бы 404.
	if e.ownerCSRF == "" {
		e.setUpOwner(t)
	}
	token, _, _ := e.createInvitation(t, e.ownerCSRF)
	client := e.newClient(t)
	csrfToken := e.fetchAuthCSRF(t, client)
	response := e.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", response.Status, response.string(t))
	}
	participantCSRF, _ := response.json(t)["csrf_token"].(string)
	if participantCSRF == "" {
		t.Fatalf("ответ активации не содержит CSRF сессии участника: %s", response.string(t))
	}
	return client, participantCSRF, token
}

// installFailTrigger устанавливает тестовый триггер, который прерывает
// операцию PostgreSQL. Это управляемая инъекция отказа в изолированной схеме,
// а не заглушка СУБД: все остальные запросы выполняет реальный PostgreSQL.
func (e *setupEnvironment) installFailTrigger(t *testing.T, name, table, timing, condition string) {
	t.Helper()
	ctx := testContext(t)
	if _, err := e.schema.conn.Exec(ctx, `
		CREATE OR REPLACE FUNCTION fail_injected() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected failure';
		END
		$$`); err != nil {
		t.Fatalf("не удалось создать функцию инъекции отказа: %v", err)
	}
	statement := "CREATE TRIGGER " + pgx.Identifier{name}.Sanitize() +
		" " + timing + " ON " + pgx.Identifier{table}.Sanitize() +
		" FOR EACH ROW"
	if condition != "" {
		statement += " WHEN (" + condition + ")"
	}
	statement += " EXECUTE FUNCTION fail_injected()"
	if _, err := e.schema.conn.Exec(ctx, statement); err != nil {
		t.Fatalf("не удалось создать триггер инъекции отказа: %v", err)
	}
}

func (e *setupEnvironment) dropFailTrigger(t *testing.T, name, table string) {
	t.Helper()
	ctx := testContext(t)
	if _, err := e.schema.conn.Exec(ctx, "DROP TRIGGER IF EXISTS "+
		pgx.Identifier{name}.Sanitize()+" ON "+pgx.Identifier{table}.Sanitize()); err != nil {
		t.Fatalf("не удалось удалить триггер инъекции отказа: %v", err)
	}
}
