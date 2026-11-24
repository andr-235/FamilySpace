// Command chat — Chat FamilySpace.
//
// Подкоманды: serve запускает HTTP-сервер отдельного сервиса переписки,
// migrate применяет миграции собственной базы Chat до старта сервиса,
// healthcheck проверяет готовность через HTTP изнутри контейнера, где нет
// curl или wget.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/andr-235/familyspace/chat/internal/config"
	"github.com/andr-235/familyspace/chat/internal/coresession"
	"github.com/andr-235/familyspace/chat/internal/database"
	"github.com/andr-235/familyspace/chat/internal/health"
	"github.com/andr-235/familyspace/chat/internal/healthcheck"
	"github.com/andr-235/familyspace/chat/internal/httpapi"
	"github.com/andr-235/familyspace/chat/internal/migrate"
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
	case "migrate":
		return runMigrate(args[1:], getenv, logOutput)
	case "healthcheck":
		return runHealthcheck(args[1:], logOutput)
	default:
		usage()
		return 2
	}
}

func runServe(getenv func(string) string, logOutput io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(logOutput, nil))

	cfg, err := config.Load(getenv)
	if err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}
	// Без адреса Core API и сервисного секрета защищённые маршруты не должны
	// запускаться: конфигурация проверяется до открытия базы и сервера.
	if err := cfg.ValidateService(); err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}

	coreClient, err := coresession.New(cfg.CoreAPIURL, cfg.InternalSecret)
	if err != nil {
		logger.Error("клиент проверки сессии не создан", "error", err.Error())
		return 1
	}

	// Пул создаётся без установки соединения: недоступная база отражается в
	// готовности, а не в падении процесса. Пул закрывается после остановки
	// HTTP-сервера.
	db, err := database.Open(cfg.DatabaseDSN)
	if err != nil {
		logger.Error("подключение к базе не настроено", "error", err.Error())
		return 1
	}
	defer db.Close()

	logger.Info("запуск сервиса",
		"service", serviceName,
		"version", version,
		"commit", commit,
		"addr", listenAddr,
		// Журналируются только имена параметров, без значений.
		"parameters", []string{
			"CHAT_DATABASE_DSN",
			config.CoreAPIParameter,
			config.InternalSecretParameter,
		},
	)

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: serviceName, Version: version, Commit: commit},
		Checker: newReadinessChecker(db.Check),
		Logger:  logger,
		Session: &httpapi.SessionDeps{Validator: coreClient},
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

// runMigrate применяет миграции собственной базы Chat до старта сервиса.
func runMigrate(args []string, getenv func(string) string, logOutput io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(logOutput, nil))

	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	flags.SetOutput(logOutput)
	dir := flags.String("dir", migrate.DefaultDir, "каталог миграций")
	lockTimeout := flags.Duration("lock-timeout", migrate.DefaultLockTimeout, "ожидание блокировки миграций")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}

	if err := migrate.Run(context.Background(), cfg.DatabaseDSN, *dir, *lockTimeout, logger); err != nil {
		logger.Error("миграции не применены", "error", err.Error())
		return 1
	}
	return 0
}

// newReadinessChecker собирает общий набор проверок /readyz и /v1/status.
// Проверка database реальная и выполняется при каждом запросе.
func newReadinessChecker(databaseProbe func(context.Context) error) *health.Checker {
	return health.NewChecker(health.Check{Name: "database", Probe: databaseProbe})
}

// runHealthcheck проверяет уже работающий HTTP-сервер, поэтому строка
// подключения к базе не читается: конфигурация сервиса здесь не нужна.
func runHealthcheck(args []string, logOutput io.Writer) int {
	flags := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	flags.SetOutput(logOutput)
	url := flags.String("url", "http://127.0.0.1:8080/readyz", "адрес HTTP-проверки")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if err := healthcheck.Run(context.Background(), http.DefaultClient, *url); err != nil {
		fmt.Fprintf(logOutput, "healthcheck: %s\n", err)
		return 1
	}
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, "использование: chat <serve|migrate|healthcheck> [параметры]")
}
