package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

// freeAddr возвращает свободный loopback-адрес для тестового сервера.
func freeAddr(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("не удалось получить свободный порт: %v", err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func TestRunCompletesActiveRequestOnShutdown(t *testing.T) {
	t.Parallel()

	addr := freeAddr(t)
	started := make(chan struct{})
	release := make(chan struct{})

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ответ активного запроса"))
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runResult := make(chan error, 1)
	go func() {
		runResult <- New(addr, handler, testLogger(), 5*time.Second).Run(ctx)
	}()

	type requestResult struct {
		status int
		body   string
		err    error
	}
	requestDone := make(chan requestResult, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			response, err := http.Get("http://" + addr + "/slow")
			if err == nil {
				defer response.Body.Close()
				body, readErr := io.ReadAll(response.Body)
				requestDone <- requestResult{status: response.StatusCode, body: string(body), err: readErr}
				return
			}
			if time.Now().After(deadline) {
				requestDone <- requestResult{err: err}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("запрос не дошёл до обработчика")
	}

	cancel()
	close(release)

	select {
	case result := <-requestDone:
		if result.err != nil {
			t.Fatalf("активный запрос завершился ошибкой: %v", result.err)
		}
		if result.status != http.StatusOK {
			t.Fatalf("активный запрос получил код %d", result.status)
		}
		if result.body != "ответ активного запроса" {
			t.Fatalf("активный запрос получил тело %q", result.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("активный запрос не завершился")
	}

	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("Run() вернул ошибку при корректном завершении: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() не завершился после отмены контекста")
	}
}

func TestRunRejectsBusyAddress(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("не удалось занять порт: %v", err)
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err = New(listener.Addr().String(), http.NotFoundHandler(), testLogger(), time.Second).Run(ctx)
	if err == nil {
		t.Fatal("Run() не вернул ошибку для занятого адреса")
	}
}
