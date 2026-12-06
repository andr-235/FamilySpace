package httpapi

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestDeletionServiceErrorLogIsSafe проверяет, что путь ошибки запуска и
// отмены удаления не выводит сырой текст ошибки и сохраняет общее сообщение.
func TestDeletionServiceErrorLogIsSafe(t *testing.T) {
	t.Parallel()

	const (
		secret  = "synthetic-secret"
		dsn     = "postgres://user:" + secret + "@db/familyspace"
		message = "удаление пространства не запущено"
	)
	var logged bytes.Buffer
	handler := deletionHandlers{deps: Deps{
		Logger: slog.New(slog.NewJSONHandler(&logged, nil)),
	}}
	recorder := httptest.NewRecorder()

	handler.writeServiceError(recorder, errors.New(dsn), message)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("статус = %d, ожидался 503", recorder.Code)
	}
	if body := recorder.Body.String(); strings.Contains(body, secret) {
		t.Fatalf("ответ содержит синтетический секрет: %s", body)
	}
	if got := logged.String(); !strings.Contains(got, message) {
		t.Fatalf("общее сообщение обработчика не сохранено: %s", got)
	}
	for _, marker := range []string{secret, "token@db", `"error"`} {
		if strings.Contains(logged.String(), marker) {
			t.Fatalf("журнал HTTP-слоя содержит %q: %s", marker, logged.String())
		}
	}
}

// TestDeletionHandlersNeverLogRawErrors — постоянный контроль запрета на
// возврат err.Error() в HTTP-путь удаления. Ветка CheckDue находится внутри
// обработчика, требующего действующую сессию, поэтому структурная проверка
// файла остаётся единственным детерминированным способом её защитить.
func TestDeletionHandlersNeverLogRawErrors(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("deletion.go")
	if err != nil {
		t.Fatalf("не удалось прочитать deletion.go: %v", err)
	}
	for _, forbidden := range []string{"err.Error()", `slog.String("error"`, `slog.Any("error"`,
		`"error",`} {
		if bytes.Contains(source, []byte(forbidden)) {
			t.Fatalf("deletion.go снова выводит сырую ошибку: найдено %q", forbidden)
		}
	}
}
