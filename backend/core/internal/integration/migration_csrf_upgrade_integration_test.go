//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/migrate"
	"github.com/andr-235/familyspace/core/internal/session"
)

// legacyFixture описывает строки, созданные до появления схемы CSRF.
type legacyFixture struct {
	accountID    string
	spaceID      string
	membershipID string
	fullToken    string
	fullCSRF     string
	exportToken  string
	exportCSRF   string
	revokedToken string
	revokedCSRF  string
	expiredToken string
	expiredCSRF  string
}

// migrationsUpTo собирает временный каталог с production-миграциями до версии
// включительно: так проверяется реальный путь 9 → 10, а не строка legacy,
// созданная уже на новой схеме.

func randomRawToken(t *testing.T) string {
	t.Helper()
	buffer := make([]byte, session.TokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		t.Fatalf("токен сессии не сгенерирован: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}

func randomLegacyCSRF(t *testing.T) string {
	t.Helper()
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		t.Fatalf("legacy CSRF не сгенерирован: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}

// seedLegacySchema заполняет схему версии 9 строками в том виде, в каком их
// создавала прежняя реализация: случайный CSRF, SHA-256 в базе.
func seedLegacySchema(t *testing.T, conn *pgx.Conn) legacyFixture {
	t.Helper()
	ctx := testContext(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	fixture := legacyFixture{
		fullToken:    randomRawToken(t),
		fullCSRF:     randomLegacyCSRF(t),
		exportToken:  randomRawToken(t),
		exportCSRF:   randomLegacyCSRF(t),
		revokedToken: randomRawToken(t),
		revokedCSRF:  randomLegacyCSRF(t),
		expiredToken: randomRawToken(t),
		expiredCSRF:  randomLegacyCSRF(t),
	}

	if err := conn.QueryRow(ctx, `
		INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state, created_at)
		VALUES ('legacy.owner', 'Владелец до миграции', $1, $2, 'active', $2)
		RETURNING id::text`,
		hashOf("legacy-password"), now.Add(-90*24*time.Hour),
	).Scan(&fixture.accountID); err != nil {
		t.Fatalf("аккаунт версии 9 не создан: %v", err)
	}

	if err := conn.QueryRow(ctx, `
		INSERT INTO spaces (state, created_at)
		VALUES ('active', $1) RETURNING id::text`,
		now.Add(-90*24*time.Hour),
	).Scan(&fixture.spaceID); err != nil {
		t.Fatalf("пространство версии 9 не создано: %v", err)
	}

	if err := conn.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias, joined_at)
		VALUES ($1, $2, 1, 'active', 'Владелец', $3)
		RETURNING id::text`,
		fixture.spaceID, fixture.accountID, now.Add(-90*24*time.Hour),
	).Scan(&fixture.membershipID); err != nil {
		t.Fatalf("членство версии 9 не создано: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`,
		fixture.spaceID, fixture.membershipID); err != nil {
		t.Fatalf("владелец пространства не назначен: %v", err)
	}

	insert := func(token, csrf, scope string, created time.Time, absolute time.Time,
		revokedAt *time.Time, reason string,
	) {
		t.Helper()
		if _, err := conn.Exec(ctx, `
			INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope,
				created_at, last_seen_at, absolute_expires_at, revoked_at, revoked_reason)
			VALUES ($1, $2, $3, $4, $5, $5, $6, $7, $8)`,
			fixture.accountID, hashBytes(token), hashBytes(csrf), scope, created, absolute,
			revokedAt, nullableString(reason),
		); err != nil {
			t.Fatalf("сессия версии 9 (%s) не создана: %v", scope, err)
		}
	}

	insert(fixture.fullToken, fixture.fullCSRF, session.ScopeFull,
		now.Add(-2*time.Hour), now.Add(30*24*time.Hour), nil, "")
	insert(fixture.exportToken, fixture.exportCSRF, session.ScopeExportOnly,
		now.Add(-2*time.Hour), now.Add(30*24*time.Hour), nil, "")
	revokedAt := now.Add(-time.Hour)
	insert(fixture.revokedToken, fixture.revokedCSRF, session.ScopeFull,
		now.Add(-3*time.Hour), now.Add(29*24*time.Hour), &revokedAt, session.RevokedLogout)
	insert(fixture.expiredToken, fixture.expiredCSRF, session.ScopeFull,
		now.Add(-40*24*time.Hour), now.Add(-10*24*time.Hour), nil, "")

	return fixture
}

func nullableString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func csrfSchemeColumnExists(t *testing.T, ctx context.Context, conn *pgx.Conn) bool {
	t.Helper()
	var exists bool
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'sessions' AND column_name = 'csrf_scheme'
		)`).Scan(&exists); err != nil {
		t.Fatalf("наличие csrf_scheme не проверено: %v", err)
	}
	return exists
}

func gooseVersions(t *testing.T, ctx context.Context, conn *pgx.Conn) []versionRow {
	t.Helper()
	rows, err := conn.Query(ctx,
		`SELECT id, version_id, is_applied, tstamp FROM goose_db_version ORDER BY id`)
	if err != nil {
		t.Fatalf("goose_db_version не прочитан: %v", err)
	}
	defer rows.Close()
	versions := make([]versionRow, 0, 12)
	for rows.Next() {
		var row versionRow
		if err := rows.Scan(&row.ID, &row.VersionID, &row.IsApplied, &row.Tstamp); err != nil {
			t.Fatalf("строка goose_db_version не прочитана: %v", err)
		}
		versions = append(versions, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения goose_db_version: %v", err)
	}
	return versions
}

func sessionScheme(t *testing.T, ctx context.Context, conn *pgx.Conn, token string) string {
	t.Helper()
	var scheme string
	if err := conn.QueryRow(ctx, `
		SELECT csrf_scheme FROM sessions WHERE token_hash = $1`, hashBytes(token),
	).Scan(&scheme); err != nil {
		t.Fatalf("csrf_scheme сессии не прочитан: %v", err)
	}
	return scheme
}

func setLegacySession(t *testing.T, ctx context.Context, conn *pgx.Conn,
	token, csrf string,
) {
	t.Helper()
	if _, err := conn.Exec(ctx, `
		UPDATE sessions
		SET csrf_scheme = 'legacy', csrf_token_hash = $2
		WHERE token_hash = $1`, hashBytes(token), hashBytes(csrf)); err != nil {
		t.Fatalf("сессия не возвращена в legacy: %v", err)
	}
}

func clientWithToken(t *testing.T, env *setupEnvironment, token string) *http.Client {
	t.Helper()
	parsed, err := url.Parse(env.server.URL)
	if err != nil {
		t.Fatalf("URL тестового сервера не разобран: %v", err)
	}
	client := env.newClient(t)
	client.Jar.SetCookies(parsed, []*http.Cookie{{
		Name:  session.CookieName,
		Value: token,
		Path:  "/",
	}})
	return client
}

// TestMigration9To10PreservesLegacySessions проверяет обновление реальной
// непустой схемы версии 9: строки сохраняются, старый CSRF действует до
// перехода, производный выдаётся после, отозванные и просроченные сессии не
// восстанавливаются, повторный запуск миграций идемпотентен.
func TestMigration9To10PreservesLegacySessions(t *testing.T) {
	schema := newTestSchema(t)
	ctx := testContext(t)

	if err := migrate.Run(ctx, schema.dsn, migrationsUpTo(t, 9), migrationLockTimeout,
		discardLogger()); err != nil {
		t.Fatalf("миграции версии 9 не применились: %s", sanitized(err, schema.dsn))
	}
	conn := connect(t, schema.dsn)

	versions := gooseVersions(t, ctx, conn)
	if len(versions) != 10 || versions[len(versions)-1].VersionID != 9 {
		t.Fatalf("до миграции версия схемы = %s, ожидалась 9",
			describeVersions(versions))
	}
	if csrfSchemeColumnExists(t, ctx, conn) {
		t.Fatal("на схеме версии 9 уже существует csrf_scheme")
	}

	fixture := seedLegacySchema(t, conn)

	// Старый случайный CSRF проверяется тем же сравнением, что использовала
	// прежняя реализация; переход ещё не выполнялся.
	legacyPrincipal := session.Principal{
		CSRFTokenHash: hashBytes(fixture.fullCSRF),
		CSRFScheme:    "legacy",
	}
	if !session.VerifyCSRF(legacyPrincipal, fixture.fullCSRF) {
		t.Fatal("старый CSRF не принимается до перехода")
	}
	if session.VerifyCSRF(legacyPrincipal, randomLegacyCSRF(t)) {
		t.Fatal("чужое значение принято старым CSRF")
	}

	var accountsBefore, membershipsBefore int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&accountsBefore); err != nil {
		t.Fatalf("аккаунты не посчитаны: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM memberships`).Scan(&membershipsBefore); err != nil {
		t.Fatalf("членства не посчитаны: %v", err)
	}
	var loginBefore, nameBefore, spaceStateBefore string
	if err := conn.QueryRow(ctx, `
		SELECT a.login, a.display_name, s.state
		FROM accounts a, spaces s WHERE a.id = $1 AND s.id = $2`,
		fixture.accountID, fixture.spaceID,
	).Scan(&loginBefore, &nameBefore, &spaceStateBefore); err != nil {
		t.Fatalf("данные до миграции не прочитаны: %v", err)
	}

	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout,
		discardLogger()); err != nil {
		t.Fatalf("миграция 9 → 10 не применилась: %s", sanitized(err, schema.dsn))
	}
	if !csrfSchemeColumnExists(t, ctx, conn) {
		t.Fatal("после миграции нет csrf_scheme")
	}
	versions = gooseVersions(t, ctx, conn)
	if len(versions) != 11 || versions[len(versions)-1].VersionID != 10 {
		t.Fatalf("после миграции версия схемы = %s, ожидалась 10",
			describeVersions(versions))
	}

	var accountsAfter, membershipsAfter int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&accountsAfter); err != nil {
		t.Fatalf("аккаунты после миграции не посчитаны: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM memberships`).Scan(&membershipsAfter); err != nil {
		t.Fatalf("членства после миграции не посчитаны: %v", err)
	}
	if accountsAfter != accountsBefore || membershipsAfter != membershipsBefore {
		t.Fatalf("данные изменились: аккаунты %d → %d, членства %d → %d",
			accountsBefore, accountsAfter, membershipsBefore, membershipsAfter)
	}
	var loginAfter, nameAfter, spaceStateAfter string
	if err := conn.QueryRow(ctx, `
		SELECT a.login, a.display_name, s.state
		FROM accounts a, spaces s WHERE a.id = $1 AND s.id = $2`,
		fixture.accountID, fixture.spaceID,
	).Scan(&loginAfter, &nameAfter, &spaceStateAfter); err != nil {
		t.Fatalf("данные после миграции не прочитаны: %v", err)
	}
	if loginAfter != loginBefore || nameAfter != nameBefore || spaceStateAfter != spaceStateBefore {
		t.Fatal("логин, имя или состояние пространства изменились при миграции")
	}
	for label, token := range map[string]string{
		"full": fixture.fullToken, "export_only": fixture.exportToken,
		"revoked": fixture.revokedToken, "expired": fixture.expiredToken,
	} {
		if scheme := sessionScheme(t, ctx, conn, token); scheme != "legacy" {
			t.Fatalf("%s-сессия после миграции имеет схему %q, ожидалась legacy", label, scheme)
		}
	}

	// Повторный запуск ничего не применяет и не меняет версии.
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout,
		discardLogger()); err != nil {
		t.Fatalf("повторный запуск миграций завершился ошибкой: %s", sanitized(err, schema.dsn))
	}
	repeated := gooseVersions(t, ctx, conn)
	if len(repeated) != len(versions) || repeated[len(repeated)-1].VersionID != 10 {
		t.Fatalf("повторный запуск изменил goose_db_version: %s → %s",
			describeVersions(versions), describeVersions(repeated))
	}

	migrated := migratedSchema{testSchema: schema, conn: conn}
	env := newSetupEnvironmentOn(t, migrated)

	// Действительная full-сессия восстанавливает CSRF и переходит в derived.
	fullClient := clientWithToken(t, env, fixture.fullToken)
	recovered := env.sessionCSRFAs(t, fullClient)
	if recovered.Status != http.StatusOK {
		t.Fatalf("восстановление full-сессии вернуло %d: %s",
			recovered.Status, recovered.string(t))
	}
	if cache := recovered.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	derived, err := session.DeriveCSRF(fixture.fullToken)
	if err != nil {
		t.Fatalf("DeriveCSRF вернул ошибку: %v", err)
	}
	token, _ := recovered.json(t)["csrf_token"].(string)
	if token != derived {
		t.Fatal("восстановлен не производный CSRF")
	}
	if scheme := sessionScheme(t, ctx, conn, fixture.fullToken); scheme != "derived" {
		t.Fatalf("после восстановления схема %q, ожидалась derived", scheme)
	}
	again := env.sessionCSRFAs(t, fullClient)
	if next, _ := again.json(t)["csrf_token"].(string); next != derived {
		t.Fatal("повторное восстановление вернуло другой токен")
	}
	oldCSRF := env.logoutAs(t, fullClient, fixture.fullCSRF)
	if oldCSRF.Status != http.StatusForbidden {
		t.Fatalf("старый CSRF после перехода вернул %d, ожидался 403: %s",
			oldCSRF.Status, oldCSRF.string(t))
	}
	if me := env.getAs(t, fullClient, "/v1/me"); me.Status != http.StatusOK {
		t.Fatalf("отказ старого CSRF изменил сессию: /v1/me вернул %d", me.Status)
	}

	// export_only получает свой производный CSRF.
	exportClient := clientWithToken(t, env, fixture.exportToken)
	if response := env.sessionCSRFAs(t, exportClient); response.Status != http.StatusOK {
		t.Fatalf("восстановление export_only вернуло %d: %s",
			response.Status, response.string(t))
	}

	// Отозванная и просроченная сессии не восстанавливаются.
	revokedClient := clientWithToken(t, env, fixture.revokedToken)
	if response := env.sessionCSRFAs(t, revokedClient); response.Status != http.StatusUnauthorized {
		t.Fatalf("отозванная сессия вернула %d, ожидался 401", response.Status)
	}
	expiredClient := clientWithToken(t, env, fixture.expiredToken)
	if response := env.sessionCSRFAs(t, expiredClient); response.Status != http.StatusUnauthorized {
		t.Fatalf("просроченная сессия вернула %d, ожидался 401", response.Status)
	}
}

// TestLegacyTransitionRacesWithRevocation проверяет, что переход в derived не
// отменяет отзыв: в каждом из трёх прогонов итоговая строка остаётся
// отозванной, а конкурентное чтение либо получает производный токен до
// отзыва, либо 401 после него.
func TestLegacyTransitionRacesWithRevocation(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	ctx := testContext(t)

	rawToken := env.rawSessionToken(t, env.client)
	var sessionID string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT id::text FROM sessions WHERE token_hash = $1`, hashBytes(rawToken),
	).Scan(&sessionID); err != nil {
		t.Fatalf("сессия не найдена: %v", err)
	}

	for round := 0; round < 3; round++ {
		oldCSRF := randomLegacyCSRF(t)
		if _, err := env.schema.conn.Exec(ctx, `
			UPDATE sessions
			SET csrf_scheme = 'legacy', csrf_token_hash = $2,
			    revoked_at = NULL, revoked_reason = NULL,
			    last_seen_at = created_at
			WHERE id = $1`, sessionID, hashBytes(oldCSRF)); err != nil {
			t.Fatalf("прогон %d: сессия не подготовлена: %v", round, err)
		}
		principal, err := env.sessions.Authenticate(ctx, rawToken)
		if err != nil {
			t.Fatalf("прогон %d: сессия не аутентифицирована: %v", round, err)
		}

		var wg sync.WaitGroup
		wg.Add(2)
		var recoverErr, revokeErr error
		go func() {
			defer wg.Done()
			_, recoverErr = env.sessions.RecoverCSRF(ctx, principal, rawToken)
		}()
		go func() {
			defer wg.Done()
			revokeErr = env.sessions.Revoke(ctx, sessionID, session.RevokedLogout)
		}()
		wg.Wait()
		if revokeErr != nil {
			t.Fatalf("прогон %d: отзыв вернул ошибку: %v", round, revokeErr)
		}
		if recoverErr != nil && !errors.Is(recoverErr, session.ErrInvalid) {
			t.Fatalf("прогон %d: восстановление вернуло %v", round, recoverErr)
		}

		var revoked bool
		var scheme string
		var storedHash []byte
		if err := env.schema.conn.QueryRow(ctx, `
			SELECT revoked_at IS NOT NULL, csrf_scheme, csrf_token_hash
			FROM sessions WHERE id = $1`, sessionID,
		).Scan(&revoked, &scheme, &storedHash); err != nil {
			t.Fatalf("прогон %d: итоговая строка не прочитана: %v", round, err)
		}
		if !revoked {
			t.Fatalf("прогон %d: конкурентное восстановление отменило отзыв", round)
		}
		switch scheme {
		case "derived":
			if string(storedHash) != string(hashBytes(derivedFor(t, rawToken))) {
				t.Fatalf("прогон %d: в derived-строке не производный хеш", round)
			}
		case "legacy":
			if string(storedHash) != string(hashBytes(oldCSRF)) {
				t.Fatalf("прогон %d: legacy-хеш изменён без перехода", round)
			}
		default:
			t.Fatalf("прогон %d: неизвестная схема %q", round, scheme)
		}
		if _, err := env.sessions.Authenticate(ctx, rawToken); !errors.Is(err, session.ErrInvalid) {
			t.Fatalf("прогон %d: отозванная сессия снова действительна (%v)", round, err)
		}
		if response := env.sessionCSRFAs(t, env.client); response.Status != http.StatusUnauthorized {
			t.Fatalf("прогон %d: HTTP CSRF отозванной сессии вернул %d", round, response.Status)
		}
	}
}

func derivedFor(t *testing.T, rawToken string) string {
	t.Helper()
	value, err := session.DeriveCSRF(rawToken)
	if err != nil {
		t.Fatalf("DeriveCSRF вернул ошибку: %v", err)
	}
	return value
}

// TestLegacyTransitionKeepsSessionTimestamps проверяет, что переход не меняет
// ни абсолютный срок, ни отметку активности, а конкурентные чтения дают один
// токен (три прогона).
func TestLegacyTransitionKeepsSessionTimestamps(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	ctx := testContext(t)

	rawToken := env.rawSessionToken(t, env.client)
	var sessionID string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT id::text FROM sessions WHERE token_hash = $1`, hashBytes(rawToken),
	).Scan(&sessionID); err != nil {
		t.Fatalf("сессия не найдена: %v", err)
	}
	derived := derivedFor(t, rawToken)

	for round := 0; round < 3; round++ {
		oldCSRF := randomLegacyCSRF(t)
		if _, err := env.schema.conn.Exec(ctx, `
			UPDATE sessions
			SET csrf_scheme = 'legacy', csrf_token_hash = $2
			WHERE id = $1`, sessionID, hashBytes(oldCSRF)); err != nil {
			t.Fatalf("прогон %d: сессия не подготовлена: %v", round, err)
		}
		principal, err := env.sessions.Authenticate(ctx, rawToken)
		if err != nil {
			t.Fatalf("прогон %d: сессия не аутентифицирована: %v", round, err)
		}

		results := make(chan string, 8)
		var wg sync.WaitGroup
		for index := 0; index < 8; index++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				token, err := env.sessions.RecoverCSRF(ctx, principal, rawToken)
				if err != nil {
					results <- "error"
					return
				}
				results <- token
			}()
		}
		wg.Wait()
		close(results)
		for value := range results {
			if value != derived {
				t.Fatalf("прогон %d: конкурентное чтение вернуло %q", round, value)
			}
		}

		if after := env.readSession(t, rawToken); after.CSRFTokenHash == nil ||
			!after.LastSeenAt.Equal(principal.LastSeenAt) ||
			!after.AbsoluteExpiresAt.Equal(principal.AbsoluteExpiresAt) {
			t.Fatalf("прогон %d: переход изменил сроки сессии", round)
		}
	}
}
