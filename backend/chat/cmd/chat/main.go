// Command chat — Chat FamilySpace.
//
// Подкоманда serve запускает HTTP-сервер отдельного сервиса переписки.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/andr-235/familyspace/chat/internal/config"
	"github.com/andr-235/familyspace/chat/internal/health"
	"github.com/andr-235/familyspace/chat/internal/httpapi"
	"github.com/andr-235/familyspace/chat/internal/server"
)

const (
	serviceName = "chat"
	// listenAddr фиксирован: его используют gateway и healthcheck контейнера.
	listenAddr      = ":8080"
	shutdownTimeout = 10 * time.Second
)

// version и commit передаются при сборке через -ldflags.
var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout))
}

func run(args []string, getenv func(string) string, logOutput io.Writer) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "serve":
		return runServe(getenv, logOutput)
	default:
		usage()
		return 2
	}
}

func runServe(getenv func(string) string, logOutput io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(logOutput, nil))

	// В задаче 6.1 DSN только проверяется: соединение и пул появятся в 6.2.
	if _, err := config.Load(getenv); err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}

	logger.Info("запуск сервиса",
		"service", serviceName,
		"version", version,
		"commit", commit,
		"addr", listenAddr,
		// Журналируются только имена параметров, без значений.
		"parameters", []string{"CHAT_DATABASE_DSN"},
	)

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: serviceName, Version: version, Commit: commit},
		Checker: newReadinessChecker(),
		Logger:  logger,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := server.New(listenAddr, handler, logger, shutdownTimeout).Run(ctx); err != nil {
		logger.Error("HTTP-сервер завершился с ошибкой", "error", err.Error())
		return 1
	}

	logger.Info("сервис остановлен", "service", serviceName)
	return 0
}

// newReadinessChecker собирает общий набор проверок /readyz и /v1/status.
// Собственная база Chat подключается в задаче 6.2: до неё проверка database
// объявлена, но не интегрирована, и готовность честно не подтверждается.
func newReadinessChecker() *health.Checker {
	return health.NewChecker(health.Pending("database"))
}

func usage() {
	fmt.Fprintln(os.Stderr, "использование: chat <serve>")
}
