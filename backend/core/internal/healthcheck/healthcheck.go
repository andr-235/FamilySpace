// Package healthcheck выполняет HTTP-проверку сервиса изнутри контейнера:
// distroless-образ не содержит curl или wget.
package healthcheck

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// requestTimeout ограничивает всю HTTP-проверку. Готовность выполняет две
// последовательные проверки: PostgreSQL с таймаутом 2 с и S3 с таймаутом 3 с,
// поэтому прежние 3 с обрывали бы запрос раньше штатного отказа зависимостей.
// Значение меньше timeout healthcheck в compose.yaml (10 с).
const requestTimeout = 8 * time.Second

// Run требует, чтобы адрес ответил кодом 200 в пределах requestTimeout.
func Run(ctx context.Context, client *http.Client, url string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("некорректный адрес проверки: %w", err)
	}

	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("запрос проверки не выполнен: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("проверка вернула код %d", response.StatusCode)
	}
	return nil
}
