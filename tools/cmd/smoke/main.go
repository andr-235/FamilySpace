// Command smoke проверяет сквозной контракт локального стека через gateway.
//
// Проверяются только внешние маршруты: статика PWA, ответы Core API и Chat по
// путям /api/v1/* и /chat/v1/*, JSON-404 на неизвестные пути и отсутствие
// опубликованных проб. Команда не обращается к контейнерам напрямую и не
// требует Go, PostgreSQL или S3 на хост-машине: достаточно запущенного стека.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// defaultBaseURL — единственный постоянный внешний адрес стека.
	defaultBaseURL = "http://127.0.0.1:8080"
	// defaultTimeout ограничивает один запрос, а не весь прогон.
	defaultTimeout = 5 * time.Second
	// maxBodySize защищает от чтения неожидаемо большого ответа.
	maxBodySize = 1 << 20
)

// contentKind задаёт ожидаемый тип тела ответа.
type contentKind int

const (
	contentHTML contentKind = iota
	contentJSON
)

// check описывает одну проверку внешнего контракта.
type check struct {
	name     string
	path     string
	status   int
	kind     contentKind
	validate func(body []byte) error
	// headers добавляются к запросу; пустое значение не меняет запрос.
	headers map[string]string
	// cacheControl, если задано, требует точное значение заголовка ответа.
	cacheControl string
	// validateHeaders проверяет заголовки ответа, когда тела недостаточно.
	validateHeaders func(header http.Header) error
}

// standardChecks — полная матрица маршрутов задачи 9.1.
func standardChecks() []check {
	return []check{
		{
			name:     "PWA: корневой маршрут",
			path:     "/",
			status:   http.StatusOK,
			kind:     contentHTML,
			validate: validateHTML,
		},
		{
			name:     "PWA: клиентский маршрут",
			path:     "/status",
			status:   http.StatusOK,
			kind:     contentHTML,
			validate: validateHTML,
		},
		{
			name:     "Core API: info",
			path:     "/api/v1/info",
			status:   http.StatusOK,
			kind:     contentJSON,
			validate: validateServiceInfo("core-api"),
		},
		{
			name:     "Core API: status",
			path:     "/api/v1/status",
			status:   http.StatusOK,
			kind:     contentJSON,
			validate: validateServiceStatus("core-api", "database", "storage"),
		},
		{
			name:     "Chat: info",
			path:     "/chat/v1/info",
			status:   http.StatusOK,
			kind:     contentJSON,
			validate: validateServiceInfo("chat"),
		},
		{
			name:     "Chat: status",
			path:     "/chat/v1/status",
			status:   http.StatusOK,
			kind:     contentJSON,
			validate: validateServiceStatus("chat", "database"),
		},
		{
			name:     "JSON-404: неизвестный путь Core API",
			path:     "/api/does-not-exist",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
		{
			name:     "JSON-404: неизвестный путь Chat",
			path:     "/chat/does-not-exist",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
		{
			name:     "JSON-404: проба Core API не опубликована",
			path:     "/api/healthz",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
		{
			name:         "Chat: защищённый маршрут требует сессию",
			path:         "/chat/v1/session-check",
			status:       http.StatusUnauthorized,
			kind:         contentJSON,
			validate:     validateErrorCode("unauthenticated"),
			cacheControl: "no-store",
		},
		{
			name:     "Gateway: внутренний маршрут Core скрыт",
			path:     "/_internal/v1/sessions/validate",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
		{
			name:     "Gateway: внутренний маршрут Core скрыт под /api",
			path:     "/api/_internal/v1/sessions/validate",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
		{
			name:     "Gateway: внутренний маршрут Chat скрыт под /chat",
			path:     "/chat/_internal/v1/sessions/validate",
			status:   http.StatusNotFound,
			kind:     contentJSON,
			validate: validateNotFound,
		},
	}
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// runCLI разбирает параметры и возвращает код завершения: 0 — все проверки
// пройдены, 1 — хотя бы одна проверка провалена, 2 — некорректные параметры.
func runCLI(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("smoke", flag.ContinueOnError)
	flags.SetOutput(stderr)

	defaultURL := strings.TrimSpace(getenv("SMOKE_BASE_URL"))
	if defaultURL == "" {
		defaultURL = defaultBaseURL
	}

	rawURL := flags.String("url", defaultURL, "базовый URL gateway")
	timeout := flags.Duration("timeout", defaultTimeout, "таймаут одного HTTP-запроса")

	if err := flags.Parse(args); err != nil {
		return 2
	}

	baseURL, err := normalizeBaseURL(*rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "smoke: %v\n", err)
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "smoke: таймаут должен быть положительным")
		return 2
	}

	runner := &runner{
		client: &http.Client{
			Timeout: *timeout,
			// Проверяется фактический ответ маршрута: скрытый редирект не должен
			// превращать отказ в успешную проверку.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: baseURL,
		timeout: *timeout,
		out:     stdout,
	}

	return runner.run(context.Background(), standardChecks())
}

// normalizeBaseURL проверяет адрес gateway и убирает завершающий слеш.
func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("базовый URL gateway не задан")
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("базовый URL gateway некорректен: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("базовый URL gateway должен использовать http или https, получено %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("базовый URL gateway не содержит хост")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("базовый URL gateway не должен содержать query или fragment")
	}

	return strings.TrimRight(raw, "/"), nil
}

// runner выполняет проверки последовательно и печатает результат каждой.
type runner struct {
	client  *http.Client
	baseURL string
	timeout time.Duration
	out     io.Writer
}

// run возвращает 0, только если пройдены все проверки.
func (r *runner) run(ctx context.Context, checks []check) int {
	failed := 0
	for _, item := range checks {
		summary, err := r.check(ctx, item)
		if err != nil {
			failed++
			fmt.Fprintf(r.out, "FAIL  GET %s — %s: %v\n", item.path, item.name, err)
			continue
		}
		fmt.Fprintf(r.out, "PASS  GET %s — %s: %s\n", item.path, item.name, summary)
	}

	passed := len(checks) - failed
	fmt.Fprintf(r.out, "Итог: пройдено %d из %d, провалено %d.\n", passed, len(checks), failed)
	if failed > 0 {
		fmt.Fprintln(r.out, "ИТОГ: FAIL")
		return 1
	}

	fmt.Fprintln(r.out, "ИТОГ: PASS")
	return 0
}

// check выполняет один запрос и проверяет статус, тип и тело ответа.
func (r *runner) check(ctx context.Context, item check) (string, error) {
	requestCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, r.baseURL+item.path, nil)
	if err != nil {
		return "", fmt.Errorf("запрос не создан: %w", err)
	}
	for name, value := range item.headers {
		req.Header.Set(name, value)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("таймаут запроса за %s", r.timeout)
		}
		return "", fmt.Errorf("запрос не выполнен: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return "", fmt.Errorf("тело ответа не прочитано: %w", err)
	}
	if len(body) > maxBodySize {
		return "", fmt.Errorf("тело ответа больше %d байт", maxBodySize)
	}

	rawContentType := resp.Header.Get("Content-Type")
	if resp.StatusCode != item.status {
		return "", fmt.Errorf(
			"ожидался статус %d, получен %d (Content-Type: %q)",
			item.status, resp.StatusCode, rawContentType,
		)
	}

	mediaType, _, err := mime.ParseMediaType(rawContentType)
	if err != nil {
		return "", fmt.Errorf("некорректный Content-Type %q", rawContentType)
	}

	summary := fmt.Sprintf("%d %s", resp.StatusCode, mediaType)

	if err := checkContentType(item.kind, mediaType); err != nil {
		return summary, err
	}
	if item.cacheControl != "" {
		if got := resp.Header.Get("Cache-Control"); got != item.cacheControl {
			return summary, fmt.Errorf("ожидался Cache-Control %q, получен %q", item.cacheControl, got)
		}
	}
	if item.validateHeaders != nil {
		if err := item.validateHeaders(resp.Header); err != nil {
			return summary, err
		}
	}
	if item.validate != nil {
		if err := item.validate(body); err != nil {
			return summary, err
		}
	}

	return summary, nil
}

// checkContentType сравнивает фактический тип с ожидаемым.
func checkContentType(kind contentKind, mediaType string) error {
	switch kind {
	case contentHTML:
		if mediaType != "text/html" {
			return fmt.Errorf("ожидался Content-Type text/html, получен %q", mediaType)
		}
	case contentJSON:
		if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
			return fmt.Errorf("ожидался Content-Type application/json, получен %q", mediaType)
		}
	}
	return nil
}

// validateHTML проверяет, что ответ является HTML-оболочкой PWA, а не JSON,
// текстом ошибки или обрезанным фрагментом.
func validateHTML(body []byte) error {
	text := strings.ToLower(string(body))
	if !strings.Contains(text, "<!doctype html") {
		return errors.New("ответ не является HTML-документом")
	}
	if !strings.Contains(text, "<html") || !strings.Contains(text, "</html>") {
		return errors.New("HTML-документ не содержит html")
	}
	if !strings.Contains(text, `id="root"`) {
		return errors.New("HTML-документ не содержит точку монтирования PWA")
	}
	return nil
}

// serviceInfo — существенные поля GET /v1/info.
type serviceInfo struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

func validateServiceInfo(wantService string) func([]byte) error {
	return func(body []byte) error {
		var info serviceInfo
		if err := json.Unmarshal(body, &info); err != nil {
			return fmt.Errorf("некорректный JSON: %w", err)
		}
		if info.Service != wantService {
			return fmt.Errorf("ожидался сервис %q, получен %q", wantService, info.Service)
		}
		if strings.TrimSpace(info.Version) == "" {
			return errors.New("поле version пустое")
		}
		if strings.TrimSpace(info.Commit) == "" {
			return errors.New("поле commit пустое")
		}
		return nil
	}
}

// statusPayload — существенные поля GET /v1/status.
type statusPayload struct {
	Status string `json:"status"`
	Checks []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	} `json:"checks"`
}

func validateServiceStatus(serviceName string, required ...string) func([]byte) error {
	return func(body []byte) error {
		var payload statusPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			return fmt.Errorf("некорректный JSON: %w", err)
		}
		if payload.Status != "ok" {
			return fmt.Errorf("ожидался status %q, получен %q", "ok", payload.Status)
		}

		states := make(map[string]string, len(payload.Checks))
		for _, item := range payload.Checks {
			states[item.Name] = item.State
		}
		for _, name := range required {
			if states[name] != "ok" {
				return fmt.Errorf("%s: проверка %q ожидалась в состоянии ok, получено %q", serviceName, name, states[name])
			}
		}
		return nil
	}
}

// errorEnvelope — контракт ошибки API.
type errorEnvelope struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func validateNotFound(body []byte) error {
	var envelope errorEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("некорректный JSON: %w", err)
	}
	if envelope.Code != "not_found" {
		return fmt.Errorf("ожидался code %q, получен %q", "not_found", envelope.Code)
	}
	if strings.TrimSpace(envelope.Message) == "" {
		return errors.New("поле message пустое")
	}
	return nil
}

// validateErrorCode требует конкретный машинный код ошибки и непустое
// сообщение: текст отказа не должен быть пустым или неразборчивым.
func validateErrorCode(wantCode string) func([]byte) error {
	return func(body []byte) error {
		var envelope errorEnvelope
		if err := json.Unmarshal(body, &envelope); err != nil {
			return fmt.Errorf("некорректный JSON: %w", err)
		}
		if envelope.Code != wantCode {
			return fmt.Errorf("ожидался code %q, получен %q", wantCode, envelope.Code)
		}
		if strings.TrimSpace(envelope.Message) == "" {
			return errors.New("поле message пустое")
		}
		return nil
	}
}
