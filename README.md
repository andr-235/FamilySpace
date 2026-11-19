# FamilySpace

Закрытая семейная социальная сеть для двух пользователей с возможностью расширения.

**Текущий этап: bootstrap-familyspace.** Каркас репозитория и документация подготовлены; инфраструктура и сервисы добавляются по этапам. Подтверждённое состояние и результаты проверок фиксируются в [STATE.md](STATE.md).

## Требования и первичная настройка

Для локального запуска нужны только Docker Desktop и Git. Go, Node и СУБД на хост-машине не устанавливаются: сборка, тесты и запуск выполняются внутри контейнеров.

- Windows 10/11 с включённым WSL 2 (поддерживаемая среда);
- Docker Desktop с Docker Compose v2 — проверить командой `docker compose version`;
- Git для получения репозитория.

### Первичная настройка

1. Скопировать шаблон окружения в `.env` (PowerShell):

   ```powershell
   Copy-Item .env.example .env
   ```

2. Запустить стек из корня репозитория и проверить состояние контейнеров. Версия и коммит образа передаются из Git:

   ```powershell
   $env:CORE_API_VERSION = "local"
   $env:CORE_API_COMMIT = (git rev-parse --short HEAD)
   docker compose up --build -d
   docker compose ps -a
   ```

   Все сервисы должны быть `running`; контейнеры с healthcheck — `healthy`, one-shot `migrate-core` и `storage-init` — `exited (0)`. Без переменных `CORE_API_VERSION` и `CORE_API_COMMIT` образ собирается со значениями по умолчанию `dev` и `unknown`.

3. Открыть приложение: <http://127.0.0.1:8080> (адрес начнёт отвечать после подключения gateway на этапе полного стека).

Значения в `.env.example` — демонстрационные (`local-only`). Они предназначены только для локального Docker Compose и не должны переиспользоваться в других средах.

### Остановка

```powershell
docker compose down
```

Именованные тома с данными сохраняются: повторный запуск не требует повторной инициализации схемы и хранилища.

### Запуск без `.env`

Обязательные переменные объявлены в Compose как `${VAR:?сообщение}`, поэтому запуск без `.env` завершается ошибкой, которая называет отсутствующую переменную. Решение — создать файл командой `Copy-Item .env.example .env`.

## Инфраструктура

PostgreSQL и S3-совместимое хранилище портов на хост не публикуют. Все команды ниже выполняются из корня репозитория и работают только через сеть Compose.

### PostgreSQL

Подключение суперпользователем к базе Core API:

```powershell
docker compose exec postgres psql --username postgres --dbname familyspace
```

Проверка изоляции: роль Core API не должна подключаться к базе Chat (и наоборот).

```powershell
docker compose exec postgres psql --username familyspace_core --dbname familyspace_chat
# ожидается: FATAL: permission denied for database "familyspace_chat"

docker compose exec postgres psql --username familyspace_chat --dbname familyspace
# ожидается: FATAL: permission denied for database "familyspace"
```

### Хранилище

Проверка доступности бакета (без создания):

```powershell
docker compose run --rm storage-init --check
```

Проверка того, что анонимный доступ к бакету запрещён:

```powershell
docker compose run --rm storage-init --check-anonymous
```

Инициализация бакета идемпотентна и выполняется сервисом `storage-init` при запуске стека; повторный запуск не удаляет объекты.

Конфигурация `s3.json` собирается при старте контейнера из шаблона с JSON-экранированием ключей (`deploy/storage/render-s3-config.sh`). Регрессионные тесты подстановки выполняются в том же образе, что и хранилище:

```powershell
docker run --rm --entrypoint sh -v "${PWD}/deploy/storage:/opt/familyspace:ro" `
  chrislusf/seaweedfs:4.54@sha256:4b42c212543a0acd4c0e675215ecdcaf62a186ef98def76c7e12701871222d15 `
  /opt/familyspace/render-s3-config-test.sh
```

### Сброс локальных данных

```powershell
docker compose down -v
```

Команда **удаляет тома `pgdata` и `storagedata` вместе с данными**. Применять только когда данные не нужны: следующий запуск создаст пустые базы и хранилище и повторно применит инициализацию. Обычная остановка (`docker compose down` без `-v`) данные сохраняет.

## Core API

Core API — независимый Go-модуль `backend/core`. Сервис слушает внутренний порт `8080`, наружу публикуется только через gateway, а внешний префикс `/api` удаляет сам gateway: прямой запрос `/api/v1/info` к сервису даёт JSON 404.

| Маршрут | Назначение |
| --- | --- |
| `GET /healthz` | живость процесса, без внешних зависимостей |
| `GET /readyz` | готовность: проверки зависимостей |
| `GET /v1/info` | имя сервиса, версия и коммит сборки |
| `GET /v1/status` | публичная сводка состояния, 200 или 503 |

Каждая проверка в ответе `/readyz` и `/v1/status` имеет состояние: `ok` — зависимость проверена и доступна, `failed` — проверка выполнена, зависимость недоступна, `not_integrated` — проверка объявлена, но не реализована в этой сборке. Состояние `not_integrated` не считается успешным.

`/readyz` отвечает 200 только при хотя бы одной интегрированной и пройденной проверке, поэтому поэтапная интеграция выглядит так: этап 3 — 503, проверки `database` и `storage` не интегрированы; этап 4 — 200 только при доступной PostgreSQL, хранилище остаётся `not_integrated`; этап 5 — 200 только при доступных базе и бакете. Решение зафиксировано в `docs/adr/0006-staged-readiness-contract.md`.

Сейчас реализован этап 4.1: Core API создаёт пул `pgxpool` по `CORE_DATABASE_DSN` и проверяет базу запросом `SELECT 1` с ограничением 2 с. Проверка `database` принимает значение `ok` или `failed`, проверка `storage` остаётся `not_integrated`. Пул создаётся без установки соединения, поэтому недоступная или неверно настроенная база не роняет процесс: `/healthz` отвечает 200, `/readyz` и `/v1/status` — 503, а после восстановления PostgreSQL готовность возвращается без перезапуска.

Схему подготавливает one-shot сервис `migrate-core`: он применяет миграции из `backend/core/migrations` под сессионной advisory-блокировкой PostgreSQL и завершается с кодом 0, после чего стартует `core-api` (`service_completed_successfully`). Миграции в образе лежат в `/app/migrations`; каталог доменных таблиц пока не содержит — только служебная baseline-миграция и таблица `goose_db_version`. Подробный раздел о миграциях и интеграционных тестах появится в задаче 4.4.

Состояние готовности:

| database | storage | `/readyz` |
| --- | --- | --- |
| `ok` | `not_integrated` | 200 |
| `failed` | `not_integrated` | 503 |

### Сборка образа

```powershell
docker build --build-arg VERSION=local --build-arg COMMIT=$(git rev-parse --short HEAD) -t familyspace-core:local backend/core
```

Версия и коммит передаются через `-ldflags` и возвращаются в `GET /v1/info`.

### Запуск и проверка

PostgreSQL не публикует порт на хост, поэтому контейнер Core API запускается в сети Compose и подключается к базе по имени сервиса:

```powershell
$coreDbPassword = (Select-String -Path .env -Pattern '^CORE_DB_PASSWORD=(.*)$').Matches.Groups[1].Value
docker run -d --rm --name familyspace-core-local --network familyspace_default -p 127.0.0.1:18080:8080 `
  -e CORE_DATABASE_DSN="postgres://familyspace_core:${coreDbPassword}@postgres:5432/familyspace?sslmode=disable" `
  familyspace-core:local

Invoke-RestMethod http://127.0.0.1:18080/healthz
Invoke-RestMethod http://127.0.0.1:18080/readyz
Invoke-RestMethod http://127.0.0.1:18080/v1/status
docker exec familyspace-core-local core healthcheck --url http://127.0.0.1:8080/readyz
```

При доступной базе `/readyz` отвечает 200 с `database: ok` и `storage: not_integrated`. Проверка отказа и восстановления без перезапуска сервиса:

```powershell
docker compose stop postgres
Invoke-WebRequest http://127.0.0.1:18080/readyz -SkipHttpErrorCheck   # 503, database: failed
Invoke-WebRequest http://127.0.0.1:18080/healthz -SkipHttpErrorCheck  # 200
docker compose start postgres                                        # дождаться healthy: готовность вернётся без перезапуска Core API

docker stop familyspace-core-local
```

`CORE_DATABASE_DSN` обязателен: без него процесс завершается с ненулевым кодом и сообщением, называющим параметр, но не его значение. Неверные учётные данные не роняют сервис: готовность не подтверждается, пока подключение не начнёт проходить. Ответы `/readyz` и `/v1/status` и журнал не содержат DSN, пароля и адреса базы. Порт `127.0.0.1:18080` публикуется только для этой ручной проверки. В distroless-образе нет `curl`, поэтому HTTP-проверку выполняет сам бинарник подкомандой `healthcheck`.

### Модульные тесты

Go на хост-машине не требуется:

```powershell
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go test ./...
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go vet ./...
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go mod verify
```

Модульные тесты не обращаются к PostgreSQL и хранилищу: проверка базы описана тестами на недоступный адрес и отменённый контекст. Интеграционные тесты против реальной базы появятся в задаче 4.3. При установленном Go 1.26.11 те же команды выполняются в каталоге `backend/core` напрямую.

## Версии

Версии зафиксированы точными тегами и digest; запуск на непроверенной платформе не гарантируется (проверено на Windows/amd64).

| Компонент | Тег | Digest |
| --- | --- | --- |
| PostgreSQL | `postgres:18.7` | `sha256:12060a1464f232e4f8c721538b342687c6f17cead32a389586cd683262b1d848` |
| S3-хранилище | `chrislusf/seaweedfs:4.54` | `sha256:4b42c212543a0acd4c0e675215ecdcaf62a186ef98def76c7e12701871222d15` |
| Go (сборка служебных команд) | `golang:1.26.11-trixie` | `sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d` |
| Go (модули) | `1.26.11` в `tools/go.mod` и `backend/core/go.mod` | — |
| pgx (PostgreSQL, Core API) | `github.com/jackc/pgx/v5 v5.13.0` | фиксируется в `backend/core/go.sum` |
| Runtime Go-сервисов и служебных команд | `gcr.io/distroless/static-debian12:nonroot` | `sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab` |

## Документация

- [PROJECT.md](PROJECT.md) — назначение, согласованные решения и ограничения.
- [STATE.md](STATE.md) — проверенное состояние и следующий шаг.
- [AGENTS.md](AGENTS.md) — правила работы с репозиторием.
- [docs/PRODUCT.md](docs/PRODUCT.md) — продуктовые рамки и открытые решения.
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — целевое устройство, топология и границы сервисов.
- [docs/ROADMAP.md](docs/ROADMAP.md) — этапы, границы и критерии готовности.
- [docs/TECH_DEBT.md](docs/TECH_DEBT.md) — технический долг, риски и принятые ограничения.
- [docs/adr/](docs/adr/README.md) — архитектурные решения.

## Согласованный стек

Go Core API + Go Chat; React/TypeScript PWA; PostgreSQL; локальное S3-совместимое хранилище; Docker Compose. Процесс работы: OpenSpec + OpenCode.

Разработка пока локальная, без платного VPS. Потолок будущих расходов на хостинг — 2 000 ₽/мес.

## Продолжение работы

Перед новой задачей прочитать PROJECT.md и STATE.md. Активное изменение — `bootstrap-familyspace` в `openspec/changes/`; реализация ведётся по группам задач из его `tasks.md`.

## Источники контекста

GitHub — основной источник актуальной документации. В ChatGPT Project можно использовать GitHub-коннектор с доступом к этому приватному репозиторию и ссылками на документы либо загружать копии с ручным обновлением. Ссылка сама по себе не предоставляет доступ к приватному содержимому.

## Данные

Не добавлять секреты, личные данные, пользовательские медиа, дампы базы и резервные копии. Приватность репозитория не заменяет это правило.
