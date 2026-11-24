package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newRunner создаёт runner с коротким таймаутом для тестов.
func newRunner(baseURL string, timeout time.Duration, out io.Writer) *runner {
	return &runner{
		client:  &http.Client{Timeout: timeout},
		baseURL: baseURL,
		timeout: timeout,
		out:     out,
	}
}

// stackHandler отвечает на все маршруты стандартной матрицы так, как это
// делает исправный стек; отдельные маршруты можно заменить в тесте.
func stackHandler(overrides map[string]http.HandlerFunc) http.HandlerFunc {
	htmlBody := "<!doctype html><html lang=\"ru\"><body><div id=\"root\"></div></body></html>"

	return func(w http.ResponseWriter, r *http.Request) {
		if override, ok := overrides[r.URL.Path]; ok {
			override(w, r)
			return
		}

		switch r.URL.Path {
		case "/", "/status":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, htmlBody)
		case "/api/v1/info":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, `{"service":"core-api","version":"test","commit":"abcdef0"}`)
		case "/api/v1/status":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, `{"service":"core-api","status":"ok","checks":[{"name":"database","state":"ok"},{"name":"storage","state":"ok"}]}`)
		case "/chat/v1/info":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, `{"service":"chat","version":"test","commit":"abcdef0"}`)
		case "/chat/v1/status":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, `{"service":"chat","status":"ok","checks":[{"name":"database","state":"ok"}]}`)
		case "/api/does-not-exist", "/chat/does-not-exist", "/api/healthz",
			"/_internal/v1/sessions/validate",
			"/api/_internal/v1/sessions/validate",
			"/chat/_internal/v1/sessions/validate":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"code":"not_found","message":"unknown route"}`)
		case "/chat/v1/session-check":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"code":"unauthenticated","message":"требуется действующая сессия"}`)
		default:
			http.NotFound(w, r)
		}
	}
}

func TestRunPassesHealthyStack(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(nil))
	defer server.Close()

	var out bytes.Buffer
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), standardChecks())

	if code != 0 {
		t.Fatalf("run() вернул %d, ожидался 0; вывод:\n%s", code, out.String())
	}
	if got := strings.Count(out.String(), "PASS  GET"); got != len(standardChecks()) {
		t.Fatalf("PASS встречается %d раз, ожидалось %d; вывод:\n%s", got, len(standardChecks()), out.String())
	}
	if !strings.Contains(out.String(), "ИТОГ: PASS") {
		t.Fatalf("в выводе нет общего успеха:\n%s", out.String())
	}
}

func TestRunDetectsWrongStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(map[string]http.HandlerFunc{
		"/api/v1/status": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"status":"degraded"}`)
		},
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[3]}
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "FAIL") || !strings.Contains(out.String(), "ожидался статус 200") {
		t.Fatalf("вывод не называет неверный статус:\n%s", out.String())
	}
}

func TestRunDetectsWrongContentType(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(map[string]http.HandlerFunc{
		"/api/v1/info": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>ошибка</html>")
		},
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[2]}
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "ожидался Content-Type application/json") {
		t.Fatalf("вывод не называет тип ответа:\n%s", out.String())
	}
}

func TestRunDetectsInvalidJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(map[string]http.HandlerFunc{
		"/chat/v1/info": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"service":`)
		},
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[4]}
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "некорректный JSON") {
		t.Fatalf("вывод не называет невалидный JSON:\n%s", out.String())
	}
}

func TestRunChecksNotFoundContract(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(map[string]http.HandlerFunc{
		"/api/does-not-exist": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"code":"oops","message":""}`)
		},
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[6]}
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), `ожидался code "not_found"`) {
		t.Fatalf("вывод не называет контракт ошибки:\n%s", out.String())
	}
}

// TestRunChecksProtectedRouteCacheControl проверяет, что отсутствие no-store на
// защищённом маршруте обнаруживается: кэширование ответа о сессии недопустимо.
func TestRunChecksProtectedRouteCacheControl(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(map[string]http.HandlerFunc{
		"/chat/v1/session-check": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"code":"unauthenticated","message":"требуется сессия"}`)
		},
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[9]}
	code := newRunner(server.URL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "Cache-Control") {
		t.Fatalf("вывод не называет обязательный Cache-Control:\n%s", out.String())
	}
}

func TestRunDetectsUnavailableServer(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(nil))
	baseURL := server.URL
	server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[0]}
	code := newRunner(baseURL, time.Second, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "запрос не выполнен") {
		t.Fatalf("вывод не называет недоступность сервера:\n%s", out.String())
	}
}

func TestRunDetectsTimeout(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	var out bytes.Buffer
	checks := []check{standardChecks()[0]}
	code := newRunner(server.URL, 50*time.Millisecond, &out).run(context.Background(), checks)

	if code != 1 {
		t.Fatalf("run() вернул %d, ожидался 1; вывод:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "таймаут запроса") {
		t.Fatalf("вывод не называет таймаут:\n%s", out.String())
	}
}

func TestRunCLIValidatesParameters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "неподдерживаемая схема", args: []string{"-url", "ftp://127.0.0.1:8080"}},
		{name: "пустой адрес", args: []string{"-url", " "}},
		{name: "нулевой таймаут", args: []string{"-url", defaultBaseURL, "-timeout", "0s"}},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			code := runCLI(test.args, func(string) string { return "" }, &stdout, &stderr)

			if code != 2 {
				t.Fatalf("runCLI() вернул %d, ожидался 2; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("при некорректных параметрах нет вывода проверок, получено: %s", stdout.String())
			}
		})
	}
}

func TestRunCLIUsesEnvironmentBaseURL(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(stackHandler(nil))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := runCLI(
		nil,
		func(key string) string {
			if key == "SMOKE_BASE_URL" {
				return server.URL + "/"
			}
			return ""
		},
		&stdout,
		&stderr,
	)

	if code != 0 {
		t.Fatalf("runCLI() вернул %d, ожидался 0; stderr: %s; stdout:\n%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "ИТОГ: PASS") {
		t.Fatalf("в выводе нет общего успеха:\n%s", stdout.String())
	}
}
