//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/storage"
)

var exportDatePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,6})?Z$`)

type artifactRow struct {
	TokenHash    []byte
	ObjectKey    string
	State        string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	DownloadedAt *time.Time
}

type exportManifest struct {
	FormatVersion int     `json:"format_version"`
	GeneratedAt   string  `json:"generated_at"`
	AccountID     string  `json:"account_id"`
	SpaceID       *string `json:"space_id"`
	Mode          string  `json:"mode"`
	Files         []struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	} `json:"files"`
	Sections struct {
		Shared struct {
			Path    string `json:"path"`
			Entries int    `json:"entries"`
		} `json:"shared"`
		Media struct {
			Path    string `json:"path"`
			Entries int    `json:"entries"`
		} `json:"media"`
	} `json:"sections"`
}

type exportAccountDocument struct {
	Account struct {
		Login       string  `json:"login"`
		DisplayName string  `json:"display_name"`
		State       string  `json:"state"`
		CreatedAt   string  `json:"created_at"`
		PurgeDueAt  *string `json:"purge_due_at"`
	} `json:"account"`
	Membership *struct {
		Slot        int     `json:"slot"`
		State       string  `json:"state"`
		AuthorAlias string  `json:"author_alias"`
		JoinedAt    string  `json:"joined_at"`
		EndedAt     *string `json:"ended_at"`
		PurgeDueAt  *string `json:"purge_due_at"`
	} `json:"membership"`
	Notifications []struct {
		Kind      string          `json:"kind"`
		Payload   json.RawMessage `json:"payload"`
		CreatedAt string          `json:"created_at"`
	} `json:"notifications"`
}

func (e *setupEnvironment) createExportAs(t *testing.T, client *http.Client, csrfToken string) setupResponse {
	t.Helper()
	return e.postAs(t, client, "/v1/export", "", csrfToken)
}

func (e *setupEnvironment) downloadExportAs(t *testing.T, client *http.Client, token string) setupResponse {
	t.Helper()
	return e.getAs(t, client, "/v1/export/"+token)
}

func (e *setupEnvironment) artifactByToken(t *testing.T, token string) artifactRow {
	t.Helper()

	sum := sha256.Sum256([]byte(token))
	var row artifactRow
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT token_hash, object_key, state, created_at, expires_at, downloaded_at
		FROM export_artifacts
		WHERE token_hash = $1`,
		sum[:],
	).Scan(&row.TokenHash, &row.ObjectKey, &row.State, &row.CreatedAt, &row.ExpiresAt, &row.DownloadedAt)
	if err != nil {
		t.Fatalf("артефакт экспорта не прочитан: %v", err)
	}
	return row
}

func (e *setupEnvironment) readObject(t *testing.T, key string) []byte {
	t.Helper()

	object, err := e.objectStore.GetObject(testContext(t), key)
	if err != nil {
		t.Fatalf("объект %q не прочитан из хранилища: %v", key, err)
	}
	defer func() { _ = object.Body.Close() }()

	content, err := io.ReadAll(object.Body)
	if err != nil {
		t.Fatalf("объект %q не дочитан: %v", key, err)
	}
	return content
}

func exportToken(t *testing.T, response setupResponse) string {
	t.Helper()

	body := response.json(t)
	token, _ := body["token"].(string)
	if token == "" {
		t.Fatalf("ответ экспорта не содержит токена: %s", response.string(t))
	}
	if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
		t.Fatalf("токен экспорта не является base64url: %v", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(token)
	if len(raw) != 32 {
		t.Fatalf("длина токена %d байт", len(raw))
	}
	if body["download_path"] != "/v1/export/"+token {
		t.Fatalf("download_path = %v", body["download_path"])
	}
	return token
}

func parseExportArchive(t *testing.T, data []byte) (exportManifest, exportAccountDocument, map[string][]byte) {
	t.Helper()

	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("ответ экспорта не является ZIP: %v", err)
	}

	entries := make(map[string][]byte, len(reader.File))
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			t.Fatalf("в архиве есть каталоговая запись %q", file.Name)
		}
		if strings.HasPrefix(file.Name, "/") || strings.ContainsAny(file.Name, `\:`+"\x00") ||
			path.Clean(file.Name) != file.Name {
			t.Fatalf("в архиве недопустимый путь %q", file.Name)
		}
		for _, segment := range strings.Split(file.Name, "/") {
			if segment == "" || segment == "." || segment == ".." {
				t.Fatalf("в архиве недопустимый сегмент пути %q", file.Name)
			}
		}
		opened, err := file.Open()
		if err != nil {
			t.Fatalf("файл %q не открыт: %v", file.Name, err)
		}
		content, err := io.ReadAll(opened)
		_ = opened.Close()
		if err != nil {
			t.Fatalf("файл %q не прочитан: %v", file.Name, err)
		}
		entries[file.Name] = content
	}

	for _, required := range []string{"manifest.json", "account.json", "README.txt"} {
		if _, ok := entries[required]; !ok {
			t.Fatalf("в архиве отсутствует %q", required)
		}
	}

	var manifest exportManifest
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatalf("manifest.json не разобран: %v", err)
	}
	var account exportAccountDocument
	if err := json.Unmarshal(entries["account.json"], &account); err != nil {
		t.Fatalf("account.json не разобран: %v", err)
	}
	return manifest, account, entries
}

func assertExportManifest(t *testing.T, manifest exportManifest, accountID string, entries map[string][]byte) {
	t.Helper()

	if manifest.FormatVersion != 1 {
		t.Fatalf("format_version = %d, ожидалось 1", manifest.FormatVersion)
	}
	if !exportDatePattern.MatchString(manifest.GeneratedAt) {
		t.Fatalf("generated_at = %q", manifest.GeneratedAt)
	}
	if manifest.AccountID != accountID {
		t.Fatalf("account_id = %q, ожидался %q", manifest.AccountID, accountID)
	}
	if manifest.Sections.Shared.Path != "shared/" || manifest.Sections.Media.Path != "media/" {
		t.Fatalf("sections = %+v", manifest.Sections)
	}
	if manifest.Sections.Shared.Entries != 0 || manifest.Sections.Media.Entries != 0 {
		t.Fatalf("в этапе 2 разделы должны быть пусты: %+v", manifest.Sections)
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("files = %+v", manifest.Files)
	}
	previous := ""
	for _, file := range manifest.Files {
		if file.Path <= previous {
			t.Fatalf("files не отсортирован: %+v", manifest.Files)
		}
		previous = file.Path
		if file.Path == "manifest.json" {
			t.Fatal("манифест не должен перечислять сам себя")
		}
		content, ok := entries[file.Path]
		if !ok {
			t.Fatalf("манифест ссылается на отсутствующий файл %q", file.Path)
		}
		sum := sha256.Sum256(content)
		if file.SHA256 != fmt.Sprintf("%x", sum[:]) {
			t.Fatalf("sha256 %q не совпадает", file.Path)
		}
		if file.Size != int64(len(content)) {
			t.Fatalf("size %q = %d, ожидалось %d", file.Path, file.Size, len(content))
		}
	}
}

func assertNoExportedSecrets(t *testing.T, label, text string) {
	t.Helper()
	for _, marker := range []string{
		setupTestPassword, participantPassword, "password_hash", "csrf_token", "token_hash",
	} {
		if marker != "" && strings.Contains(text, marker) {
			t.Fatalf("%s содержит запрещённые данные %q", label, marker)
		}
	}
}

func TestExportCreateAndDownload(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)
	spaceID := env.spaceID(t)
	cfg := s3Config(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	row := env.artifactByToken(t, token)
	sum := sha256.Sum256([]byte(token))
	if !bytes.Equal(row.TokenHash, sum[:]) {
		t.Fatal("в PostgreSQL хранится не SHA-256 токена")
	}
	if row.State != "ready" || row.DownloadedAt != nil {
		t.Fatalf("состояние артефакта %q, downloaded_at = %v", row.State, row.DownloadedAt)
	}
	if !strings.HasPrefix(row.ObjectKey, env.exportPrefix+accountID+"/") {
		t.Fatalf("ключ объекта %q вне приватного префикса", row.ObjectKey)
	}
	if strings.Contains(row.ObjectKey, token) {
		t.Fatal("ключ объекта содержит токен")
	}
	if row.ExpiresAt.Sub(row.CreatedAt) <= 0 || row.ExpiresAt.Sub(row.CreatedAt) > export.Lifetime+time.Second {
		t.Fatalf("TTL = %v", row.ExpiresAt.Sub(row.CreatedAt))
	}

	stored := env.readObject(t, row.ObjectKey)
	if len(stored) == 0 {
		t.Fatal("объект экспорта пуст")
	}
	if bytes.Contains(stored, []byte(token)) {
		t.Fatal("архив содержит токен скачивания")
	}

	status, anonymousBody := anonymousGet(t, "GET артефакта экспорта", s3ObjectURL(t, cfg, row.ObjectKey))
	if status == http.StatusOK {
		t.Fatalf("анонимный GET артефакта вернул %d", status)
	}
	assertNoS3Secrets(t, "анонимный ответ S3", string(anonymousBody), cfg)

	download := env.downloadExportAs(t, env.client, token)
	if download.Status != http.StatusOK {
		t.Fatalf("GET /v1/export/{token} вернул %d: %s", download.Status, download.string(t))
	}
	if !bytes.Equal(download.Body, stored) {
		t.Fatal("скачанный архив не совпадает с объектом в хранилище")
	}
	if download.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", download.Header.Get("Cache-Control"))
	}
	if download.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("Content-Type = %q", download.Header.Get("Content-Type"))
	}
	if !strings.Contains(download.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("Content-Disposition = %q", download.Header.Get("Content-Disposition"))
	}
	if download.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q", download.Header.Get("Referrer-Policy"))
	}
	if download.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", download.Header.Get("X-Content-Type-Options"))
	}

	manifest, account, entries := parseExportArchive(t, download.Body)
	assertExportManifest(t, manifest, accountID, entries)
	if manifest.SpaceID == nil || *manifest.SpaceID != spaceID {
		t.Fatalf("space_id = %v, ожидался %q", manifest.SpaceID, spaceID)
	}
	if manifest.Mode != "active" {
		t.Fatalf("mode = %q", manifest.Mode)
	}
	if account.Account.Login != setupTestLogin || account.Membership == nil ||
		account.Membership.State != "active" {
		t.Fatalf("account.json = %+v", account)
	}
	if !exportDatePattern.MatchString(account.Account.CreatedAt) {
		t.Fatalf("created_at = %q", account.Account.CreatedAt)
	}
	assertNoExportedSecrets(t, "account.json", string(entries["account.json"]))

	second := env.downloadExportAs(t, env.client, token)
	if second.Status != http.StatusNotFound {
		t.Fatalf("повторное скачивание вернуло %d: %s", second.Status, second.string(t))
	}
	row = env.artifactByToken(t, token)
	if row.State != "downloaded" || row.DownloadedAt == nil {
		t.Fatalf("состояние после скачивания %q", row.State)
	}

	logged := env.logs.String()
	if strings.Contains(logged, token) {
		t.Fatal("журнал содержит токен экспорта")
	}
	if !strings.Contains(logged, "/v1/export/{token}") {
		t.Fatal("журнал не содержит редактированный путь экспорта")
	}
	assertNoS3Secrets(t, "журнал Core API", logged, cfg)
}

func TestExportBelongsToSessionAccount(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	ownerResponse := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF)
	if ownerResponse.Status != http.StatusCreated {
		t.Fatalf("экспорт владельца не создан: %d %s", ownerResponse.Status, ownerResponse.string(t))
	}
	ownerToken := exportToken(t, ownerResponse)

	foreign := env.downloadExportAs(t, state.MemberClient, ownerToken)
	if foreign.Status != http.StatusNotFound {
		t.Fatalf("участник получил чужой экспорт: %d %s", foreign.Status, foreign.string(t))
	}
	if row := env.artifactByToken(t, ownerToken); row.State != "ready" {
		t.Fatalf("чужая попытка погасила токен: %q", row.State)
	}

	memberResponse := env.createExportAs(t, state.MemberClient, state.MemberCSRF)
	if memberResponse.Status != http.StatusCreated {
		t.Fatalf("экспорт участника не создан: %d %s", memberResponse.Status, memberResponse.string(t))
	}
	memberToken := exportToken(t, memberResponse)

	foreign = env.downloadExportAs(t, state.OwnerClient, memberToken)
	if foreign.Status != http.StatusNotFound {
		t.Fatalf("владелец получил экспорт участника: %d %s", foreign.Status, foreign.string(t))
	}
	if row := env.artifactByToken(t, memberToken); row.State != "ready" {
		t.Fatalf("чужая попытка погасила токен участника: %q", row.State)
	}

	if response := env.downloadExportAs(t, state.OwnerClient, ownerToken); response.Status != http.StatusOK {
		t.Fatalf("владелец не скачал свой экспорт: %d %s", response.Status, response.string(t))
	}
	if response := env.downloadExportAs(t, state.MemberClient, memberToken); response.Status != http.StatusOK {
		t.Fatalf("участник не скачал свой экспорт: %d %s", response.Status, response.string(t))
	}

	body, err := json.Marshal(map[string]string{"account_id": state.MemberAccount})
	if err != nil {
		t.Fatalf("тело с account_id не собрано: %v", err)
	}
	strict := env.postAs(t, state.OwnerClient, "/v1/export", string(body), state.OwnerCSRF)
	if strict.Status != http.StatusBadRequest {
		t.Fatalf("account_id в теле принят: %d %s", strict.Status, strict.string(t))
	}
	if code, _ := strict.json(t)["code"].(string); code != "invalid_request" {
		t.Fatalf("код ошибки %q", code)
	}
}

func TestExcludedExportContainsOnlyOwnData(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	excluded := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if excluded.Status != http.StatusOK {
		t.Fatalf("исключение участника вернуло %d: %s", excluded.Status, excluded.string(t))
	}
	memberCSRF := env.loginParticipant(t, state.MemberClient)

	response := env.createExportAs(t, state.MemberClient, memberCSRF)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт исключённого не создан: %d %s", response.Status, response.string(t))
	}
	memberToken := exportToken(t, response)
	row := env.artifactByToken(t, memberToken)

	var purgeDue time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT purge_due_at FROM accounts WHERE id = $1`, state.MemberAccount,
	).Scan(&purgeDue); err != nil {
		t.Fatalf("срок очистки участника не прочитан: %v", err)
	}
	if row.ExpiresAt.After(purgeDue) {
		t.Fatalf("expires_at %v позже срока полномочий %v", row.ExpiresAt, purgeDue)
	}

	download := env.downloadExportAs(t, state.MemberClient, memberToken)
	if download.Status != http.StatusOK {
		t.Fatalf("экспорт исключённого не скачан: %d %s", download.Status, download.string(t))
	}
	manifest, account, entries := parseExportArchive(t, download.Body)
	assertExportManifest(t, manifest, state.MemberAccount, entries)
	if manifest.Mode != "excluded" {
		t.Fatalf("mode = %q", manifest.Mode)
	}
	if account.Membership == nil || account.Membership.State != "ended" ||
		account.Membership.EndedAt == nil || account.Membership.PurgeDueAt == nil {
		t.Fatalf("membership = %+v", account.Membership)
	}
	foundExclusion := false
	for _, item := range account.Notifications {
		if item.Kind == "membership_excluded" {
			foundExclusion = true
		}
	}
	if !foundExclusion {
		t.Fatal("экспорт исключённого не содержит уведомление об исключении")
	}
	accountJSON := string(entries["account.json"])
	for _, foreign := range []string{state.OwnerAccount, state.OwnerMember} {
		if strings.Contains(accountJSON, foreign) {
			t.Fatalf("экспорт исключённого содержит идентификатор владельца %q", foreign)
		}
	}
	if strings.Contains(accountJSON, `"login": "`+setupTestLogin+`"`) {
		t.Fatalf("экспорт исключённого содержит логин владельца %q", setupTestLogin)
	}
	if strings.Contains(accountJSON, setupTestName) {
		t.Fatalf("экспорт исключённого содержит имя владельца %q", setupTestName)
	}

	if response := env.postAs(t, state.MemberClient, "/v1/invitations", "{}", memberCSRF); response.Status != http.StatusForbidden {
		t.Fatalf("export_only выпустил приглашение: %d %s", response.Status, response.string(t))
	}
	if response := env.postAs(t, state.MemberClient, "/v1/membership/leave", "{}", memberCSRF); response.Status != http.StatusForbidden {
		t.Fatalf("export_only изменил членство: %d %s", response.Status, response.string(t))
	}

	ownerResponse := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF)
	if ownerResponse.Status != http.StatusCreated {
		t.Fatalf("экспорт владельца не создан: %d %s", ownerResponse.Status, ownerResponse.string(t))
	}
	ownerDownload := env.downloadExportAs(t, state.OwnerClient, exportToken(t, ownerResponse))
	if ownerDownload.Status != http.StatusOK {
		t.Fatalf("экспорт владельца не скачан: %d %s", ownerDownload.Status, ownerDownload.string(t))
	}
	ownerManifest, _, ownerEntries := parseExportArchive(t, ownerDownload.Body)
	assertExportManifest(t, ownerManifest, state.OwnerAccount, ownerEntries)
	if ownerManifest.Mode != "active" {
		t.Fatalf("mode владельца = %q", ownerManifest.Mode)
	}
	ownerJSON := string(ownerEntries["account.json"])
	for _, foreign := range []string{state.MemberAccount, state.MemberMember} {
		if strings.Contains(ownerJSON, foreign) {
			t.Fatalf("экспорт владельца содержит идентификатор участника %q", foreign)
		}
	}
	if strings.Contains(ownerJSON, `"login": "`+participantLogin+`"`) {
		t.Fatalf("экспорт владельца содержит логин участника %q", participantLogin)
	}
}

func TestExportExpiryNeverOutlivesAuthority(t *testing.T) {
	env := newSetupEnvironmentWithExportAttemptLimit(t, 20)
	csrfToken := env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)
	spaceID := env.spaceID(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE export_artifacts
		SET created_at = now() - interval '2 seconds', expires_at = now() - interval '1 second'
		WHERE token_hash = $1`,
		hashBytes(token),
	); err != nil {
		t.Fatalf("срок артефакта не изменён: %v", err)
	}
	if expired := env.downloadExportAs(t, env.client, token); expired.Status != http.StatusNotFound {
		t.Fatalf("истёкший артефакт выдан: %d %s", expired.Status, expired.string(t))
	}

	// Срок аккаунта ограничивает TTL, даже если пространство активно.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts SET state = 'pending_deletion', purge_due_at = now() + interval '1 hour'
		WHERE id = $1`, accountID,
	); err != nil {
		t.Fatalf("срок аккаунта не установлен: %v", err)
	}
	limited := env.createExportAs(t, env.client, csrfToken)
	if limited.Status != http.StatusCreated {
		t.Fatalf("экспорт со сроком аккаунта не создан: %d %s", limited.Status, limited.string(t))
	}
	var accountPurge time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT purge_due_at FROM accounts WHERE id = $1`, accountID,
	).Scan(&accountPurge); err != nil {
		t.Fatalf("срок аккаунта не прочитан: %v", err)
	}
	limitedRow := env.artifactByToken(t, exportToken(t, limited))
	if limitedRow.ExpiresAt.After(accountPurge) {
		t.Fatalf("expires_at %v не ограничен сроком аккаунта %v", limitedRow.ExpiresAt, accountPurge)
	}

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts SET created_at = now() - interval '2 hours',
			purge_due_at = now() - interval '1 hour'
		WHERE id = $1`, accountID,
	); err != nil {
		t.Fatalf("истёкший срок аккаунта не установлен: %v", err)
	}
	if denied := env.createExportAs(t, env.client, csrfToken); denied.Status != http.StatusForbidden {
		t.Fatalf("экспорт после срока полномочий создан: %d %s", denied.Status, denied.string(t))
	}
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts SET state = 'active', purge_due_at = NULL WHERE id = $1`, accountID,
	); err != nil {
		t.Fatalf("состояние аккаунта не восстановлено: %v", err)
	}

	// Активный участник в удаляемом пространстве ограничен purge_effective_at.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET state = 'pending_deletion', deletion_started_at = now(),
			purge_not_before = now() + interval '2 hours',
			purge_effective_at = now() + interval '2 hours'
		WHERE id = $1`, spaceID,
	); err != nil {
		t.Fatalf("состояние пространства не изменено: %v", err)
	}
	spaceLimited := env.createExportAs(t, env.client, csrfToken)
	if spaceLimited.Status != http.StatusCreated {
		t.Fatalf("экспорт в удаляемом пространстве не создан: %d %s", spaceLimited.Status, spaceLimited.string(t))
	}
	var purgeEffective time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT purge_effective_at FROM spaces WHERE id = $1`, spaceID,
	).Scan(&purgeEffective); err != nil {
		t.Fatalf("purge_effective_at не прочитан: %v", err)
	}
	spaceRow := env.artifactByToken(t, exportToken(t, spaceLimited))
	if spaceRow.ExpiresAt.After(purgeEffective) {
		t.Fatalf("expires_at %v позже purge_effective_at %v", spaceRow.ExpiresAt, purgeEffective)
	}

	// Без purge_effective_at используется purge_not_before.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET purge_effective_at = NULL,
			purge_not_before = now() + interval '3 hours'
		WHERE id = $1`, spaceID,
	); err != nil {
		t.Fatalf("purge_effective_at не сброшен: %v", err)
	}
	fallback := env.createExportAs(t, env.client, csrfToken)
	if fallback.Status != http.StatusCreated {
		t.Fatalf("экспорт с purge_not_before не создан: %d %s", fallback.Status, fallback.string(t))
	}
	var purgeNotBefore time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT purge_not_before FROM spaces WHERE id = $1`, spaceID,
	).Scan(&purgeNotBefore); err != nil {
		t.Fatalf("purge_not_before не прочитан: %v", err)
	}
	if row := env.artifactByToken(t, exportToken(t, fallback)); row.ExpiresAt.After(purgeNotBefore) {
		t.Fatalf("expires_at %v позже purge_not_before %v", row.ExpiresAt, purgeNotBefore)
	}

	// Неизвестный срок полномочий — отказ fail-closed, а не 24 часа по умолчанию.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET purge_not_before = NULL, purge_effective_at = NULL WHERE id = $1`,
		spaceID,
	); err != nil {
		t.Fatalf("сроки пространства не сброшены: %v", err)
	}
	if unknown := env.createExportAs(t, env.client, csrfToken); unknown.Status != http.StatusServiceUnavailable {
		t.Fatalf("экспорт без срока полномочий создан: %d %s", unknown.Status, unknown.string(t))
	}
}

func TestExportAuthorityEndsWithSpacePurge(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET state = 'purging', deletion_started_at = now(),
			purge_not_before = now() + interval '1 hour',
			purge_effective_at = now() + interval '1 hour',
			purge_started_at = now()
		WHERE id = $1`, spaceID,
	); err != nil {
		t.Fatalf("состояние purging не установлено: %v", err)
	}
	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusForbidden {
		t.Fatalf("экспорт в purging создан: %d %s", response.Status, response.string(t))
	}

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET state = 'purged', purged_at = now() WHERE id = $1`, spaceID,
	); err != nil {
		t.Fatalf("состояние purged не установлено: %v", err)
	}
	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusForbidden {
		t.Fatalf("экспорт в purged создан: %d %s", response.Status, response.string(t))
	}
}

func TestExportCleanupRemovesOnlyExpiredArtifacts(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	ctx := testContext(t)

	first := env.createExportAs(t, env.client, csrfToken)
	if first.Status != http.StatusCreated {
		t.Fatalf("первый экспорт не создан: %d %s", first.Status, first.string(t))
	}
	firstToken := exportToken(t, first)
	firstRow := env.artifactByToken(t, firstToken)

	second := env.createExportAs(t, env.client, csrfToken)
	if second.Status != http.StatusCreated {
		t.Fatalf("второй экспорт не создан: %d %s", second.Status, second.string(t))
	}
	secondToken := exportToken(t, second)
	secondRow := env.artifactByToken(t, secondToken)

	unrelatedKey := newTestObjectKey(t)
	if err := env.objectStore.PutObject(ctx, unrelatedKey, strings.NewReader("unrelated"), 9, "text/plain"); err != nil {
		t.Fatalf("посторонний объект не создан: %v", err)
	}
	t.Cleanup(func() { _ = env.objectStore.DeleteObject(context.Background(), unrelatedKey) })

	if _, err := env.schema.conn.Exec(ctx,
		`UPDATE export_artifacts
		 SET created_at = now() - interval '2 seconds', expires_at = now() - interval '1 second'
		 WHERE token_hash = $1`,
		hashBytes(firstToken),
	); err != nil {
		t.Fatalf("срок первого артефакта не изменён: %v", err)
	}

	cleaned, err := env.exports.Cleanup(ctx)
	if err != nil {
		t.Fatalf("очистка вернула ошибку: %v", err)
	}
	if cleaned != 1 {
		t.Fatalf("очищено %d артефактов, ожидался 1", cleaned)
	}
	if row := env.artifactByToken(t, firstToken); row.State != "expired" {
		t.Fatalf("первый артефакт в состоянии %q", row.State)
	}
	if row := env.artifactByToken(t, secondToken); row.State != "ready" {
		t.Fatalf("неистёкший артефакт в состоянии %q", row.State)
	}
	if _, err := env.objectStore.GetObject(ctx, firstRow.ObjectKey); !storage.IsNotFound(err) {
		t.Fatalf("объект истёкшего артефакта остался: %v", err)
	}
	env.readObject(t, secondRow.ObjectKey)
	env.readObject(t, unrelatedKey)

	cleaned, err = env.exports.Cleanup(ctx)
	if err != nil || cleaned != 0 {
		t.Fatalf("повторная очистка: %d, %v", cleaned, err)
	}

	// Отсутствующий объект считается успешно очищенным.
	if err := env.objectStore.DeleteObject(ctx, secondRow.ObjectKey); err != nil {
		t.Fatalf("объект второго артефакта не удалён: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx,
		`UPDATE export_artifacts
		 SET created_at = now() - interval '2 seconds', expires_at = now() - interval '1 second'
		 WHERE token_hash = $1`,
		hashBytes(secondToken),
	); err != nil {
		t.Fatalf("срок второго артефакта не изменён: %v", err)
	}
	cleaned, err = env.exports.Cleanup(ctx)
	if err != nil {
		t.Fatalf("очистка отсутствующего объекта: %v", err)
	}
	if cleaned != 1 {
		t.Fatalf("очищено %d артефактов вместо 1", cleaned)
	}
	if row := env.artifactByToken(t, secondToken); row.State != "expired" {
		t.Fatalf("второй артефакт в состоянии %q", row.State)
	}
	env.readObject(t, unrelatedKey)
}

func TestExportDownloadIsSingleUseUnderConcurrency(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	const attempts = 8
	type result struct {
		status int
		body   []byte
		err    error
	}
	results := make(chan result, attempts)
	var wait sync.WaitGroup
	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()
			request, err := http.NewRequest(http.MethodGet, env.server.URL+"/v1/export/"+token, nil)
			if err != nil {
				results <- result{err: err}
				return
			}
			request.Host = setupTestHost
			reply, err := env.client.Do(request)
			if err != nil {
				results <- result{err: err}
				return
			}
			defer func() { _ = reply.Body.Close() }()
			body, readErr := io.ReadAll(reply.Body)
			results <- result{status: reply.StatusCode, body: body, err: readErr}
		}()
	}
	wait.Wait()
	close(results)

	successes := 0
	notFound := 0
	for item := range results {
		if item.err != nil {
			t.Fatalf("параллельный запрос не выполнен: %v", item.err)
		}
		switch item.status {
		case http.StatusOK:
			successes++
			if _, _, entries := parseExportArchive(t, item.body); len(entries) != 3 {
				t.Fatalf("успешный ответ содержит %d файлов", len(entries))
			}
		case http.StatusNotFound:
			notFound++
		default:
			t.Fatalf("параллельный запрос вернул %d", item.status)
		}
	}
	if successes != 1 || notFound != attempts-1 {
		t.Fatalf("успехов %d, отказов %d", successes, notFound)
	}
	if row := env.artifactByToken(t, token); row.State != "downloaded" {
		t.Fatalf("состояние артефакта %q", row.State)
	}
}

func TestExportDownloadRequiresSession(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	logout := env.postAs(t, env.client, "/v1/auth/logout", "", csrfToken)
	if logout.Status != http.StatusOK {
		t.Fatalf("выход вернул %d: %s", logout.Status, logout.string(t))
	}
	if unauthorized := env.downloadExportAs(t, env.client, token); unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("без сессии получен %d: %s", unauthorized.Status, unauthorized.string(t))
	}
	if row := env.artifactByToken(t, token); row.State != "ready" || row.DownloadedAt != nil {
		t.Fatalf("отказ без сессии погасил токен: %q", row.State)
	}

	anonymous := env.newClient(t)
	if unauthorized := env.downloadExportAs(t, anonymous, token); unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("анонимный клиент получил %d: %s", unauthorized.Status, unauthorized.string(t))
	}

	env.loginOK(t, env.client)
	if download := env.downloadExportAs(t, env.client, token); download.Status != http.StatusOK {
		t.Fatalf("после повторного входа экспорт не выдан: %d %s", download.Status, download.string(t))
	}
}

func TestExportHeadDoesNotRedeemToken(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	request, err := http.NewRequest(http.MethodHead, env.server.URL+"/v1/export/"+token, nil)
	if err != nil {
		t.Fatalf("HEAD-запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	reply, err := env.client.Do(request)
	if err != nil {
		t.Fatalf("HEAD-запрос не выполнен: %v", err)
	}
	_ = reply.Body.Close()
	if reply.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD вернул %d, ожидался 405", reply.StatusCode)
	}
	if allow := reply.Header.Get("Allow"); allow != http.MethodGet {
		t.Fatalf("Allow = %q, ожидался GET", allow)
	}
	if row := env.artifactByToken(t, token); row.State != "ready" || row.DownloadedAt != nil {
		t.Fatalf("HEAD погасил токен: state = %q, downloaded_at = %v", row.State, row.DownloadedAt)
	}
	if download := env.downloadExportAs(t, env.client, token); download.Status != http.StatusOK {
		t.Fatalf("после HEAD экспорт не выдан: %d %s", download.Status, download.string(t))
	}
}

func TestExportCreationRequiresOriginJSONAndCSRF(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)

	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/export", strings.NewReader(""))
	if err != nil {
		t.Fatalf("запрос без Origin не создан: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(session.CSRFHeader, csrfToken)
	if response := env.do(t, env.client, request); response.Status != http.StatusForbidden {
		t.Fatalf("без Origin получен %d: %s", response.Status, response.string(t))
	}

	if response := env.postAs(t, env.client, "/v1/export", "", ""); response.Status != http.StatusForbidden {
		t.Fatalf("без CSRF получен %d: %s", response.Status, response.string(t))
	}

	body, err := json.Marshal(map[string]string{"account_id": "0f0e0d0c-0b0a-4908-8706-050403020100"})
	if err != nil {
		t.Fatalf("тело не собрано: %v", err)
	}
	if response := env.postAs(t, env.client, "/v1/export", string(body), csrfToken); response.Status != http.StatusBadRequest {
		t.Fatalf("неизвестное поле принято: %d %s", response.Status, response.string(t))
	}

	if countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`) != 0 {
		t.Fatal("отклонённые запросы создали артефакт")
	}
}
