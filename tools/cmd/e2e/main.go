// Command e2e проверяет полный путь через gateway на изолированном Compose-проекте.
//
// Инструмент сам создаёт временный env-файл со сгенерированными тестовыми
// секретами, отдельный override с портом loopback и собственным тегом образов,
// поднимает проект и всегда удаляет контейнеры и тома (в том числе после FAIL).
// Рабочее окружение, его секреты и данные не используются.
//
// Запуск из корня репозитория:
//
//	go run ./tools/cmd/e2e
//	go run ./tools/cmd/e2e -port 18088 -keep   # оставить проект для разбора
//
// Инструмент печатает только длину и признаки секретов, сами значения не
// выводятся.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	ownerLogin     = "owner-e2e"
	ownerPassword  = "Owner e2e password 2026!"
	ownerName      = "Владелец E2E"
	memberLogin    = "member-e2e"
	memberPassword = "Member e2e password 2026!"
	memberName     = "Участник E2E"
	owner2Login    = "owner-e2e-b"
	owner2Password = "Owner e2e second password 2026!"
	owner2Name     = "Владелец E2E Б"
	imageTag       = "e2e"
)

type options struct {
	project      string
	port         int
	repo         string
	build        bool
	keep         bool
	mode         string
	uiScript     string
	artifacts    string
	purgeTimeout time.Duration
}

type suite struct {
	opts         options
	base         string
	origin       string
	repoRoot     string
	workDir      string
	envFile      string
	overrideFile string
	composeFile  string
	passed       int
	failed       int
	cleaned      bool
	secrets      []string
	markers      []string
	responses    []*response
	exportKey    string

	runStarted      time.Time
	runErr          error
	outCapture      *diagCapture
	errCapture      *diagCapture
	stdoutOutput    *diagOutput
	stderrOutput    *diagOutput
	outputStopped   bool
	checkLog        []diagCheck
	finalizeMu      sync.Mutex
	finalized       bool
	diagnosticsDone bool
}

type client struct {
	http  *http.Client
	name  string
	csrf  string
	scope string
}

type response struct {
	status       int
	header       http.Header
	body         []byte
	json         map[string]any
	allowSecrets bool
}

func main() {
	runStarted := time.Now().UTC()

	opts := options{}
	flag.StringVar(&opts.project, "project", "familyspace-e2e", "имя временного проекта Compose")
	flag.IntVar(&opts.port, "port", 18087, "loopback-порт временного gateway")
	flag.StringVar(&opts.repo, "repo", "..", "корень репозитория относительно каталога tools")
	flag.BoolVar(&opts.build, "build", true, "пересобрать образы перед прогоном")
	flag.BoolVar(&opts.keep, "keep", false, "оставить проект и тома после прогона")
	flag.StringVar(&opts.mode, "mode", "api", "сценарий: api (HTTP через gateway) или ui (браузерный прогон)")
	flag.StringVar(&opts.uiScript, "ui-script", "", "путь к браузерному сценарию; по умолчанию tools/ui/section12.cjs")
	flag.StringVar(&opts.artifacts, "artifacts", "", "каталог для снимков экрана браузерного прогона; по умолчанию временный")
	flag.DurationVar(&opts.purgeTimeout, "purge-timeout", 7*time.Minute, "ожидание планировщика очистки")
	flag.Parse()

	if opts.mode != "api" && opts.mode != "ui" {
		fmt.Println("FAIL неизвестный -mode:", opts.mode, "(ожидается api или ui)")
		os.Exit(2)
	}

	// Перехват начинается после разбора флагов: сообщение об ошибке флагов и
	// справка должны попасть на терминал сразу, а не остаться в pipe-буфере.
	limits := defaultDiagLimits()
	outCapture := newDiagCapture(int(limits.maxWorkingMemory))
	errCapture := newDiagCapture(int(limits.maxWorkingMemory))
	stdoutOutput := startDiagOutput(os.Stdout, outCapture)
	stderrOutput := startDiagOutput(os.Stderr, errCapture)
	os.Stdout = stdoutOutput.writer
	os.Stderr = stderrOutput.writer

	repo, err := filepath.Abs(opts.repo)
	if err != nil {
		fmt.Println("FAIL корень репозитория:", err)
		os.Exit(1)
	}
	if opts.uiScript == "" {
		opts.uiScript = filepath.Join(repo, "tools", "ui", "section12.cjs")
	}

	s := &suite{
		opts:         opts,
		composeFile:  filepath.Join(repo, "compose.yaml"),
		repoRoot:     repo,
		runStarted:   runStarted,
		outCapture:   outCapture,
		errCapture:   errCapture,
		stdoutOutput: stdoutOutput,
		stderrOutput: stderrOutput,
	}
	s.base = fmt.Sprintf("http://127.0.0.1:%d", opts.port)
	s.origin = s.base

	if err := s.prepare(); err != nil {
		s.runErr = err
		fmt.Println("FAIL подготовка изолированного проекта:", s.redact(err.Error()))
		s.finalize(1)
		os.Exit(1)
	}
	code := 1
	defer func() {
		s.finalize(code)
		os.Exit(code)
	}()

	if err := s.start(); err != nil {
		s.runErr = err
		fmt.Println("FAIL запуск изолированного проекта:", s.redact(err.Error()))
		return
	}
	if opts.mode == "ui" {
		if err := s.runUI(); err != nil {
			s.runErr = err
			fmt.Println("FAIL браузерный прогон:", s.redact(err.Error()))
			return
		}
		code = 0
		return
	}
	s.run()
	code = exitCodeFor(s.failed, s.runErr)
	fmt.Printf("\nE2E: PASS %d, FAIL %d\n", s.passed, s.failed)
}

// finalize выполняет диагностику строго до cleanup. Обе операции ограничены
// по времени и не меняют исходный код возврата.
func (s *suite) finalize(code int) {
	s.finalizeMu.Lock()
	if s.finalized {
		s.finalizeMu.Unlock()
		return
	}
	s.finalized = true
	s.finalizeMu.Unlock()
	s.stopOutput()
	failed := code != 0 || diagnosticsRequired(s.failed, s.runErr)
	finishRun(finishPlan{Failed: failed, Collect: s.collectDiagnostics, Cleanup: s.cleanup})
}

// stopOutput останавливает перехват stdout/stderr до сбора диагностики:
// к этому моменту буферы содержат весь вывод прогона, а WARN снова виден
// пользователю напрямую.
func (s *suite) stopOutput() {
	if s.outputStopped {
		return
	}
	s.outputStopped = true
	if s.stdoutOutput != nil {
		s.stdoutOutput.stop()
		os.Stdout = s.stdoutOutput.original
	}
	if s.stderrOutput != nil {
		s.stderrOutput.stop()
		os.Stderr = s.stderrOutput.original
	}
}

// collectDiagnostics собирает только изолированный проект. Журналы рабочего
// семейного пространства и его .env сюда не попадают.
func (s *suite) collectDiagnostics() {
	if s.diagnosticsDone {
		return
	}
	s.diagnosticsDone = true
	secrets := append([]string{}, s.secrets...)
	secrets = append(secrets, ownerPassword, memberPassword, owner2Password)
	if s.exportKey != "" {
		secrets = append(secrets, s.exportKey)
	}
	secrets = append(secrets, readEnvSecretValues(s.envFile)...)
	markers := append([]string{}, s.markers...)
	markers = append(markers, ownerLogin, memberLogin, owner2Login, ownerName, memberName, owner2Name)

	result := "FAIL"
	finished := time.Now().UTC()
	outcome := runDiagnostics(diagRunOptions{
		RepoRoot:  s.repoRoot,
		Project:   s.opts.project,
		Mode:      s.opts.mode,
		Port:      s.opts.port,
		Keep:      s.opts.keep,
		Result:    result,
		Passed:    s.passed,
		Failed:    s.failed,
		Started:   s.runStarted,
		Finished:  finished,
		Secrets:   secrets,
		Markers:   markers,
		Checks:    s.checkLog,
		Artifacts: s.diagnosticArtifacts(),
		Limits:    defaultDiagLimits(),
		Now:       time.Now,
		Warn: func(message string) {
			fmt.Println("WARN диагностика:", message)
		},
	})
	if outcome.Err != nil {
		fmt.Println("WARN диагностика:", diagWarnReason(outcome.Err))
		return
	}
	fmt.Println("Диагностика сохранена:", outcome.Dir)
}

// prepare создаёт временный env-файл и override. Секреты генерируются заново,
// поэтому рабочее окружение и его .env не нужны.
func (s *suite) prepare() error {
	base := filepath.Join(os.TempDir(), "opencode")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(base, "familyspace-e2e-*")
	if err != nil {
		return err
	}
	s.workDir = dir
	s.envFile = filepath.Join(dir, "e2e.env")
	s.overrideFile = filepath.Join(dir, "compose.override.yaml")

	generated := map[string]string{
		"POSTGRES_PASSWORD":       randomHex(24),
		"CORE_DB_PASSWORD":        randomHex(24),
		"CHAT_DB_PASSWORD":        randomHex(24),
		"SERVICE_INTERNAL_SECRET": randomHex(32),
		"S3_ACCESS_KEY":           "fs-e2e-" + randomHex(12),
		"S3_SECRET_KEY":           randomHex(24),
	}
	for _, value := range generated {
		s.secrets = append(s.secrets, value)
	}

	env := fmt.Sprintf(`# Сгенерировано e2e; одноразовые тестовые значения, не секреты окружения.
POSTGRES_USER=postgres
POSTGRES_PASSWORD=%s
CORE_DB_PASSWORD=%s
CHAT_DB_PASSWORD=%s
SERVICE_INTERNAL_SECRET=%s
S3_ENDPOINT=http://storage:8333
S3_REGION=us-east-1
S3_ACCESS_KEY=%s
S3_SECRET_KEY=%s
S3_BUCKET=familyspace-media
CORE_SETUP_DEV_ORIGIN=%s
`, generated["POSTGRES_PASSWORD"], generated["CORE_DB_PASSWORD"],
		generated["CHAT_DB_PASSWORD"], generated["SERVICE_INTERNAL_SECRET"],
		generated["S3_ACCESS_KEY"], generated["S3_SECRET_KEY"], s.origin)
	if err := os.WriteFile(s.envFile, []byte(env), 0o600); err != nil {
		return err
	}

	override := fmt.Sprintf(`services:
  migrate-core:
    image: familyspace-core:%s
  core-api:
    image: familyspace-core:%s
  migrate-chat:
    image: familyspace-chat:%s
  chat:
    image: familyspace-chat:%s
  gateway:
    image: familyspace-gateway:%s
    ports: !override
      - "127.0.0.1:%d:80"
`, imageTag, imageTag, imageTag, imageTag, imageTag, s.opts.port)
	return os.WriteFile(s.overrideFile, []byte(override), 0o600)
}

func (s *suite) docker(args ...string) (string, error) {
	command := exec.Command("docker", args...)
	output, err := command.CombinedOutput()
	return string(output), err
}

func (s *suite) composeArgs(args ...string) []string {
	full := []string{
		"compose", "-p", s.opts.project,
		"--env-file", s.envFile,
		"-f", s.composeFile,
		"-f", s.overrideFile,
	}
	return append(full, args...)
}

func (s *suite) compose(args ...string) (string, error) {
	return s.docker(s.composeArgs(args...)...)
}

func (s *suite) composeContext(ctx context.Context, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "docker", s.composeArgs(args...)...)
	command.WaitDelay = 2 * time.Second
	output, err := command.CombinedOutput()
	return string(output), err
}

func (s *suite) dockerContext(ctx context.Context, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "docker", args...)
	command.WaitDelay = 2 * time.Second
	output, err := command.CombinedOutput()
	return string(output), err
}

func (s *suite) container(service string) string {
	return fmt.Sprintf("%s-%s-1", s.opts.project, service)
}

// runUI запускает браузерный сценарий против поднятого изолированного проекта.
// Playwright не входит в зависимости приложения: сценарий ищет модуль по
// PLAYWRIGHT_MODULE, затем в локальных node_modules. Отсутствие модуля — явная
// ошибка с подсказкой, а не тихий пропуск.
func (s *suite) runUI() error {
	if _, err := os.Stat(s.opts.uiScript); err != nil {
		return fmt.Errorf("сценарий не найден: %s", s.opts.uiScript)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return errors.New("node не найден в PATH")
	}
	artifacts := s.opts.artifacts
	if artifacts == "" {
		artifacts = filepath.Join(s.workDir, "ui")
	}
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return err
	}
	absArtifacts, err := filepath.Abs(artifacts)
	if err != nil {
		return err
	}
	command := exec.Command(node, s.opts.uiScript)
	command.Dir = filepath.Dir(s.opts.uiScript)
	command.Env = append(os.Environ(), "UI_BASE="+s.base, "UI_ARTIFACTS="+absArtifacts)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	fmt.Printf("Браузерный сценарий: %s, снимки: %s\n", s.opts.uiScript, absArtifacts)
	if err := command.Run(); err != nil {
		return fmt.Errorf("сценарий завершился с ошибкой: %w", err)
	}
	return nil
}

func (s *suite) start() error {
	if s.opts.build {
		out, err := s.compose("build")
		if err != nil {
			return fmt.Errorf("compose build: %w: %s", err, tail(out, 800))
		}
	}
	if out, err := s.compose("up", "-d", "--remove-orphans"); err != nil {
		return fmt.Errorf("compose up: %w: %s", err, tail(out, 800))
	}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		r, err := s.rawRequest("GET", "/api/v1/setup/status", nil, nil)
		if err == nil && r.status == 200 {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New("gateway не ответил на /api/v1/setup/status")
}

func (s *suite) cleanup() {
	if s.cleaned {
		return
	}
	s.cleaned = true
	if s.opts.keep {
		fmt.Printf("Проект %s и тома оставлены по -keep\n", s.opts.project)
		return
	}
	if !runBounded(diagCleanupTimeout, s.cleanupProject) {
		fmt.Println("WARN очистка проекта: таймаут")
	}
}

func (s *suite) cleanupProject() {
	ctx, cancel := context.WithTimeout(context.Background(), diagCleanupTimeout)
	defer cancel()
	if _, err := s.composeContext(ctx, "down", "-v", "--remove-orphans", "--timeout", "20"); err != nil {
		fmt.Println("WARN очистка проекта:", diagCleanupReason(err))
	}
	for _, image := range []string{
		"familyspace-core:" + imageTag,
		"familyspace-chat:" + imageTag,
		"familyspace-gateway:" + imageTag,
	} {
		_, _ = s.dockerContext(ctx, "image", "rm", image)
	}
	if s.workDir != "" {
		if err := os.RemoveAll(s.workDir); err != nil {
			fmt.Println("WARN очистка временного каталога: ошибка")
		}
	}
}

func diagCleanupReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "таймаут"
	}
	return "ошибка"
}

func (s *suite) check(name string, condition bool, detail string) {
	s.checkLog = append(s.checkLog, diagCheck{Passed: condition, Name: name})
	if condition {
		s.passed++
		fmt.Printf("PASS %s\n", name)
		return
	}
	s.failed++
	msg := strings.TrimSpace(s.redact(detail))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	fmt.Printf("FAIL %s%s\n", name, func() string {
		if msg == "" {
			return ""
		}
		return ": " + msg
	}())
}

// redact заменяет контролируемые секреты и маркеры, чтобы диагностика не
// выводила их в консоль даже при падении проверки.
func (s *suite) redact(text string) string {
	for _, secret := range append(append([]string{}, s.secrets...), s.markers...) {
		if len(secret) >= 4 {
			text = strings.ReplaceAll(text, secret, "{secret}")
		}
	}
	return text
}

func (s *suite) expect(name string, r *response, want int) bool {
	if r == nil {
		s.check(name, false, "нет ответа")
		return false
	}
	ok := r.status == want
	detail := ""
	if !ok {
		detail = fmt.Sprintf("получен %d %s", r.status, truncate(r.body))
	}
	s.check(name, ok, detail)
	return ok
}

func (s *suite) collect(values ...string) {
	for _, value := range values {
		if len(value) >= 8 {
			s.secrets = append(s.secrets, value)
		}
	}
}

func (s *suite) mark(value string) {
	if value != "" {
		s.markers = append(s.markers, value)
	}
}

// scan ищет контролируемые секреты в тексте. Возвращает число совпавших
// значений, не раскрывая их.
func (s *suite) scan(text string) int {
	found := 0
	for _, secret := range s.secrets {
		if strings.Contains(text, secret) {
			found++
		}
	}
	return found
}

func (s *suite) containsMarker(text string) bool {
	for _, marker := range s.markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func newClient(name string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{http: &http.Client{Jar: jar, Timeout: 45 * time.Second}, name: name}
}

func newRawClient(name, cookieValue string) *client {
	c := newClient(name)
	parsed, _ := url.Parse("http://127.0.0.1")
	c.http.Jar.SetCookies(parsed, []*http.Cookie{{Name: "fs_session", Value: cookieValue, Path: "/"}})
	return c
}

func (s *suite) rawRequest(method, path string, payload any, headers map[string]string) (*response, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, s.base+path, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Origin", s.origin)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	raw, err := (&http.Client{Timeout: 60 * time.Second}).Do(request)
	if err != nil {
		return nil, err
	}
	defer raw.Body.Close()
	body, err := io.ReadAll(io.LimitReader(raw.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	result := &response{status: raw.StatusCode, header: raw.Header, body: body}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	_ = decoder.Decode(&result.json)
	return result, nil
}

func (c *client) request(s *suite, method, path string, payload any, csrf string) (*response, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, s.base+path, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Origin", s.origin)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		request.Header.Set("X-CSRF-Token", csrf)
	}
	raw, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer raw.Body.Close()
	body, err := io.ReadAll(io.LimitReader(raw.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	result := &response{status: raw.StatusCode, header: raw.Header, body: body}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	_ = decoder.Decode(&result.json)
	s.responses = append(s.responses, result)
	return result, nil
}

func (c *client) sessionToken(base string) string {
	parsed, _ := url.Parse(base)
	for _, cookie := range c.http.Jar.Cookies(parsed) {
		if cookie.Name == "fs_session" {
			return cookie.Value
		}
	}
	return ""
}

func (r *response) str(key string) string {
	value, _ := r.json[key].(string)
	return value
}

func (r *response) arr(key string) []any {
	value, _ := r.json[key].([]any)
	return value
}

func nestedString(root map[string]any, keys ...string) string {
	var current any = root
	for _, key := range keys {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	switch value := current.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	default:
		return ""
	}
}

func truncate(body []byte) string {
	text := string(body)
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

func tail(text string, size int) string {
	text = strings.TrimSpace(text)
	if len(text) <= size {
		return text
	}
	return text[len(text)-size:]
}

func randomHex(size int) string {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buffer)
}

func (s *suite) psql(query string) (string, error) {
	return s.docker("exec", s.container("postgres"), "psql", "-U", "postgres", "-d", "familyspace", "-Atc", query)
}

func (s *suite) weedList(bucketPath string) (string, error) {
	return s.docker("exec", s.container("storage"), "sh", "-c",
		"printf 'fs.ls "+bucketPath+"\\n' | /usr/bin/weed shell -master=localhost:9333")
}

// checkPurgedObject подтверждает удаление объекта экспорта из хранилища:
// каталог объекта больше не содержит зарегистрированный ключ.
func (s *suite) checkPurgedObject() {
	if s.exportKey == "" {
		s.check("20 S3: ключ объекта экспорта известен", false, "ключ не был зарегистрирован")
		return
	}
	parts := strings.Split(s.exportKey, "/")
	parent := strings.Join(parts[:len(parts)-1], "/")
	list, err := s.weedList("/buckets/familyspace-media/" + parent)
	s.check("20 S3: объект экспорта удалён", err == nil && !strings.Contains(list, parts[len(parts)-1]), strings.TrimSpace(list))
}

func (s *suite) waitStatus(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		r, err := s.rawRequest("GET", path, nil, nil)
		if err == nil && r.status == 200 {
			return true
		}
		time.Sleep(2 * time.Second)
	}
	return false
}

func (s *suite) preAuthCSRF(c *client) (string, error) {
	r, err := c.request(s, "GET", "/api/v1/auth/csrf", nil, "")
	if err != nil {
		return "", err
	}
	if r.status != 200 {
		return "", fmt.Errorf("csrf: %d %s", r.status, truncate(r.body))
	}
	token := r.str("csrf_token")
	r.allowSecrets = true
	s.collect(token)
	return token, nil
}

func (s *suite) setupCSRF(c *client) (string, error) {
	r, err := c.request(s, "GET", "/api/v1/setup/csrf", nil, "")
	if err != nil {
		return "", err
	}
	if r.status != 200 {
		return "", fmt.Errorf("setup csrf: %d %s", r.status, truncate(r.body))
	}
	token := r.str("csrf_token")
	r.allowSecrets = true
	s.collect(token)
	return token, nil
}

func (s *suite) login(c *client, loginName, password string) (*response, error) {
	csrf, err := s.preAuthCSRF(c)
	if err != nil {
		return nil, err
	}
	r, err := c.request(s, "POST", "/api/v1/auth/login", map[string]any{
		"csrf_token": csrf, "login": loginName, "password": password,
	}, "")
	if err != nil {
		return nil, err
	}
	r.allowSecrets = true
	if token := r.str("csrf_token"); token != "" {
		c.csrf = token
		s.collect(token)
	}
	c.scope = nestedString(r.json, "scope")
	s.collect(c.sessionToken(s.base))
	return r, nil
}

func (s *suite) sessionCSRF(c *client) (string, error) {
	r, err := c.request(s, "GET", "/api/v1/auth/session/csrf", nil, "")
	if err != nil {
		return "", err
	}
	if r.status != 200 {
		return "", fmt.Errorf("session csrf: %d %s", r.status, truncate(r.body))
	}
	r.allowSecrets = true
	token := r.str("csrf_token")
	s.collect(token)
	return token, nil
}

func (s *suite) run() {
	started := time.Now()
	owner := newClient("owner")
	member := newClient("member")

	// 1. Первоначальная настройка владельца.
	r := s.must(owner.request(s, "GET", "/api/v1/setup/status", nil, ""))
	s.check("1 setup/status 200 setup_required", r.status == 200 && r.str("status") == "setup_required", truncate(r.body))

	csrf := s.mustToken(s.setupCSRF(owner))
	r = s.must(owner.request(s, "POST", "/api/v1/setup", map[string]any{
		"csrf_token": csrf, "login": ownerLogin, "display_name": ownerName, "password": ownerPassword,
	}, ""))
	r.allowSecrets = true
	s.expect("2 setup 201", r, 201)
	codes := r.arr("recovery_codes")
	s.check("2 первоначальные резервные коды: 10", len(codes) == 10, fmt.Sprintf("%d", len(codes)))
	for _, code := range codes {
		s.collect(code.(string))
	}
	owner.csrf = r.str("csrf_token")
	s.collect(owner.csrf, owner.sessionToken(s.base), ownerPassword)
	s.check("2 setup: csrf и сессия выданы", owner.csrf != "" && owner.sessionToken(s.base) != "" && r.str("status") == "configured", truncate(r.body))

	// 3. Выход и вход.
	r = s.must(owner.request(s, "POST", "/api/v1/auth/logout", map[string]any{}, owner.csrf))
	s.expect("3 logout 200", r, 200)
	r = s.must(owner.request(s, "GET", "/api/v1/me", nil, ""))
	s.expect("3 после выхода /me 401", r, 401)
	r = s.must(s.login(owner, ownerLogin, ownerPassword))
	s.expect("3 login 200", r, 200)
	s.check("3 login: роль owner", nestedString(r.json, "membership", "role") == "owner", truncate(r.body))
	derived := s.mustToken(s.sessionCSRF(owner))
	s.check("3 CSRF после F5 совпадает", derived == owner.csrf, "производный токен отличается")

	// 4-5. Приглашение и его активация.
	r = s.must(owner.request(s, "POST", "/api/v1/invitations", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	s.expect("4 приглашение 201", r, 201)
	inviteToken := r.str("token")
	s.collect(inviteToken)
	s.check("4 токен приглашения 43 символа", len(inviteToken) == 43, fmt.Sprintf("%d", len(inviteToken)))
	r = s.must(owner.request(s, "GET", "/api/v1/invitations/current", nil, ""))
	s.check("4 приглашение после F5: active без токена",
		r.status == 200 && nestedString(r.json, "invitation", "status") == "active" &&
			!bytes.Contains(r.body, []byte(inviteToken)), truncate(r.body))

	activationCSRF := s.mustToken(s.preAuthCSRF(member))
	r = s.must(member.request(s, "POST", "/api/v1/invitations/activate", map[string]any{
		"csrf_token": activationCSRF, "token": inviteToken, "login": memberLogin,
		"display_name": memberName, "password": memberPassword,
	}, ""))
	r.allowSecrets = true
	s.expect("5 активация приглашения 201", r, 201)
	member.csrf = r.str("csrf_token")
	s.collect(member.csrf, member.sessionToken(s.base), memberPassword)
	memberCodes := r.arr("recovery_codes")
	s.check("5 коды участника: 10", len(memberCodes) == 10, fmt.Sprintf("%d", len(memberCodes)))
	for _, code := range memberCodes {
		s.collect(code.(string))
	}
	s.check("5 активация: роль member и слот 2",
		nestedString(r.json, "membership", "role") == "member" &&
			nestedString(r.json, "membership", "slot") == "2", truncate(r.body))

	// 6. Состав пространства.
	r = s.must(owner.request(s, "GET", "/api/v1/members", nil, ""))
	s.check("6 состав 200: два участника без логинов",
		r.status == 200 && len(r.arr("members")) == 2 &&
			!bytes.Contains(r.body, []byte(ownerLogin)) && !bytes.Contains(r.body, []byte(memberLogin)),
		truncate(r.body))

	// 7. Chat: рабочая сессия, затем отказ Core и восстановление.
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("7 Chat с действующей сессией 200", r, 200)
	s.stopContainer("core-api")
	time.Sleep(3 * time.Second)
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("7 Chat при отказе Core 503", r, 503)
	r = s.must(member.request(s, "GET", "/api/v1/status", nil, ""))
	s.check("7 gateway при недоступном Core 502", r.status == 502, fmt.Sprintf("получен %d", r.status))
	s.startContainer("core-api")
	s.check("7 Core восстановился", s.waitStatus("/api/v1/status", 90*time.Second), "нет 200 /api/v1/status")
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("7 Chat после восстановления 200", r, 200)

	// 8. Внутренние маршруты снаружи — JSON 404.
	for _, path := range []string{
		"/_internal/v1/sessions/validate",
		"/api/_internal/v1/sessions/validate",
		"/chat/_internal/v1/sessions/validate",
	} {
		r = s.must(owner.request(s, "POST", path, map[string]any{}, ""))
		s.check("8 JSON 404 "+path,
			r.status == 404 && r.str("code") == "not_found", fmt.Sprintf("получен %d %s", r.status, truncate(r.body)))
	}

	// 22. Матрица Chat через gateway: 401/403/200/503/502.
	s.chatMatrix(owner, member)

	// 9-12. Передача владения и отзыв сессий.
	r = s.must(owner.request(s, "POST", "/api/v1/ownership-transfer", map[string]any{"current_password": ownerPassword}, owner.csrf))
	s.expect("9 передача инициирована 200", r, 200)
	r = s.must(member.request(s, "GET", "/api/v1/ownership-transfer", nil, ""))
	s.check("9 передача после F5 видна участнику",
		r.status == 200 && nestedString(r.json, "transfer", "status") == "pending" &&
			!bytes.Contains(r.body, []byte(ownerLogin)) && !bytes.Contains(r.body, []byte(memberLogin)),
		truncate(r.body))
	r = s.must(member.request(s, "POST", "/api/v1/ownership-transfer/confirm", map[string]any{"current_password": memberPassword}, member.csrf))
	s.expect("10 передача подтверждена 200", r, 200)
	for name, c := range map[string]*client{"owner": owner, "member": member} {
		r = s.must(c.request(s, "GET", "/api/v1/me", nil, ""))
		s.check("11 сессия отозвана: "+name, r.status == 401, fmt.Sprintf("получен %d", r.status))
	}

	// 12. Повторный вход с актуальными ролями.
	oldOwner := newClient("old-owner")
	r = s.must(s.login(oldOwner, ownerLogin, ownerPassword))
	s.expect("12 повторный вход прежнего владельца 200", r, 200)
	s.check("12 прежний владелец теперь member", nestedString(r.json, "membership", "role") == "member", truncate(r.body))
	newOwner := newClient("new-owner")
	r = s.must(s.login(newOwner, memberLogin, memberPassword))
	s.expect("12 повторный вход нового владельца 200", r, 200)
	s.check("12 новый владелец role=owner", nestedString(r.json, "membership", "role") == "owner", truncate(r.body))

	// 13-15. Удаление, read-only и экспорт.
	r = s.must(newOwner.request(s, "POST", "/api/v1/space/deletion", map[string]any{"current_password": memberPassword}, newOwner.csrf))
	s.expect("13 удаление запущено 200", r, 200)
	s.check("13 состояние pending_deletion", r.str("state") == "pending_deletion", truncate(r.body))
	r = s.must(newOwner.request(s, "POST", "/api/v1/invitations", map[string]any{}, newOwner.csrf))
	s.check("14 read-only: приглашение 409 space_inactive",
		r.status == 409 && r.str("code") == "space_inactive", fmt.Sprintf("%d %s", r.status, truncate(r.body)))
	r = s.must(oldOwner.request(s, "POST", "/api/v1/membership/leave", map[string]any{}, oldOwner.csrf))
	s.check("14 read-only: выход 409 space_inactive",
		r.status == 409 && r.str("code") == "space_inactive", fmt.Sprintf("%d %s", r.status, truncate(r.body)))
	r = s.must(newOwner.request(s, "POST", "/api/v1/ownership-transfer", map[string]any{"current_password": memberPassword}, newOwner.csrf))
	s.check("14 read-only: передача 409 space_inactive",
		r.status == 409 && r.str("code") == "space_inactive", fmt.Sprintf("%d %s", r.status, truncate(r.body)))

	// 23. Матрица журналов gateway: токен экспорта не попадает в журналы.
	s.logMatrix(newOwner, oldOwner)

	// 16-17. Отмена и повторное удаление.
	r = s.must(newOwner.request(s, "DELETE", "/api/v1/space/deletion", map[string]any{"current_password": memberPassword}, newOwner.csrf))
	s.expect("16 удаление отменено 200", r, 200)
	r = s.must(newOwner.request(s, "POST", "/api/v1/space/deletion", map[string]any{"current_password": memberPassword}, newOwner.csrf))
	s.expect("17 повторное удаление 200", r, 200)

	// 18-19. Достижение срока и переход в purging.
	out := s.mustOut(s.psql(`UPDATE export_artifacts SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE state IN ('ready','downloaded'); UPDATE spaces SET deletion_started_at = now() - interval '721 hours', purge_not_before = now() - interval '1 minute', purge_effective_at = now() - interval '1 minute' WHERE state = 'pending_deletion' RETURNING state`))
	s.check("18 тестовые сроки сдвинуты", strings.Contains(out, "pending_deletion"), out)
	r = s.must(newOwner.request(s, "GET", "/api/v1/space/deletion", nil, ""))
	s.check("19 запрос зафиксировал purging", r.status == 200 && r.str("state") == "purging", truncate(r.body))

	// Планировщик очистки просыпается раз в 5 минут. Перезапуск Core запустил
	// бы сверку экспорта, поэтому ждём штатный тик.
	purged := false
	deadline := time.Now().Add(s.opts.purgeTimeout)
	for time.Now().Before(deadline) {
		state, err := s.psql(`SELECT state FROM spaces ORDER BY created_at DESC LIMIT 1`)
		if err == nil && strings.TrimSpace(state) == "purged" {
			purged = true
			break
		}
		time.Sleep(3 * time.Second)
	}
	s.check("20 PostgreSQL очищен: spaces=purged", purged, "состояние не purged")

	counts := s.mustOut(s.psql(`SELECT 'accounts='||(SELECT count(*) FROM accounts)||',memberships='||(SELECT count(*) FROM memberships)||',sessions='||(SELECT count(*) FROM sessions)||',invitations='||(SELECT count(*) FROM invitations)||',transfers='||(SELECT count(*) FROM ownership_transfers)||',exports='||(SELECT count(*) FROM export_artifacts)||',purge_objects='||(SELECT count(*) FROM purge_objects)||',audit='||(SELECT count(*) FROM audit_events)||',spaces='||(SELECT count(*) FROM spaces)`))
	s.check("20 PostgreSQL: строки удалены, терминальное пространство сохранено",
		strings.Contains(counts, "accounts=0") && strings.Contains(counts, "memberships=0") &&
			strings.Contains(counts, "sessions=0") && strings.Contains(counts, "invitations=0") &&
			strings.Contains(counts, "transfers=0") && strings.Contains(counts, "exports=0") &&
			strings.Contains(counts, "purge_objects=0") && strings.Contains(counts, "spaces=1"), strings.TrimSpace(counts))
	s.checkPurgedObject()

	// 21. Повторный setup.
	r = s.must(owner.request(s, "GET", "/api/v1/setup/status", nil, ""))
	s.check("21 setup снова доступен", r.status == 200 && r.str("status") == "setup_required", truncate(r.body))
	fresh := newClient("fresh")
	freshCSRF := s.mustToken(s.setupCSRF(fresh))
	r = s.must(fresh.request(s, "POST", "/api/v1/setup", map[string]any{
		"csrf_token": freshCSRF, "login": owner2Login, "display_name": owner2Name, "password": owner2Password,
	}, ""))
	r.allowSecrets = true
	s.expect("21 повторная настройка 201", r, 201)
	s.collect(owner2Password, r.str("csrf_token"), fresh.sessionToken(s.base))
	for _, code := range r.arr("recovery_codes") {
		s.collect(code.(string))
	}

	// 24. Расширенная проверка отсутствия секретов.
	s.securityAudit()

	fmt.Printf("\nE2E завершён за %s, PASS %d, FAIL %d\n", time.Since(started).Round(time.Second), s.passed, s.failed)
}

// chatMatrix проверяет защищённый диагностический маршрут Chat через gateway.
func (s *suite) chatMatrix(owner, member *client) {
	// 22.1 Без сессии.
	anonymous := newClient("anonymous")
	r := s.must(anonymous.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat без сессии 401", r, 401)

	// 22.2 Недействительная сессия.
	invalid := newRawClient("invalid", randomHex(32))
	r = s.must(invalid.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat с недействительной сессией 401", r, 401)

	// 22.3 Отозванная сессия.
	memberToken := member.sessionToken(s.base)
	r = s.must(member.request(s, "POST", "/api/v1/auth/logout", map[string]any{}, member.csrf))
	s.expect("22 выход участника для отзыва сессии 200", r, 200)
	revoked := newRawClient("revoked", memberToken)
	r = s.must(revoked.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat с отозванной сессией 401", r, 401)
	r = s.must(s.login(member, memberLogin, memberPassword))
	s.expect("22 повторный вход участника после отзыва 200", r, 200)

	// 22.4 Просроченная сессия.
	memberToken = member.sessionToken(s.base)
	sum := sha256.Sum256([]byte(memberToken))
	out := s.mustOut(s.psql(fmt.Sprintf(
		`UPDATE sessions SET created_at = now() - interval '2 hours', last_seen_at = now() - interval '2 hours', absolute_expires_at = now() - interval '1 hour' WHERE token_hash = decode('%x','hex') RETURNING id`, sum)))
	s.check("22 срок сессии сдвинут в прошлое", strings.TrimSpace(out) != "", out)
	expired := newRawClient("expired", memberToken)
	r = s.must(expired.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat с просроченной сессией 401", r, 401)
	r = s.must(s.login(member, memberLogin, memberPassword))
	s.expect("22 повторный вход участника после истечения 200", r, 200)

	// 22.5 Действительная export_only сессия.
	s.mustOut(s.psql(`UPDATE accounts SET state = 'pending_deletion', purge_due_at = now() + interval '720 hours' WHERE login = '` + memberLogin + `'`))
	exportOnly := newClient("export-only")
	r = s.must(s.login(exportOnly, memberLogin, memberPassword))
	s.check("22 вход в export_only выдаёт scope export_only", r.status == 200 && nestedString(r.json, "scope") == "export_only", truncate(r.body))
	r = s.must(exportOnly.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat с export_only сессией 403", r, 403)
	s.mustOut(s.psql(`UPDATE accounts SET state = 'active', purge_due_at = NULL WHERE login = '` + memberLogin + `'`))
	r = s.must(s.login(member, memberLogin, memberPassword))
	s.expect("22 повторный вход участника после export_only 200", r, 200)

	// 22.6 Полная сессия уже проверена в шаге 7; повторяем после восстановления.
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat с полной сессией 200", r, 200)

	// 22.7 Core API недоступен при работающем Chat.
	s.stopContainer("core-api")
	time.Sleep(3 * time.Second)
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat при недоступном Core 503", r, 503)
	r = s.must(owner.request(s, "GET", "/api/v1/status", nil, ""))
	s.expect("22 gateway при остановленном Core 502", r, 502)
	s.startContainer("core-api")
	s.check("22 Core восстановился после матрицы Chat", s.waitStatus("/api/v1/status", 90*time.Second), "нет 200")
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat восстановился 200", r, 200)

	// 22.8 Chat остановлен.
	s.stopContainer("chat")
	time.Sleep(3 * time.Second)
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 gateway при остановленном Chat 502", r, 502)
	s.startContainer("chat")
	s.check("22 Chat восстановился после остановки", s.waitStatus("/chat/v1/status", 120*time.Second), "нет 200 /chat/v1/status")
	r = s.must(member.request(s, "GET", "/chat/v1/session-check", nil, ""))
	s.expect("22 Chat после остановки 200", r, 200)
}

// logMatrix проверяет, что одноразовый токен экспорта не попадает в журналы
// gateway ни при успехе, ни при отказе, и что безопасная диагностика остаётся.
func (s *suite) logMatrix(owner, member *client) {
	invalidMarker := "invalid-export-" + randomHex(8)
	queryMarker := "query-" + randomHex(8)
	s.mark(invalidMarker)
	s.mark(queryMarker)

	// Успешное скачивание и повторное использование токена.
	r := s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	s.expect("23 экспорт создан 201", r, 201)
	token := r.str("token")
	s.collect(token)
	s.mark(token)

	download, err := owner.request(s, "GET", "/api/v1/export/"+token, nil, "")
	s.check("23 экспорт скачан 200 application/zip", err == nil && download.status == 200 &&
		strings.Contains(download.header.Get("Content-Type"), "application/zip") &&
		download.header.Get("Cache-Control") == "no-store", "статус или заголовки не совпали")
	s.check("23 ZIP: manifest/account/README, format_version=1", func() bool {
		if download == nil {
			return false
		}
		ok, _ := inspectZip(download.body)
		return ok
	}(), "структура архива не совпала")
	s.check("23 ZIP без секретов", download != nil && s.scan(string(download.body)) == 0 && s.scan(zipText(download.body)) == 0, "секрет найден в архиве")
	repeat, err := owner.request(s, "GET", "/api/v1/export/"+token, nil, "")
	s.check("23 повторное скачивание 404", err == nil && repeat != nil && repeat.status == 404, "повторный GET не 404")

	// Недействительный токен.
	r = s.must(owner.request(s, "GET", "/api/v1/export/"+invalidMarker, nil, ""))
	s.expect("23 недействительный токен 404", r, 404)

	// URL-кодирование: сегмент пути с percent-encoding.
	r = s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	encodedToken := r.str("token")
	s.collect(encodedToken)
	s.mark("%" + fmt.Sprintf("%02x", encodedToken[0]) + encodedToken[1:])
	encodedPath := "/api/v1/export/%" + fmt.Sprintf("%02x", encodedToken[0]) + encodedToken[1:]
	encoded, err := owner.request(s, "GET", encodedPath, nil, "")
	s.check("23 URL-кодированный токен обработан по контракту", err == nil && encoded != nil && encoded.status == 200, "статус не 200")

	// Query string с чувствительным ключом.
	r = s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	queryToken := r.str("token")
	s.collect(queryToken)
	s.mark(queryToken)
	withQuery, err := owner.request(s, "GET", "/api/v1/export/"+queryToken+"?token="+queryMarker+"&x=1", nil, "")
	s.check("23 токен с query string скачан", err == nil && withQuery != nil && withQuery.status == 200, "статус не 200")

	// Core API остановлен: ошибка gateway до Core, токен остаётся действующим.
	r = s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	coreDownToken := r.str("token")
	s.collect(coreDownToken)
	s.mark(coreDownToken)
	s.stopContainer("core-api")
	time.Sleep(3 * time.Second)
	failed, err := owner.request(s, "GET", "/api/v1/export/"+coreDownToken, nil, "")
	s.check("23 Core остановлен: gateway 502", err == nil && failed != nil && failed.status == 502, "статус не 502")
	if failed != nil {
		s.check("23 тело ошибки 502 без токена", !bytes.Contains(failed.body, []byte(coreDownToken)), "токен найден в теле ошибки")
	}
	s.startContainer("core-api")
	s.check("23 Core восстановился после ошибки экспорта", s.waitStatus("/api/v1/status", 90*time.Second), "нет 200")
	recovered, err := owner.request(s, "GET", "/api/v1/export/"+coreDownToken, nil, "")
	s.check("23 токен не погашен ошибкой gateway и скачивается", err == nil && recovered != nil && recovered.status == 200, "статус не 200")

	// Ошибка S3 при скачивании.
	r = s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	s3Token := r.str("token")
	s.collect(s3Token)
	s.mark(s3Token)
	s.stopContainer("storage")
	time.Sleep(2 * time.Second)
	s3Failed, err := owner.request(s, "GET", "/api/v1/export/"+s3Token, nil, "")
	s.check("23 S3 недоступен: отказ без раскрытия секрета",
		err == nil && s3Failed != nil && s3Failed.status >= 500 && !bytes.Contains(s3Failed.body, []byte(s3Token)), "неожидаемый статус или токен в теле")
	s.startContainer("storage")
	s.check("23 хранилище восстановилось", s.waitStatus("/api/v1/status", 120*time.Second), "нет 200 /api/v1/status")

	// Просроченный токен.
	r = s.must(owner.request(s, "POST", "/api/v1/export", map[string]any{}, owner.csrf))
	r.allowSecrets = true
	expiredToken := r.str("token")
	s.collect(expiredToken)
	s.mark(expiredToken)
	s.mustOut(s.psql(`UPDATE export_artifacts SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE state = 'ready'`))
	expired, err := owner.request(s, "GET", "/api/v1/export/"+expiredToken, nil, "")
	s.expect("23 просроченный токен 404", expired, 404)

	// Объект существует в S3 и зарегистрирован в PostgreSQL до очистки.
	objectKey := strings.TrimSpace(s.mustOut(s.psql(`SELECT object_key FROM export_artifacts WHERE state = 'ready' ORDER BY created_at DESC LIMIT 1`)))
	s.check("23 объект экспорта зарегистрирован в PostgreSQL", strings.HasPrefix(objectKey, "exports/"), objectKey)
	if objectKey != "" {
		s.exportKey = objectKey
		parts := strings.Split(objectKey, "/")
		parent := strings.Join(parts[:len(parts)-1], "/")
		list, err := s.weedList("/buckets/familyspace-media/" + parent)
		s.check("23 объект экспорта существует в S3", err == nil && strings.Contains(list, parts[len(parts)-1]), "filer не показал ключ")
	}

	// Положительный контроль: сканер журналов видит реальную запись.
	probe := "fs-e2e-log-probe-" + randomHex(8)
	r = s.must(s.rawRequestWithHeaders("GET", "/api/v1/status", map[string]string{"User-Agent": probe}))
	s.expect("23 положительный контроль: запрос с маркером 200", r, 200)

	logs, err := s.docker("logs", "--since", "3h", s.container("gateway"))
	if err != nil {
		s.check("23 журнал gateway прочитан", false, err.Error())
		return
	}
	s.check("23 положительный контроль: сканер видит маркер в журнале", strings.Contains(logs, probe), "маркер не найден")
	s.check("23 журнал gateway не содержит токенов и маркеров", !s.containsMarker(logs) && s.scan(logs) == 0, "найден контролируемый секрет или маркер")
	s.check("23 журнал gateway содержит безопасный маршрут", strings.Contains(logs, "/api/v1/export/{token}"), "безопасный маршрут не найден")
	s.check("23 журнал gateway сохраняет диагностику", strings.Contains(logs, `"method":"GET"`) &&
		strings.Contains(logs, `"status":502`) && strings.Contains(logs, `"duration"`), "нет метода, статуса или длительности")
	s.check("23 журнал gateway не содержит X-CSRF-Token", !strings.Contains(logs, "X-CSRF-Token"), "заголовок CSRF не удалён")
}

func (s *suite) rawRequestWithHeaders(method, path string, headers map[string]string) (*response, error) {
	return s.rawRequest(method, path, nil, headers)
}

// securityAudit проверяет отсутствие секретов в ответах, дампе и журналах.
func (s *suite) securityAudit() {
	// Ответы API: разрешённая выдача помечена allowSecrets и не проверяется.
	leaked := 0
	for _, response := range s.responses {
		if response == nil || response.allowSecrets {
			continue
		}
		if s.scan(string(response.body)) > 0 {
			leaked++
		}
	}
	s.check("24 ответы API не содержат лишних секретов", leaked == 0, fmt.Sprintf("утечек: %d", leaked))

	dump, err := s.docker("exec", s.container("postgres"), "pg_dump", "-U", "postgres", "--data-only", "-d", "familyspace")
	if err != nil {
		s.check("24 дамп PostgreSQL прочитан", false, err.Error())
	} else {
		s.check("24 в дампе PostgreSQL нет секретов", s.scan(dump) == 0, "секрет найден в дампе")
	}

	for _, service := range []string{"core-api", "chat", "gateway", "migrate-core", "migrate-chat"} {
		logs, err := s.docker("logs", "--since", "3h", s.container(service))
		if err != nil {
			s.check("24 журнал "+service+" прочитан", false, err.Error())
			continue
		}
		s.check("24 журнал "+service+" без секретов", s.scan(logs) == 0, "секрет найден в журнале")
	}
}

func (s *suite) stopContainer(service string) {
	if out, err := s.docker("stop", s.container(service)); err != nil {
		s.check("остановка "+service, false, tail(out, 200))
	}
}

func (s *suite) startContainer(service string) {
	if out, err := s.docker("start", s.container(service)); err != nil {
		s.check("запуск "+service, false, tail(out, 200))
	}
}

// must прерывает прогон при сетевой ошибке: дальнейшие проверки бессмысленны.
func (s *suite) must(r *response, err error) *response {
	if err != nil {
		s.abort("сетевой запрос: " + err.Error())
	}
	return r
}

func (s *suite) mustToken(token string, err error) string {
	if err != nil {
		s.abort("получение токена: " + err.Error())
	}
	return token
}

func (s *suite) mustOut(out string, err error) string {
	if err != nil {
		s.abort("команда: " + err.Error() + " " + tail(out, 200))
	}
	return out
}

// abort печатает причину без секретов, сохраняет диагностику до cleanup и
// завершает прогон ненулевым кодом. os.Exit не выполняет defer, поэтому
// завершение вызывается явно.
func (s *suite) abort(message string) {
	s.runErr = errors.New("прогон прерван")
	fmt.Println("FAIL", s.redact(message))
	s.dumpForDebug()
	s.finalize(1)
	os.Exit(1)
}

func (s *suite) dumpForDebug() {
	if !s.opts.keep {
		return
	}
	fmt.Printf("Проект %s оставлен: docker logs %s-gateway-1\n", s.opts.project, s.opts.project)
}

func inspectZip(body []byte) (bool, string) {
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return false, err.Error()
	}
	names := map[string]bool{}
	for _, file := range reader.File {
		names[file.Name] = true
	}
	manifest, err := readZipFile(reader, "manifest.json")
	if err != nil {
		return false, err.Error()
	}
	var parsed map[string]any
	decoder := json.NewDecoder(bytes.NewReader(manifest))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return false, "manifest.json не JSON"
	}
	version, _ := parsed["format_version"].(json.Number)
	ok := names["manifest.json"] && names["account.json"] && names["README.txt"] && version.String() == "1"
	return ok, fmt.Sprintf("entries=%d version=%s", len(names), version.String())
}

func readZipFile(reader *zip.Reader, name string) ([]byte, error) {
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		handle, err := file.Open()
		if err != nil {
			return nil, err
		}
		defer handle.Close()
		return io.ReadAll(io.LimitReader(handle, 8<<20))
	}
	return nil, fmt.Errorf("нет %s", name)
}

func zipText(body []byte) string {
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return ""
	}
	var builder strings.Builder
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			continue
		}
		content, _ := io.ReadAll(io.LimitReader(handle, 8<<20))
		handle.Close()
		builder.Write(content)
	}
	return builder.String()
}
