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

	err = Run(context.Background(), &http.Client{Timeout: time.Second}, "http://"+addr+"/healthz")
	if err == nil {
		t.Fatal("Run() не вернул ошибку для недоступного адреса")
	}
}

func TestRunInvalidURL(t *testing.T) {
	t.Parallel()

	if err := Run(context.Background(), http.DefaultClient, "://bad"); err == nil {
		t.Fatal("Run() не вернул ошибку для некорректного адреса")
	}
}
