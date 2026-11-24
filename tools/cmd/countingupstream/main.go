// Command countingupstream — управляемый upstream для проверки gateway.
//
// Сервер отвечает 200 на любой путь, считает полученные запросы и отдаёт
// счётчик по служебным путям /__stats и /__reset. Служебные запросы не
// считаются, поэтому проверка «gateway не пропустил запрос» опирается на
// фактическое число вызовов, а не на журналы.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

const (
	// listenAddr — порт, на который gateway отправляет upstream-трафик.
	listenAddr = ":8080"
	// maxRememberedRequests ограничивает историю: для диагностики достаточно
	// последних запросов, а память должна оставаться предсказуемой.
	maxRememberedRequests = 50
)

// receivedRequest описывает один запрос, дошедший до upstream.
type receivedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Host   string `json:"host"`
}

// counter хранит состояние upstream под мьютексом: gateway присылает запросы
// параллельно, а проверка читает счётчик в любой момент.
type counter struct {
	mu       sync.Mutex
	name     string
	total    int
	received []receivedRequest
}

func (c *counter) record(request *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.total++
	if len(c.received) >= maxRememberedRequests {
		c.received = c.received[1:]
	}
	c.received = append(c.received, receivedRequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Host:   request.Host,
	})
}

func (c *counter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.total = 0
	c.received = nil
}

func (c *counter) snapshot() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()

	received := make([]receivedRequest, len(c.received))
	copy(received, c.received)
	return map[string]any{
		"name":     c.name,
		"total":    c.total,
		"requests": received,
	}
}

func main() {
	name := strings.TrimSpace(os.Getenv("UPSTREAM_NAME"))
	if name == "" {
		name = "upstream"
	}
	state := &counter{name: name}

	mux := http.NewServeMux()
	mux.HandleFunc("/__stats", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, state.snapshot())
	})
	mux.HandleFunc("/__reset", func(w http.ResponseWriter, _ *http.Request) {
		state.reset()
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		state.record(r)
		writeJSON(w, http.StatusOK, map[string]string{
			"upstream": state.name,
			"method":   r.Method,
			"path":     r.URL.Path,
		})
	})

	server := &http.Server{
		Addr:    listenAddr,
		Handler: mux,
	}
	log.Printf("counting upstream %q слушает %s", state.name, listenAddr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("upstream остановлен: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}
