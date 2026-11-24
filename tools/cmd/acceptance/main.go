// Command acceptance проверяет раздел 10 на реальном стеке.
//
// Поднимается отдельный проект Compose (production compose.yaml + оверрайд
// tools/compose/acceptance.override.yaml) с собственными томами и портом
// 18085. Рабочий стек и его базы не затрагиваются. Проверяются:
//
//   - Chat проверяет сессию в реальном Core API по внутреннему маршруту;
//   - успешная проверка повторяется без кэша, выход отзывает сессию сразу;
//   - остановка Core API даёт 503, восстановление возвращает 200;
//   - gateway скрывает внутренние маршруты в собранном production-образе;
//   - изоляция баз: Chat владеет только своей схемой, доступа к чужой нет;
//   - повторный прогон миграций не меняет версию схемы.
//
// Запуск из каталога tools:
//
//	go run ./cmd/acceptance
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultProject     = "familyspace-acceptance"
	defaultGatewayPort = 18085
	defaultTimeout     = 10 * time.Second
	// maxBodySize ограничивает ответы, которые читает проверка.
	maxBodySize = 1 << 20

	setupLogin    = "owner"
	setupName     = "Владелец"
	setupPassword = "correct horse battery staple"

	memberLogin       = "member"
	memberName        = "Участник"
	memberPassword    = "member password for acceptance"
	memberNewPassword = "member new password for acceptance"
)

// checkResult — одна проверка приёмки.
type checkResult struct {
	name string
	err  error
}

// acceptance держит состояние прогона.
type acceptance struct {
	stdout  io.Writer
	stderr  io.Writer
	project string
	baseURL string
	origin  string
	client  *http.Client
	// bare — клиент без cookie jar: им отправляется явный токен, чтобы
	// проверить отзыв сессии, не полагаясь на удаление cookie браузером.
	bare    *http.Client
	checks  []checkResult
	failed  int
	keep    bool
	tokens  []string
	secrets []string
	// capturedLogs хранит журналы, снятые до пересоздания контейнеров: после
	// force-recreate прежние записи недоступны.
	capturedLogs []string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("acceptance", flag.ContinueOnError)
	flags.SetOutput(stderr)

	project := flags.String("project", defaultProject, "имя временного проекта Compose")
	gatewayPort := flags.Int("gateway-port", defaultGatewayPort, "loopback-порт временного gateway")
	timeout := flags.Duration("timeout", defaultTimeout, "таймаут одного HTTP-запроса")
	keep := flags.Bool("keep", false, "оставить стек и тома для разбора")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *gatewayPort <= 0 || *gatewayPort > 65535 {
		fmt.Fprintln(stderr, "acceptance: -gateway-port должен быть в диапазоне 1..65535")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "acceptance: таймаут должен быть положительным")
		return 2
	}

	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "acceptance: %v\n", err)
		return 2
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		fmt.Fprintf(stderr, "acceptance: cookie jar не создан: %v\n", err)
		return 2
	}

	origin := fmt.Sprintf("http://127.0.0.1:%d", *gatewayPort)
	engine := &acceptance{
		stdout:  stdout,
		stderr:  stderr,
		project: *project,
		baseURL: origin,
		origin:  origin,
		client: &http.Client{
			Timeout: *timeout,
			Jar:     jar,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		bare: &http.Client{
			Timeout: *timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		keep: *keep,
	}
	return engine.run(root)
}

// findRepoRoot ищет корень репозитория по compose.yaml и каталогу backend.
func findRepoRoot() (string, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("текущий каталог недоступен: %w", err)
	}
	for directory := workingDir; ; directory = filepath.Dir(directory) {
		if _, err := os.Stat(filepath.Join(directory, "compose.yaml")); err == nil {
			if _, err := os.Stat(filepath.Join(directory, "backend", "core", "go.mod")); err == nil {
				return directory, nil
			}
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", errors.New("корень репозитория не найден: запускайте команду из каталога tools")
		}
	}
}

func (a *acceptance) run(root string) int {
	// Повторяемый прогон начинается с чистого временного проекта. Остановка
	// касается только проекта acceptance: рабочие тома не затрагиваются.
	_, _ = a.compose(root, "down", "-v", "--remove-orphans")
	defer func() {
		if a.keep {
			fmt.Fprintf(a.stdout, "Стек оставлен: docker compose -p %s ... (порт %s)\n", a.project, a.baseURL)
			return
		}
		if output, err := a.compose(root, "down", "-v", "--remove-orphans"); err != nil {
			fmt.Fprintf(a.stderr, "acceptance: временный проект не остановлен: %v\n%s\n", err, output)
		}
	}()

	if output, err := a.compose(root, "up", "-d"); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: стек не поднят: %v\n%s\n", err, output)
		return 1
	}
	if err := a.waitGateway(); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: gateway не готов: %v\n", err)
		return 1
	}

	a.step("Подготовка владельца через gateway")
	csrf, err := a.setup()
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: настройка не выполнена: %v\n", err)
		return 1
	}
	ownerToken, err := a.sessionToken(a.client)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: токен владельца не прочитан: %v\n", err)
		return 1
	}
	a.tokens = append(a.tokens, ownerToken)

	a.expect("в базе Chat нет пользовательских записей до тестов", a.chatHasNoUserRecords())

	a.step("Chat проверяет сессию в реальном Core API")
	// Три повтора подтверждают отсутствие локального кэша: каждый запрос —
	// новый вызов Core API, поэтому отзыв действует немедленно.
	for i := 1; i <= 3; i++ {
		a.expect(fmt.Sprintf("GET /chat/v1/session-check #%d возвращает 200 без данных сессии", i), a.sessionCheck(http.StatusOK))
	}

	a.step("Участник, смена пароля, исключение и export_only")
	member := a.newJarClient()
	invitation, err := a.invite(csrf)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: приглашение не создано: %v\n", err)
		return 1
	}
	a.tokens = append(a.tokens, invitation)

	activationCSRF, membershipID, err := a.activate(member, invitation)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: приглашение не активировано: %v\n", err)
		return 1
	}
	memberActivationToken, err := a.sessionToken(member)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: токен участника не прочитан: %v\n", err)
		return 1
	}
	a.tokens = append(a.tokens, memberActivationToken)
	a.expect("участник с действительной сессией получает 200", a.sessionCheckAs(member, http.StatusOK))

	a.expect("смена пароля участника", a.changePassword(member, activationCSRF, memberPassword, memberNewPassword))
	a.expect("отозванная сменой пароля сессия получает 401",
		a.sessionCheckToken(memberActivationToken, http.StatusUnauthorized))

	_, scope, err := a.login(member, memberLogin, memberNewPassword)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: повторный вход участника не выполнен: %v\n", err)
		return 1
	}
	a.expect("повторный вход с новым паролем даёт полный доступ", expectScope(scope, "full"))
	memberToken, err := a.sessionToken(member)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: новая сессия участника не прочитана: %v\n", err)
		return 1
	}
	a.tokens = append(a.tokens, memberToken)
	a.expect("новая сессия участника получает 200", a.sessionCheckAs(member, http.StatusOK))

	a.expect("владелец исключает участника", a.excludeMember(csrf, membershipID))
	a.expect("отозванная исключением сессия получает 401",
		a.sessionCheckToken(memberToken, http.StatusUnauthorized))

	_, exportScope, err := a.login(member, memberLogin, memberNewPassword)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: вход исключённого не выполнен: %v\n", err)
		return 1
	}
	a.expect("повторный вход исключённого даёт export_only", expectScope(exportScope, "export_only"))
	exportToken, err := a.sessionToken(member)
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: export_only-токен не прочитан: %v\n", err)
		return 1
	}
	a.tokens = append(a.tokens, exportToken)
	a.expect("действительная export_only-сессия получает 403, а не 401",
		a.sessionCheckAs(member, http.StatusForbidden))
	a.expect("экспирация export_only-сессии", a.expireSessions(memberLogin))
	a.expect("просроченная export_only-сессия получает 401, а не 403",
		a.sessionCheckToken(exportToken, http.StatusUnauthorized))

	a.captureLogs(root)

	a.step("Недоступность Core API")
	if output, err := a.compose(root, "stop", "core-api"); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: Core API не остановлен: %v\n%s\n", err, output)
		return 1
	}
	a.expect("Chat отвечает 503 при недоступном Core API", a.sessionCheck(http.StatusServiceUnavailable))
	if output, err := a.compose(root, "start", "core-api"); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: Core API не запущен: %v\n%s\n", err, output)
		return 1
	}
	a.expect("Core API восстановился", a.waitCore())
	a.expect("после восстановления сессия снова проходит проверку", a.sessionCheck(http.StatusOK))

	a.step("Недоступность PostgreSQL Core API")
	if output, err := a.compose(root, "stop", "postgres"); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: PostgreSQL не остановлена: %v\n%s\n", err, output)
		return 1
	}
	a.expect("Chat отвечает 503 при недоступной базе Core API", a.sessionCheck(http.StatusServiceUnavailable))
	if output, err := a.compose(root, "start", "postgres"); err != nil {
		fmt.Fprintf(a.stderr, "acceptance: PostgreSQL не запущена: %v\n%s\n", err, output)
		return 1
	}
	a.expect("PostgreSQL восстановилась", a.waitCoreStatus())
	a.expect("после восстановления базы сессия проходит проверку", a.sessionCheck(http.StatusOK))

	a.captureLogs(root)

	a.step("Ротация сервисного секрета (ручная, с краткой остановкой)")
	oldSecret, err := dotEnvValue(root, "SERVICE_INTERNAL_SECRET")
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: сервисный секрет не прочитан: %v\n", err)
		return 1
	}
	a.secrets = append(a.secrets, oldSecret)
	newSecret, err := randomSecret()
	if err != nil {
		fmt.Fprintf(a.stderr, "acceptance: новый секрет не создан: %v\n", err)
		return 1
	}
	a.secrets = append(a.secrets, newSecret)

	a.expect("до ротации совпадающий старый секрет принимается: 200", a.sessionCheck(http.StatusOK))
	a.expect("Chat с новым секретом и Core со старым: 503",
		a.recreateAndWait(root, "chat", newSecret, http.StatusServiceUnavailable))
	a.expect("Core доступен при несовпадении секретов", a.coreStatusOK())
	a.expect("Core и Chat с новым секретом: 200",
		a.recreateAndWait(root, "core-api", newSecret, http.StatusOK))
	a.expect("Chat со старым секретом и Core с новым: 503",
		a.recreateAndWait(root, "chat", oldSecret, http.StatusServiceUnavailable))
	a.expect("Core доступен при отклонении старого секрета", a.coreStatusOK())
	a.expect("Chat снова с новым секретом: 200",
		a.recreateAndWait(root, "chat", newSecret, http.StatusOK))

	a.step("Выход отзывает сессию без ожидания кэша")
	a.expect("POST /api/v1/auth/logout завершает сессию", a.logout(csrf))
	for i := 1; i <= 3; i++ {
		a.expect(fmt.Sprintf("GET /chat/v1/session-check #%d после выхода возвращает 401", i),
			a.sessionCheck(http.StatusUnauthorized))
	}

	a.step("Gateway скрывает внутренние маршруты")
	for _, path := range []string{
		"/_internal/v1/sessions/validate",
		"/api/_internal/v1/sessions/validate",
		"/chat/_internal/v1/sessions/validate",
		"//_internal/v1/sessions/validate",
		"/api//_internal/v1/sessions/validate",
		"/%5Finternal/v1/sessions/validate",
		"/%255Finternal/v1/sessions/validate",
	} {
		a.expect(fmt.Sprintf("GET %s — JSON 404", path), a.guard(path))
	}

	a.step("Изоляция баз данных")
	a.expect("обе базы существуют", a.databaseExists("familyspace"))
	a.expect("база Chat существует отдельно", a.databaseExists("familyspace_chat"))
	a.expect("роль Core не имеет доступа к базе Chat",
		a.databasePrivilege("familyspace_core", "familyspace_chat", false))
	a.expect("роль Chat не имеет доступа к базе Core",
		a.databasePrivilege("familyspace_chat", "familyspace", false))
	a.expect("в базе Chat нет пользовательских таблиц", a.chatHasNoDomainTables())
	a.expect("пользовательские таблицы живут в базе Core", a.coreHasDomainTables())
	a.expect("в базе Chat нет пользовательских записей после тестов", a.chatHasNoUserRecords())

	a.step("Идемпотентность миграций")
	a.expect("повторный migrate-core не меняет схему", a.migrationsStable(root, "migrate-core", "familyspace"))
	a.expect("повторный migrate-chat не меняет схему", a.migrationsStable(root, "migrate-chat", "familyspace_chat"))

	a.step("Отсутствие утечек в фактических журналах")
	a.expect("в журналах временного стека нет тестовых токенов и секретов", a.logsClean(root))
	if checked, err := a.workingLogsClean(root, oldSecret); checked {
		a.expect("в журналах рабочего стека нет сервисного секрета", err)
	} else {
		fmt.Fprintln(a.stdout, "SKIP  рабочий стек не запущен: журналы рабочего стека не проверялись")
	}

	return a.summary()
}

// step печатает заголовок группы проверок.
func (a *acceptance) step(name string) {
	fmt.Fprintf(a.stdout, "\n== %s ==\n", name)
}

// expect фиксирует результат проверки.
func (a *acceptance) expect(name string, err error) {
	if err == nil {
		fmt.Fprintf(a.stdout, "PASS  %s\n", name)
		a.checks = append(a.checks, checkResult{name: name})
		return
	}
	a.failed++
	fmt.Fprintf(a.stdout, "FAIL  %s: %v\n", name, err)
	a.checks = append(a.checks, checkResult{name: name, err: err})
}

func (a *acceptance) summary() int {
	fmt.Fprintf(a.stdout, "\nИтог: пройдено %d из %d, провалено %d.\n", len(a.checks)-a.failed, len(a.checks), a.failed)
	if a.failed > 0 {
		fmt.Fprintln(a.stdout, "ИТОГ: FAIL")
		return 1
	}
	fmt.Fprintln(a.stdout, "ИТОГ: PASS")
	return 0
}

// compose выполняет команду docker compose для временного проекта.
func (a *acceptance) compose(root string, args ...string) (string, error) {
	return a.composeWithEnv(root, "", args...)
}

// composeWithEnv выполняет команду с дополнительной переменной окружения:
// Compose подставляет её вместо значения из .env.
func (a *acceptance) composeWithEnv(root, extraEnv string, args ...string) (string, error) {
	base := []string{
		"compose",
		"-p", a.project,
		"--project-directory", root,
		"-f", filepath.Join(root, "compose.yaml"),
		"-f", filepath.Join(root, "tools", "compose", "acceptance.override.yaml"),
	}
	command := exec.Command("docker", append(base, args...)...)
	command.Dir = root
	// Origin настройки передаётся в Core API через compose-подстановку: это
	// единственная точка входа временного проекта.
	env := append(os.Environ(), "CORE_SETUP_DEV_ORIGIN="+a.origin)
	if extraEnv != "" {
		env = append(env, extraEnv)
	}
	command.Env = env
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	err := command.Run()
	return output.String(), err
}

// waitGateway ждёт готовности gateway и статики PWA.
func (a *acceptance) waitGateway() error {
	return a.waitFor(120*time.Second, func() error {
		status, header, body, err := a.request(http.MethodGet, a.baseURL+"/", nil, nil)
		if err != nil {
			return err
		}
		contentType := header.Get("Content-Type")
		if status != http.StatusOK || !strings.Contains(contentType, "text/html") {
			return fmt.Errorf("gateway ответил %d (%s)", status, contentType)
		}
		if !strings.Contains(string(body), `id="root"`) {
			return errors.New("gateway не отдал оболочку PWA")
		}
		return nil
	})
}

// waitCore ждёт готовности Core API после перезапуска.
func (a *acceptance) waitCore() error {
	return a.waitFor(120*time.Second, func() error {
		status, _, _, err := a.request(http.MethodGet, a.baseURL+"/api/v1/info", nil, nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("Core API ответил %d", status)
		}
		return nil
	})
}

// waitCoreStatus ждёт готовности зависимостей Core API: проверка /v1/status
// обращается к PostgreSQL.
func (a *acceptance) waitCoreStatus() error {
	return a.waitFor(120*time.Second, a.coreStatusOK)
}

// coreStatusOK подтверждает, что Core API и его база доступны: так 503 в Chat
// при несовпадении секретов не маскирует отказ зависимости.
func (a *acceptance) coreStatusOK() error {
	status, _, body, err := a.request(http.MethodGet, a.baseURL+"/api/v1/status", nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("Core API /v1/status ответил %d: %s", status, body)
	}
	return nil
}

func (a *acceptance) waitFor(limit time.Duration, probe func() error) error {
	deadline := time.Now().Add(limit)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := probe(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("за %s не дождались: %v", limit, lastErr)
}

// recreateAndWait пересоздаёт сервис с заданным сервисным секретом и ждёт
// ожидаемый статус защищённого маршрута Chat. Остальные сервисы не трогаются:
// так моделируется рассинхронизация и синхронизация секрета.
func (a *acceptance) recreateAndWait(root, service, secret string, wantStatus int) error {
	output, err := a.composeWithEnv(root, "SERVICE_INTERNAL_SECRET="+secret,
		"up", "-d", "--no-deps", "--force-recreate", service)
	if err != nil {
		return fmt.Errorf("%s не пересоздан: %v\n%s", service, err, output)
	}
	return a.waitFor(120*time.Second, func() error {
		return a.sessionCheck(wantStatus)
	})
}

// randomSecret создаёт случайный сервисный секрет длиной 32 байта.
func randomSecret() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", errors.New("источник случайных чисел недоступен")
	}
	return hex.EncodeToString(buffer), nil
}

// dotEnvValue читает значение переменной из локального .env. Значение не
// печатается и используется только для подстановки и поиска в журналах.
func dotEnvValue(root, key string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, ".env"))
	if err != nil {
		return "", errors.New("локальный .env не прочитан")
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		name, value, found := strings.Cut(trimmed, "=")
		if found && strings.TrimSpace(name) == key {
			value = strings.Trim(strings.TrimSpace(value), `"'`)
			if value == "" {
				break
			}
			return value, nil
		}
	}
	return "", fmt.Errorf("в .env нет значения %s", key)
}

// setup выполняет реальную настройку владельца и возвращает CSRF сессии.
func (a *acceptance) setup() (string, error) {
	status, _, body, err := a.request(http.MethodGet, a.baseURL+"/api/v1/setup/csrf", nil, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("GET /api/v1/setup/csrf вернул %d: %s", status, body)
	}
	var csrfResponse struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &csrfResponse); err != nil || csrfResponse.CSRFToken == "" {
		return "", fmt.Errorf("setup/csrf не вернул токен: %s", body)
	}

	payload, err := json.Marshal(map[string]string{
		"csrf_token":   csrfResponse.CSRFToken,
		"login":        setupLogin,
		"display_name": setupName,
		"password":     setupPassword,
	})
	if err != nil {
		return "", err
	}
	headers := map[string]string{
		"Origin":       a.origin,
		"Content-Type": "application/json",
	}
	status, _, body, err = a.request(http.MethodPost, a.baseURL+"/api/v1/setup", payload, headers)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", fmt.Errorf("POST /api/v1/setup вернул %d: %s", status, body)
	}
	var created struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.CSRFToken == "" {
		return "", fmt.Errorf("настройка не вернула CSRF сессии: %s", body)
	}
	return created.CSRFToken, nil
}

// logout завершает сессию владельца.
func (a *acceptance) logout(csrf string) error {
	status, _, body, err := a.request(http.MethodPost, a.baseURL+"/api/v1/auth/logout",
		[]byte("{}"), map[string]string{
			"X-CSRF-Token": csrf,
			"Origin":       a.origin,
			"Content-Type": "application/json",
		})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("POST /api/v1/auth/logout вернул %d: %s", status, body)
	}
	return nil
}

// sessionCheck проверяет диагностический маршрут Chat: ожидаемый статус,
// no-store и отсутствие данных сессии в теле.
func (a *acceptance) sessionCheck(wantStatus int) error {
	return a.sessionCheckWith(a.client, nil, wantStatus)
}

// sessionCheckAs проверяет маршрут клиентом с отдельным cookie jar.
func (a *acceptance) sessionCheckAs(client *http.Client, wantStatus int) error {
	return a.sessionCheckWith(client, nil, wantStatus)
}

// sessionCheckToken проверяет маршрут с явным токеном, не полагаясь на то, что
// браузерный клиент удалит cookie после отзыва.
func (a *acceptance) sessionCheckToken(token string, wantStatus int) error {
	return a.sessionCheckWith(a.bare, map[string]string{"Cookie": "fs_session=" + token}, wantStatus)
}

func (a *acceptance) sessionCheckWith(client *http.Client, headers map[string]string, wantStatus int) error {
	status, header, body, err := a.requestWith(client, http.MethodGet, a.baseURL+"/chat/v1/session-check", nil, headers)
	if err != nil {
		return err
	}
	response := response{status: status, header: header, body: body}
	if response.status != wantStatus {
		return fmt.Errorf("статус %d, ожидался %d: %s", response.status, wantStatus, response.body)
	}
	if cache := response.header.Get("Cache-Control"); cache != "no-store" {
		return fmt.Errorf("Cache-Control %q, ожидался no-store", cache)
	}
	if response.status == http.StatusOK {
		var body map[string]any
		if err := json.Unmarshal(response.body, &body); err != nil {
			return fmt.Errorf("ответ не является JSON: %w", err)
		}
		if len(body) != 2 || body["status"] != "ok" || body["session"] != "validated" {
			return fmt.Errorf("ответ раскрывает лишние поля: %v", body)
		}
	}
	return nil
}

// newJarClient создаёт клиент с собственным cookie jar для второго пользователя.
func (a *acceptance) newJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout:       a.client.Timeout,
		Jar:           jar,
		CheckRedirect: a.client.CheckRedirect,
	}
}

// sessionToken читает сырой токен сессии из cookie jar клиента.
func (a *acceptance) sessionToken(client *http.Client) (string, error) {
	if client.Jar == nil {
		return "", errors.New("cookie jar отсутствует")
	}
	parsed, err := url.Parse(a.baseURL)
	if err != nil {
		return "", errors.New("адрес gateway не разобран")
	}
	for _, cookie := range client.Jar.Cookies(parsed) {
		if cookie.Name == "fs_session" {
			return cookie.Value, nil
		}
	}
	return "", errors.New("cookie fs_session отсутствует")
}

// expectScope сверяет действующий scope входа с ожидаемым.
func expectScope(got, want string) error {
	if got != want {
		return fmt.Errorf("scope = %q, ожидался %q", got, want)
	}
	return nil
}

// login выполняет вход с новой доавторизационной парой и возвращает CSRF
// сессии и действующий scope.
func (a *acceptance) login(client *http.Client, login, password string) (string, string, error) {
	preAuth, err := a.authCSRF(client)
	if err != nil {
		return "", "", err
	}
	payload, err := json.Marshal(map[string]string{
		"csrf_token": preAuth,
		"login":      login,
		"password":   password,
	})
	if err != nil {
		return "", "", err
	}
	status, _, body, err := a.requestWith(client, http.MethodPost, a.baseURL+"/api/v1/auth/login", payload,
		map[string]string{"Origin": a.origin, "Content-Type": "application/json"})
	if err != nil {
		return "", "", err
	}
	if status != http.StatusOK {
		return "", "", fmt.Errorf("POST /api/v1/auth/login вернул %d: %s", status, body)
	}
	var response struct {
		CSRFToken string `json:"csrf_token"`
		Scope     string `json:"scope"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.CSRFToken == "" {
		return "", "", fmt.Errorf("вход не вернул CSRF сессии: %s", body)
	}
	return response.CSRFToken, response.Scope, nil
}

// authCSRF получает доавторизационную CSRF-пару.
func (a *acceptance) authCSRF(client *http.Client) (string, error) {
	status, _, body, err := a.requestWith(client, http.MethodGet, a.baseURL+"/api/v1/auth/csrf", nil, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("GET /api/v1/auth/csrf вернул %d: %s", status, body)
	}
	var response struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.CSRFToken == "" {
		return "", fmt.Errorf("auth/csrf не вернул токен: %s", body)
	}
	return response.CSRFToken, nil
}

// invite создаёт приглашение и возвращает его одноразовый токен.
func (a *acceptance) invite(csrf string) (string, error) {
	status, _, body, err := a.request(http.MethodPost, a.baseURL+"/api/v1/invitations", []byte("{}"),
		map[string]string{
			"X-CSRF-Token": csrf,
			"Origin":       a.origin,
			"Content-Type": "application/json",
		})
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", fmt.Errorf("POST /api/v1/invitations вернул %d: %s", status, body)
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Token == "" {
		return "", fmt.Errorf("приглашение не вернуло токен: %s", body)
	}
	return response.Token, nil
}

// activate принимает приглашение и возвращает CSRF сессии и id членства.
func (a *acceptance) activate(client *http.Client, token string) (string, string, error) {
	preAuth, err := a.authCSRF(client)
	if err != nil {
		return "", "", err
	}
	payload, err := json.Marshal(map[string]string{
		"csrf_token":   preAuth,
		"token":        token,
		"login":        memberLogin,
		"display_name": memberName,
		"password":     memberPassword,
	})
	if err != nil {
		return "", "", err
	}
	status, _, body, err := a.requestWith(client, http.MethodPost, a.baseURL+"/api/v1/invitations/activate", payload,
		map[string]string{"Origin": a.origin, "Content-Type": "application/json"})
	if err != nil {
		return "", "", err
	}
	if status != http.StatusCreated {
		return "", "", fmt.Errorf("POST /api/v1/invitations/activate вернул %d: %s", status, body)
	}
	var response struct {
		CSRFToken  string `json:"csrf_token"`
		Membership struct {
			ID string `json:"id"`
		} `json:"membership"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.CSRFToken == "" || response.Membership.ID == "" {
		return "", "", fmt.Errorf("активация не вернула CSRF и членство: %s", body)
	}
	return response.CSRFToken, response.Membership.ID, nil
}

// changePassword меняет пароль участника; Core отзывает все его сессии.
func (a *acceptance) changePassword(client *http.Client, csrf, current, next string) error {
	payload, err := json.Marshal(map[string]string{
		"current_password": current,
		"new_password":     next,
	})
	if err != nil {
		return err
	}
	status, _, body, err := a.requestWith(client, http.MethodPost, a.baseURL+"/api/v1/auth/password", payload,
		map[string]string{
			"X-CSRF-Token": csrf,
			"Origin":       a.origin,
			"Content-Type": "application/json",
		})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("POST /api/v1/auth/password вернул %d: %s", status, body)
	}
	return nil
}

// excludeMember исключает участника по id членства.
func (a *acceptance) excludeMember(csrf, membershipID string) error {
	status, _, body, err := a.request(http.MethodDelete, a.baseURL+"/api/v1/members/"+membershipID, []byte("{}"),
		map[string]string{
			"X-CSRF-Token": csrf,
			"Origin":       a.origin,
			"Content-Type": "application/json",
		})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("DELETE /api/v1/members/%s вернул %d: %s", membershipID, status, body)
	}
	return nil
}

// expireSessions отодвигает активность всех действующих сессий аккаунта за
// пределы окна бездействия. Это проверяет реальную просрочку без ожидания
// семи суток.
func (a *acceptance) expireSessions(login string) error {
	// created_at сдвигается вместе с last_seen_at: схема требует
	// last_seen_at >= created_at. Абсолютный срок не меняется и остаётся в
	// будущем, поэтому проверяется именно просрочка бездействия.
	result, err := a.psql("familyspace", fmt.Sprintf(`
		UPDATE sessions
		SET created_at = now() - interval '10 days',
		    last_seen_at = now() - interval '8 days'
		WHERE account_id = (SELECT id FROM accounts WHERE login = '%s')
		  AND revoked_at IS NULL`, login))
	if err != nil {
		return err
	}
	if result != "UPDATE 1" {
		return fmt.Errorf("экспирация затронула %q сессий, ожидалась одна", result)
	}
	return nil
}

// guard проверяет, что gateway отвечает JSON 404 и не отдаёт SPA-оболочку.
func (a *acceptance) guard(path string) error {
	response, err := a.do(http.MethodGet, a.baseURL+path, nil, nil)
	if err != nil {
		return err
	}
	if response.status != http.StatusNotFound {
		return fmt.Errorf("статус %d, ожидался 404", response.status)
	}
	mediaType, _, err := mime.ParseMediaType(response.header.Get("Content-Type"))
	if err != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
		return fmt.Errorf("Content-Type %q, ожидался JSON", response.header.Get("Content-Type"))
	}
	var envelope struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.body, &envelope); err != nil || envelope.Code != "not_found" {
		return fmt.Errorf("ответ не является JSON-404: %s", response.body)
	}
	return nil
}

// databaseExists проверяет наличие базы.
func (a *acceptance) databaseExists(name string) error {
	value, err := a.psql("postgres", fmt.Sprintf(
		"SELECT count(*) FROM pg_database WHERE datname = '%s'", name))
	if err != nil {
		return err
	}
	if value != "1" {
		return fmt.Errorf("база %s не найдена", name)
	}
	return nil
}

// databasePrivilege проверяет право CONNECT роли на чужую базу.
func (a *acceptance) databasePrivilege(role, database string, want bool) error {
	value, err := a.psql("postgres", fmt.Sprintf(
		"SELECT has_database_privilege('%s','%s','CONNECT')", role, database))
	if err != nil {
		return err
	}
	wantValue := "f"
	if want {
		wantValue = "t"
	}
	if value != wantValue {
		return fmt.Errorf("право CONNECT %s → %s = %s, ожидалось %s", role, database, value, wantValue)
	}
	return nil
}

// chatHasNoDomainTables проверяет, что в базе Chat нет пользовательских таблиц.
func (a *acceptance) chatHasNoDomainTables() error {
	value, err := a.psql("familyspace_chat",
		"SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name <> 'goose_db_version'")
	if err != nil {
		return err
	}
	if value != "0" {
		return fmt.Errorf("в базе Chat найдено %s пользовательских таблиц", value)
	}
	return nil
}

// chatHasNoUserRecords подтверждает, что в публичной схеме Chat нет строк в
// таблицах, кроме служебной goose_db_version. Запрос считает строки в каждой
// найденной пользовательской таблице; при их отсутствии сумма равна нулю.
func (a *acceptance) chatHasNoUserRecords() error {
	value, err := a.psql("familyspace_chat", `
		SELECT coalesce(sum(cnt), 0) FROM (
			SELECT (xpath('/row/c/text()', query_to_xml(
				format('SELECT count(*) AS c FROM public.%I', table_name), false, true, ''
			)))[1]::text::bigint AS cnt
			FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name <> 'goose_db_version'
		) counts`)
	if err != nil {
		return err
	}
	if value != "0" {
		return fmt.Errorf("в базе Chat найдено %s пользовательских записей", value)
	}
	return nil
}

// coreHasDomainTables подтверждает, что данные живут только в базе Core.
func (a *acceptance) coreHasDomainTables() error {
	value, err := a.psql("familyspace",
		"SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('accounts','sessions','memberships','spaces')")
	if err != nil {
		return err
	}
	if value != "4" {
		return fmt.Errorf("в базе Core найдено %s из 4 ключевых таблиц", value)
	}
	return nil
}

// migrationsStable повторно применяет миграции и сверяет версию схемы.
func (a *acceptance) migrationsStable(root, service, database string) error {
	before, err := a.schemaVersion(database)
	if err != nil {
		return err
	}
	output, err := a.compose(root, "run", "--rm", service)
	if err != nil {
		return fmt.Errorf("%s завершился с ошибкой: %v\n%s", service, err, output)
	}
	after, err := a.schemaVersion(database)
	if err != nil {
		return err
	}
	if before != after {
		return fmt.Errorf("версия схемы изменилась: %s → %s", before, after)
	}
	return nil
}

// schemaVersion читает последнюю применённую версию goose.
func (a *acceptance) schemaVersion(database string) (string, error) {
	return a.psql(database, "SELECT version_id FROM goose_db_version ORDER BY id DESC LIMIT 1")
}

// psql выполняет запрос от суперпользователя и возвращает одну строку.
func (a *acceptance) psql(database, query string) (string, error) {
	user, err := a.composeOutput("exec", "-T", "postgres", "printenv", "POSTGRES_USER")
	if err != nil {
		return "", fmt.Errorf("имя суперпользователя не прочитано: %w", err)
	}
	return a.composeOutput("exec", "-T", "postgres", "psql",
		"--username", strings.TrimSpace(user),
		"--dbname", database,
		"--no-psqlrc",
		"--tuples-only",
		"--no-align",
		"--command", query)
}

func (a *acceptance) composeOutput(args ...string) (string, error) {
	root, err := findRepoRoot()
	if err != nil {
		return "", err
	}
	output, err := a.compose(root, args...)
	return strings.TrimSpace(output), err
}

// captureLogs запоминает журналы текущих контейнеров до их пересоздания.
func (a *acceptance) captureLogs(root string) {
	output, err := a.compose(root, "logs", "--no-color", "core-api", "chat", "gateway")
	if err != nil {
		return
	}
	a.capturedLogs = append(a.capturedLogs, output)
}

// logsClean проверяет фактические журналы временного стека на тестовые токены
// и сервисные секреты. Совпадение не печатает само значение.
func (a *acceptance) logsClean(root string) error {
	output, err := a.compose(root, "logs", "--no-color", "core-api", "chat", "gateway")
	if err != nil {
		return fmt.Errorf("журналы временного стека не прочитаны: %v", err)
	}
	all := strings.Join(append(append([]string{}, a.capturedLogs...), output), "\n")
	needles := append(append([]string{}, a.tokens...), a.secrets...)
	return assertNoNeedles("журналы временного стека", all, needles...)
}

// workingLogsClean проверяет журналы рабочего стека на сервисный секрет.
// Незапущенный рабочий стек — не ошибка: проверка помечается пропущенной.
func (a *acceptance) workingLogsClean(root, secret string) (bool, error) {
	command := exec.Command("docker", "compose",
		"--project-directory", root,
		"-f", filepath.Join(root, "compose.yaml"),
		"logs", "--no-color", "core-api", "chat", "gateway")
	command.Dir = root
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		return false, nil
	}
	return true, assertNoNeedles("журналы рабочего стека", output.String(), secret)
}

// assertNoNeedles проверяет отсутствие значений в тексте, не выводя сами
// значения в сообщение об ошибке.
func assertNoNeedles(where, text string, needles ...string) error {
	for _, needle := range needles {
		if needle == "" {
			continue
		}
		if strings.Contains(text, needle) {
			return fmt.Errorf("%s содержат тестовое значение (длина %d)", where, len(needle))
		}
	}
	return nil
}

// response — прочитанный ответ.
type response struct {
	status int
	header http.Header
	body   []byte
}

func (a *acceptance) do(method, target string, body []byte, headers map[string]string) (response, error) {
	status, header, data, err := a.request(method, target, body, headers)
	return response{status: status, header: header, body: data}, err
}

// request выполняет запрос с ограничением тела и без скрытых редиректов.
func (a *acceptance) request(method, target string, body []byte, headers map[string]string) (int, http.Header, []byte, error) {
	return a.requestWith(a.client, method, target, body, headers)
}

// requestWith выполняет запрос указанным клиентом: cookie jar и явный токен
// проверяются разными клиентами.
func (a *acceptance) requestWith(client *http.Client, method, target string, body []byte, headers map[string]string) (int, http.Header, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer response.Body.Close()

	data, err := io.ReadAll(io.LimitReader(response.Body, maxBodySize+1))
	if err != nil {
		return response.StatusCode, response.Header, nil, err
	}
	if len(data) > maxBodySize {
		return response.StatusCode, response.Header, nil, fmt.Errorf("тело ответа больше %d байт", maxBodySize)
	}
	return response.StatusCode, response.Header, data, nil
}
