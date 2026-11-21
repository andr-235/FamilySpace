//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

func TestInvitationActivationCreatesAccountMembershipAndSession(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, token,
		"  MemBer ", "  "+participantName+"  ", participantPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", response.Status, response.string(t))
	}

	body := response.json(t)
	if body["status"] != "activated" {
		t.Fatalf("status = %v, ожидался activated", body["status"])
	}
	if body["session_issued"] != true {
		t.Fatalf("session_issued = %v, ожидался true", body["session_issued"])
	}
	if body["scope"] != session.ScopeFull {
		t.Fatalf("scope = %v, ожидался full", body["scope"])
	}
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", response.Header.Get("Cache-Control"))
	}
	if cookie := sessionCookie(t, response); cookie == "" {
		t.Fatal("ответ активации не установил fs_session")
	}
	participantCSRF, _ := body["csrf_token"].(string)
	if participantCSRF == "" {
		t.Fatal("ответ активации не содержит CSRF сессии")
	}
	assertNoSensitiveValues(t, "ответ активации", response.string(t), token)

	account, _ := body["account"].(map[string]any)
	if account["login"] != participantLogin {
		t.Fatalf("login = %v, ожидался %q", account["login"], participantLogin)
	}
	if account["display_name"] != participantName {
		t.Fatalf("display_name = %v, ожидался %q", account["display_name"], participantName)
	}
	membership, _ := body["membership"].(map[string]any)
	if membership["role"] != "member" || membership["slot"] != float64(2) ||
		membership["state"] != "active" || membership["author_alias"] != "Участник 2" {
		t.Fatalf("membership = %v", membership)
	}
	if space, _ := body["space"].(map[string]any); space["state"] != "active" {
		t.Fatalf("space = %v", body["space"])
	}

	me := env.meAs(t, client)
	if me.Status != http.StatusOK {
		t.Fatalf("/v1/me участника вернул %d: %s", me.Status, me.string(t))
	}
	meBody := me.json(t)
	meAccount, _ := meBody["account"].(map[string]any)
	if meAccount["login"] != participantLogin {
		t.Fatalf("/v1/me login = %v", meAccount["login"])
	}
	if meBody["scope"] != session.ScopeFull {
		t.Fatalf("/v1/me scope = %v", meBody["scope"])
	}

	owner := env.readOwner(t)
	if owner.MembershipsCount != 2 {
		t.Fatalf("активных членств = %d, ожидалось 2", owner.MembershipsCount)
	}

	var (
		memberID     string
		memberSlot   int
		memberState  string
		memberAlias  string
		memberSpace  string
		memberHash   []byte
		memberLogin  string
		memberNameDB string
	)
	err := env.schema.conn.QueryRow(testContext(t), `
		SELECT m.id::text, m.slot, m.state, m.author_alias, m.space_id::text,
		       a.password_hash, a.login, a.display_name
		FROM accounts a
		JOIN memberships m ON m.account_id = a.id
		WHERE a.login = $1`, participantLogin,
	).Scan(&memberID, &memberSlot, &memberState, &memberAlias, &memberSpace,
		&memberHash, &memberLogin, &memberNameDB)
	if err != nil {
		t.Fatalf("не удалось прочитать участника: %v", err)
	}
	if memberSlot != 2 || memberState != "active" || memberAlias != "Участник 2" {
		t.Fatalf("членство участника: slot=%d state=%q alias=%q", memberSlot, memberState, memberAlias)
	}
	if memberSpace != owner.SpaceID || memberID == owner.MembershipID {
		t.Fatal("членство участника относится не к тому пространству")
	}
	if memberLogin != participantLogin || memberNameDB != participantName {
		t.Fatalf("данные аккаунта: login=%q name=%q", memberLogin, memberNameDB)
	}
	if !bytes.HasPrefix(memberHash, []byte("$argon2id$v=19$m=65536,t=3,p=2$")) {
		t.Fatalf("хеш пароля не Argon2id с параметрами ADR 0008: %q", memberHash)
	}
	if ok, err := password.Verify(participantPassword, memberHash); err != nil || !ok {
		t.Fatalf("пароль не подтверждается хешем: ok=%t err=%v", ok, err)
	}

	used := env.invitationByToken(t, token)
	if used.State != "used" || used.UsedAt == nil {
		t.Fatalf("приглашение: state=%q used_at=%v", used.State, used.UsedAt)
	}
	if used.RevokedAt != nil {
		t.Fatal("использованное приглашение имеет revoked_at")
	}

	// Обычный вход с паролем работает и после активации.
	if logout := env.logoutAs(t, client, participantCSRF); logout.Status != http.StatusOK {
		t.Fatalf("выход участника вернул %d: %s", logout.Status, logout.string(t))
	}
	login := env.login(t, client, participantLogin, participantPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("вход участника вернул %d: %s", login.Status, login.string(t))
	}
	if login.json(t)["scope"] != session.ScopeFull {
		t.Fatalf("scope входа участника = %v", login.json(t)["scope"])
	}
}

func TestInvitationActivationRejectsInvalidInputWithoutChanges(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	validBody := func(overrides map[string]string) string {
		values := map[string]string{
			"csrf_token":   csrfToken,
			"token":        token,
			"login":        participantLogin,
			"display_name": participantName,
			"password":     participantPassword,
		}
		for key, value := range overrides {
			values[key] = value
		}
		raw, err := json.Marshal(values)
		if err != nil {
			t.Fatalf("тело не собрано: %v", err)
		}
		return string(raw)
	}

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "короткий пароль", body: validBody(map[string]string{"password": "short"}), wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "неверный логин", body: validBody(map[string]string{"login": "a"}), wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "пустое имя", body: validBody(map[string]string{"display_name": "   "}), wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "неверный формат токена", body: validBody(map[string]string{"token": "short"}), wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "неизвестный токен", body: validBody(map[string]string{"token": unknownToken(t)}), wantStatus: http.StatusConflict, wantCode: "invitation_invalid"},
		{name: "неизвестное поле", body: strings.TrimSuffix(validBody(nil), "}") + `,"extra":1}`, wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "нет CSRF-пары", body: validBody(map[string]string{"csrf_token": "wrong"}), wantStatus: http.StatusForbidden, wantCode: "csrf_invalid"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			response := env.postAs(t, client, "/v1/invitations/activate", test.body, "")
			if response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", response.Status, test.wantStatus, response.string(t))
			}
			if response.json(t)["code"] != test.wantCode {
				t.Fatalf("код ошибки = %v, ожидался %q", response.json(t)["code"], test.wantCode)
			}
			if accounts := env.count(t, "accounts"); accounts != 1 {
				t.Fatalf("после отказа аккаунтов = %d, ожидался только владелец", accounts)
			}
			if row := env.invitationByToken(t, token); row.State != "active" {
				t.Fatalf("после отказа приглашение state=%q", row.State)
			}
		})
	}

	// Тело больше лимита отклоняется до обращения к сервису.
	huge := validBody(map[string]string{"password": strings.Repeat("x", 20_000)})
	response := env.postAs(t, client, "/v1/invitations/activate", huge, "")
	if response.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("слишком большое тело: код %d, ожидался 413", response.Status)
	}

	// Недопустимый Content-Type и Origin отклоняются до тела.
	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/invitations/activate",
		strings.NewReader(validBody(nil)))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "text/plain")
	if got := env.do(t, client, request); got.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("Content-Type text/plain: код %d, ожидался 415", got.Status)
	}

	request, err = http.NewRequest(http.MethodPost, env.server.URL+"/v1/invitations/activate",
		strings.NewReader(validBody(nil)))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", "http://evil.example")
	request.Header.Set("Content-Type", "application/json")
	if got := env.do(t, client, request); got.Status != http.StatusForbidden {
		t.Fatalf("чужой Origin: код %d, ожидался 403", got.Status)
	}

	// После всех отказов тот же токен ещё действителен.
	ok := env.postAs(t, client, "/v1/invitations/activate", validBody(nil), "")
	if ok.Status != http.StatusCreated {
		t.Fatalf("активация после отказов вернула %d: %s", ok.Status, ok.string(t))
	}
}

func TestInvitationActivationRollsBackOnFailures(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	// Занятый логин владельца: аккаунт и членство не создаются, приглашение
	// остаётся активным.
	taken := env.activateInvitationAs(t, client, csrfToken, token,
		setupTestLogin, participantName, participantPassword)
	if taken.Status != http.StatusConflict || taken.json(t)["code"] != "login_unavailable" {
		t.Fatalf("занятый логин: %d %v", taken.Status, taken.json(t))
	}
	assertActivationRolledBack(t, env, token, 1, 1)

	// Отказ вставки членства откатывает уже созданный аккаунт.
	env.installFailTrigger(t, "fail_membership_insert", "memberships", "BEFORE INSERT", "NEW.slot = 2")
	membershipFailure := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if membershipFailure.Status != http.StatusServiceUnavailable {
		t.Fatalf("отказ членства: %d %s", membershipFailure.Status, membershipFailure.string(t))
	}
	assertActivationRolledBack(t, env, token, 1, 1)
	env.dropFailTrigger(t, "fail_membership_insert", "memberships")

	// Отказ погашения приглашения откатывает аккаунт и членство.
	env.installFailTrigger(t, "fail_invitation_used", "invitations", "BEFORE UPDATE", "NEW.state = 'used'")
	consumeFailure := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if consumeFailure.Status != http.StatusServiceUnavailable {
		t.Fatalf("отказ погашения: %d %s", consumeFailure.Status, consumeFailure.string(t))
	}
	assertActivationRolledBack(t, env, token, 1, 1)
	env.dropFailTrigger(t, "fail_invitation_used", "invitations")

	// После снятия инъекций тот же токен активируется штатно.
	ok := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if ok.Status != http.StatusCreated {
		t.Fatalf("активация после откатов вернула %d: %s", ok.Status, ok.string(t))
	}
}

func assertActivationRolledBack(t *testing.T, env *setupEnvironment, token string, accounts, memberships int) {
	t.Helper()
	if got := env.count(t, "accounts"); got != accounts {
		t.Fatalf("аккаунтов = %d, ожидалось %d", got, accounts)
	}
	if got := env.count(t, "memberships"); got != memberships {
		t.Fatalf("членств = %d, ожидалось %d", got, memberships)
	}
	if row := env.invitationByToken(t, token); row.State != "active" || row.UsedAt != nil {
		t.Fatalf("приглашение после отката: state=%q used_at=%v", row.State, row.UsedAt)
	}
}

func TestInvitationActivationRejectsExpiredAtBoundary(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	first, _, firstExpires := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	// Ровно 48 часов: граница считается просроченной. Доавторизационная
	// CSRF-пара живёт 15 минут, поэтому после перевода часов берётся новая:
	// иначе отказ пришёл бы от CSRF, а не от срока приглашения.
	env.clock.Advance(firstExpires.Sub(env.clock.Now()))
	csrfToken = env.fetchAuthCSRF(t, client)
	expired := env.activateInvitationAs(t, client, csrfToken, first,
		participantLogin, participantName, participantPassword)
	if expired.Status != http.StatusConflict || expired.json(t)["code"] != "invitation_invalid" {
		t.Fatalf("граница 48 часов: %d %v", expired.Status, expired.json(t))
	}
	if row := env.invitationByToken(t, first); row.State != "expired" {
		t.Fatalf("просроченное приглашение state=%q, ожидался expired", row.State)
	}
	if accounts := env.count(t, "accounts"); accounts != 1 {
		t.Fatalf("после просрочки аккаунтов = %d", accounts)
	}

	// За секунду до 48 часов приглашение действительно.
	second, _, _ := env.createInvitation(t, ownerCSRF)
	env.clock.Advance(48*time.Hour - time.Second)
	csrfToken = env.fetchAuthCSRF(t, client)
	ok := env.activateInvitationAs(t, client, csrfToken, second,
		participantLogin, participantName, participantPassword)
	if ok.Status != http.StatusCreated {
		t.Fatalf("за секунду до срока активация вернула %d: %s", ok.Status, ok.string(t))
	}
}

func TestInvitationActivationSessionFailureKeepsAccount(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	brokenConfig, err := pgxpool.ParseConfig(env.schema.dsn)
	if err != nil {
		t.Fatalf("не удалось разобрать DSN: %v", err)
	}
	brokenPool, err := pgxpool.NewWithConfig(context.Background(), brokenConfig)
	if err != nil {
		t.Fatalf("не удалось создать второй пул: %v", err)
	}
	brokenPool.Close()

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
		Checker: health.NewChecker(health.Check{Name: "database", Probe: env.pool.Ping}),
		Logger:  slog.New(slog.NewJSONHandler(env.logs, nil)),
		Auth: &httpapi.AuthDeps{
			Service:         env.authService,
			Sessions:        env.sessions,
			Issuer:          env.issuer,
			Access:          httpapi.NewSetupAccess(nil),
			Limiter:         env.authLimiter,
			Recovery:        env.recoveryService,
			RecoveryLimiter: env.recoveryLimiter,
		},
		Invitation: &httpapi.InvitationDeps{
			Service:  env.invitations,
			Sessions: session.New(brokenPool),
		},
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client := env.newClient(t)
	csrfRequest, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/csrf", nil)
	if err != nil {
		t.Fatalf("запрос CSRF не создан: %v", err)
	}
	csrfResponse := doAgainst(t, client, csrfRequest)
	if csrfResponse.Status != http.StatusOK {
		t.Fatalf("GET /v1/auth/csrf вернул %d: %s", csrfResponse.Status, csrfResponse.string(t))
	}
	csrfToken, _ := csrfResponse.json(t)["csrf_token"].(string)

	body, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"token":        token,
		"login":        participantLogin,
		"display_name": participantName,
		"password":     participantPassword,
	})
	if err != nil {
		t.Fatalf("тело не собрано: %v", err)
	}
	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/invitations/activate", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("запрос активации не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	response := doAgainst(t, client, request)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация без сессии вернула %d: %s", response.Status, response.string(t))
	}
	responseBody := response.json(t)
	if responseBody["session_issued"] != false || responseBody["reauthentication_required"] != true {
		t.Fatalf("ответ = %v, ожидался отказ выдачи сессии без отката аккаунта", responseBody)
	}
	if cookiePresent(response, session.CookieName) {
		t.Fatal("ответ установил fs_session при отказе сервиса сессий")
	}

	if accounts := env.count(t, "accounts"); accounts != 2 {
		t.Fatalf("аккаунтов = %d, ожидалось 2", accounts)
	}
	if row := env.invitationByToken(t, token); row.State != "used" {
		t.Fatalf("приглашение state=%q, ожидался used", row.State)
	}

	// Новый участник входит обычным способом.
	login := env.login(t, env.newClient(t), participantLogin, participantPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("вход после отказа сессии вернул %d: %s", login.Status, login.string(t))
	}
}

func TestInvitationActivationRejectsOccupiedSecondSlot(t *testing.T) {
	env := newSetupEnvironment(t)
	env.activateParticipant(t)

	// Второй слот занят. Прямая фикстура создаёт активное приглашение, чтобы
	// проверить отказ сервиса, а не HTTP-проверку выпуска.
	token := unknownToken(t)
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO invitations (space_id, token_hash, created_at, expires_at, state)
		SELECT id, $1, now(), now() + interval '48 hours', 'active'
		FROM spaces WHERE state = 'active'`, tokenHash(token)); err != nil {
		t.Fatalf("не удалось создать фикстуру приглашения: %v", err)
	}

	activation, err := invitation.Normalize(token, participantLogin, participantName, participantPassword)
	if err != nil {
		t.Fatalf("Normalize() вернул ошибку: %v", err)
	}
	if _, err := env.invitations.Activate(testContext(t), activation); !errors.Is(err, invitation.ErrSpaceFull) {
		t.Fatalf("активация при занятом слоте: ошибка %v, ожидалась ErrSpaceFull", err)
	}
	if accounts := env.count(t, "accounts"); accounts != 2 {
		t.Fatalf("аккаунтов = %d, ожидалось 2", accounts)
	}
	if memberships := env.count(t, "memberships"); memberships != 2 {
		t.Fatalf("членств = %d, ожидалось 2", memberships)
	}
}

func TestInvitationAliasSurvivesMembershipCleanup(t *testing.T) {
	env := newSetupEnvironment(t)
	env.activateParticipant(t)

	// Очистка участника удаляет членство и аккаунт, но не счётчик пространства:
	// подпись «Участник 2» не должна достаться другому человеку.
	ctx := testContext(t)
	if _, err := env.schema.conn.Exec(ctx, `
		DELETE FROM memberships
		WHERE account_id = (SELECT id FROM accounts WHERE login = $1)`, participantLogin); err != nil {
		t.Fatalf("не удалось удалить членство участника: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx,
		`DELETE FROM accounts WHERE login = $1`, participantLogin); err != nil {
		t.Fatalf("не удалось удалить аккаунт участника: %v", err)
	}
	if accounts := env.count(t, "accounts"); accounts != 1 {
		t.Fatalf("аккаунтов после очистки = %d, ожидался только владелец", accounts)
	}
	if memberships := env.count(t, "memberships"); memberships != 1 {
		t.Fatalf("членств после очистки = %d, ожидалось только владельца", memberships)
	}

	token, _, _ := env.createInvitation(t, env.ownerCSRF)
	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, token,
		"member-second", "Второй участник", participantPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация после очистки вернула %d: %s", response.Status, response.string(t))
	}
	membership, _ := response.json(t)["membership"].(map[string]any)
	if membership["author_alias"] != "Участник 3" {
		t.Fatalf("подпись нового участника = %v, ожидался Участник 3", membership["author_alias"])
	}

	var seq int
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT author_alias_seq FROM spaces`).Scan(&seq); err != nil {
		t.Fatalf("не удалось прочитать счётчик подписи: %v", err)
	}
	if seq != 3 {
		t.Fatalf("author_alias_seq = %d, ожидалось 3", seq)
	}
}

// unknownToken возвращает токен правильного формата, которого нет в базе.
func unknownToken(t *testing.T) string {
	t.Helper()
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, invitation.TokenBytes))
}

func doAgainst(t *testing.T, client *http.Client, request *http.Request) setupResponse {
	t.Helper()
	defaultHost(request)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("запрос %s %s не выполнен: %v", request.Method, request.URL.Path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body := new(bytes.Buffer)
	if _, err := body.ReadFrom(response.Body); err != nil {
		t.Fatalf("тело ответа не прочитано: %v", err)
	}
	return setupResponse{Status: response.StatusCode, Header: response.Header, Body: body.Bytes()}
}

func cookiePresent(response setupResponse, name string) bool {
	prefix := name + "="
	for _, cookie := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(cookie, prefix) && !strings.Contains(cookie, name+"=;") {
			return true
		}
	}
	return false
}
