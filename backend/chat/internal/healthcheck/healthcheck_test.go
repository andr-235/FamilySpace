package healthcheck

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int
		wantErr    bool
		wantInErr  string
	}{
		{name: "успешная проверка", statusCode: http.StatusOK},
		{name: "деградация", statusCode: http.StatusServiceUnavailable, wantErr: true, wantInErr: "503"},
		{name: "внутренняя ошибка", statusCode: http.StatusInternalServerError, wantErr: true, wantInErr: "500"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.statusCode)
			}))
			defer server.Close()

			err := Run(context.Background(), server.Client(), server.URL)

			if !test.wantErr {
				if err != nil {
					t.Fatalf("Run() вернул ошибку: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Run() не вернул ошибку")
			}
			if !strings.Contains(err.Error(), test.wantInErr) {
				t.Fatalf("ошибка %q не содержит %q", err, test.wantInErr)
			}
		})
	}
}

func TestRunUnreachable(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("не удалось получить свободный порт: %v", err)
	}
	addr := listener.Addr().String()
	listener.Close()

	err = Run(context.Background(), &http.Client{Timeout: time.Second}, "http://"+addr+"/readyz")
	if err == nil {
		t.Fatal("Run() не вернул ошибку для недоступного адреса")
	}
}

// TestRunTimeout проверяет, что проверка не ждёт бесконечно: зависший сервер
// обрывается по собственному таймауту пакета.
func TestRunTimeout(t *testing.T) {
	t.Parallel()

	blocked := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-blocked:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(blocked)
		server.Close()
	}()

	started := time.Now()
	err := run(context.Background(), server.Client(), server.URL, 100*time.Millisecond)
	if err == nil {
		t.Fatal("run() не вернул ошибку по таймауту")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("проверка ждала %s, таймаут не ограничил запрос", elapsed)
	}
}

// TestRunCanceledContext проверяет, что отмена вызывающей стороны прекращает
// проверку раньше собственного таймаута.
func TestRunCanceledContext(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := Run(ctx, server.Client(), server.URL); err == nil {
		t.Fatal("Run() не вернул ошибку для отменённого контекста")
	}
}

func TestRunInvalidURL(t *testing.T) {
	t.Parallel()

	if err := Run(context.Background(), http.DefaultClient, "://bad"); err == nil {
		t.Fatal("Run() не вернул ошибку для некорректного адреса")
	}
}

// TestErrorsDoNotExposeSecrets проверяет, что отказ не содержит параметров
// подключения: healthcheck работает только с HTTP-адресом сервиса.
func TestErrorsDoNotExposeSecrets(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	err := Run(context.Background(), server.Client(), server.URL)
	if err == nil {
		t.Fatal("Run() не вернул ошибку")
	}
	for _, secret := range []string{"postgres://", "password", "CHAT_DATABASE_DSN"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает %q: %v", secret, err)
		}
	}
}
