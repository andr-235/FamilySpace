package coresession

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSecret = "local-only-internal-secret-0123456789abcdef"
	testToken  = "session-token-for-chat-tests-0123456789"

	testAccountID = "6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab"
	testSpaceID   = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

// testNow фиксирует время в тестах, чтобы проверка срока не зависела от даты
// запуска.
var testNow = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func newTestClient(t *testing.T, handler http.Handler, options Options) *Client {
	t.Helper()
	if options.Now == nil {
		options.Now = func() time.Time { return testNow }
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewWithOptions(server.URL, testSecret, options)
	if err != nil {
		t.Fatalf("клиент не создан: %v", err)
	}
	return client
}

func successHandler(t *testing.T, requests *atomic.Int64) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("метод = %s, ожидался POST", r.Method)
		}
		if r.URL.Path != ValidatePath {
			t.Errorf("путь = %s, ожидался %s", r.URL.Path, ValidatePath)
		}
		if r.Header.Get(SecretHeader) != testSecret {
			t.Errorf("сервисный секрет не передан")
		}
		if r.Header.Get("Cookie") != "" {
			t.Errorf("внутренний вызов содержит cookie пользователя")
		}

		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("тело запроса не является JSON: %v", err)
		}
		if payload["session_token"] != testToken {
			t.Errorf("токен в теле = %q", payload["session_token"])
		}
		if len(payload) != 1 {
			t.Errorf("тело содержит лишние поля: %v", payload)
		}

		if requests != nil {
			requests.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"account_id":"` + testAccountID + `","space_id":"` + testSpaceID + `","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`))
	})
}

func TestValidateSuccess(t *testing.T) {
	t.Parallel()

	var requests atomic.Int64
	client := newTestClient(t, successHandler(t, &requests), Options{})

	result, err := client.Validate(context.Background(), testToken)
	if err != nil {
		t.Fatalf("Validate() вернул ошибку: %v", err)
	}
	if result.AccountID != testAccountID || result.SpaceID != testSpaceID || result.Role != "owner" {
		t.Fatalf("результат = %+v", result)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC); !result.ExpiresAt.Equal(want) {
		t.Fatalf("expiresAt = %s, ожидалось %s", result.ExpiresAt, want)
	}
	if requests.Load() != 1 {
		t.Fatalf("запросов к Core = %d, ожидался 1", requests.Load())
	}
}

func TestValidateAcceptsExpiryJustInFuture(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"account_id":"` + testAccountID + `","space_id":"` + testSpaceID +
			`","role":"member","expires_at":"2026-11-24T12:00:01Z"}`))
	})
	client := newTestClient(t, handler, Options{})

	result, err := client.Validate(context.Background(), testToken)
	if err != nil {
		t.Fatalf("Validate() вернул ошибку на границе срока: %v", err)
	}
	if result.Role != "member" {
		t.Fatalf("роль = %q, ожидалась member", result.Role)
	}
}

func TestValidateHasNoLocalCache(t *testing.T) {
	t.Parallel()

	var requests atomic.Int64
	client := newTestClient(t, successHandler(t, &requests), Options{})

	for i := 0; i < 3; i++ {
		if _, err := client.Validate(context.Background(), testToken); err != nil {
			t.Fatalf("вызов %d вернул ошибку: %v", i+1, err)
		}
	}
	if requests.Load() != 3 {
		t.Fatalf("запросов к Core = %d, ожидалось 3: результат кэшируется", requests.Load())
	}
}

func TestValidateErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    error
		wantInText string
	}{
		{name: "сессия отозвана", status: http.StatusUnauthorized,
			body:    `{"code":"unauthenticated","message":"требуется действующая сессия"}`,
			wantErr: ErrInvalidSession},
		{name: "неверный сервисный секрет", status: http.StatusUnauthorized,
			body:    `{"code":"invalid_service_secret","message":"сервисная авторизация не пройдена"}`,
			wantErr: ErrServiceAuth},
		{name: "export_only", status: http.StatusForbidden,
			body:    `{"code":"forbidden","message":"доступ к пространству недоступен"}`,
			wantErr: ErrForbidden},
		{name: "core 503", status: http.StatusServiceUnavailable,
			body:    `{"code":"unavailable","message":"сервис временно недоступен"}`,
			wantErr: ErrUnavailable},
		{name: "core 500", status: http.StatusInternalServerError,
			body: `internal error`, wantErr: ErrUnavailable},
		{name: "неизвестный 401", status: http.StatusUnauthorized,
			body: `{"code":"other"}`, wantErr: ErrUnavailable},
		{name: "401 не JSON", status: http.StatusUnauthorized,
			body: `unauthorized`, wantErr: ErrUnavailable},
		{name: "403 не JSON", status: http.StatusForbidden,
			body: `<html>forbidden</html>`, wantErr: ErrUnavailable},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			})
			client := newTestClient(t, handler, Options{})

			_, err := client.Validate(context.Background(), testToken)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("ошибка = %v, ожидалась %v", err, test.wantErr)
			}
			if strings.Contains(err.Error(), testSecret) || strings.Contains(err.Error(), testToken) {
				t.Fatalf("ошибка раскрывает секрет или токен: %q", err)
			}
			if test.wantInText != "" && !strings.Contains(err.Error(), test.wantInText) {
				t.Fatalf("ошибка %q не содержит %q", err, test.wantInText)
			}
		})
	}
}

func TestValidateStrictSuccessStructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
	}{
		{name: "пустое тело", body: ``},
		{name: "не объект", body: `[]`},
		{name: "неизвестное поле", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z","login":"owner"}`},
		{name: "нет account_id", body: `{"space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "пустой account_id", body: `{"account_id":"","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "account_id не UUID", body: `{"account_id":"account-1","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "account_id null", body: `{"account_id":null,"space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "нет space_id", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "space_id не UUID", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"space-1","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "space_id null", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":null,"role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "недопустимая роль", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"admin","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "role null", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":null,"expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "неверный срок", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"soon"}`},
		{name: "expires_at null", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":null}`},
		{name: "истёкший срок", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-11-24T11:59:59Z"}`},
		{name: "срок равен текущему моменту", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-11-24T12:00:00Z"}`},
		{name: "два объекта", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}{}`},
		{name: "повторяющийся account_id", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","account_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`},
		{name: "повторяющийся role", body: `{"account_id":"6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab","space_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","role":"owner","role":"member","expires_at":"2026-12-01T10:00:00Z"}`},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(test.body))
			})
			client := newTestClient(t, handler, Options{})
			if _, err := client.Validate(context.Background(), testToken); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
			}
		})
	}
}

func TestValidateLimitsResponseSize(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"account_id":"a","space_id":"s","role":"owner","expires_at":"2026-12-01T10:00:00Z","padding":"` +
			strings.Repeat("x", 4096) + `"}`))
	})
	client := newTestClient(t, handler, Options{MaxResponseBytes: 256})
	if _, err := client.Validate(context.Background(), testToken); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
}

func TestValidateTimeout(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	client := newTestClient(t, handler, Options{Timeout: 100 * time.Millisecond})

	_, err := client.Validate(context.Background(), testToken)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("ошибка %q не классифицирована как timeout", err)
	}
}

func TestValidateContextCancellation(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	client := newTestClient(t, handler, Options{Timeout: time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Validate(ctx, testToken); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
}

func TestValidateDoesNotFollowRedirect(t *testing.T) {
	t.Parallel()

	var foreignRequests atomic.Int64
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignRequests.Add(1)
		if r.Header.Get(SecretHeader) != "" {
			t.Errorf("сервисный секрет ушёл на сторонний сервер")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"account_id":"a","space_id":"s","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`))
	}))
	t.Cleanup(foreign.Close)

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	client, err := New(redirector.URL, testSecret)
	if err != nil {
		t.Fatalf("клиент не создан: %v", err)
	}
	if _, err := client.Validate(context.Background(), testToken); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
	if foreignRequests.Load() != 0 {
		t.Fatalf("редирект выполнен: сторонний сервер получил %d запрос(ов)", foreignRequests.Load())
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		url    string
		secret string
	}{
		{name: "пустой URL", secret: testSecret},
		{name: "относительный URL", url: "/core", secret: testSecret},
		{name: "неподдерживаемая схема", url: "ftp://core-api:8080", secret: testSecret},
		{name: "с путём", url: "http://core-api:8080/api", secret: testSecret},
		{name: "с учётными данными", url: "http://user:pass@core-api:8080", secret: testSecret},
		{name: "пустой секрет", url: "http://core-api:8080"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(test.url, test.secret); err == nil {
				t.Fatal("New() принял недопустимую конфигурацию")
			} else if strings.Contains(err.Error(), test.secret) && test.secret != "" {
				t.Fatalf("ошибка раскрывает секрет: %q", err)
			}
		})
	}
}

func TestValidateEmptyTokenDoesNotCallCore(t *testing.T) {
	t.Parallel()

	var requests atomic.Int64
	client := newTestClient(t, successHandler(t, &requests), Options{})
	if _, err := client.Validate(context.Background(), ""); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("ошибка = %v, ожидалась ErrInvalidSession", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("Core получил %d запрос(ов) для пустого токена", requests.Load())
	}
}
