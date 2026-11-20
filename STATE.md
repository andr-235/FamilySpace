# FamilySpace — текущее состояние

Дата обновления: 2026-11-20.

## Статус

**bootstrap-familyspace в работе: 21/37 задач подтверждено. Этап 3, задачи 4.1–4.4 и этап 5 (задачи 5.1–5.4) приняты владельцем. Этап 5 — Core API: объектное хранилище и сводка состояния — полностью реализован, проверен и принят владельцем 2026-11-20. Задача 6.1 — каркас отдельного Go Chat — принята владельцем 2026-11-20. Задача 6.2 — база Chat, миграции и изоляция — реализована, проверена по представленному отчёту и принята владельцем 2026-11-20; прогресс — 21/37. Следующий потенциальный шаг — 6.3, только после отдельного разрешения владельца. Задача 1.4 остаётся открытой.**

## Зафиксировано

- Согласованные решения и ограничения — `PROJECT.md`.
- Продуктовые рамки — `docs/PRODUCT.md`; целевая архитектура — `docs/ARCHITECTURE.md`; этапы и ворота — `docs/ROADMAP.md`; риски и принятые обмены — `docs/TECH_DEBT.md`; правила работы — `AGENTS.md`.
- Активный change — `openspec/changes/bootstrap-familyspace`; `openspec validate --all --strict` проходит.
- ADR 0001–0005 имеют статус «предложено»; ADR 0006 «Поэтапная интеграция проверок готовности» согласован и имеет статус «принято»; индекс — `docs/adr/README.md`.
- `.env` игнорируется Git (`git check-ignore` подтверждает), в индексе его нет.
- В `tasks.md` отмечены задачи 1.1–1.3, 2.1–2.4, 3.1–3.4, 4.1–4.4, 5.1–5.4, 6.1–6.2 — 21/37. Задача 1.4 не закрыта; задачи 6.3–9.4 не начаты. Перед началом 4.1 было 11/37 задач, перед 5.1 — 15/37, перед 5.2 — 16/37, перед 5.3 — 17/37, перед приёмкой 5.4 — 18/37, перед приёмкой 6.1 — 19/37, перед приёмкой 6.2 — 20/37.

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

### Задача 4.3 — интеграционные тесты против реальной PostgreSQL (проверено 2026-11-20, принята владельцем 2026-11-20)

- Тесты отделены build tag `integration` и собраны в `backend/core/internal/integration`: `doc.go` (пакет без тестов для обычной сборки), `helpers_integration_test.go`, `migrate_integration_test.go`, `readiness_integration_test.go`, `roles_integration_test.go`. Обычный `go test ./...` интеграционные тесты не запускает и PostgreSQL не требует. Отсутствие `CORE_DATABASE_DSN` — ошибка теста с диагностикой, а не `t.Skip`.
- Изоляция данных: каждый тест создаёт уникальную схему `fs_it_<16 hex>`, проверяет её отсутствие до создания, владельца `familyspace_core` и фактический `search_path` подключения. `t.Cleanup` удаляет только эту схему через `DROP SCHEMA ... CASCADE` с экранированием `pgx.Identifier` и подтверждает отсутствие схемы после удаления. Объекты `public` (имена, виды, OID) и записи `public.goose_db_version` снимаются до и после и сравниваются. Тесты требуют роль `familyspace_core` без прав суперпользователя и базу `familyspace`: при другом подключении тест падает.
- Миграции: используется production-каталог `backend/core/migrations` и существующий `internal/migrate.Run` (goose, advisory lock), а не альтернативная реализация. Первый запуск: до миграции `goose_db_version` в тестовой схеме отсутствует; после — только служебная таблица `goose_db_version` и записи `version=0 applied=true`, `version=1 applied=true`; `public` не изменён. Повторный запуск: `applied: 0`, записи таблицы версий (id, version, is_applied, tstamp) полностью совпадают с состоянием до запуска. Конкурентный запуск двух независимых `Run` на временной миграции с `pg_sleep(1)`: интервалы выполнения пересекались 1,02 с, создана ровно одна запись маркера и ровно одна запись версии 1. Ошибочная временная миграция: возвращена `ErrMigrationFailed` с названием миграции 1 и файла, DDL откатился, в `goose_db_version` осталась только версия 0; DSN и пароль в ошибке и журнале отсутствуют.
- Readiness: на всё тестовое время создаются один `database.DB` и один `httpapi.NewHandler`, HTTP-вызовы идут через `httptest.NewServer`, а `pgxpool` направлен через прозрачный TCP-прокси в тестовом процессе. Прокси передаёт байты настоящей PostgreSQL и не формирует SQL-ответов; при паузе активные соединения разрываются, новые принимаются и сразу закрываются. Измеренные переходы на одном экземпляре: 503 `degraded` (`database: failed`, `storage: not_integrated`) через 1,6 мс → 200 `ok` (`database: ok`) через 5,5 мс после восстановления → 503 через 0,34 мс. `/v1/status` повторяет 503/200 и те же состояния; `/healthz` во всех трёх состояниях 200; после восстановления отдельный SQL-запрос через прокси вернул `current_database()=familyspace`. В телах ответов и журнале нет DSN и пароля.
- Права PostgreSQL: роль `familyspace_core` подключается к `familyspace`, `SELECT 1` возвращает 1, `current_database()` — `familyspace`. Подключение к `familyspace_chat` отклонено PostgreSQL с SQLSTATE 42501 и сообщением `permission denied for database "familyspace_chat"`; у роли `PUBLIC` нет `CONNECT` на базу Chat. Имя целевой базы подменяется разбором URL, а не конкатенацией.
- Запуск без Go на хосте: в `compose.yaml` добавлен test-only сервис `core-integration-test` в профиле `test` на закреплённом `golang:1.26.11-trixie`, монтирует `backend/core:/src:ro`, получает существующий DSN роли Core API, ожидает `postgres: service_healthy`, не публикует порты, не получает Docker socket и не имеет `restart`. `docker compose run --rm core-integration-test` выполняет `go test -tags=integration -count=1 -timeout=3m ./...`; обычный `docker compose up` этот сервис не запускает. Отдельный тест запускается через `-run` в том же сервисе.
- Проверки: в закреплённом `golang:1.26.11-trixie` без PostgreSQL пройдены `go test ./...`, `go vet ./...`, `go mod verify`, `gofmt -l .`; `go vet -tags=integration ./...` — без замечаний. `docker compose run --rm core-integration-test` пройден дважды подряд (весь набор, 1,57–1,59 с после загрузки модулей) и с `-run` для readiness и изоляции ролей. `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check` — пройдены.
- Безопасность и состояние: после прогонов временных схем `fs_it_%` — 0; `public.goose_db_version` содержит только версии 0 и 1; `postgres` и `storage` — `healthy`, `core-api` — `healthy`, `migrate-core` и `storage-init` — `exited (0)`; тестовый контейнер удалён; тома `familyspace_pgdata` и `familyspace_storagedata` на месте; новых опубликованных портов нет; вывод тестов и журналы сервисов не содержат пароля и `postgres://`. Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 14/37.

### Задача 4.4 — README о миграциях и интеграционных тестах (проверено 2026-11-20, принята владельцем 2026-11-20)

- В `README.md` добавлены подразделы «Миграции PostgreSQL», «Интеграционные тесты» и «Диагностика Core API». Раздел миграций фиксирует goose `v3.30.1` как библиотеку, `pgx/v5` и `pgx/v5/stdlib`, каталоги `backend/core/migrations` и `/app/migrations`, подкоманду `core migrate`, one-shot `migrate-core`, порядок `service_completed_successfully`, `goose_db_version`, baseline без доменных таблиц, повторный запуск без новых применений, сессионную advisory-блокировку и откат транзакционной миграции; откат для `-- +goose NO TRANSACTION` не обещан. Раздел тестов фиксирует build tag `integration`, реальную PostgreSQL 18.7 без заглушки СУБД, `CORE_DATABASE_DSN`, сервис `core-integration-test`, временные схемы `fs_it_<16 hex>`, очистку и снимки `public`, требования к роли и отказ к базе Chat. Раздел диагностики описывает семь симптомов с безопасными действиями. Обновлены ссылка из обзора Core API, абзац модульных тестов, таблица версий (добавлен goose) и формулировка «этап 4».
- Документированные команды выполнены в PowerShell на PostgreSQL `18.7 (Debian 18.7-1.pgdg13+2)`: `docker compose up -d postgres` и `ps postgres` — `healthy`; повторный `docker compose run --rm migrate-core` — `"applied":0` дважды; первое применение в изолированной временной базе — `"applied":1`, в схеме только `goose_db_version` с версиями 0 и 1, база удалена; `docker compose ps -a migrate-core` — `Exited (0)`; журнал — `"applied":0`; чтение `goose_db_version` — те же две записи; удержанная advisory-блокировка `4097083626` в целевой базе — exit 1 и безопасное сообщение о таймауте; запуск без DSN — exit 1 с именем параметра; неверный пароль — exit 1 и `PostgreSQL недоступен`; процедура временной базы с `DROP DATABASE` оставляет список баз без остатка.
- Интеграционные тесты: `docker compose run --rm core-integration-test` — весь набор `ok`, пакет `internal/integration` 1,589 с, `server_version=18.7`; один тест через `-run` — PASS. Фактические результаты внутри набора подтверждают `applied:1`/`applied:0`, откат неуспешной миграции, пересечение параллельных запусков с одной записью версии, переходы `/readyz` 503→200→503 при `/healthz` 200, `/v1/status` с теми же состояниями и отказ к `familyspace_chat` с SQLSTATE `42501`.
- Проверки Go в закреплённом `golang:1.26.11-trixie` без PostgreSQL: `go test ./...` (пакет `internal/integration` — `no test files`), `go vet ./...`, `go vet -tags=integration ./...`, `go mod verify` (`all modules verified`), `gofmt -l .` (пусто). Дополнительно пройдены `docker compose config --quiet`, `openspec validate --all --strict` (1 passed) и `git diff --check`; `git status --short` содержит только `README.md`.
- Безопасность и состояние: временных схем `fs_it_%` — 0, `public` содержит только `goose_db_version` с двумя записями; тома `familyspace_pgdata` и `familyspace_storagedata` сохранены, бакет доступен (`storage-init --check`); новых опубликованных портов нет; `postgres`, `core-api` и `storage` — `healthy`, `migrate-core` и `storage-init` — `exited (0)`. `docker compose down -v` не выполнялся, пароли и DSN в выводе команд и в README не печатались.
- Ограничения: хранилище и функциональность Chat этими тестами не покрыты (задачи 5.3 и 6.4); markdown-линтер в репозитории отсутствует, поэтому разметка README проверена только чтением; `docker compose run` заменяет команду сервиса, а журнал `run`-контейнера не попадает в `docker compose logs` — оба поведения описаны в README. Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 15/37.

### Задача 5.1 — S3-клиент и проверка бакета (проверено 2026-11-20, принята владельцем 2026-11-20)

- `backend/core/internal/storage` содержит независимый S3-клиент Core API на `github.com/aws/aws-sdk-go-v2/service/s3 v1.116.0` (SDK `v1.48.0`). `LoadConfig` читает только окружение: `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET`; все пять обязательны, endpoint/region/bucket нормализуются по краям. Ошибки называют параметр и не раскрывают значение.
- Проверка endpoint ограничена форматом: схема `http`/`https`, наличие хоста, отсутствие учётных данных, параметров запроса и фрагмента. Сеть при загрузке конфигурации и создании клиента не используется.
- `New` создаёт клиент с `BaseEndpoint` из конфигурации, `UsePathStyle=true` и контрольными суммами `RequestChecksumCalculation`/`ResponseChecksumValidation` в значении `WhenRequired` — как требует ADR 0004.
- `CheckBucket` выполняет `HeadBucket` с таймаутом `3s`; `context.Context` вызывающей стороны соблюдается, более короткий срок отменяет операцию раньше. Отказы сведены к категориям `not_found`, `access_denied`, `unavailable`, `canceled`, `timeout`; исходная ошибка сохраняется для `errors.Is`/`errors.As`, но в текст не выводится. Сообщения не содержат endpoint, ключей, URL запроса и ответа SDK.
- Секреты закрыты на уровне типа: `Config.String`, `Config.GoString` и `Config.LogValue` заменяют оба ключа на `[скрыто]`; журнал содержит endpoint, region и bucket, но не ключи.
- Модульные тесты: таблица конфигурации, включая отсутствие каждого из пяти параметров отдельно и недопустимые endpoint (без схемы, `ftp`, без хоста, с учётными данными, с параметрами, не-URL); проверка редактирования в `%v`, `%+v`, `%#v`, `%s` и `slog`; HTTP-проверки через `httptest` — единственный подписанный `HEAD` по path-style адресу, коды 404/403, транспортный отказ, отмена контекста и истечение срока.
- Клиент проверен против реального SeaweedFS 4.54 из Compose (временный прогон в сети `familyspace_default`): существующий бакет `familyspace-media` доступен, несуществующий даёт безопасное `бакет не найден` без адреса и ключей; `UsePathStyle` подтверждён. Временный проверочный файл после прогона удалён.
- PostgreSQL не затронута: `go test ./...`, `go vet ./...`, `gofmt -l .` в `golang:1.26.11-trixie` и `docker compose run --rm core-integration-test` (пакет `internal/integration`, 1,641 с) проходят; интеграционные проверки PostgreSQL не нарушены.
- Ограничение: проверка хранилища ещё не включена в готовность; `/readyz` и `/v1/status` продолжают видеть `storage: not_integrated` до задачи 5.2. Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 16/37.

### Задача 5.2 — проверка хранилища в готовности и Compose (проверено 2026-11-20, принята владельцем 2026-11-20)

- `core serve` читает `CORE_DATABASE_DSN` и пять S3-переменных через существующий `storage.LoadConfig`; при отсутствии или неверном формате процесс завершается с кодом 1 и называет параметр без значения. `storage.New` создаёт клиент один раз до старта HTTP-сервера и не выполняет сетевых вызовов: недоступный бакет не мешает запуску.
- `health.Pending("storage")` заменён проверкой `storage.CheckBucket`; `newReadinessChecker` собирает один набор для `/readyz` и `/v1/status` в порядке `database`, `storage`. Успешный результат не кэшируется: оба маршрута выполняют `HeadBucket` и `SELECT 1` при каждом запросе. Контекст HTTP-запроса передаётся в проверки, поэтому отмена клиента прекращает незавершённые операции.
- Бюджет проверки согласован: PostgreSQL — 2 с, S3 — 3 с из задачи 5.1, последовательно до 5 с. Таймаут подкоманды `healthcheck` увеличен с 3 с до 8 с, `timeout` healthcheck в Compose — с 5 с до 10 с; прежние значения обрывали бы штатный отказ зависимостей раньше сервера.
- `compose.yaml`: `core-api` получает те же пять S3-переменных с обязательной подстановкой, что и `storage-init`, и зависит от `migrate-core` и `storage-init` по `service_completed_successfully`. `storage-init` по-прежнему ждёт `storage: service_healthy`; порты не публикуются, тома и `stop_grace_period: 15s` не менялись. `migrate-core` S3-переменных не получает.
- Матрица unit-тестов на контролируемых probe-функциях: `ok/ok` → 200 `ok`; `failed/ok` → 503 `degraded`; `ok/failed` → 503 `degraded`; `failed/failed` → 503 `degraded`. Проверены порядок `database`, `storage`, отсутствие `not_integrated` в производственной сборке, отмена контекста, отсутствие S3-ключей, endpoint и DSN в JSON и журнале, а также отсутствие каждого из пяти S3-параметров в конфигурации `serve`.
- Реальная проверка A (после `docker compose up -d --build core-api`): `migrate-core` — exit 0, `storage-init` — exit 0, `core-api` — `healthy`; `/readyz` — 200 `{"database":"ok","storage":"ok"}`, `/v1/status` — 200 `ok`, `/healthz` — 200.
- Реальная проверка B (`docker compose stop storage`): `/readyz` — 503 `degraded`, `database: ok`, `storage: failed`; `/v1/status` — 503 `degraded` с теми же состояниями; `/healthz` — 200. Контейнер продолжил работу, `id` и `StartedAt` не изменились, `restarts=0`; Docker health перешёл в `unhealthy` примерно через 73 с (12 повторов).
- Реальная проверка C (`docker compose start storage`): после `healthy` хранилища `/readyz` и `/v1/status` — 200 `ok`, `storage: ok`, Docker health вернулся в `healthy`; Core API не перезапускался, бакет и тома сохранены.
- Реальная проверка D (остановка PostgreSQL): `/readyz` и `/v1/status` — 503, `database: failed`, `storage: ok`, `/healthz` — 200; после запуска PostgreSQL — снова 200 без перезапуска Core API.
- Реальная проверка E: временный контейнер Core API с уникальным несуществующим бакетом (рабочий `.env` не менялся) дал `/readyz` и `/v1/status` 503 с `storage: failed` и безопасным `бакет не найден`, `/healthz` — 200; `storage-init --check` для этого имени завершился с кодом 1, то есть бакет не создан. Временный контейнер удалён.
- Реальная проверка F: `docker compose ps` показывает только внутренние порты, `docker compose port core-api 8080`, `postgres 5432` и `storage 8333` не возвращают публикацию. Gateway не реализован, внешний `/api/readyz` не проверялся и недоступность снаружи утверждается только для отсутствия опубликованных портов.
- Сохранность данных: тома `familyspace_pgdata` и `familyspace_storagedata` на месте; `goose_db_version` содержит только версии 0 и 1; временных схем `fs_it_*` — 0; `storage-init --check` и `--check-anonymous` — exit 0; `core-api` — тот же контейнер, `restarts=0`.
- Проверки 5.2: `go test ./...`, `go vet ./...`, `go vet -tags=integration ./...`, `go mod verify`, `gofmt -l .` (пусто), `go test -race ./...`, `docker compose run --rm core-integration-test` (пакет `internal/integration`, 1,587 с), `docker compose config --quiet`, `openspec validate --all --strict`, `git diff --check` — пройдены. Образ `familyspace-core:local` пересобран и проверен именно в задаче 5.2.
- Ограничения и риски: README пока описывает этап 4 и `storage: not_integrated` — обновление входит в задачу 5.4; контрактные операции хранилища через SDK (put/get/head/delete) не входят в 5.2 и остаются за 5.3; Docker замечает отказ хранилища через 12 повторов, поэтому `unhealthy` появляется не мгновенно, но процесс не перезапускается. Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 17/37.

### Задача 5.3 — интеграционные тесты S3 (принята владельцем 2026-11-20)

- Интеграционные тесты находятся в `backend/core/internal/integration` под build tag `integration`: `storage_helpers_integration_test.go` (клиент, ключи, очистка, анонимные запросы, проверка секретов) и `storage_integration_test.go` (жизненный цикл объекта, изоляция очистки, отсутствующий бакет). Используются AWS SDK и настоящий SeaweedFS 4.54 из Compose; mock, fake и in-memory S3 отсутствуют.
- `TestStorageObjectLifecycle` проходит полный цикл: объект отсутствует (`HeadObject` → 404) → `PutObject` → `HeadObject` (размер и метаданные) → `GetObject` (побайтовое совпадение содержимого) → `DeleteObject` → `HeadObject` → 404.
- Безопасность: неподписанные GET собственного объекта и LIST приватного бакета (`list-type=2`) отклоняются с 401/403; тело объекта и ключ анонимным клиентам не раскрываются. Ключи уникальны — `fs_it/object-<16 hex>` из криптографического источника; `t.Cleanup` удаляет только собственный объект, отдельный тест подтверждает, что соседний объект не затрагивается; массового удаления объектов и удаления бакета нет. Отсутствие любого обязательного `S3_*` даёт FAIL, а не SKIP; сообщение называет параметр и не раскрывает его значение.
- `TestMissingBucketReadiness`: отдельный экземпляр Core API на `httptest` с реальными `database.Open` и `health.NewChecker` и несуществующим именем бакета `familyspace-missing-<random>`. `HeadBucket` возвращает `storage.Error` категории `not_found`; `/readyz` и `/v1/status` — 503 `degraded` (`database: ok`, `storage: failed`), `/healthz` — 200. Повторная проверка подтверждает, что бакет не создан; в HTTP-ответах и журнале нет DSN, endpoint и секретных ключей; рабочий `.env` и production-контейнер не менялись.
- `compose.yaml`: `core-integration-test` получает пять `S3_*` с обязательной подстановкой и `GOFLAGS=-mod=readonly`, зависит от `postgres: service_healthy` и `storage-init: service_completed_successfully`; публикации портов нет, Docker-сокет не монтируется, каталог модуля смонтирован read-only. Production-образ Core API не изменён.
- Результаты проверок при реализации и приёмке — PASS: `gofmt -l .`, `go mod verify`, `go vet ./...`, `go vet -tags=integration ./...`, `go test ./...`, `go test -race ./...`, `docker compose run --rm core-integration-test` (два последовательных полных прогона при реализации и один при приёмке), адресные прогоны S3-тестов, `docker compose config --quiet`, `storage-init --check` и `--check-anonymous`, `openspec validate --all --strict`, `git diff --check`. Принудительно пустые `S3_SECRET_KEY` и `S3_ENDPOINT` дали ожидаемый FAIL с безопасным сообщением.
- Сохранность данных: тома `familyspace_pgdata` и `familyspace_storagedata` на месте; `goose_db_version` — 2 строки, версии 0 и 1; схем `fs_it_*` — 0; после прогонов под префиксом `fs_it/` объектов не осталось (проверка списком при приёмке); `core-api` — тот же контейнер, `restarts=0`, `healthy`.
- Ограничения: параллельные нагрузочные прогоны против одного бакета отдельно не проверялись; приёмку 5.3 это не блокирует. Исторический тест готовности 4.3 с `health.Pending("storage")` намеренно не изменён как контракт своего этапа; README обновляется в 5.4. Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 18/37.

### Задача 5.4 — документация S3 и проверка смены конфигурации (принята владельцем 2026-11-20)

**Документация**

- Все пять обязательных S3-переменных (`S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET`) описаны в README с назначением; там же — передача через Compose в `core-api`, `storage-init` и `core-integration-test` и отсутствие S3-переменных у `migrate-core`.
- Объяснено назначение `.env` (локальный источник значений, не коммитится) и `.env.example` (шаблон с демонстрационными значениями `local-only`, не переиспользуется в других средах); реальные секреты не попадают в Git, журналы и клиентскую сборку.
- Описано применение изменённой конфигурации без пересборки образа: изменение `.env` не меняет окружение запущенного контейнера, новые значения применяются его пересозданием, например `docker compose up -d --no-deps --no-build --force-recreate core-api`; параметры читаются процессом при старте.
- Устаревшие сведения о `storage: not_integrated` исправлены: README описывает фактический контракт этапа 5, а поэтапная история этапов 3–4 и ADR 0006 сохранены и явно отделены от текущего состояния.
- Документирован текущий readiness-контракт: `SELECT 1` с ограничением 2 с для базы, `HeadBucket` с ограничением 3 с для хранилища, общий набор `/readyz` и `/v1/status`, независимый `/healthz`, последовательный порядок `database` → `storage`, матрица `ok/ok → 200`, остальные сочетания → 503, безопасные причины отказа без endpoint, ключей и DSN.
- Описаны диагностика хранилища и отсутствующего бакета, различия `storage-init`, `--check`, `--check-anonymous` и `core-integration-test`, сценарии S3 в интеграционных тестах, процедура смены S3-провайдера из семи шагов и контракт клиента AWS SDK (`BaseEndpoint`, `UsePathStyle=true`, контрольные суммы `WhenRequired`).
- Уточнено, что смена `S3_BUCKET` не переименовывает и не переносит существующие объекты; перенос между провайдерами — отдельная процедура с резервным копированием, в репозитории не выполнялась.

**Реальная проверка**

- Исходная конфигурация: `/readyz` и `/v1/status` — 200, `database: ok`, `storage: ok`; `/healthz` — 200; `postgres`, `storage`, `core-api` — `healthy`; тома `familyspace_pgdata` и `familyspace_storagedata` на месте; объектов `fs_it/` нет.
- `.env` сохранён вне репозитория с ограниченным доступом, исходный SHA-256 зафиксирован. Изменена только строка `S3_BUCKET` — на уникальное `familyspace-missing-9f69e9b65cb0`; до изменения `storage-init --check` с этим именем дал exit 1 «бакет не найден», то есть бакет отсутствовал и не создавался.
- Пересоздан только `core-api`: `docker compose up -d --no-deps --no-build --force-recreate core-api`.
- При отсутствующем бакете: `/readyz` — 503 `degraded`, `database: ok`, `storage: failed`, причина `бакет не найден`; `/v1/status` — 503 `degraded` с теми же состояниями; `/healthz` — 200. Docker health перешёл в `unhealthy`, контейнер остался `running`, `restarts=0`; процесс продолжил работать.
- После восстановления `.env` и пересоздания тем же способом без сборки: `/readyz` и `/v1/status` — 200 `ok`, `/healthz` — 200, Docker health вернулся в `healthy`.
- В журнале нет секретного ключа, endpoint и имени отсутствующего бакета (проверка подстрокой, значения не выводились).

**Доказательство отсутствия пересборки**

Один и тот же образ использовался до теста, во время деградации и после восстановления:

```text
sha256:f22db503cc44bfedf2a3f59378e97accbf069c891206c9c25106d04ca4423c82
```

Применялись только новые переменные окружения; `--no-build` в команде пересоздания.

**Безопасность и сохранность данных**

- `.env` восстановлен байт-в-байт: SHA-256 совпал с исходным, временная копия удалена после сверки.
- Рабочие тома PostgreSQL и SeaweedFS сохранены; `goose_db_version` не изменена — версии 0 и 1.
- Временные схемы `fs_it_*` и тестовые объекты не остались: схем — 0, объектов под `fs_it/` — 0.
- Исходные контейнеры PostgreSQL и SeaweedFS не пересоздавались: те же ID и `StartedAt`, `storage-init` не перезапускался.
- Отсутствующий бакет не создан: повторный `storage-init --check` с тестовым именем после восстановления снова дал exit 1 «бакет не найден»; для рабочего бакета `--check` и `--check-anonymous` — exit 0.
- Секреты не раскрыты: значения переменных и endpoint не выводились. `docker compose down -v` не выполнялся.

**Выполненные проверки**

Результаты получены при реализации и приёмке 5.4; при документальной фиксации они не перезапускались.

- PASS — полный `core-integration-test`: `docker compose run --rm core-integration-test` — exit 0.
- PASS — ручной запуск Core API с S3-конфигурацией: `/readyz` и `/v1/status` 200 с `storage: ok`.
- PASS — `storage-init --check` (рабочий бакет) — exit 0.
- PASS — `storage-init --check-anonymous` — exit 0.
- PASS — `docker compose config --quiet`.
- PASS — `openspec validate --all --strict`.
- PASS — `git diff --check`.
- PASS — проверка отсутствия секретов: в журнале и ответах нет секретного ключа, endpoint и DSN.
- SKIP — повторные `gofmt`, `go vet`, `go test`, `go test -race`: код в 5.4 не изменялся.

**Ограничения**

- Проверена смена имени бакета на том же SeaweedFS; совместимость с другим провайдером документирована, но фактически не проверена, миграция объектов не выполнялась.
- Отдельного markdown-линтера в репозитории нет — README проверен чтением и выполнением команд.

Задача отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 19/37.

### Этап 5 — Core API: объектное хранилище и сводка состояния (принят владельцем 2026-11-20)

| Задача | Состояние |
| --- | --- |
| 5.1 — S3-клиент и HeadBucket | Принята |
| 5.2 — интеграция readiness | Принята |
| 5.3 — интеграционные тесты S3 | Принята |
| 5.4 — документация и смена конфигурации | Принята |

Итог этапа:

- Core API работает с PostgreSQL и S3-совместимым SeaweedFS.
- Готовность зависит от доступности обеих зависимостей.
- S3-объекты проверены интеграционными тестами.
- Конфигурация S3 документирована и проверена.
- Этап полностью закрыт по утверждённым критериям OpenSpec.

Пользовательские загрузки медиа и функциональность социальной сети этим этапом не реализованы.

### Задача 6.1 — каркас Go Chat (принята владельцем 2026-11-20)

- `backend/chat` — независимый Go-модуль `github.com/andr-235/familyspace/chat` с `go 1.26.11`, без `replace`, внешних зависимостей и импортов `backend/core`. Точка входа — `cmd/chat`, пакеты — `internal/config`, `internal/health`, `internal/httpapi`, `internal/server`. Общего пакета `internal/shared` и общей библиотеки между сервисами не появилось.
- Конфигурация: единственный обязательный параметр — `CHAT_DATABASE_DSN` (собственная база `familyspace_chat`). Значение читается и проверяется без подключения: схема `postgres`/`postgresql`, наличие хоста и имени базы. Ошибки называют параметр и не содержат DSN, пароль или хост. `CORE_DATABASE_DSN` конфигурация Chat не читает. Некорректная конфигурация — fail-fast с кодом 1. База `familyspace_chat` и роль `familyspace_chat` созданы на инфраструктурном этапе (задача 2.1); на момент 6.1 Chat к ним не был подключён, соединение и пул появились в 6.2.
- HTTP на `net/http`, фиксированный внутренний порт `:8080`: `GET /healthz` — 200 без обращения к зависимостям; `GET /readyz` — 503 `degraded` с `database: not_integrated`; `GET /v1/status` — тот же набор проверок и тот же 503; `GET /v1/info` — 200 `{"service":"chat","version":"dev","commit":"unknown"}`, версия и коммит передаются через `-ldflags`. `not_integrated` не считается успехом, поэтому ложной готовности нет.
- Маршруты обслуживаются без внешнего префикса: `GET /chat/v1/info`, `GET /api/v1/info` и `/unknown` дают JSON 404 `{"code":"not_found","message":"маршрут не найден"}`; `POST /v1/info` и `PUT /healthz` — JSON 405 `method_not_allowed` с `Allow: GET`. Внутри сервиса `/chat/v1/info` не реализован: удаление префикса остаётся за gateway.
- Журналирование — `log/slog` с JSON в stdout: request-id, метод, путь, код, длительность. Входящий `X-Request-ID` принимается только из безопасного набора символов и ограниченной длины, иначе выпускается новый; идентификатор возвращается в ответе. Стартовая запись содержит имя сервиса, версию, коммит, адрес и только имена параметров. DSN, пароль и содержимое запросов в журнал не попадают — проверено тестами и ручным прогоном.
- Завершение: SIGTERM и SIGINT обрабатываются через `signal.NotifyContext`, `http.Server.Shutdown` ограничен 10 с, активный запрос получает ответ, процесс завершается с кодом 0. Отдельный тест подтверждает соблюдение таймаута без зависания.
- Проверки 2026-11-20 — PASS: в `backend/chat` `gofmt -l .` (пусто), `go vet ./...`, `go test -count=1 ./...`, `go mod verify` (`all modules verified`), `go build ./cmd/chat` во временный каталог вне репозитория; в закреплённом `golang:1.26.11-trixie` — `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`. Пакеты `cmd/chat`, `internal/config`, `internal/health`, `internal/httpapi`, `internal/server` проходят без PostgreSQL. Проверки повторены при приёмке.
- Ручной прогон Linux-контейнера при реализации (при приёмке не повторялся): без `CHAT_DATABASE_DSN` при заданном `CORE_DATABASE_DSN` — exit 1 и сообщение с именем `CHAT_DATABASE_DSN`; с валидным DSN сервер стартует при недоступной PostgreSQL. Фактические коды: `/healthz` 200, `/readyz` 503, `/v1/status` 503 с `database: not_integrated`, `/v1/info` 200, `/chat/v1/info` 404, `POST /v1/info` 405 с `Allow: GET`. `docker stop` доставил SIGTERM в PID 1 — exit 0 с записями «получен сигнал остановки», «HTTP-сервер остановлен», «сервис остановлен». В журнале нет пароля, `postgres://` и `CHAT_DATABASE_DSN=`.
- Регрессии: код `backend/core` не изменён; при приёмке PASS `go test -count=1 ./...` и `go vet ./...` в `backend/core`; PASS `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check`.
- Ограничения на момент 6.1: Chat не был подключён к Compose, Dockerfile и миграций не было; база `familyspace_chat` и роль `familyspace_chat` существовали с этапа 2.1, но Chat их не использовал, реальная проверка PostgreSQL не выполнялась. Подключение и миграции реализованы в 6.2; Dockerfile, постоянный сервис и интеграционные тесты остаются за 6.3–6.4, gateway не настроен.
- Задача 6.1 отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 20/37.

### Задача 6.2 — база Chat и миграции (принята владельцем 2026-11-20)

- `backend/chat/internal/database`: собственный пул `github.com/jackc/pgx/v5/pgxpool` версии `v5.13.0` создаётся по `CHAT_DATABASE_DSN` без установки соединения и закрывается после остановки HTTP-сервера. Проверка готовности выполняет `SELECT 1` с ограничением 2 с; любой отказ сводится к `PostgreSQL недоступен` без DSN, роли, хоста, имени базы и SQL-диагностики. Некорректная строка подключения — fail-fast; `CORE_DATABASE_DSN` не читается и не используется.
- Readiness: `health.Pending("database")` заменён реальной проверкой; `/readyz` и `/v1/status` используют один `Checker`, `/healthz` не зависит от базы. Подтверждено: доступная база — 200 `ok`; недоступная база или неверный пароль — 503 `degraded` с `database: failed`; после восстановления — снова 200 без перезапуска процесса. Состояние `not_integrated` в рабочих ответах Chat больше не появляется.
- Миграции: `backend/chat/internal/migrate` на `github.com/pressly/goose/v3 v3.30.1` как библиотеке; каталог `backend/chat/migrations` читается через `os.DirFS`, `--dir` по умолчанию `/app/migrations`, `--lock-timeout` по умолчанию 30 с и принимается только положительным. Сессионная advisory-блокировка goose с идентификатором `4097083626` удерживается на всей критической секции и освобождается при завершении. Ошибки называют версию и файл миграции, но не DSN, пароль или адрес. Baseline `00001_baseline.sql` содержит `SELECT 1` и доменных таблиц не создаёт.
- CLI: подкоманды `chat serve` и `chat migrate`; `serve` миграции не применяет. Временный `migrate-chat` в Compose работает с ролью и базой `familyspace_chat`, собирает DSN из `CHAT_DB_PASSWORD`, ждёт `postgres: service_healthy`, не публикует порты, `restart: "no"`. До 6.3 используется временная схема: закреплённый Go-образ и read-only монтирование `backend/chat`, профиль `chat-migrate`; запуск — `docker compose run --rm migrate-chat`. Постоянного runtime-образа и сервиса `chat` нет: это 6.3.
- Проверки Go — PASS: `gofmt -l .` (пусто), `go vet ./...`, `go test -count=1 ./...`, `go mod verify`, `go build ./cmd/chat`; в закреплённом `golang:1.26.11-trixie` — `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`. Модульные тесты не требуют PostgreSQL.
- Реальные проверки на PostgreSQL 18.7 из Compose (временные базы `fs_chat_it_*` с владельцем `familyspace_chat`, удалены после проверок; mock, fake и SQLite не использовались):
  - A. Первый запуск на пустой базе — exit 0, `applied: 1`, создана только `goose_db_version` с версиями 0 и 1, доменных таблиц 0.
  - B. Повторный запуск — exit 0, `applied: 0`, история (`id`, `version_id`, `is_applied`, `tstamp`) полностью совпала с состоянием до запуска.
  - C. Два одновременных процесса на одной базе — оба exit 0, один `applied: 1`, второй `applied: 0`, таблица-маркер создана один раз, версия 1 записана один раз. Удержанная advisory-блокировка: `--lock-timeout 1s` — exit 1 через ~1,3 с с безопасным сообщением; после освобождения блокировки — exit 0 и `applied: 1`.
  - D. Временная миграция с намеренной ошибкой — exit 1, сообщение `миграция 1 (00001_fail.sql)` без пароля и `postgres://`; созданная в транзакции таблица отсутствует, в `goose_db_version` осталась только версия 0.
  - E. Изоляция: роль `familyspace_chat` подключается к `familyspace_chat` (exit 0); к `familyspace` — `FATAL: permission denied for database`, exit 2; роль `familyspace_core` к `familyspace_chat` — такой же отказ, exit 2.
  - F. Временный Chat с доступом к собственной базе: `/healthz` 200; `/readyz` и `/v1/status` 200 с `database: ok`; после запрета подключений к тестовой базе — 503 с `database: failed` при `/healthz` 200; после восстановления — 200 без перезапуска (тот же `StartedAt`); SIGTERM — exit 0 с записями об остановке. В журнале нет пароля и `postgres://`.
- Сценарии A–F — исторические доказательства реализации 2026-11-20; при приёмке они не повторялись.
- `docker compose run --rm migrate-chat` при реализации — exit 0, в рабочей `familyspace_chat` применена baseline (`applied: 1`), создана только `goose_db_version` с версиями 0 и 1; история миграций `familyspace` не изменилась.
- Приёмка 2026-11-20 — PASS: `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go mod verify` и `go test -race -count=1 ./...` в закреплённом `golang:1.26.11-trixie`; `go vet ./...` и `go test -count=1 ./...` в `backend/core`; `docker compose config --quiet` и `docker compose --profile chat-migrate config --quiet`; `openspec validate --all --strict`; `git diff --check`. Контрольный повтор `docker compose run --rm migrate-chat` — exit 0, `applied: 0`, история `familyspace` не изменилась, в `familyspace_chat` остаётся только `goose_db_version` с версиями 0 и 1.
- Регрессии: PASS `go test -count=1 ./...` и `go vet ./...` в `backend/core`; PASS `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check`.
- Сохранность: `postgres`, `storage`, `core-api` — `healthy`, `restarts=0`, `StartedAt` не изменился; тома `familyspace_pgdata` и `familyspace_storagedata` на месте; healthcheck Core API — exit 0; временных баз `fs_chat_it_*` и `fs_it_*` — 0; `docker compose down -v` не выполнялся.
- Ограничения: `migrate-chat` — временная схема без runtime-образа и постоянного сервиса (6.3); полного интеграционного набора и документации Chat нет (6.4); gateway не настроен (этап 8); доменных таблиц и функций переписки нет. Рабочая `familyspace_chat` содержит только служебную `goose_db_version`.
- Задача 6.2 отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 21/37.

### Инфраструктура и хранилище (проверено 2026-11-19)

- PostgreSQL 18.7 и SeaweedFS 4.54 работают в Compose и находятся в состоянии `healthy`; `storage-init --check` и `--check-anonymous` подтверждают доступность бакета и запрет анонимного доступа.
- Дефект подстановки S3-ключей в `s3.json` устранён: `deploy/storage/render-s3-config.sh` экранирует `"`, `\`, `&`, переводы строк, табуляцию и управляющие символы. Регрессионный тест `deploy/storage/render-s3-config-test.sh` проходит в образе хранилища; приёмочная проверка с ключами `k"e\y&x` и `s"e\c&r` дала валидный JSON с точными значениями, стек после пересоздания `storage` остаётся `healthy`.

### Контракт готовности (согласован 2026-11-19, ADR 0006)

- 200 на `/readyz` возможен только при наличии хотя бы одной интегрированной и пройденной проверки; `not_integrated` не считается успехом и всегда виден в ответе.
- Этап 3 — 503; после задачи 4.1 — 200 только при доступной PostgreSQL; этап 5 — 200 только при доступных PostgreSQL и бакете. Итоговый контракт требует обе зависимости.
- Решение зафиксировано в `docs/adr/0006-staged-readiness-contract.md`, спецификации `core-api` и задачах 4.1, 4.2, 5.2.

## Не подтверждено

- Другие S3-провайдеры фактически не тестировались; миграция объектов между провайдерами не выполнялась.
- Chat: задача 6.2 принята; полноценный Dockerfile, постоянный сервис `chat` в Compose, gateway-маршрут, интеграционные тесты и README Chat не реализованы (6.3–6.4, этап 8).
- PWA, gateway, smoke-проверки полного стека и production-развёртывание не подтверждены.

## Следующий шаг

**Задача 6.2 принята владельцем 2026-11-20. Следующий потенциальный шаг — задача 6.3 (Dockerfile Chat и постоянный сервис в Compose); начало требует отдельного разрешения владельца. Задача 6.3 не начата.**

Задача 1.4 остаётся открытой.

## Правило обновления

После каждого проверенного этапа фиксировать выполненное, подтверждающие результаты, оставшиеся вопросы и следующий шаг. Не отмечать реализацию или тесты выполненными по одному лишь обсуждению, наличию документации или отмеченному checkbox.
