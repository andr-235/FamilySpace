# FamilySpace — текущее состояние

Дата обновления: 2026-11-20.

## Статус

**bootstrap-familyspace в работе: 13/37 задач подтверждено. Этап 3 и задачи 4.1–4.2 приняты владельцем. Задача 4.3 реализована и проверена, ожидает принятия владельцем; задача 4.4 не начата.**

## Зафиксировано

- Согласованные решения и ограничения — `PROJECT.md`.
- Продуктовые рамки — `docs/PRODUCT.md`; целевая архитектура — `docs/ARCHITECTURE.md`; этапы и ворота — `docs/ROADMAP.md`; риски и принятые обмены — `docs/TECH_DEBT.md`; правила работы — `AGENTS.md`.
- Активный change — `openspec/changes/bootstrap-familyspace`; `openspec validate --all --strict` проходит.
- ADR 0001–0005 имеют статус «предложено»; ADR 0006 «Поэтапная интеграция проверок готовности» согласован и имеет статус «принято»; индекс — `docs/adr/README.md`.
- `.env` игнорируется Git (`git check-ignore` подтверждает), в индексе его нет.
- В `tasks.md` отмечены задачи 1.1–1.3, 2.1–2.4, 3.1–3.4, 4.1 и 4.2 — 13/37. Задача 1.4 не закрыта; задача 4.3 реализована и проверена, но не отмечена до принятия владельцем; задачи 4.4–9.4 не начаты. Перед началом 4.1 было 11/37 задач.

### Этап 3 — каркас Core API (принят владельцем 2026-11-19)

- `backend/core` — независимый Go-модуль 1.26.11. Конфигурация читается только из окружения с fail-fast валидацией: `CORE_DATABASE_DSN` обязателен, проверяется как postgres-URL; ошибки называют параметр и не раскрывают значение.
- HTTP на стандартной библиотеке: `GET /healthz` (без зависимостей), `GET /readyz`, `GET /v1/info`, `GET /v1/status`; неизвестный маршрут — JSON 404, неподдерживаемый метод — JSON 405 с `Allow: GET`; журнал содержит request-id, метод, путь, код и длительность; завершение по SIGTERM — `http.Server.Shutdown` с таймаутом 10 с.
- `/readyz` и `/v1/status` используют один набор проверок с состояниями `ok`, `failed`, `not_integrated`. На этапе 3 ни одна проверка не интегрирована, поэтому оба маршрута отвечали 503 `degraded` с явным `not_integrated`: ложной готовности нет.
- Образ Core API собирается multi-stage на закреплённых digest, runtime — distroless nonroot; версия и коммит передаются через `-ldflags` и возвращаются в `/v1/info`.
- Проверки: `go test ./...`, `go vet ./...`, `go mod verify`, `gofmt -l .` и `docker build` проходят без PostgreSQL и хранилища; в контейнере подтверждены коды 200/404/405/503, `Allow: GET`, версия и коммит из build args, exit 1 без DSN и при некорректном DSN, exit 0 при остановке по SIGTERM, отсутствие DSN и пароля в логах; `docker compose config --quiet`, `openspec validate --strict` и `git diff --check` проходят.
- Задачи 3.1–3.4 завершены; этап принят владельцем проекта. Контракт готовности из ADR 0006 сохраняется.

### Задача 4.1 — PostgreSQL и проверка готовности (проверено 2026-11-19)

- `backend/core` использует `github.com/jackc/pgx/v5/pgxpool` версии `v5.13.0`; версии зависимостей зафиксированы в `go.mod` и `go.sum`, Dockerfile копирует оба файла до `go mod download && go mod verify`.
- `internal/database` создаёт пул по `CORE_DATABASE_DSN` без установки соединения: недоступная база не мешает старту сервиса. Пул закрывается при завершении сервиса после остановки HTTP-сервера.
- Проверка `database` — реальный запрос `SELECT 1` с таймаутом 2 с через `context`; любая ошибка подключения и запроса возвращает одно обезличенное описание `PostgreSQL недоступен`. DSN, пароль, роль, хост и имя базы не попадают ни в ответ, ни в журнал.
- `health.Pending("database")` заменён реальной проверкой; `storage` остаётся `not_integrated`. Таблица готовности: `database=ok`, `storage=not_integrated` → `/readyz` 200; `database=failed`, `storage=not_integrated` → 503. `/v1/status` использует тот же набор проверок, `/healthz` отвечает 200 независимо от базы.
- Проверено на реальной PostgreSQL 18.7 из Compose, без заглушек (временный контейнер Core API в сети `familyspace_default`): при доступной базе `/readyz` — 200 `{"status":"ok","checks":[{"name":"database","state":"ok"},{"name":"storage","state":"not_integrated",...}]}`; после `docker compose stop postgres` — 503 с `database: failed`, `/healthz` — 200, процесс жив; после `docker compose start postgres` и перехода в `healthy` — снова 200 без перезапуска Core API.
- Отдельно проверены: запуск без `CORE_DATABASE_DSN` — exit 1 и сообщение с именем параметра; неверный пароль — сервис работает, `/readyz` 503 `database: failed`; остановка по SIGTERM — exit 0 и запись об остановке; в журнале нет пароля, `postgres://` и DSN; `/v1/status` не содержит строк подключения.
- Проверки задачи: `go test ./...`, `go vet ./...`, `go mod verify`, `gofmt -l .`, `docker build` Core API, `docker compose config --quiet`, `openspec validate --all --strict`, `git diff --check` — пройдены. Инфраструктура после проверок восстановлена: `postgres` и `storage` — `healthy`, `storage-init` — `exited (0)`, тома сохранены.

### Задача 4.2 — миграции и Compose (принята владельцем 2026-11-19)

- `core migrate` реализован на `github.com/pressly/goose/v3 v3.30.1` как библиотеке; второй стек доступа к данным не появился — используется тот же `pgx/v5` через `pgx/v5/stdlib`. Миграции читаются через `os.DirFS`, в runtime-образе — из `/app/migrations`; путь по умолчанию не зависит от рабочего каталога, переопределяется `--dir`.
- Пустой каталог миграций проверен фактически: `Provider` версии `v3.30.1` завершается ошибкой `no migrations found` (exit 1; CLI сообщает «в каталоге миграций … нет файлов») и служебную таблицу не создаёт — в пустой базе после такой попытки таблиц нет. Поэтому добавлена служебная baseline-миграция `00001_baseline.sql` с единственным `SELECT 1`: доменных таблиц она не создаёт, но фиксирует версию 1 в стандартной `goose_db_version`. Повторный запуск возвращает `applied: 0`.
- Блокировка включена явно через `goose.WithSessionLocker`: PostgreSQL advisory lock с идентификатором `lock.DefaultLockID` удерживается на всей критической секции применения. Собственная реализация `SessionLocker` (эквивалент `lock.NewPostgresSessionLocker`) выбрана ради точного `--lock-timeout` (по умолчанию 30 с, положительное значение валидируется) и отделения таймаута блокировки от отказа соединения. Блокировка снимается при завершении; при обрыве соединения PostgreSQL освобождает её сам.
- Ошибки миграций не раскрывают DSN и учётные данные: журнал называет только версию и имя файла миграции (`миграция 1 (00001_fail.sql)`), для отказа подключения — `PostgreSQL недоступен`, прочие причины сводятся к `миграции не применены`.
- Dockerfile сохраняет multi-stage, закреплённые digest, distroless nonroot, `CGO_ENABLED=0` и build args версии и коммита; `go.mod` и `go.sum` копируются до `go mod download && go mod verify`; каталог миграций включается в финальный образ.
- `compose.yaml` содержит один образ `familyspace-core:local` для `migrate-core` и `core-api`, DSN собирается из `CORE_DB_PASSWORD`. `migrate-core` — one-shot (`restart: "no"`), зависит от `postgres: service_healthy`, не публикует порты. `core-api` зависит от `migrate-core: service_completed_successfully`, имеет `stop_grace_period: 15s` и healthcheck `core healthcheck --url http://127.0.0.1:8080/readyz` в exec-form; порт 8080 на хост не публикуется.
- Проверено на реальной PostgreSQL 18.7 в изолированных временных базах (созданы и удалены после проверок): первый запуск — exit 0, `applied: 1`, создана только `goose_db_version` (версии 0 и 1, доменных таблиц нет); повторный — exit 0, `applied: 0`, состав таблицы версий не изменился. Конкурентный запуск двух процессов на медленной миграции: первый применил версию 1, второй после ожидания блокировки применил 0; вставка в тестовую таблицу осталась одна, версия 1 записана один раз. Удержанная блокировка: второй процесс с `--lock-timeout 1s` завершился exit 1 через ~1 с с безопасным сообщением, первый завершился exit 0; повторный запуск после освобождения — exit 0, `applied: 0`. Неуспешная миграция — exit 1 с названием версии и файла, изменения откатились, в `goose_db_version` осталась только версия 0.
- Compose подтверждён фактическими событиями: `postgres` healthy → `migrate-core` started/finished с exit 0 → `core-api` started, затем Docker health `healthy`. При падении миграции `docker compose up` завершился ошибкой, `migrate-core` — exit 1, `core-api` остался в состоянии `created` и не стартовал.
- Readiness после запуска Compose: `/healthz` 200; `/readyz` и `/v1/status` 200, `database: ok`, `storage: not_integrated`; Docker health `healthy`. После `docker compose stop postgres`: `/healthz` 200, `/readyz` и `/v1/status` 503 `degraded` с `database: failed`, контейнер `running`, `restarts=0`, Docker health `unhealthy`. После `docker compose start postgres` и перехода в `healthy`: 200 и Docker health `healthy` без перезапуска Core API (`StartedAt` не изменился).
- Остановка по SIGTERM — exit 0 с записью об остановке. В журналах `core-api` и `migrate-core` нет пароля, `postgres://` и `CORE_DATABASE_DSN=`; в HTTP-ответах нет строк подключения. `storage-init --check` подтвердил доступность бакета; тома `familyspace_pgdata` и `familyspace_storagedata` сохранены.
- Проверки: `go test ./...`, `go vet ./...`, `go mod verify`, `gofmt -l .` в закреплённом `golang:1.26.11-trixie`; `docker compose config --quiet`, `openspec validate --all --strict`, `git diff --check` — пройдены. Compose передаёт build args `CORE_API_VERSION` и `CORE_API_COMMIT` в `-ldflags`: при `CORE_API_VERSION=local` и `CORE_API_COMMIT` из `git rev-parse --short HEAD` сборка через Compose вернула в `/v1/info` `{"version":"local","commit":"8085a8b"}`. Без этих переменных остаются значения по умолчанию `dev`/`unknown`; порядок запуска описан в README.
- Замечания ревью устранены: Compose передаёт фактический коммит из окружения, а design отражает проверенное поведение goose на пустом каталоге миграций. Задача 4.2 отмечена в `tasks.md` и принята владельцем 2026-11-19. На момент принятия 4.2 задачи 4.3–4.4 не были начаты; интеграционные тесты реализованы в 4.3, полный раздел README о миграциях остаётся за 4.4.

### Задача 4.3 — интеграционные тесты против реальной PostgreSQL (проверено 2026-11-20, ожидает принятия владельцем)

- Тесты отделены build tag `integration` и собраны в `backend/core/internal/integration`: `doc.go` (пакет без тестов для обычной сборки), `helpers_integration_test.go`, `migrate_integration_test.go`, `readiness_integration_test.go`, `roles_integration_test.go`. Обычный `go test ./...` интеграционные тесты не запускает и PostgreSQL не требует. Отсутствие `CORE_DATABASE_DSN` — ошибка теста с диагностикой, а не `t.Skip`.
- Изоляция данных: каждый тест создаёт уникальную схему `fs_it_<16 hex>`, проверяет её отсутствие до создания, владельца `familyspace_core` и фактический `search_path` подключения. `t.Cleanup` удаляет только эту схему через `DROP SCHEMA ... CASCADE` с экранированием `pgx.Identifier` и подтверждает отсутствие схемы после удаления. Объекты `public` (имена, виды, OID) и записи `public.goose_db_version` снимаются до и после и сравниваются. Тесты требуют роль `familyspace_core` без прав суперпользователя и базу `familyspace`: при другом подключении тест падает.
- Миграции: используется production-каталог `backend/core/migrations` и существующий `internal/migrate.Run` (goose, advisory lock), а не альтернативная реализация. Первый запуск: до миграции `goose_db_version` в тестовой схеме отсутствует; после — только служебная таблица `goose_db_version` и записи `version=0 applied=true`, `version=1 applied=true`; `public` не изменён. Повторный запуск: `applied: 0`, записи таблицы версий (id, version, is_applied, tstamp) полностью совпадают с состоянием до запуска. Конкурентный запуск двух независимых `Run` на временной миграции с `pg_sleep(1)`: интервалы выполнения пересекались 1,02 с, создана ровно одна запись маркера и ровно одна запись версии 1. Ошибочная временная миграция: возвращена `ErrMigrationFailed` с названием миграции 1 и файла, DDL откатился, в `goose_db_version` осталась только версия 0; DSN и пароль в ошибке и журнале отсутствуют.
- Readiness: на всё тестовое время создаются один `database.DB` и один `httpapi.NewHandler`, HTTP-вызовы идут через `httptest.NewServer`, а `pgxpool` направлен через прозрачный TCP-прокси в тестовом процессе. Прокси передаёт байты настоящей PostgreSQL и не формирует SQL-ответов; при паузе активные соединения разрываются, новые принимаются и сразу закрываются. Измеренные переходы на одном экземпляре: 503 `degraded` (`database: failed`, `storage: not_integrated`) через 1,6 мс → 200 `ok` (`database: ok`) через 5,5 мс после восстановления → 503 через 0,34 мс. `/v1/status` повторяет 503/200 и те же состояния; `/healthz` во всех трёх состояниях 200; после восстановления отдельный SQL-запрос через прокси вернул `current_database()=familyspace`. В телах ответов и журнале нет DSN и пароля.
- Права PostgreSQL: роль `familyspace_core` подключается к `familyspace`, `SELECT 1` возвращает 1, `current_database()` — `familyspace`. Подключение к `familyspace_chat` отклонено PostgreSQL с SQLSTATE 42501 и сообщением `permission denied for database "familyspace_chat"`; у роли `PUBLIC` нет `CONNECT` на базу Chat. Имя целевой базы подменяется разбором URL, а не конкатенацией.
- Запуск без Go на хосте: в `compose.yaml` добавлен test-only сервис `core-integration-test` в профиле `test` на закреплённом `golang:1.26.11-trixie`, монтирует `backend/core:/src:ro`, получает существующий DSN роли Core API, ожидает `postgres: service_healthy`, не публикует порты, не получает Docker socket и не имеет `restart`. `docker compose run --rm core-integration-test` выполняет `go test -tags=integration -count=1 -timeout=3m ./...`; обычный `docker compose up` этот сервис не запускает. Отдельный тест запускается через `-run` в том же сервисе.
- Проверки: в закреплённом `golang:1.26.11-trixie` без PostgreSQL пройдены `go test ./...`, `go vet ./...`, `go mod verify`, `gofmt -l .`; `go vet -tags=integration ./...` — без замечаний. `docker compose run --rm core-integration-test` пройден дважды подряд (весь набор, 1,57–1,59 с после загрузки модулей) и с `-run` для readiness и изоляции ролей. `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check` — пройдены.
- Безопасность и состояние: после прогонов временных схем `fs_it_%` — 0; `public.goose_db_version` содержит только версии 0 и 1; `postgres` и `storage` — `healthy`, `core-api` — `healthy`, `migrate-core` и `storage-init` — `exited (0)`; тестовый контейнер удалён; тома `familyspace_pgdata` и `familyspace_storagedata` на месте; новых опубликованных портов нет; вывод тестов и журналы сервисов не содержат пароля и `postgres://`. Задача в `tasks.md` не отмечена и в 13/37 не входит до принятия владельцем.

### Инфраструктура и хранилище (проверено 2026-11-19)

- PostgreSQL 18.7 и SeaweedFS 4.54 работают в Compose и находятся в состоянии `healthy`; `storage-init --check` и `--check-anonymous` подтверждают доступность бакета и запрет анонимного доступа.
- Дефект подстановки S3-ключей в `s3.json` устранён: `deploy/storage/render-s3-config.sh` экранирует `"`, `\`, `&`, переводы строк, табуляцию и управляющие символы. Регрессионный тест `deploy/storage/render-s3-config-test.sh` проходит в образе хранилища; приёмочная проверка с ключами `k"e\y&x` и `s"e\c&r` дала валидный JSON с точными значениями, стек после пересоздания `storage` остаётся `healthy`.

### Контракт готовности (согласован 2026-11-19, ADR 0006)

- 200 на `/readyz` возможен только при наличии хотя бы одной интегрированной и пройденной проверки; `not_integrated` не считается успехом и всегда виден в ответе.
- Этап 3 — 503; после задачи 4.1 — 200 только при доступной PostgreSQL; этап 5 — 200 только при доступных PostgreSQL и бакете. Итоговый контракт требует обе зависимости.
- Решение зафиксировано в `docs/adr/0006-staged-readiness-contract.md`, спецификации `core-api` и задачах 4.1, 4.2, 5.2.

## Не подтверждено

- Задача 4.3 реализована и проверена, но не принята владельцем: checkbox в `tasks.md` не отмечен, в 13/37 она не входит.
- Проверка хранилища с реальной зависимостью: `storage` остаётся `not_integrated` до задачи 5.2. До 5.2 хранилище не считается проверенным.
- Раздел README о миграциях и интеграционных тестах Core API — задача 4.4.
- Chat, PWA, gateway, smoke-проверки, продакшен-размещение, HTTPS, резервное копирование и мониторинг.

## Следующий шаг

**Ревью и принятие задачи 4.3 владельцем; после принятия — задача 4.4** (раздел README о миграциях и интеграционных тестах Core API).

## Правило обновления

После каждого проверенного этапа фиксировать выполненное, подтверждающие результаты, оставшиеся вопросы и следующий шаг. Не отмечать реализацию или тесты выполненными по одному лишь обсуждению, наличию документации или отмеченному checkbox.
