//go:build integration

package integration

import (
	"crypto/sha256"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
)

// sessionCSRFAs читает производный CSRF действующей сессии.
func (e *setupEnvironment) sessionCSRFAs(t *testing.T, client *http.Client) setupResponse {
	t.Helper()
	return e.getAs(t, client, "/v1/auth/session/csrf")
}

// rawSessionToken достаёт значение cookie fs_session из cookie jar клиента.
func (e *setupEnvironment) rawSessionToken(t *testing.T, client *http.Client) string {
	t.Helper()
	parsed, err := url.Parse(e.server.URL)
	if err != nil {
		t.Fatalf("URL тестового сервера не разобран: %v", err)
	}
	for _, cookie := range client.Jar.Cookies(parsed) {
		if cookie.Name == session.CookieName {
			return cookie.Value
		}
	}
	t.Fatal("cookie сессии отсутствует")
	return ""
}

// issueExportOnlySession создаёт отдельную export_only-сессию аккаунта.
func (e *setupEnvironment) issueExportOnlySession(t *testing.T, login string) *http.Client {
	t.Helper()
	var accountID string
	if err := e.schema.conn.QueryRow(testContext(t), `
		SELECT id::text FROM accounts WHERE login = $1`, login).Scan(&accountID); err != nil {
		t.Fatalf("аккаунт %q не найден: %v", login, err)
	}
	tokens, err := e.sessions.Issue(testContext(t), accountID, session.ScopeExportOnly)
	if err != nil {
		t.Fatalf("export_only-сессия не создана: %v", err)
	}
	parsed, err := url.Parse(e.server.URL)
	if err != nil {
		t.Fatalf("URL тестового сервера не разобран: %v", err)
	}
	client := e.newClient(t)
	client.Jar.SetCookies(parsed, []*http.Cookie{{
		Name:  session.CookieName,
		Value: tokens.Token,
		Path:  "/",
	}})
	return client
}

func TestSessionCSRFRecoveryIntegration(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfAtLogin := env.setUpOwner(t)

	response := env.sessionCSRFAs(t, env.client)
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/auth/session/csrf вернул %d: %s", response.Status, response.string(t))
	}
	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	recovered, _ := response.json(t)["csrf_token"].(string)
	if recovered == "" || recovered != csrfAtLogin {
		t.Fatalf("восстановленный CSRF = %q, ожидался %q", recovered, csrfAtLogin)
	}

	// Производное значение совпадает с HMAC от cookie, а не является случайным.
	rawToken := env.rawSessionToken(t, env.client)
	derived, err := session.DeriveCSRF(rawToken)
	if err != nil || derived != recovered {
		t.Fatalf("производный CSRF = %q (%v), ожидался %q", derived, err, recovered)
	}

	sessionRow := env.readSession(t, rawToken)
	if sessionRow.CSRFTokenHash == nil {
		t.Fatal("хеш CSRF отсутствует в сессии")
	}
	wantHash := sha256.Sum256([]byte(recovered))
	if string(sessionRow.CSRFTokenHash) != string(wantHash[:]) {
		t.Fatal("в базе хранится не SHA-256 производного CSRF")
	}
	var scheme string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT csrf_scheme FROM sessions WHERE id = $1`, sessionRow.ID).Scan(&scheme); err != nil {
		t.Fatalf("схема CSRF не прочитана: %v", err)
	}
	if scheme != session.CSRFSchemeDerived {
		t.Fatalf("csrf_scheme = %q, ожидалась derived", scheme)
	}

	// Чтение не продлевает абсолютный срок.
	again := env.sessionCSRFAs(t, env.client)
	if again.Status != http.StatusOK {
		t.Fatalf("повторный GET CSRF вернул %d", again.Status)
	}
	if next, _ := again.json(t)["csrf_token"].(string); next != recovered {
		t.Fatal("повторное чтение вернуло другой CSRF")
	}
	if after := env.readSession(t, rawToken); !after.AbsoluteExpiresAt.Equal(sessionRow.AbsoluteExpiresAt) {
		t.Fatal("восстановление CSRF продлило абсолютный срок сессии")
	}

	// export_only тоже получает токен.
	exportClient := env.issueExportOnlySession(t, setupTestLogin)
	exportResponse := env.sessionCSRFAs(t, exportClient)
	if exportResponse.Status != http.StatusOK {
		t.Fatalf("export_only CSRF вернул %d: %s", exportResponse.Status, exportResponse.string(t))
	}
	exportToken, _ := exportResponse.json(t)["csrf_token"].(string)
	if exportToken == "" || exportToken == recovered {
		t.Fatal("export_only и full-сессия должны иметь разные CSRF")
	}

	// После отзыва сессия не восстанавливается.
	if logout := env.logoutAs(t, env.client, recovered); logout.Status != http.StatusOK {
		t.Fatalf("выход с восстановленным CSRF вернул %d: %s", logout.Status, logout.string(t))
	}
	if revoked := env.sessionCSRFAs(t, env.client); revoked.Status != http.StatusUnauthorized {
		t.Fatalf("CSRF отозванной сессии вернул %d, ожидался 401", revoked.Status)
	}
}

func TestSessionCSRFRecoveryLegacyTransition(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)

	rawToken := env.rawSessionToken(t, env.client)
	row := env.readSession(t, rawToken)
	// Случайный CSRF старой схемы: он не выводится из cookie и после перехода
	// больше не принимается.
	oldCSRF := "legacy-random-csrf-value"

	derived, err := session.DeriveCSRF(rawToken)
	if err != nil {
		t.Fatalf("DeriveCSRF вернул ошибку: %v", err)
	}

	// Три конкурентных прогона: переход идемпотентен и не инвалидирует
	// значение между вкладками.
	for round := 0; round < 3; round++ {
		oldHash := sha256.Sum256([]byte(oldCSRF))
		if _, err := env.schema.conn.Exec(testContext(t), `
			UPDATE sessions
			SET csrf_scheme = 'legacy', csrf_token_hash = $2
			WHERE id = $1`,
			row.ID, oldHash[:]); err != nil {
			t.Fatalf("сессия не переведена в legacy: %v", err)
		}

		results := make(chan setupResponse, 2)
		var wg sync.WaitGroup
		for index := 0; index < 2; index++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results <- env.sessionCSRFAs(t, env.client)
			}()
		}
		wg.Wait()
		close(results)

		for response := range results {
			if response.Status != http.StatusOK {
				t.Fatalf("прогон %d: конкурентный GET CSRF вернул %d: %s",
					round, response.Status, response.string(t))
			}
			token, _ := response.json(t)["csrf_token"].(string)
			if token != derived {
				t.Fatalf("прогон %d: конкурентный CSRF = %q, ожидался %q", round, token, derived)
			}
		}
	}

	var scheme string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT csrf_scheme FROM sessions WHERE id = $1`, row.ID).Scan(&scheme); err != nil {
		t.Fatalf("схема CSRF не прочитана: %v", err)
	}
	if scheme != session.CSRFSchemeDerived {
		t.Fatalf("csrf_scheme = %q, ожидалась derived", scheme)
	}

	// Старый случайный CSRF больше не принимается.
	legacy := env.logoutAs(t, env.client, oldCSRF)
	if legacy.Status != http.StatusForbidden {
		t.Fatalf("старый CSRF вернул %d, ожидался 403: %s", legacy.Status, legacy.string(t))
	}
	if fresh := env.logoutAs(t, env.client, derived); fresh.Status != http.StatusOK {
		t.Fatalf("производный CSRF вернул %d, ожидался 200: %s", fresh.Status, fresh.string(t))
	}
}

// sameInstant сравнивает моменты с точностью PostgreSQL: timestamptz хранит
// микросекунды, а значение из ответа создания приглашения приходит из Go с
// наносекундами.
func sameInstant(got, want time.Time) bool {
	return got.Truncate(time.Microsecond).Equal(want.Truncate(time.Microsecond))
}

func readMembers(t *testing.T, response setupResponse) []map[string]any {
	t.Helper()
	body := response.json(t)
	raw, ok := body["members"].([]any)
	if !ok {
		t.Fatalf("ответ не содержит массив members: %s", response.string(t))
	}
	members := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		record, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("элемент members не объект: %v", item)
		}
		members = append(members, record)
	}
	return members
}

func TestMembersListIntegration(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	ownerResponse := env.getAs(t, state.OwnerClient, "/v1/members")
	if ownerResponse.Status != http.StatusOK {
		t.Fatalf("GET /v1/members владельцем вернул %d: %s",
			ownerResponse.Status, ownerResponse.string(t))
	}
	if cache := ownerResponse.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	ownerMembers := readMembers(t, ownerResponse)
	if len(ownerMembers) != 2 {
		t.Fatalf("владелец видит %d членств, ожидалось 2", len(ownerMembers))
	}
	roles := map[string]string{}
	for _, member := range ownerMembers {
		if len(member) != 3 {
			t.Fatalf("элемент состава содержит лишние поля: %v", member)
		}
		id, _ := member["id"].(string)
		name, _ := member["display_name"].(string)
		role, _ := member["role"].(string)
		if id == "" || name == "" || (role != "owner" && role != "member") {
			t.Fatalf("некорректный элемент состава: %v", member)
		}
		if _, exists := member["login"]; exists {
			t.Fatal("состав раскрывает логин")
		}
		roles[role] = name
	}
	if roles["owner"] != setupTestName || roles["member"] != participantName {
		t.Fatalf("имена состава = %v", roles)
	}

	memberResponse := env.getAs(t, state.MemberClient, "/v1/members")
	if memberResponse.Status != http.StatusOK {
		t.Fatalf("GET /v1/members участником вернул %d: %s",
			memberResponse.Status, memberResponse.string(t))
	}
	if got := readMembers(t, memberResponse); len(got) != len(ownerMembers) {
		t.Fatalf("участник видит %d членств, ожидалось %d", len(got), len(ownerMembers))
	}

	exportClient := env.issueExportOnlySession(t, participantLogin)
	if response := env.getAs(t, exportClient, "/v1/members"); response.Status != http.StatusForbidden {
		t.Fatalf("export_only GET /v1/members вернул %d, ожидался 403", response.Status)
	}

	// Пространство в pending_deletion остаётся читаемым для действующих членств.
	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	pending := env.getAs(t, state.OwnerClient, "/v1/members")
	if pending.Status != http.StatusOK {
		t.Fatalf("состав в pending_deletion вернул %d: %s", pending.Status, pending.string(t))
	}
	if got := readMembers(t, pending); len(got) != 2 {
		t.Fatalf("в pending_deletion видно %d членств, ожидалось 2", len(got))
	}
}

func TestInvitationCurrentStateIntegration(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	empty := env.getAs(t, env.client, "/v1/invitations/current")
	if empty.Status != http.StatusOK {
		t.Fatalf("GET current без приглашения вернул %d: %s", empty.Status, empty.string(t))
	}
	if cache := empty.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	if value, exists := empty.json(t)["invitation"]; !exists || value != nil {
		t.Fatalf("ожидалось invitation: null, получено %v", value)
	}

	token, createdAt, expiresAt := env.createInvitation(t, ownerCSRF)
	active := env.getAs(t, env.client, "/v1/invitations/current")
	if active.Status != http.StatusOK {
		t.Fatalf("GET current вернул %d: %s", active.Status, active.string(t))
	}
	record, ok := active.json(t)["invitation"].(map[string]any)
	if !ok {
		t.Fatalf("invitation не объект: %s", active.string(t))
	}
	if len(record) != 3 || record["status"] != "active" {
		t.Fatalf("некорректное состояние приглашения: %v", record)
	}
	if _, exists := record["token"]; exists {
		t.Fatal("состояние приглашения раскрывает сырой токен")
	}
	if got := readTime(t, record, "created_at"); !sameInstant(got, createdAt) {
		t.Fatalf("created_at = %s, ожидалось %s", got, createdAt)
	}
	if got := readTime(t, record, "expires_at"); !sameInstant(got, expiresAt) {
		t.Fatalf("expires_at = %s, ожидалось %s", got, expiresAt)
	}
	repeated := env.getAs(t, env.client, "/v1/invitations/current")
	if got := readTime(t, repeated.json(t)["invitation"].(map[string]any), "expires_at"); !sameInstant(got, expiresAt) {
		t.Fatal("повторное чтение изменило срок приглашения")
	}

	// Участник после активации не читает состояние приглашения.
	memberClient, _, _ := env.activateParticipant(t)
	if response := env.getAs(t, memberClient, "/v1/invitations/current"); response.Status != http.StatusForbidden {
		t.Fatalf("участник GET current вернул %d, ожидался 403", response.Status)
	}
	afterUse := env.getAs(t, env.client, "/v1/invitations/current")
	if value := afterUse.json(t)["invitation"]; value != nil {
		t.Fatalf("использованное приглашение выдано как действующее: %v", value)
	}
	_ = token
}

func TestInvitationCurrentExpiredAndInactive(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	env.createInvitation(t, env.ownerCSRF)

	env.clock.Advance(time.Hour)
	before := env.getAs(t, env.client, "/v1/invitations/current")
	if before.json(t)["invitation"] == nil {
		t.Fatal("приглашение пропало до истечения 48 часов")
	}

	env.clock.Advance(48 * time.Hour)
	expired := env.getAs(t, env.client, "/v1/invitations/current")
	if value := expired.json(t)["invitation"]; value != nil {
		t.Fatalf("просроченное приглашение выдано как действующее: %v", value)
	}

	if response := env.startDeletionAs(t, env.client, env.ownerCSRF, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	inactive := env.getAs(t, env.client, "/v1/invitations/current")
	if inactive.Status != http.StatusConflict {
		t.Fatalf("GET current в pending_deletion вернул %d, ожидался 409: %s",
			inactive.Status, inactive.string(t))
	}
	if code, _ := inactive.json(t)["code"].(string); code != "space_inactive" {
		t.Fatalf("код = %q, ожидался space_inactive", code)
	}
}

func readTransfer(t *testing.T, response setupResponse) map[string]any {
	t.Helper()
	value := response.json(t)["transfer"]
	if value == nil {
		return nil
	}
	record, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("transfer не объект: %s", response.string(t))
	}
	return record
}

func TestOwnershipTransferCurrentStateIntegration(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	for name, client := range map[string]*http.Client{
		"владелец": state.OwnerClient,
		"участник": state.MemberClient,
	} {
		response := env.getAs(t, client, "/v1/ownership-transfer")
		if response.Status != http.StatusOK {
			t.Fatalf("%s GET transfer вернул %d: %s", name, response.Status, response.string(t))
		}
		if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("%s Cache-Control = %q, ожидался no-store", name, cache)
		}
		if record := readTransfer(t, response); record != nil {
			t.Fatalf("%s видит передачу без запроса: %v", name, record)
		}
	}

	created := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if created.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", created.Status, created.string(t))
	}
	expiresAt := readTime(t, created.json(t), "expires_at")

	seen := map[string]map[string]any{}
	for name, client := range map[string]*http.Client{
		"владелец": state.OwnerClient,
		"участник": state.MemberClient,
	} {
		response := env.getAs(t, client, "/v1/ownership-transfer")
		record := readTransfer(t, response)
		if record == nil {
			t.Fatalf("%s не видит ожидающую передачу", name)
		}
		if len(record) != 3 || record["status"] != "pending" {
			t.Fatalf("%s получил некорректное состояние: %v", name, record)
		}
		for _, forbidden := range []string{"from_membership_id", "to_membership_id", "id", "account_id"} {
			if _, exists := record[forbidden]; exists {
				t.Fatalf("состояние передачи раскрывает %q", forbidden)
			}
		}
		if got := readTime(t, record, "expires_at"); !sameInstant(got, expiresAt) {
			t.Fatalf("%s expires_at = %s, ожидалось %s", name, got, expiresAt)
		}
		seen[name] = record
	}
	if seen["владелец"]["requested_at"] != seen["участник"]["requested_at"] {
		t.Fatal("стороны видят разное время запроса")
	}

	if response := env.cancelTransferAs(t, state.MemberClient, state.MemberCSRF); response.Status != http.StatusOK {
		t.Fatalf("отклонение передачи вернуло %d: %s", response.Status, response.string(t))
	}
	for name, client := range map[string]*http.Client{
		"владелец": state.OwnerClient,
		"участник": state.MemberClient,
	} {
		response := env.getAs(t, client, "/v1/ownership-transfer")
		if record := readTransfer(t, response); record != nil {
			t.Fatalf("%s видит отменённую передачу: %v", name, record)
		}
	}

	exportClient := env.issueExportOnlySession(t, participantLogin)
	if response := env.getAs(t, exportClient, "/v1/ownership-transfer"); response.Status != http.StatusForbidden {
		t.Fatalf("export_only GET transfer вернул %d, ожидался 403", response.Status)
	}
}

func TestOwnershipTransferCurrentExpired(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)
	if response := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", response.Status, response.string(t))
	}

	env.clock.Advance(25 * time.Hour)
	response := env.getAs(t, state.MemberClient, "/v1/ownership-transfer")
	if record := readTransfer(t, response); record != nil {
		t.Fatalf("просроченная передача выдана как действующая: %v", record)
	}
}

// countRecoveryCodes считает коды конкретного аккаунта: у владельца тоже есть
// свой набор, поэтому общий count(*) по таблице не показателен.
func (e *setupEnvironment) countRecoveryCodes(t *testing.T, accountID string) int {
	t.Helper()
	var count int
	if err := e.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM recovery_codes WHERE account_id = $1`,
		accountID).Scan(&count); err != nil {
		t.Fatalf("количество резервных кодов аккаунта не прочитано: %v", err)
	}
	return count
}

func recoveryCodesFromActivation(t *testing.T, response setupResponse) []string {
	t.Helper()
	raw, ok := response.json(t)["recovery_codes"].([]any)
	if !ok {
		t.Fatalf("ответ активации не содержит recovery_codes: %s", response.string(t))
	}
	codes := make([]string, 0, len(raw))
	for _, item := range raw {
		code, ok := item.(string)
		if !ok || code == "" {
			t.Fatalf("некорректный резервный код в ответе: %v", item)
		}
		codes = append(codes, code)
	}
	return codes
}

func TestInvitationActivationIssuesRecoveryCodes(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", response.Status, response.string(t))
	}
	codes := recoveryCodesFromActivation(t, response)
	if len(codes) != recovery.CodeCount {
		t.Fatalf("получено %d кодов, ожидалось %d", len(codes), recovery.CodeCount)
	}
	unique := map[string]bool{}
	for _, code := range codes {
		unique[code] = true
	}
	if len(unique) != recovery.CodeCount {
		t.Fatal("набор содержит повторяющиеся коды")
	}

	var accountID string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT id::text FROM accounts WHERE login = $1`, participantLogin).Scan(&accountID); err != nil {
		t.Fatalf("аккаунт участника не найден: %v", err)
	}
	rows, err := env.schema.conn.Query(testContext(t), `
		SELECT code_hash FROM recovery_codes WHERE account_id = $1`, accountID)
	if err != nil {
		t.Fatalf("коды не прочитаны: %v", err)
	}
	defer rows.Close()
	stored := map[string]bool{}
	for rows.Next() {
		var hash []byte
		if err := rows.Scan(&hash); err != nil {
			t.Fatalf("хеш кода не прочитан: %v", err)
		}
		stored[string(hash)] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения кодов: %v", err)
	}
	if len(stored) != recovery.CodeCount {
		t.Fatalf("в базе %d кодов, ожидалось %d", len(stored), recovery.CodeCount)
	}
	for _, code := range codes {
		hash, ok := recovery.HashInput(code)
		if !ok {
			t.Fatalf("выданный код не канонизируется: %q", code)
		}
		if !stored[string(hash)] {
			t.Fatalf("хеш выданного кода отсутствует в базе: %q", code)
		}
		if stored[code] {
			t.Fatal("в базе хранится сырой код")
		}
	}

	// Повторная активация того же приглашения не выдаёт второй набор.
	secondClient := env.newClient(t)
	secondCSRF := env.fetchAuthCSRF(t, secondClient)
	repeated := env.activateInvitationAs(t, secondClient, secondCSRF, token,
		"another", "Другой", participantPassword)
	if repeated.Status != http.StatusConflict {
		t.Fatalf("повторная активация вернула %d, ожидался 409: %s",
			repeated.Status, repeated.string(t))
	}
	if count := env.countRecoveryCodes(t, accountID); count != recovery.CodeCount {
		t.Fatalf("после повторной активации %d кодов, ожидалось %d", count, recovery.CodeCount)
	}
}

func TestInvitationActivationReturnsCodesWithoutSession(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	env.installFailTrigger(t, "fail_session_issue", "sessions", "BEFORE INSERT", "")

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("активация без сессии вернула %d: %s", response.Status, response.string(t))
	}
	body := response.json(t)
	if body["session_issued"] != false {
		t.Fatalf("session_issued = %v, ожидалось false", body["session_issued"])
	}
	if body["reauthentication_required"] != true {
		t.Fatal("ответ не требует повторного входа")
	}
	if codes := recoveryCodesFromActivation(t, response); len(codes) != recovery.CodeCount {
		t.Fatalf("получено %d кодов, ожидалось %d", len(codes), recovery.CodeCount)
	}

	// Приглашение погашено, аккаунт и коды созданы одной транзакцией.
	if row := env.invitationByToken(t, token); row.State != "used" {
		t.Fatalf("состояние приглашения %q, ожидалось used", row.State)
	}
	var accountID string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT id::text FROM accounts WHERE login = $1`, participantLogin).Scan(&accountID); err != nil {
		t.Fatalf("аккаунт участника не найден: %v", err)
	}
	if count := env.countRecoveryCodes(t, accountID); count != recovery.CodeCount {
		t.Fatalf("в базе %d кодов, ожидалось %d", count, recovery.CodeCount)
	}
	if count := env.count(t, "memberships"); count != 2 {
		t.Fatalf("в пространстве %d членств, ожидалось 2", count)
	}
}
