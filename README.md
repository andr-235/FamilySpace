# FamilySpace

Закрытая семейная социальная сеть для двух пользователей с возможностью расширения.

**Четыре change завершены, приняты владельцем и архивированы: `bootstrap-familyspace` (37/37, 2026-11-20), `access-and-family-space` (72/72, 2026-11-26), `ui-design-contract` (5/5, 2026-11-20) и `web-structure-refactor` (14/14, 2026-12-02); всего принято 128 задач из четырёх архивов — 109 задач двух основных этапов и 123 задачи трёх changes без отдельного `ui-design-contract`; активен один change — `family-feed` (13/120 задач, 66 требований, 323 сценария; технический проект принят владельцем 2026-12-02 вместе с ADR 0015–0018, раздел 1 принят 2026-12-02 после независимого ревью опубликованного кода, раздел 2 — общие серверные примитивы — принят владельцем 2026-12-02 после заключительного независимого ревью, разделы 3–14 не начаты).** Локальный стек реализован, обновлён до коммита `830e14e` и проверен: 15 секунд недоступности при обновлении, миграции `applied: 0`, Core schema 10, Chat schema 1, E2E 96/96, Playwright 36/36, smoke 13/13; владелец подтвердил ручную проверку приложения. Реализованы: схема и миграции Core API, первоначальная настройка, вход и серверные сессии, резервные коды и `owner-recover`, приглашения и роли, передача владения с выходом и исключением, экспорт с одноразовым скачиванием и очисткой артефактов, удаление пространства с отменой, durable-очисткой PostgreSQL и S3 и повторной настройкой, аудит и retention, контракт Chat → Core, PWA. Приёмка 12.9 ограничена этапом 2: проверка реальных публикаций автором и модерации владельцем перенесена на этап 3. Архивы этапа 2, визуального контракта и рефакторинга — `openspec/changes/archive/2026-11-26-access-and-family-space/`, `openspec/changes/archive/2026-11-20-ui-design-contract/` и `openspec/changes/archive/2026-12-02-web-structure-refactor/`; архив bootstrap — `openspec/changes/archive/2026-11-20-bootstrap-familyspace/`. Реализация этапа 3 не начата: продуктовая концепция и состав MVP первой очереди утверждены владельцем 2026-12-02 (`docs/PRODUCT.md` §11), продуктовые решения Family Feed v1.0 (FF-01–FF-31) утверждены и описаны в `docs/PRODUCT.md` §11.4; техническое проектирование выполнено и принято владельцем 2026-12-02 в OpenSpec change `family-feed` (proposal, design, восемь delta specs, 120 задач, 13 выполнено; 66 требований, 323 сценария) вместе с ADR 0015–0018; раздел 1 (решения, зависимости, воспроизводимая Unicode-таблица, изолированное тестовое окружение) принят 2026-12-02 после независимого ревью опубликованного кода; раздел 2 (общие серверные примитивы) принят владельцем 2026-12-02 после заключительного независимого ревью; доменные функции ленты не реализованы. Подтверждённое состояние и результаты проверок — в [STATE.md](STATE.md).

## Требования и первичная настройка

Краткий путь от клонирования репозитория до работающего стека. Полный набор команд — в разделе [Полный стек Docker Compose](#полный-стек-docker-compose).

Поддерживаемая среда — Windows 10/11 с WSL 2 и Docker Desktop; проверено на Windows/amd64, точные версии образов — в разделе [Версии](#версии).

- Docker Desktop запущен, Docker Engine отвечает: `docker info` завершается без ошибок.
- Docker Compose как плагин Docker CLI: `docker compose version` печатает версию (проверено на `v5.7.0`); устаревший отдельный бинарник `docker-compose` не используется.
- Git нужен для получения репозитория и подстановки коммита в build args.
- Go, Node.js, PostgreSQL и S3-сервер на хост не устанавливаются: сборка, тесты и запуск выполняются в контейнерах, а документированная настройка вызывает только `docker compose` и `git`. Клиент PWA при необходимости проверяется на хосте (Node.js + Corepack) или в Docker без Node.js — см. раздел [Клиент PWA](#клиент-pwa-react--typescript).

### Первичная настройка

1. Создать `.env` из шаблона, не перезаписывая существующий файл:

   ```powershell
   if (-not (Test-Path .env)) { Copy-Item .env.example .env }
   ```

   Значения в `.env.example` — демонстрационные (`local-only`) и предназначены только для локального Docker Compose; в других средах они не переиспользуются.

2. Запустить стек из корня репозитория и дождаться готовности:

   ```powershell
   docker compose up --build -d --wait
   docker compose ps -a
   ```

   Все сервисы с healthcheck (`postgres`, `storage`, `core-api`, `chat`, `gateway`) должны быть `healthy`, one-shot `migrate-core`, `migrate-chat` и `storage-init` — `exited (0)`. `--wait` не возвращает управление до готовности и успешного завершения one-shot шагов; без него команда завершается сразу после запуска контейнеров.

3. Открыть приложение: <http://127.0.0.1:8080> — единственный постоянный опубликованный порт стека.

### Остановка

```powershell
docker compose down
```

Команда останавливает и удаляет контейнеры и сеть проекта, а именованные тома с данными сохраняет: повторный запуск не требует повторной инициализации схемы и хранилища. Различия `stop`, `start`, `down` и `down -v` — в разделе [Остановка и повторный запуск](#остановка-и-повторный-запуск).

### Запуск без `.env`

Без `.env` стек не стартует: обязательные переменные объявлены в `compose.yaml` как `${VAR:?сообщение}`, поэтому Compose завершается с кодом 1 и ошибкой, которая называет отсутствующую переменную и команду копирования, например `Не задан CORE_DB_PASSWORD. Скопируйте .env.example в .env командой Copy-Item .env.example .env`. Решение — шаг 1 первичной настройки; существующий `.env` не перезаписывается, потому что в нём могут быть изменённые локальные значения.

## Полный стек Docker Compose

Раздел описывает эксплуатацию локального стека целиком: сборку с версией и коммитом, проверку конфигурации и доступности, журналы, остановку, dev-профиль, доступ к служебным сервисам и сброс данных. Подготовка окружения и первый запуск — в разделе [Требования и первичная настройка](#требования-и-первичная-настройка); одинаковые команды здесь не повторяются. Устройство отдельных частей — в разделах [Инфраструктура](#инфраструктура), [Core API](#core-api), [Chat](#chat), [Клиент PWA](#клиент-pwa-react--typescript) и [Gateway (Caddy)](#gateway-caddy). Все команды выполняются из корня репозитория в PowerShell.

### Проверка конфигурации и запуск

Проверка синтаксиса Compose и подстановки обязательных переменных без запуска контейнеров:

```powershell
docker compose config --quiet
```

Запуск — `docker compose up --build -d --wait` из раздела [Требования и первичная настройка](#требования-и-первичная-настройка), состояние контейнеров — `docker compose ps -a`. Версия и коммит передаются только в build args сервисов `core-api`, `migrate-core`, `chat` и `migrate-chat` (`CORE_API_VERSION`/`CORE_API_COMMIT` и `CHAT_VERSION`/`CHAT_COMMIT` из `compose.yaml`); `gateway` собирается без них и серверных переменных не получает. Чтобы значения попали в образ, задать их до сборки:

```powershell
$env:CORE_API_VERSION = "local"
$env:CORE_API_COMMIT = (git rev-parse --short HEAD)
$env:CHAT_VERSION = "local"
$env:CHAT_COMMIT = (git rev-parse --short HEAD)
```

Без переменных используются значения по умолчанию `dev` и `unknown`, а `GET /v1/info` возвращает то, что было собрано.

- `docker compose up -d` создаёт и запускает контейнеры и сразу возвращает управление, не дожидаясь healthcheck;
- `docker compose up -d --wait` дополнительно ждёт перехода в `healthy` и успешного завершения one-shot шагов; ненулевой код возврата означает, что готовность не достигнута;
- `healthy` — healthcheck контейнера проходит, `starting` — ещё выполняется, `unhealthy` — перестал проходить после старта;
- `exited (0)` у one-shot сервисов — ожидаемый результат успешного одноразового шага, а не сбой.

Порядок запуска: `postgres` и `storage` → `healthy`; `migrate-core`, `migrate-chat` и `storage-init` → `exited (0)`; `core-api` и `chat` → `healthy`; `gateway` → `healthy`. Приложение открывается на <http://127.0.0.1:8080> — единственном постоянном опубликованном порту стека; `web-dev` без профиля `dev` не создаётся.

| Сервис | Состояние после запуска |
| --- | --- |
| postgres | running / healthy |
| storage | running / healthy |
| core-api | running / healthy |
| chat | running / healthy |
| gateway | running / healthy |
| migrate-core | exited (0) |
| migrate-chat | exited (0) |
| storage-init | exited (0) |

### Проверка доступности

```powershell
curl.exe -i http://127.0.0.1:8080/
curl.exe -i http://127.0.0.1:8080/api/v1/status
curl.exe -i http://127.0.0.1:8080/chat/v1/status
```

Проверяются HTTP-статус, заголовок `Content-Type` и основные поля JSON:

- `/` — 200 и `text/html`: оболочка PWA из gateway;
- `/api/v1/status` — 200 и `application/json` при доступных PostgreSQL и бакете; в теле `status: "ok"` и проверки `database: "ok"`, `storage: "ok"`, при отказе зависимости — 503 и провал в теле;
- `/chat/v1/status` — 200 и `application/json` при доступной PostgreSQL; в теле `status: "ok"` и `database: "ok"`.

Это не smoke-проверка этапа 9 ([`tools/cmd/smoke`](#smoke-через-gateway)): здесь проверяются только три маршрута вручную. Полная матрица маршрутов gateway — в разделе [Gateway (Caddy)](#gateway-caddy).

### Журналы

```powershell
docker compose logs --tail=100 gateway core-api chat
docker compose logs --tail=100 postgres storage
docker compose logs --tail=100 migrate-core migrate-chat storage-init
```

Непрерывный просмотр и выход:

```powershell
docker compose logs -f --tail=20 gateway core-api chat
# выход — Ctrl+C; контейнеры продолжают работать
```

Как отличать причины:

- отказ зависимости начинается с недоступности (`connection refused`, `PostgreSQL недоступен`, `бакет не найден`) и повторяется у зависимого сервиса при доступном собственном процессе;
- ошибка приложения — собственная ошибка процесса или миграции с версией и файлом при доступных зависимостях;
- `migrate-core`, `migrate-chat` и `storage-init` выполняют один прогон и завершаются; их журнал читается после `up` той же командой `logs`, а также `docker compose logs --no-color <сервис>`.

Журналы не содержат паролей, DSN, S3-ключей и содержимого пользовательских данных: причины отказа называют безопасные категории.

### Остановка и повторный запуск

`docker compose down` останавливает и удаляет контейнеры проекта, не удаляя именованные тома, а `docker compose up -d --wait` запускает стек снова. Различия команд:

| Команда | Что делает | Данные |
| --- | --- | --- |
| `docker compose stop` | останавливает контейнеры, не удаляя их | тома сохраняются |
| `docker compose start` | снова запускает остановленные контейнеры | тома сохраняются |
| `docker compose down` | останавливает и удаляет контейнеры и сеть проекта | **именованные тома сохраняются** |
| `docker compose down -v` | то же плюс удаление именованных томов | **данные удаляются** — см. [Сброс данных](#сброс-данных) |

Обычный `down` не затрагивает тома `familyspace_pgdata` и `familyspace_storagedata`: повторный `up` не требует повторной инициализации схемы и хранилища, а версии в `goose_db_version` остаются прежними. Отдельный сервис останавливается и запускается командами `docker compose stop <сервис>` и `docker compose start <сервис>`. Чтение применённых миграций — в разделах [Миграции PostgreSQL](#миграции-postgresql) и [Chat](#chat).

### Dev-профиль Vite

```powershell
docker compose --profile dev config --quiet
docker compose --profile dev up -d --wait
docker compose --profile dev ps -a
```

- приложение — <http://127.0.0.1:5173/>; публикуется только loopback-порт;
- маршрут: браузер → Vite (`127.0.0.1:5173`) → gateway (`gateway:80`) → `core-api` / `chat`; Vite не переписывает `/api` и `/chat`, внешние префиксы удаляет Caddy, поэтому пути совпадают с обычным стеком;
- HMR применяет изменения frontend-файлов без пересборки gateway, Core API и Chat; на Windows Docker Desktop доставляет их опросом файлов;
- постоянный gateway остаётся на `127.0.0.1:8080`, базовые сервисы и маршрутизация не меняются;
- остановка только dev-сервера — `docker compose stop web-dev`; backend и gateway продолжают работать, повторный `docker compose --profile dev up -d --wait` возвращает Vite;
- полное удаление контейнеров профиля — `docker compose --profile dev down`: обычный `docker compose down` профильные контейнеры не удаляет, и оставшийся `web-dev` может не стартовать после пересоздания сети; тогда его пересоздают командой `docker compose --profile dev up -d --wait --force-recreate web-dev`.

Устройство профиля, проверка прокси и ограничения — в разделе [Dev-профиль в Docker Compose](#dev-профиль-в-docker-compose). Локальный `corepack pnpm dev` на хосте прокси не включает: без серверного флага `FS_DEV_PROXY_TARGET` Vite отвечает на `/api` и `/chat` оболочкой SPA, и для реальных ответов нужен профиль `dev`.

### Exec-доступ и диагностика

PostgreSQL и хранилище портов на хост не публикуют, поэтому доступ идёт через сеть Compose:

```powershell
docker compose exec postgres psql --username postgres --dbname familyspace
docker compose exec -T postgres psql --username postgres --dbname familyspace -c "SELECT 1;"
docker compose exec -T postgres psql --username postgres --dbname familyspace `
  -c "SELECT id, version_id, is_applied FROM goose_db_version ORDER BY id;"
```

- `exec` выполняет команду в уже запущенном контейнере; `-T` отключает TTY и нужен для неинтерактивного вывода;
- `psql` без `-c` открывает интерактивную сессию, выход — `\q`;
- здесь выполняются только чтение служебной таблицы и `SELECT 1`; изменяющие пользовательские данные запросы не документированы и не выполняются.

Хранилище проверяется имеющимися командами без публикации порта:

```powershell
docker compose run --rm storage-init --check
docker compose run --rm storage-init --check-anonymous
```

`--check` подтверждает доступность и наличие бакета без создания, `--check-anonymous` — что неподписанный запрос отклоняется; объекты обе команды не удаляют. `storage-init` без флагов создаёт отсутствующий бакет, поэтому с проверяемым «отсутствующим» именем его не запускают.

Проверка готовности без shell — тем же бинарником, что использует healthcheck:

```powershell
docker compose exec -T core-api /usr/local/bin/core healthcheck --url http://127.0.0.1:8080/readyz
docker compose exec -T chat /usr/local/bin/chat healthcheck --url http://127.0.0.1:8080/readyz
```

Ограничения доступа:

- `core-api` и `chat` работают в distroless-образе: shell, `curl` и `wget` в них отсутствуют, поэтому `docker compose exec <сервис> sh` не выполняется;
- внутренние порты не публикуются и не пробрасываются вручную; наружу открыт только gateway на loopback;
- `docker inspect`, `docker compose config` и команды вывода окружения не используются для показа переменных: `config` подставляет реальные значения из `.env`, включая пароли и S3-ключи.

### Сброс данных

```powershell
docker compose down -v
```

> **Внимание: команда разрушительная.** `-v` удаляет именованные тома `familyspace_pgdata` (обе базы PostgreSQL) и `familyspace_storagedata` (объекты SeaweedFS). Применять только для сознательного сброса локальной среды; обычная остановка — `docker compose down` без `-v` — данные сохраняет.

Следующий запуск создаёт пустые базы и хранилище заново: init-скрипт PostgreSQL создаёт базы и роли, `migrate-core` и `migrate-chat` применяют baseline, `storage-init` создаёт бакет. Восстановления удалённых данных из репозитория нет: резервные копии в Git не хранятся.

### Диагностика типичных проблем

| Проблема | Что проверить |
| --- | --- |
| Docker Desktop недоступен | Состояние Docker Engine: `docker info`, затем запуск Docker Desktop |
| Нет `.env` | Копирование `.env.example` в `.env`; ошибка Compose называет отсутствующую переменную |
| Контейнер `unhealthy` | `docker compose ps -a`, healthcheck сервиса и его журнал |
| Ошибка миграции | Журнал `migrate-core` / `migrate-chat`; транзакционная миграция уже откатилась |
| Gateway возвращает 502 | Доступность соответствующего upstream: `docker compose ps core-api` или `chat` |
| API возвращает 503 | Проверки PostgreSQL и S3 в `/v1/status`; бакет — `storage-init --check` |
| Dev-порт 5173 недоступен | Профиль `dev`, контейнер `web-dev` и его журнал |
| `web-dev` не стартует: `network ... not found` | Контейнер остался от прежней сети: `docker compose --profile dev down` или `docker compose --profile dev up -d --wait --force-recreate web-dev` |
| Vite не видит изменения | HMR и опрос файлов (`FS_DEV_WATCH_POLLING`); см. [Dev-профиль в Docker Compose](#dev-профиль-в-docker-compose) |
| UI показывает старую версию | Кэш и service worker: [Сброс service worker и кэша](#сброс-service-worker-и-кэша) |

Детальные безопасные действия по зависимостям — в разделах [Диагностика Core API](#диагностика-core-api), [Безопасная диагностика](#безопасная-диагностика) (Chat) и [Диагностика клиента](#диагностика-клиента).

## Проверки

Единый набор проверок кода и запущенного стека. Команды выполняются из корня репозитория в PowerShell; блок «Клиент» начинается с перехода в `web/`. Go, Node.js и pnpm на хосте не обязательны: используются закреплённые образы из раздела [Версии](#версии). Устройство и подробности каждого набора — в разделах [Core API](#core-api), [Chat](#chat) и [Клиент PWA](#клиент-pwa-react--typescript).

### Smoke через gateway

`tools/cmd/smoke` проверяет внешний контракт через единственный опубликованный порт приложения. Стек должен быть запущен.

```powershell
docker compose run --rm smoke
```

Проверяются тринадцать маршрутов:

| Маршрут | Ожидание |
| --- | --- |
| `/` | 200, `text/html`, HTML-оболочка PWA |
| `/status` | 200, `text/html`, тот же SPA-fallback |
| `/api/v1/info` | 200, `application/json`, `service: "core-api"`, непустые `version` и `commit` |
| `/api/v1/status` | 200, `status: "ok"`, проверки `database` и `storage` — `ok` |
| `/chat/v1/info` | 200, `application/json`, `service: "chat"`, непустые `version` и `commit` |
| `/chat/v1/status` | 200, `status: "ok"`, проверка `database` — `ok` |
| `/api/does-not-exist` | 404, JSON, `code: "not_found"` и непустой `message` |
| `/chat/does-not-exist` | 404, JSON, `code: "not_found"` и непустой `message` |
| `/api/healthz` | 404, JSON, `code: "not_found"` (проба не опубликована) |
| `/chat/v1/session-check` | 401, JSON, `code: "unauthenticated"`, `Cache-Control: no-store` (без cookie сессии) |
| `/_internal/v1/sessions/validate` | 404, JSON, `code: "not_found"` (внутренний маршрут скрыт) |
| `/api/_internal/v1/sessions/validate` | 404, JSON, `code: "not_found"` |
| `/chat/_internal/v1/sessions/validate` | 404, JSON, `code: "not_found"` |

Результат каждой строки — `PASS` или `FAIL` с причиной, в конце — `Итог: пройдено N из 13` и `ИТОГ: PASS` либо `ИТОГ: FAIL`:

- все проверки пройдены — код завершения 0;
- хотя бы одна проверка провалена — код 1;
- некорректные `-url` или `-timeout` — код 2.

Параметры: `-url` — базовый URL gateway (по умолчанию `SMOKE_BASE_URL` из окружения, иначе `http://127.0.0.1:8080`), `-timeout` — таймаут одного HTTP-запроса (по умолчанию `5s`). В Compose сервис `smoke` получает `SMOKE_BASE_URL=http://gateway:80` и входит в профиль `test`, поэтому обычный `docker compose up` его не запускает. `depends_on` у сервиса нет: smoke не поднимает остановленные зависимости, а фиксирует отказ. После изменения `tools/` образ пересобирается командой `docker compose run --rm --build smoke`.

С хоста при установленном Go 1.26.11:

```powershell
cd tools
go run ./cmd/smoke
cd ..
```

Отказы зависимостей воспроизводятся без разрушительных действий:

```powershell
docker compose stop chat
docker compose run --rm smoke   # FAIL на /chat/v1/*, 502 от gateway, exit 1
docker compose start chat       # дождаться healthy
docker compose stop storage
docker compose run --rm smoke   # FAIL на /api/v1/status, 503 degraded, exit 1
docker compose start storage    # дождаться healthy
```

### Внутренний маршрут сессии и защита gateway

Две проверки раздела 10 запускаются с хоста при установленном Go и уже собранном production-образе gateway: `docker compose build gateway`.

`internalguard` доказывает, что gateway не пропускает `_internal` до upstream. Поднимаются реальный образ gateway и два управляемых upstream-счётчика; матрица 24 вариантов записи пути (повторные слеши, dot-segments, percent-encoding, двойное кодирование, регистр) × 4 метода обязана получить JSON 404, после чего счётчики upstream остаются нулевыми. Контрольные `/api/v1/info` и `/chat/v1/status` увеличивают счётчики: стенд действительно проксирует, а нулевой результат означает работающий guard, а не сломанную конфигурацию.

```powershell
docker compose build gateway
cd tools
go run ./cmd/internalguard
cd ..
```

`acceptance` поднимает отдельный проект Compose `familyspace-acceptance` с собственными томами и портом `127.0.0.1:18085` и проверяет на реальных контейнерах: настройку владельца, трёхкратный вызов Chat → Core, отзыв сессии выходом, 503 при остановленном Core API и восстановление, скрытие `_internal` собранным gateway, изоляцию баз и идемпотентность миграций. Рабочий стек и его тома не затрагиваются; временный проект удаляется вместе с его томами.

```powershell
cd tools
go run ./cmd/acceptance
cd ..
```

Обе команды печатают `PASS`/`FAIL` по каждой проверке и возвращают 1 при первом провале. Параметры (`-gateway-port`, `-project`, `-keep`) описаны в `go run ./cmd/internalguard -h` и `go run ./cmd/acceptance -h`.

### E2E через gateway и браузерный прогон

`e2e` поднимает отдельный проект Compose со сгенерированными секретами и портом `127.0.0.1:18087`, прогоняет сценарии через собранный gateway и удаляет контейнеры и тома в любом исходе — и при PASS, и при FAIL. Рабочий `.env`, его секреты и данные не используются: временный env-файл и override создаются в `%TEMP%\opencode\familyspace-e2e-*`, тестовые образы получают тег `:e2e` и удаляются после прогона.

```powershell
cd tools
go run ./cmd/e2e              # HTTP-сценарии через gateway
go run ./cmd/e2e -mode ui     # браузерный сценарий Chromium
cd ..
```

HTTP-сценарии: настройка и резервные коды, вход и выход, CSRF после F5, приглашение и активация, состав, матрица Chat через gateway (401 без сессии и для недействительной, отозванной и просроченной сессии, 403 `export_only`, 200 `full`, 503 при недоступном Core, 502 при остановленном Chat), JSON 404 на `_internal`, передача владения, отзыв сессий, удаление и read-only, экспорт ZIP, матрица журналов gateway, очистка PostgreSQL и S3, повторная настройка и расширенный поиск секретов в журналах, дампе и ответах API.

Матрица журналов проверяет, что одноразовый токен экспорта не попадает в `access`-лог и `http.log.error` ни при успешном скачивании, ни при остановленном Core (502), недоступном S3, недействительном, повторном и просроченном токене, URL-кодировании и query string; там же проверяется отсутствие `X-CSRF-Token` и сохранение метода, статуса, длительности и безопасного маршрута `/api/v1/export/{token}`. Положительный контроль подтверждает, что сканер действительно видит записи журнала. `caddy validate` проверяет только синтаксис и не заменяет этот прогон.

Браузерный сценарий использует Playwright, которого нет в зависимостях приложения. Модуль ищется по `PLAYWRIGHT_MODULE`, затем в `web/node_modules`, затем в `node_modules`; Chromium устанавливается `npx playwright install chromium`. Отсутствие модуля — явная ошибка, а не пропуск. Снимки экрана сохраняются только при `-artifacts <каталог>`. Сценарий покрывает мастер настройки, F5 с восстановлением CSRF, активацию приглашения вторым контекстом, доступность действий состава, вторую вкладку, исключение участника, `export_only` и пустые браузерные хранилища.

### Go: модульные тесты, vet и проверка модулей

```powershell
$goImage = "golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d"
docker run --rm -v "${PWD}/backend/core:/src" -w /src $goImage sh -c "go test -count=1 ./... && go vet ./... && go mod verify"
docker run --rm -v "${PWD}/backend/chat:/src" -w /src $goImage sh -c "go test -count=1 ./... && go vet ./... && go mod verify"
docker run --rm -v "${PWD}/tools:/src" -w /src $goImage sh -c "go test -count=1 ./... && go vet ./... && go mod verify"
```

Ожидается `ok` для каждого пакета и `all modules verified`; PostgreSQL и хранилище не нужны. Интеграционные тесты под build tag `integration` эти команды не запускают.

### Интеграционные тесты

Стек должен быть запущен: тесты используют реальные PostgreSQL и S3, а Chat дополнительно обращается к работающему Core API.

```powershell
docker compose run --rm core-integration-test
docker compose run --rm chat-integration-test
```

Ожидается `ok` для пакета `internal/integration` в обоих модулях. Сервисы входят в профиль `test`, портов не публикуют и не заменяют зависимости заглушками; подробности и изоляция данных — в разделах [Интеграционные тесты](#интеграционные-тесты) (Core API) и [Интеграционные тесты](#интеграционные-тесты-1) (Chat).

### Клиент

```powershell
cd web
corepack pnpm install --frozen-lockfile --strict-peer-dependencies
corepack pnpm typecheck
corepack pnpm lint
corepack pnpm test
corepack pnpm build
corepack pnpm verify:dist
corepack pnpm verify:secrets
cd ..
```

`verify:dist` и `verify:secrets` читают `dist/`, поэтому выполняются после `build`. Без Node.js на хосте те же команды запускаются в сессии закреплённого образа из раздела [Docker без Node.js на хосте](#docker-без-nodejs-на-хосте); для проверки секретов там указывается `--env /repo/.env.example`. Что именно проверяет каждая команда — в разделе [Проверки клиента](#проверки-клиента).

### Конфигурация и OpenSpec

```powershell
docker compose config --quiet
openspec validate --all --strict
```

Обе команды завершаются с кодом 0; `openspec validate` печатает `9 passed` при активном change `family-feed` (восемь основных спецификаций и change) или `8 passed`, когда активных changes нет; `config --quiet` не выводит ничего. `config --quiet` проверяет синтаксис Compose и подстановку обязательных переменных, не запуская контейнеры.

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

Локальный S3-совместимый сервер (SeaweedFS, версия зафиксирована в разделе [Версии](#версии)) доступен сервисам по внутреннему адресу `http://storage:8333`. Порт на хост не публикуется: диагностика выполняется через `docker compose run` и `docker compose exec`.

#### Переменные S3

| Переменная | Назначение |
| --- | --- |
| `S3_ENDPOINT` | Адрес S3 API внутри сети Compose |
| `S3_REGION` | Регион для конфигурации клиента |
| `S3_ACCESS_KEY` | Идентификатор доступа |
| `S3_SECRET_KEY` | Секретный ключ |
| `S3_BUCKET` | Имя используемого бакета |

- Источник значений — локальный `.env`, созданный из `.env.example`.
- `.env.example` содержит только демонстрационные значения с пометкой `local-only`; они предназначены для локального Compose и не должны переиспользоваться в других средах.
- Реальные секреты не попадают в Git, журналы и клиентскую сборку: серверные переменные не имеют префикса `VITE_` и не передаются в build args.
- Compose передаёт параметры в `core-api`, `storage-init` и `core-integration-test`; сервис `storage` получает ключи доступа для конфигурации `s3.json`. `migrate-core` S3-переменных не получает: миграциям хранилище не нужно.
- Изменение `.env` само по себе не меняет окружение уже запущенного контейнера. Новые значения применяются пересозданием затронутого контейнера, например `docker compose up -d --no-deps --no-build --force-recreate core-api`. Пересборка образа не требуется: параметры читаются процессом при старте.
- Смена `S3_BUCKET` не переименовывает и не переносит существующие объекты. Новый бакет должен существовать и быть доступен теми же учётными данными; при обычном запуске стека его создаёт `storage-init`, но только для имени из `.env`.

Диагностические команды:

```powershell
docker compose run --rm storage-init --check
docker compose run --rm storage-init --check-anonymous
docker compose run --rm core-integration-test
```

Различия:

- `storage-init` без флагов создаёт отсутствующий бакет, проверяет запрет анонимного доступа и идемпотентен: повторный запуск не удаляет объекты. Эту команду нельзя запускать с именем бакета, который должен остаться отсутствующим, — она его создаст.
- `storage-init --check` проверяет доступность и наличие бакета без создания.
- `storage-init --check-anonymous` проверяет, что неподписанный запрос к бакету отклоняется, и тоже не создаёт бакет.
- `core-integration-test` выполняет реальные объектные операции через AWS SDK против настоящего хранилища и удаляет только собственные тестовые объекты с уникальными ключами.

#### Смена S3-провайдера

Клиент Core API использует только стандартный S3 API, поэтому замена сервера — это изменение конфигурации и образа сервиса, а не кода:

1. Подготовить новый S3-совместимый сервер, доступный из сети Compose.
2. Создать приватный бакет и учётные данные с доступом к нему.
3. Задать `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET` в `.env`.
4. При необходимости заменить образ и конфигурацию сервиса `storage` в `compose.yaml`; доменный код и `storage-init` не меняются.
5. Пересоздать затронутые контейнеры (`core-api`, `storage-init` и, если менялся, `storage`); пересборка Core API не требуется.
6. Проверить бакет и приватность: `storage-init --check`, `storage-init --check-anonymous`, затем 200 на `/readyz` и `/v1/status`.
7. Выполнить контрактные тесты против нового сервера: `docker compose run --rm core-integration-test`.

Архитектурный контракт клиента (ADR 0004): AWS SDK for Go v2, `BaseEndpoint` из `S3_ENDPOINT`, `UsePathStyle=true` — адресация по пути без DNS-зон, `RequestChecksumCalculation: WhenRequired` и `ResponseChecksumValidation: WhenRequired` — гибкие контрольные суммы не добавляются, если операция их не требует, потому что их принимают не все S3-совместимые реализации.

Различайте два сценария:

- **Смена бакета** — проверенный в задаче 5.4 сценарий: изменение `S3_BUCKET` в `.env`, пересоздание `core-api` без сборки, деградация при отсутствующем бакете и восстановление готовности после возврата значения.
- **Смена реального провайдера** — документированная процедура выше. Совместимость с конкретным другим провайдером не доказана до прогона контрактных тестов против него; продакшен-провайдер в bootstrap не выбирается.

Перенос объектов между провайдерами — отдельная процедура с резервным копированием и проверкой целостности. В этом репозитории такая миграция не выполнялась и не документирована как готовая.

Конфигурация `s3.json` собирается при старте контейнера из шаблона с JSON-экранированием ключей (`deploy/storage/render-s3-config.sh`). Регрессионные тесты подстановки выполняются в том же образе, что и хранилище:

```powershell
docker run --rm --entrypoint sh -v "${PWD}/deploy/storage:/opt/familyspace:ro" `
  chrislusf/seaweedfs:4.54@sha256:4b42c212543a0acd4c0e675215ecdcaf62a186ef98def76c7e12701871222d15 `
  /opt/familyspace/render-s3-config-test.sh
```

### Сброс локальных данных

Разрушительный сброс описан вместе с предупреждением в разделе [Сброс данных](#сброс-данных): `docker compose down -v` удаляет тома `pgdata` и `storagedata` вместе с данными. Обычная остановка (`docker compose down` без `-v`) данные сохраняет.

## Core API

Core API — независимый Go-модуль `backend/core`. Сервис слушает внутренний порт `8080`, наружу публикуется только через gateway, а внешний префикс `/api` удаляет сам gateway: прямой запрос `/api/v1/info` к сервису даёт JSON 404.

| Маршрут | Назначение |
| --- | --- |
| `GET /healthz` | живость процесса, без внешних зависимостей |
| `GET /readyz` | готовность: проверки зависимостей |
| `GET /v1/info` | имя сервиса, версия и коммит сборки |
| `GET /v1/status` | публичная сводка состояния, 200 или 503 |
| `GET /v1/setup/status` | открыт ли мастер первоначальной настройки |
| `GET /v1/setup/csrf` | доавторизационная CSRF-пара для мастера |
| `POST /v1/setup` | создание владельца и семейного пространства |
| `GET /v1/auth/csrf` | доавторизационная CSRF-пара для входа |
| `POST /v1/auth/login` | вход по логину и паролю, новая серверная сессия |
| `GET /v1/me` | текущий аккаунт, роль и действительный scope |
| `GET /v1/auth/session/csrf` | восстановление CSRF-токена действующей сессии после перезагрузки и во второй вкладке |
| `POST /v1/auth/logout` | отзыв текущей сессии и очистка cookie |
| `POST /v1/auth/password` | смена пароля с отзывом всех сессий |
| `POST /v1/auth/recovery/verify` | проверка резервного кода, отзыв сессий, grant на 15 минут |
| `POST /v1/auth/recovery/password` | новый пароль по grant и новая сессия |
| `POST /v1/auth/recovery-codes/reissue` | перевыпуск набора кодов после подтверждения пароля |
| `POST /v1/invitations` | владелец выпускает одноразовое приглашение на 48 часов |
| `GET /v1/invitations/current` | действующее приглашение владельца без сырого токена; `{"invitation": null}`, если его нет |
| `DELETE /v1/invitations/current` | владелец отзывает действующее приглашение |
| `POST /v1/invitations/activate` | активация приглашения: аккаунт, членство, 10 резервных кодов и сессия участника |
| `GET /v1/members` | действующий состав пространства: идентификатор, имя и роль; без логинов |
| `POST /v1/ownership-transfer` | владелец инициирует передачу владения на 24 часа |
| `GET /v1/ownership-transfer` | действующая передача владения без идентификаторов сторон; `{"transfer": null}`, если её нет |
| `POST /v1/ownership-transfer/confirm` | участник подтверждает передачу и становится владельцем |
| `DELETE /v1/ownership-transfer` | отмена владельцем или отклонение участником, идемпотентно |
| `POST /v1/membership/leave` | добровольный выход участника в `export_only` |
| `DELETE /v1/members/{id}` | исключение участника владельцем, идемпотентно |
| `GET /v1/notifications` | уведомления аккаунта внутри приложения |
| `POST /v1/export` | создание ZIP-архива данных аккаунта и одноразовой ссылки |
| `GET /v1/export/{token}` | одноразовое скачивание архива |
| `POST /v1/space/deletion` | владелец запускает удаление пространства с повторным паролем; пространство становится read-only на 720 часов |
| `DELETE /v1/space/deletion` | владелец отменяет удаление до перехода в `purging`, повторно подтверждая пароль |
| `GET /v1/space/deletion` | состояние удаления собственного пространства и фактическая плановая дата очистки; при наступлении срока фиксирует durable-переход в `purging` |

| `POST /_internal/v1/sessions/validate` | внутренняя проверка сессии для Chat; gateway скрывает маршрут снаружи |

Маршруты `/v1/setup*` отвечают только до первой успешной настройки: затем все три возвращают JSON 404 `not_found`, в том числе после перезапуска процесса. Контракт и граница доверия — ниже и в `docs/adr/0013-setup-trust-boundary.md`.

Удаление пространства проходит `active → pending_deletion → purging → purged`. Запуск и отмена требуют полной сессии владельца, разрешённого `Origin`, JSON, CSRF и повторного подтверждения текущим паролем. В `pending_deletion` сервер отклоняет приглашения, изменение состава, передачу владения, выход и любые будущие операции с общими материалами. Очистка начинается не ранее 720 часов с запуска и не ранее последнего необходимого окна экспорта, фиксируется durable-переходом в `purging` до первого разрушительного действия и продолжается после сбоя или перезапуска. Переход выполняет планировщик (при старте и каждые 5 минут) и проверка при запросе `GET /v1/space/deletion`: наступление срока фиксируется без ожидания тика, но без удаления данных. После перехода в `purging` сессия ограничивается `export_only`: отмена и другие изменяющие запросы отклоняются `403 forbidden`, а сервисный слой дополнительно возвращает `deletion_irreversible` при прямом вызове. После `purged` PostgreSQL и приватные объекты S3 очищены, а мастер первого запуска снова доступен (`GET /v1/setup/status` — 200 `setup_required`); техническая строка `spaces` в состоянии `purged` сохраняется без персональных данных и не блокирует повторную настройку.

Каждая проверка в ответе `/readyz` и `/v1/status` имеет состояние: `ok` — зависимость проверена и доступна, `failed` — проверка выполнена, зависимость недоступна, `not_integrated` — проверка объявлена, но не реализована в этой сборке. Состояние `not_integrated` не считается успешным.

`/readyz` отвечает 200 только при хотя бы одной интегрированной и пройденной проверке, поэтому поэтапная интеграция выглядела так: этап 3 — 503, проверки `database` и `storage` не интегрированы; этап 4 — 200 только при доступной PostgreSQL, хранилище остаётся `not_integrated`; этап 5 — 200 только при доступных базе и бакете. Решение зафиксировано в `docs/adr/0006-staged-readiness-contract.md`.

Сейчас реализован этап 5 (задачи 5.1–5.3). Проверка `database` выполняет `SELECT 1` с ограничением 2 с, проверка `storage` — `HeadBucket` с ограничением 3 с. Обе интегрированы, выполняются при каждом запросе без кэширования и идут последовательно: `database`, затем `storage`. Пул `pgxpool` и S3-клиент создаются без сетевых вызовов, поэтому недоступная база или отсутствующий бакет не роняют процесс: `/healthz` отвечает 200, `/readyz` и `/v1/status` — 503 `degraded`, а после восстановления зависимостей готовность возвращается без перезапуска. Состояние `not_integrated` в производственной сборке не появляется; его историческое поведение на этапах 3–4 описано в ADR 0006.

Полный набор готовности после этапа 5:

| database | storage | `/readyz` |
| --- | --- | --- |
| `ok` | `ok` | 200 |
| `ok` | `failed` | 503 |
| `failed` | `ok` | 503 |
| `failed` | `failed` | 503 |

При отказе проверка `storage` сообщает безопасную причину: `бакет не найден`, `хранилище недоступно`, `доступ к бакету отклонён`, `истёк срок проверки бакета` или `проверка бакета отменена`. Endpoint, ключи доступа и DSN в ответы и журнал не попадают.

Схему подготавливает one-shot сервис `migrate-core`: он применяет миграции из `backend/core/migrations` под сессионной advisory-блокировкой PostgreSQL и завершается с кодом 0, после чего стартует `core-api` (`service_completed_successfully`). Миграции в образе лежат в `/app/migrations`; каталог содержит служебную baseline-миграцию и forward-only миграции схемы доступа (пространства, аккаунты, членства, сессии, приглашения, передачи, уведомления, экспорт, аудит). HTTP-маршруты и бизнес-логика этапа 2 этими миграциями не реализуются. Подробности и команды — в разделе [Миграции PostgreSQL](#миграции-postgresql).

### Первоначальная настройка

Мастер настройки создаёт первого владельца и единственное семейное пространство до появления учётных записей. Через gateway внешние адреса те же с префиксом `/api`: `GET /api/v1/setup/status`, `GET /api/v1/setup/csrf`, `POST /api/v1/setup`.

| Шаг | Запрос | Успешный ответ |
| --- | --- | --- |
| 1. Проверить состояние | `GET /api/v1/setup/status` | `200 {"status":"setup_required"}` |
| 2. Получить CSRF-пару | `GET /api/v1/setup/csrf` | `200 {"csrf_token":"…"}` + cookie `fs_csrf`, 15 минут |
| 3. Создать владельца | `POST /api/v1/setup` | `201 {"status":"configured","login":…,"display_name":…,"csrf_token":…}` + cookie `fs_session` |

Тело `POST /v1/setup` — строгий JSON без неизвестных полей, не более 8 КиБ:

```json
{"csrf_token":"<из шага 2>","login":"owner","display_name":"Андрей","password":"<12–1024 символа>"}
```

`login` нормализуется (`trim`, нижний регистр) и должен соответствовать `^[a-z0-9._-]{3,64}$`; `display_name` — 1–100 символов без управляющих символов; `password` не обрезается и хешируется только Argon2id (ADR 0008). Пароль, хеш и токен сессии в ответы и журналы не попадают.

Ограничения запроса:

| Проверка | Поведение |
| --- | --- |
| `Host` | точный allowlist `127.0.0.1:8080`, `localhost:8080`; иначе JSON 404 `not_found` |
| `Origin` | обязателен, ровно один, точное совпадение с разрешённым локальным origin; иначе 403 `origin_not_allowed` |
| `Content-Type` | только `application/json`; иначе 415 `unsupported_media_type` |
| Тело | ≤ 8 КиБ, ровно один JSON-объект; иначе 413 `request_too_large` или 400 `invalid_request` |
| CSRF | cookie `fs_csrf` + токен в теле, подпись и срок 15 минут; иначе 403 `csrf_invalid` |
| Лимит | 5 попыток `POST` за 15 минут на адрес прямого соединения; иначе 429 `rate_limited` и `Retry-After` |

Лимит и CSRF-ключ живут в памяти процесса: после перезапуска Core API окно попыток начинается заново, а ранее выданная CSRF-пара недействительна — клиент запрашивает новую. Cookies `HttpOnly`, `SameSite=Lax`, `Path=/`, без `Domain`; `Secure` включается при HTTPS.

`X-Forwarded-For`, `Forwarded` и `X-Real-IP` не читаются и не считаются доказательством loopback-происхождения. Публикация gateway только на `127.0.0.1:8080` — сетевая граница; проверки `Host`, `Origin` и CSRF на Core API — HTTP-граница; источник истины о завершённой настройке — PostgreSQL. Полная модель и остаточные риски — `docs/adr/0013-setup-trust-boundary.md`.

После успешной настройки все три маршрута отвечают JSON 404 независимо от перезапуска. Пространства в состоянии `pending_deletion` и `purging` мастер не открывают.

Настройка через dev-сервер Vite (`http://127.0.0.1:5173`) требует явного разрешения origin; production-allowlist при этом не расширяется:

```powershell
# .env (local-only), затем перезапуск core-api
CORE_SETUP_DEV_ORIGIN=http://127.0.0.1:5173
```

Переменная принимает список loopback-origin через запятую. Внешние адреса и адреса без порта отклоняются при разборе конфигурации.

Сценарий 2.4 (реальные HTTP-проверки) выполняется на отдельном временном Compose-проекте, чтобы не создавать данные в рабочей базе:

```powershell
docker compose -p fs-setup-e2e -f compose.yaml -f setup-e2e.override.yaml up -d
# проверки через 127.0.0.1:18080, затем
docker compose -p fs-setup-e2e -f compose.yaml -f setup-e2e.override.yaml down
```

Override-файл создаётся вне репозитория и только для проверки; рабочее пространство и его тома он не затрагивает.

### Вход, сессии и смена пароля

После настройки владелец входит по логину и паролю. Пароль хешируется Argon2id (ADR 0008); в базе хранится только PHC-хеш. Успешный вход создаёт новую серверную сессию, а в PostgreSQL сохраняются только SHA-256 токена сессии и CSRF-токена.

| Шаг | Запрос | Успешный ответ |
| --- | --- | --- |
| 1. Получить доавторизационную CSRF-пару | `GET /api/v1/auth/csrf` | `200 {"csrf_token":"…"}` + cookie `fs_csrf`, 15 минут |
| 2. Войти | `POST /api/v1/auth/login` | `200` с `csrf_token`, `account`, `scope`, `membership`, `space` + cookie `fs_session` |
| 3. Текущий пользователь | `GET /api/v1/me` | `200` с теми же данными, кроме CSRF-токена |
| 4. Выйти | `POST /api/v1/auth/logout` | `200 {"status":"logged_out"}`, cookie очищена, сессия отозвана |
| 5. Сменить пароль | `POST /api/v1/auth/password` | `200 {"status":"password_changed","reauthentication_required":true}`, все сессии отозваны |

Тело входа — `{"csrf_token":"…","login":"owner","password":"…"}`; тело смены пароля — `{"current_password":"…","new_password":"…"}`. Для `logout` тело не используется, но запрос передаёт `Content-Type: application/json` и `X-CSRF-Token`. Логин нормализуется так же, как в мастере настройки; пароль — 12–1024 символа без требований к составу. Неверные учётные данные дают один и тот же 401 `invalid_credentials` без указания, существует ли логин. Для отсутствующего логина выполняется служебное Argon2id-хеширование, поэтому время ответа не выдаёт аккаунт. Тело входа и смены пароля — до 16 КиБ.

Сессия живёт 7 дней бездействия и не более 30 дней с момента создания; `last_seen_at` обновляется не чаще раза в час. Cookie `fs_session` — `HttpOnly`, `SameSite=Lax`, `Path=/`, без `Domain`; `Secure` включается при TLS на сервере или по `X-Forwarded-Proto: https` от gateway. Отозванная или истёкшая сессия даёт 401 `unauthenticated`; недоступность PostgreSQL — 503 `unavailable`, а не повод удалять cookie.

После входа CSRF привязан к сессии: изменяющие запросы (`logout`, `password`) передают токен из ответа входа в заголовке `X-CSRF-Token`; доавторизационная пара `fs_csrf` для них не подходит. Смена пароля требует текущий пароль, обновляет `password_changed_at` и одной транзакцией отзывает все сессии аккаунта, включая текущую.

Сессионный CSRF выводится из секрета сессии: `Base64URL(HMAC-SHA256(raw token, "familyspace:session-csrf:v1"))` (ADR 0014). В памяти вкладки токен теряется при перезагрузке, поэтому клиент после `GET /v1/me` восстанавливает его через `GET /v1/auth/session/csrf`. Маршрут требует действующую сессию, допускает отсутствующий `Origin` (same-origin GET) и при наличии проверяет его как единственный разрешённый; ответ `200 {"csrf_token":"…"}` идёт с `Cache-Control: no-store`, 401 — без действующей сессии, 503 — при недоступной базе. Все вкладки одной сессии получают одинаковый токен. Старые сессии получают `csrf_scheme='legacy'`; первое чтение атомарно переводит строку в `derived`, повторные и конкурентные чтения возвращают тот же токен, а прежний случайный CSRF после перехода не принимается. Токен не продлевает ни срок бездействия, ни абсолютный срок сессии.

Для аккаунта в `pending_deletion` или без активного членства вход выдаёт только `export_only`: данные членства и пространства не возвращаются. В `export_only` смена пароля отвечает 403 `forbidden`. Неудачный вход ограничен 10 попытками за 15 минут на нормализованный логин и адрес прямого соединения; ответ — 429 `rate_limited` с `Retry-After`, постоянной блокировки нет. `X-Forwarded-For`, `Forwarded` и `X-Real-IP` не учитываются. Лимит и доавторизационный CSRF-ключ живут в памяти процесса.

### Резервные коды и восстановление доступа

Настройка создаёт 10 одноразовых резервных кодов и возвращает их один раз в поле `recovery_codes` ответа `POST /api/v1/setup`. Каждый код содержит 100 случайных бит и кодируется 20 символами Crockford Base32 группами по пять через дефис. В PostgreSQL хранится только SHA-256 канонической формы: регистр, дефисы и пробелы на проверку не влияют, `I` и `L` читаются как `1`, `O` — как `0`, символ `U` отклоняется. По базе исходный код не восстанавливается.

| Шаг | Запрос | Успешный ответ |
| --- | --- | --- |
| 1. Получить CSRF-пару | `GET /api/v1/auth/csrf` | `200 {"csrf_token":"…"}` + cookie `fs_csrf`, 15 минут |
| 2. Проверить код | `POST /api/v1/auth/recovery/verify` | `200 {"status":"recovery_started","expires_at":…}` + HttpOnly cookie `fs_recovery` на 15 минут |
| 3. Установить пароль | `POST /api/v1/auth/recovery/password` | `200` с `status: "password_changed"`, `scope`, данными аккаунта и cookie `fs_session` |
| 4. Перевыпустить коды | `POST /api/v1/auth/recovery-codes/reissue` | `200 {"status":"recovery_codes_reissued","recovery_codes":[10 кодов]}` |

Тела запросов: проверка кода — `{"csrf_token":"…","code":"…"}`; новый пароль — `{"csrf_token":"…","new_password":"…"}`; перевыпуск — `{"current_password":"…"}` с заголовком `X-CSRF-Token` действующей сессии. Все три маршрута требуют ровно один разрешённый `Origin`, `Content-Type: application/json` и отвечают `Cache-Control: no-store`.

Поведение:

- успешная проверка кода одной транзакцией помечает код использованным, отзывает все сессии аккаунта, отменяет его незавершённую передачу владения и создаёт grant; grant хранится в PostgreSQL только как SHA-256 и не является сессией — `/v1/me` с одной cookie `fs_recovery` отвечает 401;
- использованный, удалённый перевыпуском или чужой код дают один и тот же 401 `invalid_recovery_code`; незавершённая смена пароля код в оборот не возвращает;
- `POST /api/v1/auth/recovery/password` принимает только действующий grant, проверяет пароль 12–1024 символа, одной транзакцией записывает Argon2id-хеш, обновляет `password_changed_at` и гасит grant, после чего выдаёт новую сессию; `scope` (`full` или `export_only`) вычисляется на сервере по состоянию аккаунта, членства и пространства. Истёкший или использованный grant — 401 `recovery_invalid`, короткий пароль — 400 без гашения grant;
- перевыпуск доступен только полной сессии (`export_only` — 403 `forbidden`), требует текущий пароль и одной транзакцией удаляет прежние коды и записывает новый набор; новые коды показываются один раз;
- проверка кода ограничена 5 попытками за 15 минут на адрес прямого соединения; ответ — 429 `rate_limited` с `Retry-After`. `X-Forwarded-For`, `Forwarded` и `X-Real-IP` отдельные окна не создают.

### owner-recover

`owner-recover` — локальная аварийная команда Core API, а не HTTP-маршрут: запросы на `/api/v1/owner-recover` получают JSON 404. Команда нацелена только на аккаунт текущего владельца, который определяется по `spaces.owner_membership_id` → `memberships.account_id`.

```powershell
docker compose exec core-api /usr/local/bin/core owner-recover
# или в отдельном контейнере:
docker compose run --rm --no-deps core-api owner-recover
```

Пароль вводится дважды и на терминале не отображается при запуске без `-T`: команда проверяет, что stdin является терминалом, и читает его через `term.ReadPassword`. Если stdin не является терминалом (`-T` или pipe), читаются две строки, поэтому пароль не попадает в аргументы и историю команд, но ввод в этом режиме не скрывается. Аргументы командной строки и переменные окружения для пароля не принимаются.

Одна транзакция заменяет пароль текущего владельца, отзывает его сессии, удаляет резервные коды, помечает действующие grants истёкшими, отменяет незавершённую передачу владения и записывает событие `owner_recover` в аудит без логина, хешей, кодов, токенов, IP и user agent. Команда не создаёт аккаунты, не меняет роли и указатель владельца, не переносит владение и не отменяет удаление пространства. Коды других аккаунтов не затрагиваются. Код возврата: 0 — пароль изменён, 1 — отказ или недоступная база без изменений, 2 — недопустимые аргументы.


### Приглашения и роли

Приглашение второго участника — одноразовая ссылка на 48 часов. Выпуск и отзыв доступны только текущему владельцу: владелец определяется по `spaces.owner_membership_id` и активному членству, а не по номеру слота. Участник и `export_only`-сессия получают 403 `forbidden`; без действующей сессии — 401 `unauthenticated`.

| Шаг | Запрос | Ответ |
| --- | --- | --- |
| 1. Выпустить | `POST /api/v1/invitations` с сессией, `Origin` и `X-CSRF-Token` | `201` с одноразовым `token`, `created_at`, `expires_at` и `Cache-Control: no-store` |
| 2. Прочитать действующее | `GET /api/v1/invitations/current` | `200 {"invitation":{"status":"active","created_at":"…","expires_at":"…"}}` или `{"invitation":null}`; сырого токена нет |
| 3. Отозвать | `DELETE /api/v1/invitations/current` с теми же проверками | `200 {"status":"invitation_revoked"}` или `{"status":"no_active_invitation"}` |
| 4. Получить CSRF | `GET /api/v1/auth/csrf` | `200 {"csrf_token":"…"}` + cookie `fs_csrf`, 15 минут |
| 5. Активировать | `POST /api/v1/invitations/activate` с `csrf_token`, `token`, `login`, `display_name`, `password` | `201` с сессией участника, ролью `member`, слотом 2 и `recovery_codes` (10 кодов) |

Поведение:

- на пространство допускается одно активное приглашение: новый выпуск одной транзакцией отзывает предыдущее; отзыв идемпотентен, использованные приглашения и созданные членства не затрагиваются;
- токен содержит 256 случайных бит и кодируется 43 символами base64url; в PostgreSQL хранится только SHA-256. Сырой токен возвращается ровно один раз — в успешном ответе выпуска `201` с `Cache-Control: no-store` — и далее передаётся только в URL fragment клиента и теле `POST /v1/invitations/activate`; path и query не используются, в журналах, текстах ошибок и остальных ответах токен отсутствует. Это единственное исключение из правила «в ответах нет токенов приглашений» и оно не распространяется на токены сессий и сервисные секреты;
- неизвестный, использованный, отозванный и просроченный токен дают одинаковый `409 invitation_invalid`; занятый слот — `409 space_full`, занятый логин — `409 login_unavailable`, незавершённая передача владения — `409 ownership_transfer_pending`;
- активация создаёт аккаунт, активное членство слота 2, 10 резервных кодов и погашает приглашение одной транзакцией; сессия выдаётся после `COMMIT`. Если выдача сессии не удалась, аккаунт, членство и коды сохраняются, ответ содержит `session_issued: false`, `reauthentication_required: true` и тот же набор `recovery_codes`, а вход по паролю работает обычным способом;
- подпись участника выдаётся монотонным счётчиком пространства (`Участник 2`, `Участник 3`, ...); она не содержит персональных данных и не повторяется после очистки прежнего членства.

### Передача владения, выход и исключение

Передача владения требует согласия обеих сторон и подтверждения паролем. Владелец определяется по `spaces.owner_membership_id`, а не по номеру слота; участник подтверждения определяется сервером по активному членству, а не телом запроса.

| Шаг | Запрос | Ответ |
| --- | --- | --- |
| 1. Инициировать | `POST /api/v1/ownership-transfer` с `{"current_password":"…"}`, сессией, `Origin` и `X-CSRF-Token` | `200 {"status":"ownership_transfer_pending","initiated_at":"…","expires_at":"…"}` |
| 2. Подтвердить | `POST /api/v1/ownership-transfer/confirm` с паролем участника | `200 {"status":"ownership_transfer_confirmed","reauthentication_required":true}`, cookie очищена |
| 3. Отменить или отклонить | `DELETE /api/v1/ownership-transfer` | `200` с `ownership_transfer_cancelled`, `ownership_transfer_expired` или `no_pending_ownership_transfer` |
| 4. Выйти участником | `POST /api/v1/membership/leave` | `200` с `membership_ended`, `ended_at`, `purge_due_at`; cookie очищена |
| 5. Исключить владельцем | `DELETE /api/v1/members/{membership_id}` | `200` с `membership_ended` или `membership_already_ended` |

Поведение:

- передача живёт ровно 24 часа; инициация и подтверждение проверяют пароль и состояние пространства, отзывают активные приглашения и уведомляют сторону; подтверждение атомарно меняет `owner_membership_id`, отзывает сессии обоих аккаунтов и требует повторного входа;
- отмена, отклонение, просрочка, смена пароля и использование резервного кода переводят передачу в `cancelled`/`expired` и не меняют роли;
- владелец не может выйти без передачи роли или удаления пространства — `409 owner_cannot_leave`; исключить владельца нельзя — `409 cannot_remove_owner`;
- выход и исключение завершают членство, освобождают слот, отзывают сессии и переводят аккаунт в `pending_deletion`; `purge_due_at = ended_at + 720 часов` и не продлевается входом, экспортом или удалением пространства;
- исключённый и вышедший входят только в `export_only`, видят уведомления о причине и сроке хранения, но не получают доступа к пространству;
- незавершённая и неистёкшая передача блокирует изменение состава и повторную передачу (`409 ownership_transfer_pending`); после 24 часов запрет снимается, а сама передача переводится в `expired` при следующем обращении к ней; подтверждение и запуск удаления сериализуются блокировкой строки пространства, поэтому успешен только один переход;
- уведомления хранятся в PostgreSQL и доступны `GET /v1/notifications` полной сессии и `export_only`; email, push и внешние каналы не используются, факт прочтения не гарантируется.

### Экспорт данных аккаунта

Логический формат экспорта версии 1 утверждён владельцем 2026-11-22. Архив — ZIP, который собирает стандартная библиотека Go; способ сжатия не является частью контракта. Внутри обязательны `manifest.json`, `account.json` и `README.txt`; `shared/` и `media/` — логические разделы, в текущей версии они пусты и отдельными записями ZIP не создаются.

| Шаг | Запрос | Ответ |
| --- | --- | --- |
| 1. Создать архив | `POST /api/v1/export` с сессией, `Origin`, `Content-Type: application/json` и `X-CSRF-Token`; тело пустое или `{}` | `201 {"status":"export_created","token":"…","created_at":"…","expires_at":"…","download_path":"/v1/export/…"}` |
| 2. Скачать один раз | `GET /api/v1/export/{token}` с действующей сессией того же аккаунта | `200`, `Content-Type: application/zip`, `Content-Disposition: attachment`, `Cache-Control: no-store` |

`download_path` в ответе создания указан относительно Core API (`/v1/export/…`); при обращении через gateway к нему добавляется внешний префикс `/api`. Одноразовый секрет — поле `token`; остальные поля лишь описывают созданный артефакт.

Поведение:

- `account_id` в запросе не принимается: личность берётся только из серверной сессии. Владелец не может запросить экспорт участника, а участник — данные владельца; `export_only` получает только собственные данные и собственные вклады.
- `manifest.json` содержит `format_version: 1`, `generated_at`, `account_id`, `space_id` (`null` при отсутствии связи), `mode` (`active` или `excluded`), `files` с путём, SHA-256 и размером, а также `sections.shared`/`sections.media` с числом записей. Манифест не хеширует сам себя: его целостность покрывает CRC-32 ZIP.
- `account.json` содержит `account`, `membership` (`null`, если членства нет) и `notifications`. Паролей, их хешей, сессионных токенов, CSRF-секретов, резервных кодов, grant-токенов, DSN, S3-ключей и сервисных секретов в архиве нет. Даты — RFC 3339 в UTC с дробными секундами до микросекунд (0–6 знаков); отсутствующие значения — `null`, пустые коллекции — `[]`.
- Артефакт хранится в приватном S3-префиксе `exports/<account_id>/<random>`; в PostgreSQL сохраняется только SHA-256 одноразового токена. Сырой токен возвращается один раз и не попадает в журналы: путь `/v1/export/{token}` в access-логе редактируется.
- `expires_at = min(created_at + 24 часа, authority_end)`. Для `pending_deletion` аккаунта предел — `accounts.purge_due_at`; для завершённого членства — `memberships.purge_due_at`; для активного участника пространства в `pending_deletion` — `spaces.purge_effective_at`, при его отсутствии `purge_not_before`; для активного участника в `purging` или `purged` полномочия считаются истёкшими. Если обязательный срок полномочий определить нельзя, экспорт не создаётся. Доступ не переживает срок полномочий, даже если 24 часа ещё не прошли.
- Токен погашается условным `UPDATE` до чтения S3. Ссылка одноразовая: при отказе хранилища или обрыве передачи повторное скачивание этой ссылкой не обещается — создаётся новый экспорт, пока действуют полномочия.
- Неизвестный, уже использованный, истёкший или чужой токен даёт `404 not_found`; отсутствие или отзыв сессии — `401 unauthenticated`; истёкшие полномочия при создании — `403 export_not_available`; превышение инженерного предела размера — `413 export_too_large`; превышение частоты создания или занятость сборки — `429 rate_limited` с `Retry-After`; неопределённый обязательный срок полномочий, отказ PostgreSQL или S3 — `503 unavailable`. `HEAD /v1/export/{token}` отвечает `405` с `Allow: GET` и не расходует токен.
- Инженерные пределы защищают процесс, временный диск и S3, а не задают продуктовый тариф: создание архива — не более 2 минут, операция S3 при создании, сверке и очистке — 60 секунд, скачивание — не более 2 минут, сверка и очистка — по 2 минуты; одновременно собирается не более 2 архивов; один временный файл и итоговый ZIP — до 64 MiB каждый; снимок уведомлений — до 1000 строк и 8 MiB payload; создание — не более 5 раз на аккаунт за скользящие 15 минут. Превышение размера или аномальный снимок уведомлений не создают артефакт (`413 export_too_large`), окно частоты истекает без постоянной блокировки. Пределы заданы в коде и не настраиваются переменными окружения.
- `notifications.payload` экспортируется только по явному allowlist для каждого известного типа уведомления: разрешены лишь скалярные строки с проверкой закрытого значения или даты RFC 3339 UTC. Неизвестное поле, вложенный объект, неверное значение и неизвестный тип в экспорт не попадают (`payload` — `{}`). Пароли, их хеши, токены, резервные коды, сессии, DSN и данные чужого аккаунта не экспортируются независимо от содержимого таблицы.
- При старте и далее раз в 15 минут выполняется сверка префикса `exports/` с PostgreSQL: объекты без строки артефакта удаляются, объекты с любой строкой сохраняются, отсутствующий при удалении объект считается успехом. Создание архива и сверка сериализуются транзакционной advisory-блокировкой PostgreSQL, поэтому незавершённая загрузка не может быть удалена как осиротевшая; фиксированный grace period не используется. Отказ S3 не теряет возможность повторить проход, а осиротевший объект никогда не выдаётся по HTTP. Очистка истёкших артефактов выполняется тем же циклом: удаляет объект S3 и переводит строку в `state = 'expired'` через `FOR UPDATE SKIP LOCKED`. Строки PostgreSQL сохраняются для аудита и удаляются при очистке аккаунта.
- Совместимые дополнения (новые файлы `shared/`/`media/`, новые значения `notifications.kind`, новые необязательные поля) не меняют версию; удаление или переименование обязательного поля, смена типа или смысла требует новой версии. Неизвестная `format_version` отвергается явно.

### Очистка аккаунта по сроку

Аккаунт в `pending_deletion` очищается автоматически, когда наступает `purge_due_at = ended_at + 720 часов`. Проход выполняет планировщик Core API: сразу при старте (это продолжает очистку после перезапуска) и далее каждые 5 минут. Один проход ограничен 2 минутами, одна операция S3 — 60 секундами, за проход обрабатывается до 50 аккаунтов. Состояние пространства (`active`, `pending_deletion`, `purging`) срок аккаунта не меняет и очистку не откладывает.

- Выборка и сравнение срока выполняются по часам сервиса: `state = 'pending_deletion' AND purge_due_at <= now`. Системные часы и время PostgreSQL не меняются; в тестах используется управляемое время.
- Объекты S3 определяются по строкам `export_artifacts` и по листингу приватного префикса `exports/<account_id>/`. Ключ вне префикса этого аккаунта останавливает очистку, чужие объекты не удаляются. Объекты удаляются до транзакции PostgreSQL; отсутствующий объект считается успехом, повтор после сбоя продолжает очистку.
- Транзакция удаляет событие `membership_ended` этого аккаунта и события с логином, именем, `account_id` или id членства в `metadata`, обнуляет `audit_events.actor_membership_id`, удаляет сессии, резервные коды, recovery grants, уведомления, строки артефактов и завершённые членства, затем строку аккаунта. Остальные события аудита сохраняются без ссылки на членство и ограничены сроком 90 суток. Активное членство означает нарушенный инвариант: оно проверяется до удаления объектов S3 и повторно в транзакции, очистка останавливается до разбора, членство не удаляется молча.
- Ключи удалённых объектов убираются из `purge_objects` пространства. Незавершённая очистка пространства после этого продолжается без ошибки «ключ вне пространства», даже если манифест был построен до удаления аккаунта.
- Очистка аккаунтов и очистка пространства используют общую advisory-блокировку прохода, поэтому не выполняются одновременно. Это исключает взаимоблокировку транзакций, удаляющих членства и аккаунты в разном порядке. Создание и сверка экспорта используют отдельную блокировку сверки.
- Отказ PostgreSQL или S3 не оставляет частично зафиксированной очистки: объекты S3 удаляются идемпотентно, строки PostgreSQL — одной транзакцией. При откате PostgreSQL после удаления объекта строка артефакта остаётся, а объект уже удалён; повтор завершает очистку, и доступ к артефакту этим не продлевается. Пока S3 недоступен, проход повторяется, а данные аккаунта не удаляются; аккаунт после срока недоступен для входа и экспорта.
- Доменных публикаций этапа 2 нет. Контракт `author_id uuid NULL REFERENCES accounts (id) ON DELETE SET NULL` и `author_alias text NOT NULL` проверяется интеграционным тестом на временной таблице: после очистки аккаунта `author_id` равен `NULL`, `author_alias` и строка публикации сохранены. Отдельный сценарий проверяет то же при пространстве в `pending_deletion` и подтверждает, что запуск и отмена удаления пространства не меняют срок очистки аккаунта. Это проверка будущего контракта, а не реализованная лента или публикации. Доменного API общих материалов нет, поэтому запрет их изменения в `pending_deletion` проверен на действующих маршрутах (приглашение, выход, исключение, передача, удаление), а не на публикациях.
- Аудит (задачи 9.3–9.4) реализован и принят владельцем 2026-11-24: закрытый allowlist событий и значений `metadata` проверяется ограничением схемы, индекс `audit_events (at)` обслуживает срок, события старше 90 × 24 часов удаляются при старте и далее раз в час батчами (`internal/auditretention`). Очистка пространства удаляет связанные события раньше срока, очистка аккаунта — событие окончания членства и события с персональными идентификаторами. Миграция `00009` удаляет исторические строки, не проходящие allowlist. Матрица «операция → событие → поля → тест» — в `design.md`; вход, восстановление, приглашения и экспорт намеренно не пишут аудит. Резервные копии вне охвата.

### Внутренний маршрут проверки сессии

Chat не читает базу Core API и не доверяет cookie самостоятельно: на каждом защищённом запросе он вызывает `POST /_internal/v1/sessions/validate` по внутреннему адресу `http://core-api:8080` и передаёт токен в теле, а сервисный секрет — в заголовке `X-Internal-Secret`. Маршрут не публикуется: gateway отвечает на `/_internal`, `/api/_internal` и `/chat/_internal` JSON 404 до проксирования.

| Что | Значение |
| --- | --- |
| Запрос | `{"session_token":"…"}`, `Content-Type: application/json`, ровно одно тело, не более 4 КиБ, неизвестные поля отклоняются |
| Успех | `200 {"account_id","space_id","role","expires_at"}` — только эти четыре поля |
| Роль | `owner` по актуальному `spaces.owner_membership_id`, иначе `member`; берётся из PostgreSQL при каждой проверке |
| `expires_at` | `min(absolute_expires_at, last_seen_at + 7 суток)`; проверка не создаёт сессию и не продлевает абсолютный срок |
| Активность | используется существующий `session.Authenticate`, поэтому `last_seen_at` обновляется не чаще раза в час, как у любого аутентифицированного запроса |
| Отказы | `401 unauthenticated` (нет, отозвана или просрочена), `401 invalid_service_secret` (неверный сервисный секрет), `403 forbidden` для `export_only`, `405` с `Allow: POST`, `400`/`413`/`415` для формата, `503 unavailable` при недоступной базе |
| Заголовки | `Cache-Control: no-store` на любом ответе |

`SERVICE_INTERNAL_SECRET` обязателен для `core serve` и `chat serve`: значение длиной 32–512 байт, отсутствие или неверная длина останавливают запуск, а подкоманда `migrate` секрет не требует. Секрет передаётся только сервисам `core-api` и `chat`; gateway, Vite, PWA и build args его не получают, в URL, cookie, ответы и журналы он не попадает. Сравнение — за постоянное время. Встроенного значения по умолчанию нет.

Chat принимает `200` только при точном контракте: ровно один JSON-объект, только четыре поля, уникальные ключи, `account_id`/`space_id` в формате UUID, роль `owner` или `member`, срок по RFC 3339 в будущем, тело не больше 8 КиБ. Любое отклонение — `503`, доступа нет. Отзыв и сроки проверяются раньше полномочий: отозванная или просроченная `export_only`-сессия получает `401`, а действительная `export_only` — `403`.

Ротация утверждена владельцем 2026-11-24: ручная смена с допустимой кратковременной недоступностью — новое значение задаётся сразу для Core API и Chat, оба контейнера пересоздаются (`docker compose up -d --no-deps --force-recreate core-api chat`), в окно пересоздания защищённые маршруты Chat отвечают `503`; при несовпадении секретов Chat также отвечает `503` и не выдаёт доступ; после согласованной смены Core API и Chat восстанавливают работу, старый секрет больше не принимается. При остановленном Chat gateway сохраняет существующий контракт недоступности upstream: `/chat/*` отвечает `502`. Автоматическая ротация без простоя перенесена на production-этап; необходимость её реализации будет отдельно рассмотрена перед production-развёртыванием. Процедура проверена на изолированном Compose-проекте; реальный рабочий секрет для приёмки не менялся (см. `docs/TECH_DEBT.md`).

Проверки: unit-тесты маршрута и клиента, интеграционные тесты на реальной PostgreSQL (владелец/участник, отозванные и просроченные сессии, `export_only`, недоступная база, роль после передачи владения), `tools/cmd/internalguard` со счётчиками upstream и `tools/cmd/acceptance` на реальном стеке.

### Миграции PostgreSQL

Схему Core API приводит в порядок подкоманда `core migrate`. Подкоманда `serve` миграции не выполняет: схема обновляется отдельным шагом раньше старта сервиса, а не при обработке первого запроса.

| Что | Значение |
| --- | --- |
| Библиотека миграций | `github.com/pressly/goose/v3 v3.30.1` как библиотека; отдельного CLI нет |
| Драйвер PostgreSQL | `github.com/jackc/pgx/v5`; для `database/sql` — `pgx/v5/stdlib` |
| Каталог миграций в репозитории | `backend/core/migrations` |
| Каталог миграций в образе | `/app/migrations`; переопределяется флагом `--dir` |
| Сервис Compose | `migrate-core`: one-shot, `restart: "no"`, портов не публикует |
| Порядок запуска | `core-api` стартует после `migrate-core: service_completed_successfully` |
| Учёт применённых версий | таблица `goose_db_version` в базе `familyspace` |
| Блокировка | сессионная advisory-блокировка PostgreSQL, `--lock-timeout` по умолчанию `30s` |

Поведение:

- Baseline-миграция `00001_baseline.sql` содержит единственный `SELECT 1`: доменных таблиц она не создаёт, а фиксирует версию 1 в стандартной `goose_db_version`. Это нужно потому, что goose с пустым каталогом миграций завершается ошибкой `no migrations found` и служебную таблицу не создаёт.
- Доменные миграции раздела 1 схемы доступа: `00002_spaces_accounts_memberships.sql` (`spaces`, `accounts`, `memberships`, ограничения единственного пространства, слотов и владельца), `00003_sessions_recovery.sql` (`sessions`, `recovery_codes`, `recovery_grants`), `00004_invitations_transfers.sql` (`invitations`, `ownership_transfers`), `00005_export_purge_audit.sql` (`export_artifacts`, `purge_objects`, `audit_events`), `00009_audit_retention.sql` (allowlist событий и `metadata`, индекс `at`). Они создают только схему хранения; аутентификация, HTTP-маршруты и бизнес-логика этапа 2 в них отсутствуют.
- `00006_author_alias_seq.sql` добавляет в `spaces` монотонный счётчик подписи участника; существующие пространства продолжают нумерацию с максимальной уже выданной подписи. Счётчик переживает очистку членств, поэтому номера `Участник N` не повторяются.
- `00007_notifications.sql` создаёт таблицу `notifications`: получатель, пространство, тип события, безопасный JSON-контекст и время. Строка удаляется вместе с аккаунтом; `space_id` обнуляется при очистке пространства, чтобы уведомление о причине и сроке пережило пространство в окне экспорта исключённого.
- `00010_session_csrf_scheme.sql` добавляет в `sessions` столбец `csrf_scheme` (`legacy`/`derived`): старые строки помечаются `legacy` и переводятся при первом чтении `GET /v1/auth/session/csrf`, новые сессии сразу создаются как `derived` (ADR 0014). Миграция только вперёд, откат не предусмотрен.
- Повторный запуск не применяет ничего заново: в журнале `"applied":0`, состав `goose_db_version` не меняется. Уже применённая миграция не перезаписывается и не редактируется — исправление оформляется новой миграцией.
- Каждая миграция по умолчанию выполняется в транзакции. Ошибка откатывает изменения этой миграции, запись о её применении не появляется, а в журнале называются версия и файл (`миграция 1 (00001_broken.sql)`). Для файла с `-- +goose NO TRANSACTION` такого автоматического отката нет: последствия нужно устранять явно.
- Сессионная advisory-блокировка (`pg_try_advisory_lock` с идентификатором goose `4097083626`) удерживается на всей критической секции применения. Поэтому два процесса миграции не могут применять одну версию одновременно: второй ждёт освобождения и после него видит уже применённые версии. Ожидание ограничено `--lock-timeout`; по истечении процесс завершается с кодом 1 и сообщением `не удалось получить блокировку миграций за 30s`. Блокировка снимается при завершении сессии, а при обрыве соединения PostgreSQL освобождает её сам.
- Ошибки не раскрывают строку подключения и пароль: для отказа соединения выводится `PostgreSQL недоступен`, для неуспешной миграции — версия и имя файла.

Команды выполняются из корня репозитория в PowerShell. Go и PostgreSQL на хост-машине не нужны: всё работает внутри контейнеров.

Запуск PostgreSQL и ожидание готовности:

```powershell
docker compose up -d postgres
docker compose ps postgres
```

Первый запуск миграций (на базе без `goose_db_version` в журнале будет `"applied":1`):

```powershell
docker compose run --rm migrate-core
```

Повторный запуск (ожидается `"applied":0` и неизменный состав версий):

```powershell
docker compose run --rm migrate-core
```

Обратите внимание: `docker compose run` заменяет команду сервиса целиком. Чтобы передать флаги подкоманде, её нужно указать явно, например `docker compose run --rm migrate-core migrate --lock-timeout 5s`.

Состояние one-shot контейнера и журнал запуска из `docker compose up` (`run` печатает журнал в консоль, а его контейнер удаляется флагом `--rm`):

```powershell
docker compose ps -a migrate-core
docker compose logs --no-color migrate-core
```

Чтение применённых версий:

```powershell
docker compose exec -T postgres psql --username postgres --dbname familyspace `
  -c "SELECT id, version_id, is_applied, tstamp FROM goose_db_version ORDER BY id;"
```

Проверка первого применения без риска для рабочих данных — во временной базе, которая создаётся и удаляется этой же процедурой:

```powershell
$db = "fs_probe_$(Get-Random -Minimum 100000 -Maximum 999999)"
$password = (Select-String -Path .env -Pattern '^CORE_DB_PASSWORD=(.*)$').Matches.Groups[1].Value
docker compose exec -T postgres psql --username postgres --dbname postgres -c "CREATE DATABASE $db OWNER familyspace_core"
docker compose run --rm -e "CORE_DATABASE_DSN=postgres://familyspace_core:${password}@postgres:5432/${db}?sslmode=disable" migrate-core
docker compose exec -T postgres psql --username postgres --dbname $db -c "SELECT id, version_id, is_applied FROM goose_db_version ORDER BY id;"
docker compose exec -T postgres psql --username postgres --dbname postgres -c "DROP DATABASE $db"
```

Если пароль роли содержит символы с URL-значением (`@`, `:`, `/`, `?`, `#`), в строке подключения его нужно закодировать; пароль в выводе команд не печатается.

### Сборка образа

```powershell
docker build --build-arg VERSION=local --build-arg COMMIT=$(git rev-parse --short HEAD) -t familyspace-core:local backend/core
```

Версия и коммит передаются через `-ldflags` и возвращаются в `GET /v1/info`.

### Запуск и проверка

PostgreSQL и хранилище не публикуют порты на хост, поэтому контейнер Core API запускается в сети Compose и обращается к зависимостям по именам сервисов. Команде `serve` нужны и DSN, и пять S3-переменных; `--env-file .env` передаёт последние из локального окружения:

```powershell
$coreDbPassword = (Select-String -Path .env -Pattern '^CORE_DB_PASSWORD=(.*)$').Matches.Groups[1].Value
docker run -d --rm --name familyspace-core-local --network familyspace_default -p 127.0.0.1:18080:8080 `
  --env-file .env `
  -e CORE_DATABASE_DSN="postgres://familyspace_core:${coreDbPassword}@postgres:5432/familyspace?sslmode=disable" `
  familyspace-core:local

Invoke-RestMethod http://127.0.0.1:18080/healthz
Invoke-RestMethod http://127.0.0.1:18080/readyz
Invoke-RestMethod http://127.0.0.1:18080/v1/status
docker exec familyspace-core-local core healthcheck --url http://127.0.0.1:8080/readyz
```

При доступных базе и бакете `/readyz` отвечает 200 с `database: ok` и `storage: ok`. Проверка отказа и восстановления без перезапуска сервиса:

```powershell
docker compose stop postgres
Invoke-WebRequest http://127.0.0.1:18080/readyz -SkipHttpErrorCheck   # 503, database: failed
Invoke-WebRequest http://127.0.0.1:18080/healthz -SkipHttpErrorCheck  # 200
docker compose start postgres                                        # дождаться healthy: готовность вернётся без перезапуска Core API

docker compose stop storage
Invoke-WebRequest http://127.0.0.1:18080/readyz -SkipHttpErrorCheck   # 503, database: ok, storage: failed
docker compose start storage                                         # после healthy — снова 200

docker stop familyspace-core-local
```

`CORE_DATABASE_DSN` и пять `S3_*` обязательны: без любого из параметров процесс завершается с ненулевым кодом и сообщением, называющим параметр, но не его значение. Неверные учётные данные не роняют сервис: готовность не подтверждается, пока подключение не начнёт проходить. Ответы `/readyz` и `/v1/status` и журнал не содержат DSN, пароля, адреса базы, S3-endpoint и ключей. Порт `127.0.0.1:18080` публикуется только для этой ручной проверки. В distroless-образе нет `curl`, поэтому HTTP-проверку выполняет сам бинарник подкомандой `healthcheck`.

### Модульные тесты

Go на хост-машине не требуется:

```powershell
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go test ./...
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go vet ./...
docker run --rm -v "${PWD}/backend/core:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go mod verify
```

Модульные тесты не обращаются к PostgreSQL и хранилищу: проверка базы описана тестами на недоступный адрес и отменённый контекст. Интеграционные тесты вынесены под build tag `integration` и здесь не запускаются — см. [Интеграционные тесты](#интеграционные-тесты). При установленном Go 1.26.11 те же команды выполняются в каталоге `backend/core` напрямую.

### Интеграционные тесты

Интеграционные тесты лежат в `backend/core/internal/integration` и отделены build tag `integration`. Без тега этот пакет не компилирует ни один тест (`go test ./...` показывает `[no test files]`), поэтому обычная проверка не требует PostgreSQL и хранилища. С тегом нужны настоящие зависимости из Compose: PostgreSQL 18.7 и SeaweedFS 4.54. Заглушек СУБД и S3 нет: SQL-запросы выполняет реальный сервер, объектные операции идут через AWS SDK против реального хранилища.

| Что | Значение |
| --- | --- |
| Build tag | `integration` |
| Файлы | `backend/core/internal/integration/*_integration_test.go`; `doc.go` держит пакет собираемым без тестов |
| Конфигурация подключения | `CORE_DATABASE_DSN` и пять `S3_*`; отсутствие параметра — падение теста, а не пропуск |
| База и роль | PostgreSQL 18.7, база `familyspace`, роль `familyspace_core` без прав суперпользователя |
| Хранилище | SeaweedFS 4.54, бакет из `S3_BUCKET`, уже созданный `storage-init` |
| Сервис Compose | `core-integration-test`: профиль `test`, обычным `docker compose up` не запускается, портов не публикует, зависит от `storage-init: service_completed_successfully` |
| Изоляция данных | уникальная схема `fs_it_<16 hex>` на каждый тест; уникальные ключи `fs_it/object-<16 hex>` на каждый объект |
| Заглушки | нет; транспортная недоступность БД моделируется TCP-релеем, SQL уходит в реальную базу, объекты — в реальный бакет |

Полный набор без установки Go на хост:

```powershell
docker compose run --rm core-integration-test
```

Сервис выполняет `go test -tags=integration -count=1 -timeout=3m ./...`. Без тега выполняется обычная команда `go test ./...` из раздела [Модульные тесты](#модульные-тесты): пакет `internal/integration` в ней не участвует. Отдельный интеграционный тест запускается так же, но с явной командой — `docker compose run` заменяет команду сервиса целиком.

```powershell
docker compose run --rm core-integration-test `
  go test -tags=integration -count=1 -run 'TestReadinessTracksRealPostgresAvailability' -v ./internal/integration/
```

Изоляция и очистка: каждый тест создаёт схему `fs_it_<16 hex>`, проверяет её отсутствие до создания, владельца `familyspace_core` и фактический `search_path`. В `t.Cleanup` удаляется только эта схема: имя сверяется с шаблоном и владельцем, экранируется и подтверждается отсутствием после удаления; `CASCADE` нужен из-за serial-последовательности служебной таблицы goose и затрагивает только объекты этой схемы. Снимки объектов `public` и `public.goose_db_version` сравниваются до и после теста. База `familyspace_chat` не используется. После обычного прогона временных схем не остаётся:

```powershell
docker compose exec -T postgres psql --username postgres --dbname familyspace `
  -c "SELECT nspname, pg_get_userbyid(nspowner) AS owner FROM pg_namespace WHERE nspname LIKE 'fs_it_%';"
```

Тестовые объекты удаляются поштучно: `t.Cleanup` удаляет только собственный ключ, сверяя его с шаблоном `fs_it/object-<16 hex>`, и подтверждает отсутствие после удаления. Массовой очистки префикса и удаления бакета нет; соседний объект при очистке не затрагивается — это проверяет отдельный тест.

Ожидаемое поведение при проблемах с базой: отсутствие `CORE_DATABASE_DSN`, недоступный сервер и неверные учётные данные дают **падение теста**, а не пропуск. Сообщение называет роль и базу, пароль и строка подключения заменяются. Если роль не `familyspace_core`, у роли есть права суперпользователя или выбрана другая база, тест тоже падает: иначе проверка изоляции ничего не доказывает. Отсутствие любой из пяти `S3_*` или недоступный бакет — тоже падение с названием параметра или безопасной причиной, без значений ключей и endpoint.

Что покрыто:

| Группа | Сценарий | Что подтверждается |
| --- | --- | --- |
| Миграции | первое применение | `"applied":1`, в схеме только `goose_db_version`, версии 0 и 1, `public` не изменён |
| Миграции | повторный запуск | `"applied":0`, состав `goose_db_version` идентичен состоянию до запуска |
| Миграции | параллельный запуск | два независимых запуска пересекаются по времени, маркер создан один раз, версия 1 записана один раз |
| Миграции | ошибка и откат | `ErrMigrationFailed` с версией и файлом, DDL откатился, осталась только версия 0, секретов в ошибке нет |
| Readiness | PostgreSQL недоступна | `/readyz` 503 `database: failed`, `/healthz` 200, `/v1/status` 503 |
| Readiness | PostgreSQL восстановлена | `/readyz` 200 `database: ok` без перезапуска, `/v1/status` 200 |
| Readiness | повторная недоступность | `/readyz` и `/v1/status` снова 503, `/healthz` остаётся 200 |
| Хранилище | жизненный цикл объекта | отсутствие до записи, `Put`, `Head` с размером и метаданными, `Get` с побайтовым совпадением, `Delete`, `Head` → 404 |
| Хранилище | анонимный доступ | неподписанные GET и LIST получают 401/403 и не раскрывают тело объекта и ключ |
| Хранилище | отсутствующий бакет | `HeadBucket` → категория `not_found`, `/readyz` и `/v1/status` 503 `storage: failed`, `/healthz` 200, бакет не создаётся |
| Изоляция | своя база | подключение к `familyspace`, `SELECT 1` и `current_database()` дают ожидаемый результат |
| Изоляция | чужая база | подключение к `familyspace_chat` отклонено с SQLSTATE `42501`, у `PUBLIC` нет `CONNECT` |

Недоступность в тестах readiness — реальная транспортная ошибка: пул направлен через TCP-релей в тестовом процессе, релей не формирует ни одного ответа PostgreSQL, а SQL-запросы выполняет настоящая база. Хранилище покрыто контрактными тестами задачи 5.3; интеграционные тесты и документация Chat — задача 6.4, см. раздел [Chat](#chat).

### Диагностика Core API

| Симптом | Безопасное действие |
| --- | --- |
| `postgres` не в состоянии `healthy` | `docker compose ps postgres`, затем `docker compose logs --no-color postgres`; поднять сервис `docker compose up -d postgres`. Тома не удалять: обычный `docker compose down` данные сохраняет |
| `storage` не в состоянии `healthy` | `docker compose ps storage`, затем `docker compose logs --no-color storage`. Проверить бакет без создания: `docker compose run --rm storage-init --check`. Тома не удалять |
| `storage: failed` с сообщением `бакет не найден` | Проверить `S3_BUCKET` в `.env` и что `storage-init` завершился с кодом 0. Не запускать `storage-init` без флагов с проверяемым отсутствующим именем: он создаст бакет |
| Сообщение `не заданы обязательные переменные окружения: S3_...` | В `.env` не хватает одной из пяти S3-переменных. Сверить с `.env.example`, затем пересоздать `core-api` без сборки |
| Сообщение `не задан обязательный параметр CORE_DATABASE_DSN` | Проверить наличие `.env` и значение `CORE_DB_PASSWORD`; шаблон копируется командой `Copy-Item .env.example .env`. Compose собирает DSN сам |
| `PostgreSQL недоступен` в журнале миграций, в тестах SQLSTATE `28P01` | Пароль роли не совпадает с созданным при инициализации тома. Вернуть прежнее значение `CORE_DB_PASSWORD` в `.env`; смена пароля роли — отдельное осознанное действие через `psql` |
| Отказ с SQLSTATE `42501` при подключении к другой базе | Это ожидаемая изоляция, а не дефект: роль сервиса не имеет `CONNECT` к чужой базе |
| `миграции не применены` с версией и файлом | Сообщение печатает сам `docker compose run`; при запуске через `docker compose up` — `docker compose logs --no-color migrate-core`. Транзакционная миграция уже откатилась; исправление оформляется новой миграцией, применённая не редактируется |
| `не удалось получить блокировку миграций за 30s` | Другой процесс держит advisory-блокировку. Держателя показывает только чтение: `SELECT l.pid, l.granted, a.usename, a.state FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid WHERE l.locktype = 'advisory';` в базе `familyspace`. Дождаться завершения; сессии не завершать без понимания последствий |
| Осталась схема `fs_it_*` | Возможна после аварийного завершения теста. Проверить имя и владельца запросом из раздела интеграционных тестов и удалять только схему с владельцем `familyspace_core` и без активных сессий. `public` и рабочую базу не трогать |

Безопасность диагностики: DSN, пароли, S3-endpoint и ключи доступа не печатаются и не коммитятся, `.env` остаётся вне Git. Тома не удаляются ради обычной ошибки — `docker compose down -v` применяется только осознанно. `DROP` выполняется лишь для опознанного объекта, созданного вами, и без `CASCADE` по пользовательской базе. Порты PostgreSQL и хранилища не публикуются, поэтому доступ — только через `docker compose exec` и `docker compose run`. Интеграционные тесты не изменяют `public`, не подключаются к `familyspace_chat` и удаляют только собственные тестовые объекты.

## Chat

Chat — отдельный Go-модуль `backend/chat` и отдельный процесс. Он слушает внутренний порт `8080`, имеет собственные конфигурацию, образ, миграции и базу `familyspace_chat` и не обращается к базе Core API. Личность пользователя Chat не определяет сам: сессию проверяет Core API по внутреннему HTTP-маршруту, скрытому gateway. Остановка или отказ Chat не затрагивают Core API: сервисы связаны только сетью Compose и общим `.env` для подстановки паролей.

Функциональности переписки на этапе bootstrap нет: доменных таблиц и экранов сообщений не существует, схема содержит только служебную `goose_db_version`, а маршруты ограничены служебными эндпоинтами и диагностической проверкой сессии.

### Две базы и две роли

| Что | Core API | Chat |
| --- | --- | --- |
| База | `familyspace` | `familyspace_chat` |
| Роль | `familyspace_core` | `familyspace_chat` |
| Строка подключения | `CORE_DATABASE_DSN`, собирается Compose | `CHAT_DATABASE_DSN`, собирается Compose |
| Миграции | `migrate-core`, `backend/core/migrations` | `migrate-chat`, `backend/chat/migrations` |
| Служебная таблица версий | `goose_db_version` в `familyspace` | `goose_db_version` в `familyspace_chat` |

- Обе базы живут в одном контейнере `postgres`, но изолированы правами PostgreSQL: `REVOKE CONNECT ... FROM PUBLIC`, `CONNECT` выдан только владельцу базы. Роль Chat не подключается к `familyspace`, роль Core API — к `familyspace_chat`; это проверяет интеграционный тест реальными ответами PostgreSQL, а не соглашение об именах.
- Chat читает только `CHAT_DATABASE_DSN`. Интеграционный тест подставляет в `CORE_DATABASE_DSN` заведомо неверное значение и подтверждает, что конфигурация Chat этот параметр не читает.
- Пароли в `.env` не дублируются в строках подключения: `CORE_DB_PASSWORD` и `CHAT_DB_PASSWORD` подставляются Compose при сборке DSN.

### Переменные и порядок запуска

Для `chat serve` обязательны три параметра: `CHAT_DATABASE_DSN` с базой и ролью `familyspace_chat`, `CORE_API_URL` (в Compose — `http://core-api:8080`) и `SERVICE_INTERNAL_SECRET` длиной 32–512 байт. Отсутствие любого из них останавливает запуск с сообщением, называющим параметр, но не значение; `chat migrate` требует только `CHAT_DATABASE_DSN`. В Compose строка подключения не задаётся вручную: сервисы `chat`, `migrate-chat` и `chat-integration-test` получают её из `CHAT_DB_PASSWORD`, а адрес Core API и секрет — из `compose.yaml` и `.env`. `CORE_DATABASE_DSN` и `S3_*` в окружение Chat не передаются — сервису они не нужны.

Порядок при `docker compose up -d`:

1. `postgres` переходит в `healthy`;
2. `migrate-chat` — one-shot, применяет миграции и завершается с кодом 0;
3. `chat` стартует только после успешного `migrate-chat` и становится `healthy`.

`chat migrate` **не** запускается автоматически внутри `chat serve`: схема обновляется отдельным шагом до старта сервиса. Постоянный сервис `migrate-chat` использует тот же образ `familyspace-chat:local`, что и `chat`, и отличается только командой `migrate`.

Ручной запуск из корня репозитория:

```powershell
docker compose up -d postgres
docker compose run --rm migrate-chat     # первый запуск: "applied":1, повторный: "applied":0
docker compose up -d chat                # migrate-chat выполняется первым по depends_on
docker compose ps -a chat migrate-chat
```

`docker compose run` заменяет команду сервиса целиком: чтобы передать флаги подкоманде, её указывают явно, например `docker compose run --rm migrate-chat migrate --lock-timeout 5s`.

Повторный запуск миграций безопасен: уже применённые версии не применяются заново, состав `goose_db_version` не меняется. Чтение применённых версий:

```powershell
docker compose exec -T postgres psql --username postgres --dbname familyspace_chat `
  -c "SELECT id, version_id, is_applied, tstamp FROM goose_db_version ORDER BY id;"
```

### Сборка образа, версия и коммит

```powershell
$env:CHAT_VERSION = "local"
$env:CHAT_COMMIT = (git rev-parse --short HEAD)
docker compose build chat migrate-chat
docker compose up -d --no-deps --force-recreate chat
```

Образ `familyspace-chat:local` собирается multi-stage: закреплённый `golang:1.26.11-trixie`, runtime — distroless nonroot, в котором нет shell, `curl` и `wget`. Версия и коммит передаются через `-ldflags` и возвращаются в `GET /v1/info`; без переменных окружения используются значения `dev` и `unknown`. Изменение `.env` не меняет уже запущенный контейнер: новые переменные применяются пересозданием (`--force-recreate`), а новые значения версии и коммита — только пересборкой.

### Проверка Docker health

```powershell
docker compose ps chat
docker inspect --format '{{.State.Health.Status}}' familyspace-chat-1
```

Healthcheck выполняет сам бинарник: в distroless нет `curl` и `wget`, поэтому готовность проверяется подкомандой `chat healthcheck --url http://127.0.0.1:8080/readyz` изнутри контейнера. Код выхода 0 означает, что `/readyz` вернул 200:

```powershell
docker compose exec chat /usr/local/bin/chat healthcheck --url http://127.0.0.1:8080/readyz
echo $LASTEXITCODE
```

### Служебные маршруты

Порт Chat на хост не публикуется, поэтому запросы выполняются из сети Compose по имени сервиса. Сеть проекта называется `familyspace_default` (из `name: familyspace` в `compose.yaml`). Отдельный образ для диагностики не нужен: `curl` уже есть в зафиксированном образе хранилища. Переменная ниже собирает команду временного клиента:

```powershell
$chatCurl = @("run", "--rm", "--network", "familyspace_default", "--entrypoint", "curl",
  "chrislusf/seaweedfs:4.54@sha256:4b42c212543a0acd4c0e675215ecdcaf62a186ef98def76c7e12701871222d15")
docker @chatCurl --silent --show-error --include http://chat:8080/healthz
docker @chatCurl --silent --show-error --include http://chat:8080/readyz
docker @chatCurl --silent --show-error --include http://chat:8080/v1/info
docker @chatCurl --silent --show-error --include http://chat:8080/v1/status
```

Ожидаемые ответы при доступной базе:

| Маршрут | Код | Тело |
| --- | --- | --- |
| `GET /healthz` | 200 | `{"status":"ok"}` |
| `GET /readyz` | 200 | `{"status":"ok","checks":[{"name":"database","state":"ok"}]}` |
| `GET /v1/info` | 200 | `{"service":"chat","version":"...","commit":"..."}` |
| `GET /v1/status` | 200 | статус `ok` и та же проверка `database` |
| `GET /v1/session-check` | 401 без cookie `fs_session` | `{"code":"unauthenticated","message":"..."}` |
| `GET /v1/session-check` | 200 с cookie действующей сессии Core API | `{"status":"ok","session":"validated"}` |
| `GET /v1/session-check` | 403 с действительной `export_only`-сессией | `{"code":"forbidden","message":"..."}` |

`/v1/session-check` — диагностический маршрут раздела 10: он подтверждает только факт успешной проверки сессии в Core API и не возвращает идентификаторы, роль, срок, логин или токен. На каждом запросе выполняется новый вызов Core API без локального кэша, поэтому выход и отзыв сессии действуют немедленно. Ответы всегда `Cache-Control: no-store`. Проверка сессии не даёт доступа к базе Core API: Chat получает только четыре поля внутреннего контракта и не сохраняет их.

Состояние `not_integrated` в рабочей сборке Chat не появляется: проверка `database` интегрирована и выполняется при каждом запросе (`SELECT 1` с ограничением 2 с). Ложной готовности нет: 200 возможен только при реально доступной базе.

Прямой запрос с внешним префиксом возвращает JSON 404 — префикс `/chat` удаляет gateway, а не сервис:

```powershell
docker @chatCurl --silent --show-error --include http://chat:8080/chat/v1/info
```

Ожидается `HTTP/1.1 404` и тело `{"code":"not_found","message":"маршрут не найден"}`.

### Модульные тесты

Go на хост-машине не требуется:

```powershell
docker run --rm -v "${PWD}/backend/chat:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go test -count=1 ./...
docker run --rm -v "${PWD}/backend/chat:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go vet ./...
docker run --rm -v "${PWD}/backend/chat:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go mod verify
```

Обычные тесты не обращаются к PostgreSQL: пакет `internal/integration` без build tag содержит `doc.go` и не компилирует ни одного теста (`[no test files]`). Race detector требует cgo и доступен в том же образе:

```powershell
docker run --rm -v "${PWD}/backend/chat:/src" -w /src golang:1.26.11-trixie@sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d go test -race -count=1 ./...
```

### Интеграционные тесты

Интеграционные тесты лежат в `backend/chat/internal/integration` и отделены build tag `integration`. Заглушек СУБД нет: SQL выполняет настоящая PostgreSQL 18.7 из Compose, транспортная недоступность базы моделируется прозрачным TCP-релеем в тестовом процессе, который не формирует ни одного ответа PostgreSQL.

| Что | Значение |
| --- | --- |
| Build tag | `integration` |
| Конфигурация подключения | `CHAT_DATABASE_DSN` — отсутствие параметра падает тестом, а не пропуском |
| Проверка независимости сервисов | `CORE_API_URL=http://core-api:8080`, задан в сервисе Compose |
| База и роль | `familyspace_chat`, роль `familyspace_chat` без прав суперпользователя |
| Изоляция данных | уникальная схема `fs_chat_it_<16 hex>` на каждый тест, удаляется только она |
| Сервис Compose | `chat-integration-test`: профиль `test`, портов не публикует, зависит от `postgres: service_healthy` |
| Что не запускается | one-shot `migrate-core` и `storage-init` не перезапускаются: сервис не зависит от цепочки `core-api` |

Перед прогоном стек должен быть поднят (`docker compose up -d`): проверка независимости обращается к работающему Core API, и его отсутствие даёт падение теста, а не пропуск.

```powershell
docker compose run --rm chat-integration-test
```

Сервис выполняет `go test -tags=integration -count=1 -timeout=3m ./...`. Отдельный сценарий запускается с явной командой:

```powershell
docker compose run --rm chat-integration-test `
  go test -tags=integration -count=1 -run 'TestReadinessTracksRealPostgresAvailability' -v ./internal/integration/
```

Что покрыто:

| Группа | Сценарий | Что подтверждается |
| --- | --- | --- |
| Миграции | чистая схема | схема отсутствовала, принадлежит `familyspace_chat`, baseline применена один раз, в схеме только `goose_db_version` с версиями 0 и 1, доменных таблиц нет, `public` не изменён |
| Миграции | повторный запуск | `"applied":0`, записи `goose_db_version` и состав объектов схемы идентичны состоянию до запуска |
| Готовность | недоступная база | `/readyz` 503 `degraded` (`database: failed`), `/v1/status` 503, `/healthz` 200, `/v1/info` 200 |
| Готовность | доступная база | `/readyz` 200 `ok` (`database: ok`), `/v1/status` 200, SQL через релей возвращает `current_database()=familyspace_chat` |
| Готовность | повторная недоступность | снова 503 без перезапуска процесса, `/healthz` и `/v1/info` остаются 200 |
| Готовность | восстановление | 200 без перезапуска процесса и пула, в ответах нет `not_integrated` |
| Изоляция | своя база | подключение к `familyspace_chat`, `SELECT 1`, `current_database()`, `current_user` |
| Изоляция | чужая база | `familyspace_chat` → `familyspace` отклонено PostgreSQL с SQLSTATE `42501`; `has_database_privilege` подтверждает отсутствие `CONNECT` у `familyspace_core` на `familyspace_chat`; у `PUBLIC` нет `CONNECT` на обеих базах |
| Изоляция | конфигурация | `CORE_DATABASE_DSN` не читается, проверенная строка ведёт в `familyspace_chat` |
| Сервисы | независимость | Core API до и после реальной работы тестов Chat отвечает 200 на `/healthz`, `/readyz`, `/v1/status`, `/v1/info` с `database: ok` и `storage: ok`, состояние не изменилось |

Сохранность данных: тесты не выполняют `docker compose down -v`, не удаляют базы и рабочую `goose_db_version`, не меняют пароли ролей, не останавливают `postgres` и `storage` и не удаляют контейнеры или тома. В `t.Cleanup` удаляется только схема текущего теста после проверки шаблона имени и владельца. После прогона временных схем не остаётся:

```powershell
docker compose exec -T postgres psql --username postgres --dbname familyspace_chat `
  -c "SELECT nspname, pg_get_userbyid(nspowner) AS owner FROM pg_namespace WHERE nspname LIKE 'fs_chat_it_%';"
```

### Отказ PostgreSQL

Chat продолжает работать при недоступной базе: процесс не перезапускается, `/healthz` и `/v1/info` отвечают 200, `/readyz` и `/v1/status` — 503 `degraded` с `database: failed`, Docker health переходит в `unhealthy` (12 повторов с интервалом 5 с). После восстановления базы готовность возвращается без перезапуска Chat.

Воспроизводимая проверка — интеграционный тест выше: он моделирует транспортный отказ и восстановление на одном процессе. Ручная демонстрация останавливает общий PostgreSQL, поэтому затрагивает и Core API; данные при этом сохраняются, а оба сервиса восстанавливаются сами. Команды используют `$chatCurl` из раздела [Служебные маршруты](#служебные-маршруты):

```powershell
docker compose stop postgres
docker @chatCurl --silent --show-error --include http://chat:8080/readyz    # 503, database: failed
docker @chatCurl --silent --show-error --include http://chat:8080/healthz   # 200
docker compose start postgres                                              # дождаться healthy
docker @chatCurl --silent --show-error --include http://chat:8080/v1/status # снова 200
```

### Безопасная диагностика

| Симптом | Безопасное действие |
| --- | --- |
| `chat` не запускается, `migrate-chat` — `Exited (1)` | `docker compose ps -a chat migrate-chat`, затем `docker compose logs --no-color migrate-chat`. Исправлять причину, а не перезапускать в цикле |
| `миграции не применены` с версией и файлом | Транзакционная миграция уже откатилась; исправление оформляется новой миграцией, применённая не редактируется |
| `PostgreSQL недоступен` в `migrate-chat` | Проверить `docker compose ps postgres` и значение `CHAT_DB_PASSWORD`. Смена пароля роли — отдельное осознанное действие через `psql`, а не способ «починить» запуск |
| `chat` в состоянии `unhealthy`, `/readyz` 503 `database: failed` | Проверить `postgres`; убедиться, что пароль в `.env` совпадает с созданным при инициализации тома. Контейнер Chat не перезапускать: готовность вернётся сама |
| `/readyz` 200, но данные «не те» | Chat работает только с `familyspace_chat`; содержимое `familyspace` ему недоступно по правам PostgreSQL. Это ожидаемая изоляция |
| Прямой `/chat/v1/info` отвечает 404 | Ожидаемо: префикс `/chat` удаляет gateway. Внешний маршрут — `http://127.0.0.1:8080/chat/v1/info` (в профиле `dev` также через `127.0.0.1:5173`) |
| Осталась схема `fs_chat_it_*` | Возможна после аварийного завершения теста. Проверить имя и владельца запросом из раздела тестов и удалять только схему с владельцем `familyspace_chat` и без активных сессий. `public` и рабочую базу не трогать |

Правила безопасности: не печатать и не коммитить DSN, пароли и содержимое `.env`; не публиковать вывод `docker compose config` — Compose подставляет в него реальные значения из `.env`; не выполнять `docker compose down -v` ради диагностики; не удалять базы, роли и `goose_db_version`; `DROP` применять только к опознанной схеме, созданной вами. Логи Chat не содержат строк подключения и паролей, а причины отказа в `/v1/status` обезличены.

### Ограничения Chat

- Chat доступен только из сети Compose. Порт `8080` на хост не публикуется: внешний маршрут `/chat/v1/*` идёт через gateway на `127.0.0.1:8080`, в профиле `dev` — также через Vite на `127.0.0.1:5173`.
- При остановленном Chat gateway отвечает 502 на `/chat/v1/*`, а `/api/v1/*` продолжает работать. Это проверено в задачах 8.1–8.2 и повторено для dev-профиля в 8.3.
- Функциональности переписки нет: нет доменных таблиц, отправки и чтения сообщений. Служебные эндпоинты и `GET /v1/session-check` — единственный контракт сервиса на этом этапе.
- Проверка сессии зависит от доступности Core API: при его остановке защищённые маршруты отвечают `503 unavailable`, а не `401`. Это осознанный отказ, а не недействительная сессия пользователя.
- Ротация `SERVICE_INTERNAL_SECRET` утверждена владельцем 2026-11-24 как ручная, с допустимой кратковременной недоступностью: новое значение задаётся сразу для Core API и Chat с пересозданием обоих контейнеров, в это окно защищённые маршруты отвечают `503`; при несовпадении секретов — тоже `503` без доступа; после согласованной смены работа восстанавливается, старый секрет не принимается. Автоматическая ротация без простоя перенесена на production-этап. Секрет живёт только в памяти процессов и не пишется в журналы.
- Действительная сессия `export_only` получает `403`, а отозванная или просроченная — `401`: отзыв и сроки проверяются раньше полномочий.

## Клиент PWA (React + TypeScript)

Клиент FamilySpace — отдельное приложение в `web/` на React 19, TypeScript 7 и Vite 7 с PWA-плагином. Проверка типов, линтер, тесты и сборка работают автономно, без запущенных Core API, Chat и PostgreSQL. Gateway подключён к Compose (задача 8.2), а профиль `dev` (задача 8.3) поднимает Vite-контейнер и проксирует `/api` и `/chat` в gateway, поэтому dev-страница получает реальные ответы сервисов через один origin.

### Требования

Проверено на Windows с Node.js `v24.22.3` и Corepack `0.36.0`; полный список версий — в разделе [Версии](#версии).

| Компонент | Версия | Откуда берётся |
| --- | --- | --- |
| Node.js | `24.22.3` | хост или закреплённый образ |
| Corepack | `0.36.0` | входит в Node.js |
| pnpm | `12.21.0` | Corepack по `packageManager` в `web/package.json` |
| TypeScript (компилятор) | `7.0.2` | `@typescript/native` |
| TypeScript (API для ESLint) | пакет `6.0.2`, компилятор `6.0.3` | `@typescript/typescript6` |
| Vite | `7.3.8` | `web/package.json` |
| React / React DOM | `19.3.1` | `web/package.json` |

Две версии TypeScript — временная, но обязательная схема. `pnpm typecheck` и `pnpm build` запускают `tsc` 7.0.2 из пакета `@typescript/native`. Пакет с именем `typescript` — алиас `npm:@typescript/typescript6@6.0.2`: его JS API 6 нужен `typescript-eslint` 8.73, который ещё не поддерживает API TypeScript 7 и с TS 7 завершается ошибкой `typescript-eslint does not support TS 7.0`. Условие упрощения зафиксировано в `design.md`: после официальной поддержки TS 7 в `typescript-eslint` алиасы удаляются, и все проверки выполняются на одной версии.

Работать можно двумя способами:

1. **На хосте** — Node.js 24.22.3 и Corepack; pnpm глобально не устанавливается.
2. **В Docker** — закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54` (та же версия, что в разделе [Версии](#версии)); Node.js на хосте не нужен. Каталог `web/` монтируется только на чтение, Linux-зависимости остаются в контейнере и не попадают на хост.

### Установка

Из корня репозитория:

```powershell
cd web
corepack pnpm install --frozen-lockfile --strict-peer-dependencies
```

`packageManager` в `web/package.json` фиксирует pnpm `12.21.0`; Corepack скачивает именно её. `--frozen-lockfile` запрещает менять `pnpm-lock.yaml`, `--strict-peer-dependencies` превращает конфликт peer-зависимостей в ошибку. Политики pnpm 12 (`minimumReleaseAge`, `strictDepBuilds`, `allowBuilds` в `web/pnpm-workspace.yaml`) не отключаются: удалять lock-файл, обновлять версии и ослаблять проверки безопасности не нужно. Возврат в корень — `cd ..`.

### Проверки клиента

Все команды выполняются в `web/`:

```powershell
corepack pnpm typecheck
corepack pnpm lint
corepack pnpm test
corepack pnpm build
corepack pnpm verify:dist
corepack pnpm verify:secrets
```

| Команда | Что проверяет |
| --- | --- |
| `typecheck` | `tsc -b` на TypeScript 7.0.2: типы приложения и конфигурации Vite, без запуска backend |
| `lint` | ESLint 10 и `typescript-eslint` 8.73 на API TypeScript 6 |
| `test` | Vitest 5 и Testing Library: 122 теста транспорта и парсеров API, сессии и 401, маршрутов, экранов настройки/входа/восстановления/приглашения, аккаунта, пространства, передачи владения, удаления и экспорта, состояний доступности, PWA и dev-прокси |
| `build` | `tsc -b && vite build`: production-сборка в `web/dist` с манифестом и service worker |
| `verify:dist` | 54 проверки собранной PWA: манифест, иконки, `sw.js`, precache, denylist, отсутствие API в кэше, локальные WOFF2 |
| `verify:secrets` | поиск значений известных серверных переменных и 17 маркеров конфигурации в `dist/`; значения не печатаются |

`verify:dist` и `verify:secrets` осмысленны только после `build`: они читают `dist/`. `verify:secrets` берёт значения из локального `.env` и `.env.example`; если `.env` отсутствует, для него выводится `SKIP`, а `.env.example` проверяется всегда. Совпадения выводятся именами файлов и переменных, без значений.

### Экраны, сессия и доступ

Клиент — одностраничное приложение на History API без библиотеки роутинга. Маршруты: `/setup`, `/login`, `/recover`, `/invite`, `/`, `/account`, `/space`, `/transfer`, `/space/delete`, `/export`, `/status`; неизвестный путь показывает страницу «Страница не найдена». Gateway отдаёт `index.html` для всех клиентских путей, а `/api` и `/chat` исключены из SPA-fallback.

- Сессия хранится в `HttpOnly` cookie `fs_session`; приложение не читает её из JavaScript. CSRF-токен сессии живёт только в памяти вкладки и передаётся заголовком `X-CSRF-Token`; в `localStorage`, `sessionStorage` и IndexedDB не записываются ни токены, ни резервные коды, ни приглашения.
- После перезагрузки `/v1/me` не возвращает CSRF-токен: клиент восстанавливает его через `GET /v1/auth/session/csrf` по действующей cookie сессии, не создавая новую сессию и не продлевая её сроки. Все вкладки одной сессии получают одинаковый токен.
- `401` защищённого запроса очищает состояние, прерывает запросы текущей сессии и переводит ко входу с сообщением об истечении. `403`, `409`, `429`, `502`/`503` и сетевая ошибка показываются текстом; изменяющие запросы автоматически не повторяются.
- Мастер настройки показывает резервные коды один раз; пока коды на экране, приложение не уводит в пространство. После перезагрузки коды недоступны, потому что сервер их не хранит.
- Режим `export_only` не получает экраны пространства: доступны только уведомление о режиме, экспорт и выход. Экспорт скачивается через `fetch` с cookie сессии, поэтому одноразовый токен не попадает в адресную строку и историю.
- Предупреждения об общей истории, сроке 720 часов, экспорте, удалении и передаче владения показываются до необратимого действия; даты берутся только из ответов сервера.

#### Docker без Node.js на хосте

Из корня репозитория откройте сессию в закреплённом образе:

```powershell
docker run --rm -it -v "${PWD}:/repo:ro" `
  -p 127.0.0.1:5173:5173 -p 127.0.0.1:4173:4173 `
  -w /work `
  node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54 `
  sh
```

Внутри контейнера подготовьте рабочую копию без хостовых `node_modules` и `dist` и установите зависимости:

```sh
mkdir -p /work
cd /repo/web && tar --exclude=node_modules --exclude=dist -cf - . | (cd /work && tar -xf -)
cd /work
corepack pnpm install --frozen-lockfile --strict-peer-dependencies
```

Дальше выполняются те же шесть команд (`typecheck`, `lint`, `test`, `build`, `verify:dist`, `verify:secrets`). Для проверки секретов укажите файл из смонтированного репозитория, потому что локальный `.env` в контейнер намеренно не копируется:

```sh
corepack pnpm verify:secrets --env /repo/.env.example
```

Dev- и preview-серверы в контейнере публикуют порт на хост; см. ниже. Выход из сессии (`exit`) удаляет контейнер вместе с `/work`, каталог `web/` на хосте не изменяется.

### Dev-режим

Локальный dev-сервер без Docker:

```powershell
corepack pnpm dev
```

Vite 7.3.8 отвечает на <http://localhost:5173/> (порт по умолчанию). Остановка — `Ctrl+C`.

- Регистрация service worker в dev-режиме отключена (`devOptions.enabled: false`), а `main.tsx` вызывает `registerSW` только в production-сборке. Манифест в dev-страницу не внедряется, service worker не регистрируется.
- Клиент запрашивает относительные пути `/api/v1/status` и `/chat/v1/status` на том же origin.
- В этом режиме прокси нет: без серверного флага `FS_DEV_PROXY_TARGET` Vite отвечает на `/api` и `/chat` как на обычные клиентские пути. Для реальных ответов Core API и Chat используйте dev-профиль Compose ниже.

#### Dev-профиль в Docker Compose

Профиль `dev` добавляет к базовому стеку контейнер `web-dev` с Vite. Браузер обращается к Vite, Vite проксирует `/api` и `/chat` в gateway, а gateway удаляет внешние префиксы и вызывает Core API или Chat:

```text
браузер → 127.0.0.1:5173 (Vite) → gateway:80 (Caddy) → core-api / chat
```

Запуск из корня репозитория (базовый стек поднимется сам, если ещё не запущен):

```powershell
docker compose --profile dev up -d --wait
```

Приложение открывается на <http://127.0.0.1:5173/>. Публикуется только loopback-порт `127.0.0.1:5173`; gateway остаётся на `127.0.0.1:8080`. Vite не удаляет `/api` и `/chat` — это делает Caddy, поэтому пути совпадают с production.

Проверка прокси:

```powershell
curl.exe -s http://127.0.0.1:5173/api/v1/info
curl.exe -s http://127.0.0.1:5173/chat/v1/info
```

Ожидаются JSON-ответы `service=core-api` и `service=chat`. Неизвестный путь под `/api` или `/chat` возвращает JSON 404, а не HTML-оболочку.

Остановка только dev-сервера (backend и gateway продолжают работать):

```powershell
docker compose stop web-dev
```

Устройство профиля: закреплённый образ `node:24.22.3-bookworm-slim`, pnpm `12.21.0` через Corepack по `packageManager`, установка `--frozen-lockfile --strict-peer-dependencies`, запуск `vite --host 0.0.0.0 --port 5173 --strictPort`. Исходники `web/` монтируются с хоста, а `node_modules` и кэш Corepack лежат в отдельных томах Compose: Windows-зависимости не смешиваются с Linux-зависимостями контейнера. Изменение frontend-файла применяется по HMR и не пересобирает gateway, Core API или Chat. На Windows bind-mount Docker Desktop не доставляет события inotify, поэтому dev-контейнер включает опрос файлов (`FS_DEV_WATCH_POLLING=1`, интервал 300 мс); локальный `pnpm dev` на хосте остаётся на нативных событиях.

#### Dev-сервер в одноразовой Docker-сессии

Если dev-профиль не нужен, Vite можно запустить в отдельной сессии из предыдущего раздела:

```sh
corepack pnpm dev --host 0.0.0.0 --port 5173 --strictPort
```

и открыть на хосте <http://localhost:5173/>. Прокси в этом режиме нет.

### Production-сборка и preview

```powershell
corepack pnpm build
corepack pnpm preview
```

`build` создаёт `web/dist`; `preview` отдаёт эту сборку на <http://localhost:4173/> (порт по умолчанию), остановка — `Ctrl+C`. **Vite preview — только проверка собранного клиента, а не production gateway проекта:** он не проксирует `/api` и `/chat` и не заменяет Caddy из задачи 8.1.

После сборки в `dist/` находятся `index.html`, `manifest.webmanifest`, `sw.js`, Workbox-модуль, иконки `icons/familyspace-192.png`, `icons/familyspace-512.png`, `icons/familyspace-maskable-512.png` и `assets/*.js`/`assets/*.css`. Их наличие, размеры иконок, поля манифеста и содержимое precache проверяет `corepack pnpm verify:dist`.

В Docker-сессии:

```sh
corepack pnpm build
corepack pnpm preview --host 0.0.0.0 --port 4173 --strictPort
```

и <http://localhost:4173/> на хосте.

### Service worker

- Регистрация выполняется только в production-сборке; в dev её нет.
- Стратегия — `generateSW` (`vite-plugin-pwa` 2.0.0), тип обновления — `autoUpdate`: новая версия оболочки применяется без ручной очистки кэша.
- В precache попадает оболочка: `index.html`, JS и CSS, манифест, иконки и три локальных WOFF2 (Literata 500, Golos Text 400/500) — 13 записей. Внешних адресов в precache нет.
- Runtime-кэширования ответов API нет (`runtimeCaching: []`): запросы к `/api` и `/chat` не кэшируются ни одной стратегией.
- `navigateFallbackDenylist` строится по фактическим публичным префиксам и исключает `/api` и `/chat` из SPA-fallback, поэтому неизвестный путь API не получает HTML-оболочку.
- Без сети оболочка открывается из precache, а блоки состояния показывают «Сервис недоступен»: запросы к API завершаются сетевой ошибкой, а не закэшированным ответом.

#### Сброс service worker и кэша

Безопасная процедура в Chrome или Edge:

1. Открыть приложение и DevTools (`F12`).
2. Перейти в **Application → Service Workers**.
3. Найти регистрацию для нужного origin (например, `http://localhost:4173`) и нажать **Unregister**.
4. Если нужен полный сброс, открыть **Application → Storage** и нажать **Clear site data**.
5. Перезагрузить страницу и убедиться, что регистрация создана заново.

**Clear site data удаляет все данные этого origin** — кэш, storage и другие записи приложения, а не только service worker. Применять только когда это действительно нужно.

Обычная перезагрузка, включая жёсткую (`Ctrl+F5` / hard reload), не гарантирует удаления регистрации service worker и CacheStorage: она обходит HTTP-кэш, но не снимает регистрацию. Проверено на production-сборке: после hard reload регистрация `/sw.js` осталась, после **Unregister** исчезла, **Clear site data** очистил и регистрацию, и CacheStorage, а после перезагрузки создалась новая регистрация с precache.

### Публичная конфигурация API

| Переменная | Значение по умолчанию | Назначение |
| --- | --- | --- |
| `VITE_CORE_API_PREFIX` | `/api/v1` | базовый путь Core API |
| `VITE_CHAT_API_PREFIX` | `/chat/v1` | базовый путь Chat |

Адрес запроса — `<prefix>/status`. Значения читаются при сборке (`loadEnv` в `vite.config.ts`) и подставляются в JS: смена переменной не влияет на уже собранный `dist/` и не применяется при запуске контейнера — нужна новая сборка. Переменные публичные и попадают в бандл; серверные секреты (`POSTGRES_*`, DSN, `S3_*`) через `VITE_*` не передаются и не должны передаваться.

Значение должно быть относительным путём от корня (`/...`). Абсолютный URL, `//host`, `..`, `?`, `#`, пробелы и пустая строка останавливают сборку с сообщением, называющим переменную. Пример изменения для проверки:

```powershell
$env:VITE_CORE_API_PREFIX = "/test-core/v1"
corepack pnpm build
Remove-Item Env:VITE_CORE_API_PREFIX
```

Denylist service worker строится по первому сегменту фактических префиксов: для значений по умолчанию это `/api` и `/chat`. Gateway и dev-прокси маршрутизируют только `/api` и `/chat`, поэтому произвольная маршрутизация других префиксов не поддерживается; при изменении префикса меняются и маршруты gateway, и denylist.

### Диагностика клиента

| Симптом | Проверка или действие |
| --- | --- |
| Не устанавливаются зависимости | Сверить Node.js 24.22.3, Corepack и pnpm 12.21.0 (`corepack pnpm --version` в `web/`), наличие `pnpm-lock.yaml`; `--frozen-lockfile` не должен требовать обновления lock. Политики pnpm не отключать |
| Ошибка TypeScript | Проверить согласованную схему: `tsc` 7.0.2 из `@typescript/native` для `typecheck` и `build`, API TypeScript 6 для `typescript-eslint`. Ошибка `typescript-eslint does not support TS 7.0` означает, что пакеты перепутаны местами |
| API недоступен в dev | При `corepack pnpm dev` на хосте прокси нет — это ожидаемо. В профиле `dev` проверить `docker compose --profile dev ps web-dev` и `gateway`; `502` относится к остановленному сервису, JSON `404` — к неизвестному пути, а не к Vite |
| После сборки старая версия UI | Проверить обновление service worker и кэш по процедуре сброса выше; выполнить `build` заново и `verify:dist` |
| Проблемы PWA | Выполнить `corepack pnpm build`, затем `corepack pnpm verify:dist`: манифест, иконки, `sw.js`, precache |
| Подозрение на утечку секретов | Выполнить `corepack pnpm build`, затем `corepack pnpm verify:secrets`; при необходимости указать `--env <файл>`. Значения переменных не печатать |

### Ограничения

- Gateway подключён к Compose (задача 8.2): единственный постоянный внешний адрес — `127.0.0.1:8080`. Профиль `dev` (задача 8.3) добавляет Vite на `127.0.0.1:5173` с проксированием `/api` и `/chat`; Vite preview по-прежнему не заменяет Caddy.
- В dev-контейнере HMR работает через опрос файлов из-за bind-mount Windows/Docker Desktop; это влияет на CPU, но не пересобирает backend и gateway.
- Проверка service worker выполнена в headless Chrome на production-сборке; установка PWA на устройство, Lighthouse и проверка на смартфоне не выполнялись.
- Denylist строится по фактическим префиксам, но gateway маршрутизирует только `/api` и `/chat`; смена публичного префикса требует согласованного изменения gateway.
- CSRF-токен сессии живёт только в памяти вкладки и не сохраняется в браузерных хранилищах; после перезагрузки он восстанавливается через `GET /v1/auth/session/csrf`, а при истёкшей или отозванной сессии клиент уводит ко входу.
- Список участников, исключение по идентификатору, чтение текущего приглашения и состояния передачи владения реализованы (`GET /v1/members`, `DELETE /v1/members/{id}`, `GET /v1/invitations/current`, `GET /v1/ownership-transfer`). Сырые токены приглашения и экспорта после перезагрузки недоступны: сервер хранит только их хеши.
- Проверки экранов и доступности выполнены в Chromium на Windows; Firefox, Safari, Edge и мобильные браузеры не проверялись.

## Gateway (Caddy)

`deploy/gateway` — production-подобный образ единой точки входа: Caddy 2 отдаёт собранную PWA из `/srv` и проксирует два API. Контекст сборки — корень репозитория, потому что нужны `web/` и `deploy/gateway/Caddyfile`:

```powershell
docker build -f deploy/gateway/Dockerfile -t familyspace-gateway:task8-1 .
```

Сборка многоступенчатая. Стадия `node:24.22.3-bookworm-slim` включает Corepack, ставит зависимости строго по `web/pnpm-lock.yaml` (`--frozen-lockfile --strict-peer-dependencies`) и выполняет `pnpm build`. В итоговый образ `caddy:2.11.9` копируются только `dist/` в `/srv` и `Caddyfile`: исходников, `node_modules`, `.env` и инструментов сборки в нём нет. Серверные переменные в сборку не передаются; клиент использует только публичные `VITE_CORE_API_PREFIX` и `VITE_CHAT_API_PREFIX` со значениями по умолчанию `/api/v1` и `/chat/v1`.

Маршруты: `/` и клиентские пути — статика с SPA-fallback на `/index.html`; `/api/v1/*` → `core-api:8080` с удалением `/api`; `/chat/v1/*` → `chat:8080` с удалением `/chat`; остальные пути `/api` и `/chat` — JSON 404 от gateway. Пробы `/healthz` и `/readyz` сервисов наружу не проксируются.

Внутренние маршруты сервисов скрыты отдельным первым правилом: путь с сегментом `_internal` в любом месте отвечает JSON 404 до `reverse_proxy`, `strip_prefix` и SPA-fallback. Правило не зависит от метода и заголовков и проверяет декодированный путь, поэтому покрывает точные адреса, повторные слеши, dot-segments, регистр, percent-encoding и двойное кодирование (`%5F`, `%255F`). Сегмент `_internalx` не блокируется: правило точное, а не по подстроке. Проверка со счётчиками upstream — `tools/cmd/internalguard` (см. [Внутренний маршрут сессии и защита gateway](#внутренний-маршрут-сессии-и-защита-gateway)).

Журналы не раскрывают одноразовый токен экспорта. Глобальный и site-блок `log` используют `format filter`: сегмент `/api/v1/export/{token}` и query-параметры `token`, `csrf_token`, `password`, `secret` записываются как `{token}`, заголовок `X-CSRF-Token` не пишется, cookie остаётся `REDACTED`. Фильтр применяется только к записи журнала: проксируемый в Core API URI не меняется, журналирование не отключается, метод, статус, длительность и request-id сохраняются. `caddy validate` подтверждает только синтаксис; фактическое поведение проверяет матрица журналов в `tools/cmd/e2e`.

Проверка конфигурации без запуска стека:

```powershell
docker run --rm -v "${PWD}/deploy/gateway/Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2.11.9 caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
```

Gateway подключён к Compose в задаче 8.2: постоянный сервис, публикация только `127.0.0.1:8080`, healthcheck и зависимость от `healthy` Core API и Chat. Профиль `dev` из задачи 8.3 добавляет Vite на `127.0.0.1:5173`, который проксирует `/api` и `/chat` в тот же gateway без переписывания пути.

## Версии

Версии зафиксированы точными тегами и digest; запуск на непроверенной платформе не гарантируется (проверено на Windows/amd64).

| Компонент | Тег | Digest |
| --- | --- | --- |
| PostgreSQL | `postgres:18.7` | `sha256:12060a1464f232e4f8c721538b342687c6f17cead32a389586cd683262b1d848` |
| S3-хранилище | `chrislusf/seaweedfs:4.54` | `sha256:4b42c212543a0acd4c0e675215ecdcaf62a186ef98def76c7e12701871222d15` |
| Go (сборка служебных команд) | `golang:1.26.11-trixie` | `sha256:cff05dd6b81c901f2e8249eb6f91c69a60451d0f12c26bfef08e476a85b32d4d` |
| Go (модули) | `1.26.11` в `tools/go.mod`, `backend/core/go.mod` и `backend/chat/go.mod` | — |
| pgx (PostgreSQL, Core API) | `github.com/jackc/pgx/v5 v5.13.0` | фиксируется в `backend/core/go.sum` |
| pgx (PostgreSQL, Chat) | `github.com/jackc/pgx/v5 v5.13.0` | фиксируется в `backend/chat/go.sum` |
| goose (миграции Core API) | `github.com/pressly/goose/v3 v3.30.1` | фиксируется в `backend/core/go.sum` |
| goose (миграции Chat) | `github.com/pressly/goose/v3 v3.30.1` | фиксируется в `backend/chat/go.sum` |
| Runtime Go-сервисов и служебных команд | `gcr.io/distroless/static-debian12:nonroot` | `sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab` |
| Node.js (клиент: установка, проверки, сборка) | `node:24.22.3-bookworm-slim` | `sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54` |
| Caddy (gateway) | `caddy:2.11.9` | `sha256:4851e54a46b206517c574821bb5cc67f170d2156041e9fbc4c9193b45e84a75b` |
| pnpm (клиент) | `12.21.0` в `web/package.json` (`packageManager`) | фиксируется в `web/pnpm-lock.yaml` |
| React и React DOM | `19.3.1` | фиксируется в `web/pnpm-lock.yaml` |
| Vite | `7.3.8` | фиксируется в `web/pnpm-lock.yaml` |
| TypeScript (основной компилятор, `tsc`) | `7.0.2` через `@typescript/native` | фиксируется в `web/pnpm-lock.yaml` |
| TypeScript (временный API для ESLint, `tsc6`) | пакет `@typescript/typescript6` `6.0.2`, компилятор `6.0.3` | фиксируется в `web/pnpm-lock.yaml` |
| ESLint (клиент) | `10.15.0`; `@eslint/js` `10.0.1`, `typescript-eslint` `8.73.0` | фиксируется в `web/pnpm-lock.yaml` |
| Vitest | `5.1.1` | фиксируется в `web/pnpm-lock.yaml` |
| Testing Library | `@testing-library/react` `16.3.3`, `@testing-library/dom` `10.4.2` | фиксируется в `web/pnpm-lock.yaml` |
| jsdom | `31.0.1` | фиксируется в `web/pnpm-lock.yaml` |

Node.js и pnpm для запуска стека не требуются: клиент устанавливается, проверяется и собирается в контейнере `node:24.22.3-bookworm-slim`, а pnpm запускается через Corepack по `packageManager` из `web/package.json`. Работа на хосте с Node.js 24.22.3 и Corepack поддерживается и описана в разделе [Клиент PWA](#клиент-pwa-react--typescript).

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

Перед новой задачей прочитать PROJECT.md и STATE.md. Архивных changes четыре: `bootstrap-familyspace` (37/37, `openspec/changes/archive/2026-11-20-bootstrap-familyspace/`), `access-and-family-space` (72/72, `openspec/changes/archive/2026-11-26-access-and-family-space/`), `ui-design-contract` (5/5, `openspec/changes/archive/2026-11-20-ui-design-contract/`) и `web-structure-refactor` (14/14, `openspec/changes/archive/2026-12-02-web-structure-refactor/`); всего в четырёх архивах 128 задач — 109 задач двух основных этапов и 123 задачи трёх changes без отдельного `ui-design-contract`; активен один change — `family-feed` (13/120 задач, 66 требований, 323 сценария; технический проект принят владельцем 2026-12-02 вместе с ADR 0015–0018). Основные спецификации — 8 capability, 92 требования, 232 сценария. Продуктовые решения Family Feed v1.0 (FF-01–FF-31) утверждены и подробно описаны в `docs/PRODUCT.md` §11.4; порядок модулей этапа 3 (3.1–3.5) также утверждён. Техническое проектирование выполнено в OpenSpec change `family-feed` (proposal, design, восемь delta specs, 120 задач, 13 выполнено; 66 требований, 323 сценария) и принято владельцем 2026-12-02; раздел 1 (решения, зависимости, воспроизводимая Unicode-таблица, изолированное тестовое окружение) принят 2026-12-02 после независимого ревью опубликованного кода; раздел 2 (общие серверные примитивы) принят владельцем 2026-12-02 после заключительного независимого ревью; раздел 3 не начат. Доменные функции ленты не реализованы. Приёмка 12.9 ограничена этапом 2 и остаётся обязательной на реальных публикациях и модерации до приёмки реализации общих материалов.

## Источники контекста

GitHub — основной источник актуальной документации. В ChatGPT Project можно использовать GitHub-коннектор с доступом к этому приватному репозиторию и ссылками на документы либо загружать копии с ручным обновлением. Ссылка сама по себе не предоставляет доступ к приватному содержимому.

## Данные

Не добавлять секреты, личные данные, пользовательские медиа, дампы базы и резервные копии. Приватность репозитория не заменяет это правило.
