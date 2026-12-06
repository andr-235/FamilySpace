// Command core — Core API FamilySpace.
//
// Подкоманды: serve запускает HTTP-сервер, migrate применяет миграции схемы до
// старта сервиса, healthcheck проверяет готовность через HTTP изнутри
// контейнера, где нет curl или wget.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/andr-235/familyspace/core/internal/accountpurge"
	"github.com/andr-235/familyspace/core/internal/auditretention"
	"github.com/andr-235/familyspace/core/internal/auth"
	"github.com/andr-235/familyspace/core/internal/config"
	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/database"
	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/healthcheck"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/membership"
	"github.com/andr-235/familyspace/core/internal/migrate"
	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/ownership"
	"github.com/andr-235/familyspace/core/internal/ratelimit"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/server"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/setup"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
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
	case "owner-recover":
		return runOwnerRecover(args[1:])
	default:
		usage()
		return 2
	}
}

func runServe() int {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, storageCfg, err := loadServeConfig(os.Getenv)
	if err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		return 1
	}
	// Без сервисного секрета внутренний маршрут не должен запускаться:
	// отсутствующая конфигурация — отказ старта, а не открытый endpoint.
	if err := cfg.ValidateInternalSecret(); err != nil {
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

	// Клиент хранилища тоже создаётся без сетевого вызова: недоступный бакет
	// переводит готовность в 503, а не завершает процесс.
	storageClient, err := storage.New(storageCfg)
	if err != nil {
		logger.Error("клиент хранилища не создан", "error", err.Error())
		db.Close()
		return 1
	}

	logger.Info("запуск сервиса",
		"service", serviceName,
		"version", version,
		"commit", commit,
		"addr", listenAddr,
		// Журналируются только имена параметров, без значений.
		"parameters", []string{
			"CORE_DATABASE_DSN",
			"CORE_SETUP_DEV_ORIGIN",
			"S3_ENDPOINT",
			"S3_REGION",
			"S3_ACCESS_KEY",
			"S3_SECRET_KEY",
			"S3_BUCKET",
			"SERVICE_INTERNAL_SECRET",
		},
	)

	checker := newReadinessChecker(db.Check, storageClient.CheckBucket)

	csrfIssuer, err := csrf.NewIssuer()
	if err != nil {
		logger.Error("csrf-издатель не создан", "error", err.Error())
		db.Close()
		return 1
	}

	access := httpapi.NewSetupAccess(cfg.SetupDevOrigins)
	sessions := session.New(db.Pool())
	exportService := export.New(db.Pool(), storageClient)
	exportLimiter := ratelimit.New(export.CreateAttemptLimit, export.CreateAttemptWindow, time.Now)
	deletionService := spacedeletion.New(db.Pool(), storageClient)
	// Очистка аккаунтов и очистка пространства делят advisory-блокировку
	// прохода, поэтому запускаются как два независимых цикла.
	accountPurgeService := accountpurge.New(db.Pool(), storageClient)
	// Очистка аудита по сроку не пересекается с очисткой аккаунта и
	// пространства: она удаляет только собственные строки audit_events.
	auditRetentionService := auditretention.New(db.Pool())

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: serviceName, Version: version, Commit: commit},
		Checker: checker,
		Logger:  logger,
		Setup: &httpapi.SetupDeps{
			Service:  setup.New(db.Pool()),
			Sessions: sessions,
			Issuer:   csrfIssuer,
			Access:   access,
			Limiter: httpapi.NewSetupLimiter(
				httpapi.SetupAttemptLimit, httpapi.SetupAttemptWindow, time.Now),
		},
		Auth: &httpapi.AuthDeps{
			Service:  auth.New(db.Pool(), sessions),
			Sessions: sessions,
			Issuer:   csrfIssuer,
			Access:   access,
			Limiter: ratelimit.New(
				httpapi.LoginAttemptLimit, httpapi.LoginAttemptWindow, time.Now),
			Recovery: recovery.New(db.Pool()),
			RecoveryLimiter: ratelimit.New(
				httpapi.RecoveryAttemptLimit, httpapi.RecoveryAttemptWindow, time.Now),
		},
		Invitation: &httpapi.InvitationDeps{
			Service:  invitation.New(db.Pool()),
			Sessions: sessions,
		},
		Ownership: &httpapi.OwnershipDeps{
			Service: ownership.New(db.Pool()),
		},
		Membership: &httpapi.MembershipDeps{
			Service: membership.New(db.Pool()),
		},
		Notification: &httpapi.NotificationDeps{
			Service: notification.New(db.Pool()),
		},
		Export: &httpapi.ExportDeps{
			Service: exportService,
			Limiter: exportLimiter,
		},
		Deletion: &httpapi.DeletionDeps{
			Service: deletionService,
		},
		Internal: &httpapi.InternalDeps{
			Sessions: sessions,
			Secret:   cfg.InternalSecret,
		},
	})

	// stopSignal фиксирует момент SIGINT/SIGTERM до отмены контекста: от него
	// отсчитывается общий дедлайн остановки, а не от возврата HTTP-сервера.
	stop := newStopSignal(context.Background(), time.Now, os.Interrupt, syscall.SIGTERM)
	defer stop.stop()
	ctx := stop.ctx

	work := newBackgroundWork()
	work.goRun(func() { runSessionCleanup(ctx, sessions, logger) })
	work.goRun(func() { runExportMaintenance(ctx, exportService, logger) })
	// Планировщик очистки пространств запускается сразу: незавершённая
	// очистка после перезапуска продолжается без ожидания тика.
	work.goRun(func() { deletionService.Run(ctx, logger) })
	// Очистка аккаунта по сроку 720 часов не зависит от состояния
	// пространства и тоже продолжается после перезапуска с первого прохода.
	work.goRun(func() { accountPurgeService.Run(ctx, logger) })
	// Срок хранения аудита — 90 суток; просроченные события удаляются сразу
	// после старта и далее периодически.
	work.goRun(func() { auditRetentionService.Run(ctx, logger) })

	serveErr := server.New(listenAddr, handler, logger, shutdownTimeout).Run(ctx)
	// Сервер может вернуться до сигнала (например, при ошибке запуска): начало
	// остановки берётся до отмены, а сама отмена прекращает фоновые циклы.
	stoppedAt := stop.start()
	stop.stop()

	return finishServe(serveErr, work, db, stoppedAt, defaultStopBudget(), time.Now, logger)
}

// runSessionCleanup удаляет истёкшие и давно отозванные строки сессий.
// Очистка выполняется при старте и далее раз в 15 минут; она не является
// отдельным сервисом и не меняет схему.
func runSessionCleanup(ctx context.Context, sessions *session.Service, logger *slog.Logger) {
	const interval = 15 * time.Minute

	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		removed, err := sessions.Cleanup(cleanupCtx)
		if err != nil {
			logger.Warn("очистка сессий не выполнена", "error", err.Error())
			return
		}
		if removed > 0 {
			logger.Info("истёкшие сессии удалены", "count", removed)
		}
	}

	runEvery(ctx, interval, cleanup)
}

// runExportMaintenance сверяет приватный префикс exports/ с PostgreSQL и
// удаляет истёкшие артефакты. Первый проход выполняется при старте: объект,
// оставшийся от прерванного процесса, не ждёт следующего часа. Повторный
// запуск идемпотентен; отказ S3 или PostgreSQL не теряет возможность
// повторить очистку.
func runExportMaintenance(ctx context.Context, service *export.Service, logger *slog.Logger) {
	maintenance := func() {
		reconcileCtx, reconcileCancel := context.WithTimeout(ctx, export.DefaultReconcileTimeout)
		removed, err := service.ReconcileOrphans(reconcileCtx)
		reconcileCancel()
		if err != nil {
			logger.Warn("сверка осиротевших объектов экспорта не выполнена", "error", err.Error())
		} else if removed > 0 {
			logger.Info("осиротевшие объекты экспорта удалены", "count", removed)
		}

		cleanupCtx, cleanupCancel := context.WithTimeout(ctx, export.DefaultCleanupTimeout)
		cleaned, err := service.Cleanup(cleanupCtx)
		cleanupCancel()
		if err != nil {
			logger.Warn("очистка артефактов экспорта не выполнена", "error", err.Error())
			return
		}
		if cleaned > 0 {
			logger.Info("истёкшие артефакты экспорта удалены", "count", cleaned)
		}
	}

	runEvery(ctx, export.MaintenanceInterval, maintenance)
}

// loadServeConfig читает конфигурацию подкоманды serve: базу и хранилище.
// Миграциям S3-параметры не нужны, поэтому storage.LoadConfig вызывается
// только здесь и не влияет на подкоманду migrate.
func loadServeConfig(getenv func(string) string) (config.Config, storage.Config, error) {
	dbConfig, err := config.Load(getenv)
	if err != nil {
		return config.Config{}, storage.Config{}, err
	}
	storageConfig, err := storage.LoadConfig(getenv)
	if err != nil {
		return config.Config{}, storage.Config{}, err
	}
	return dbConfig, storageConfig, nil
}

// newReadinessChecker собирает общий набор проверок /readyz и /v1/status.
// Обе проверки реальные и выполняются при каждом запросе в объявленном
// порядке: сначала database, затем storage.
func newReadinessChecker(databaseProbe, storageProbe func(context.Context) error) *health.Checker {
	return health.NewChecker(
		health.Check{Name: "database", Probe: databaseProbe},
		health.Check{Name: "storage", Probe: storageProbe},
	)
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
	fmt.Fprintln(os.Stderr, "использование: core <serve|migrate|healthcheck|owner-recover> [параметры]")
}
