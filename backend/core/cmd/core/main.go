// Command core — Core API FamilySpace.
//
// Подкоманды: serve запускает HTTP-сервер, healthcheck проверяет готовность
// через HTTP изнутри контейнера, где нет curl или wget.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/andr-235/familyspace/core/internal/config"
	"github.com/andr-235/familyspace/core/internal/database"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/healthcheck"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/migrate"
	"github.com/andr-235/familyspace/core/internal/server"
)

const (
	serviceName = "core-api"
	// listenAddr задан в образе и используется healthcheck и gateway.
	listenAddr      = ":8080"
	shutdownTimeout = 10 * time.Second
)

// version и commit передаются при сборке через -ldflags.
var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "serve":
		return runServe()
	case "migrate":
		return runMigrate(args[1:])
	case "healthcheck":
		return runHealthcheck(args[1:])
	default:
		usage()
		return 2
	}
}

func runServe() int {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}

	// Пул создаётся без установки соединения: недоступная база отражается в
	// готовности, а не в падении процесса.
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
		"parameters", []string{"CORE_DATABASE_DSN"},
	)

	checker := health.NewChecker(
		health.Check{Name: "database", Probe: db.Check},
		health.Pending("storage"),
	)

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: serviceName, Version: version, Commit: commit},
		Checker: checker,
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

// runMigrate применяет миграции схемы до старта сервиса.
func runMigrate(args []string) int {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dir := flags.String("dir", migrate.DefaultDir, "каталог миграций")
	lockTimeout := flags.Duration("lock-timeout", migrate.DefaultLockTimeout, "ожидание блокировки миграций")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(os.Getenv)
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

func runHealthcheck(args []string) int {
	flags := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	url := flags.String("url", "http://127.0.0.1:8080/readyz", "адрес HTTP-проверки")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if err := healthcheck.Run(context.Background(), http.DefaultClient, *url); err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %s\n", err)
		return 1
	}
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, "использование: core <serve|migrate|healthcheck> [параметры]")
}
