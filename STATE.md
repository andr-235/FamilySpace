# FamilySpace — текущее состояние

Дата обновления: 2026-11-21.

## Статус

**bootstrap-familyspace завершён и архивирован: 37/37 задач принято владельцем, все 9 этапов закрыты. Задачи 1.1–1.4, 2.1–2.4, 3.1–3.4, 4.1–4.4, 5.1–5.4, 6.1–6.4, 7.1–7.5, 8.1–8.4 и 9.1–9.4 приняты владельцем 2026-11-20; финальный локальный коммит приёмки — `e097c17`. OpenSpec change перенесён официальным CLI в архив 2026-11-20 (см. «Архивация change»). Выполненный bootstrap: базовый gateway работает постоянно в Compose и публикует единственный постоянный внешний порт `127.0.0.1:8080`; dev-сервер Vite доступен только при активном профиле `dev` на `127.0.0.1:5173` и проксирует `/api` и `/chat` в тот же gateway. Активный change `access-and-family-space` (этап 2), продуктовая модель доступа v0.6 и ADR 0007–0013 приняты владельцем как документальная основа этапа 2; раздел 1 (задачи 1.1–1.6: схема и миграции Core API) реализован, проверен и принят владельцем 2026-11-20; раздел 2 (задачи 2.1–2.4: первоначальная настройка и граница доверия) реализован, проверен и принят владельцем 2026-11-21 — 10/72; checkbox 1.1–1.6 и 2.1–2.4 отмечены. Остальные задачи не начаты.**

## Зафиксировано

- Согласованные решения и ограничения — `PROJECT.md`.
- Продуктовые рамки — `docs/PRODUCT.md`; целевая архитектура — `docs/ARCHITECTURE.md`; этапы и ворота — `docs/ROADMAP.md`; риски и принятые обмены — `docs/TECH_DEBT.md`; правила работы — `AGENTS.md`.
- Change `bootstrap-familyspace` полностью выполнен и архивирован 2026-11-20 в `openspec/changes/archive/2026-11-20-bootstrap-familyspace/`; основные спецификации созданы из delta specs (5 capability, 45 требований), `openspec validate --all --strict` проходит.
- ADR 0001–0005 имеют статус «предложено»; ADR 0006 «Поэтапная интеграция проверок готовности» согласован и имеет статус «принято»; ADR 0007–0012 этапа 2 приняты 2026-11-20; ADR 0013 «Граница доверия первоначальной настройки» принят 2026-11-21 и заменяет ADR 0009; индекс — `docs/adr/README.md`.
- Продуктовая модель доступа v0.6 зафиксирована в `docs/PRODUCT.md` §5: один владелец и один участник, настройка, сессии, приглашение, восстановление, передача владения, выход и исключение, экспорт, независимые сроки и удаление пространства. Модель принята 2026-11-20; реализованы схема хранения раздела 1 и мастер настройки раздела 2, остальная бизнес-логика отсутствует.
- `docs/ARCHITECTURE.md` §5.1 содержит принятый 2026-11-20 контракт Chat → Core API; `docs/TECH_DEBT.md` — принятые ограничения и открытые вопросы этапа 2; `docs/ROADMAP.md` — статус этапа 2 и ворота. Контракт Chat → Core API кодом не подтверждён; принятые ограничения остаются в силе.
- OpenSpec change `access-and-family-space` создан официальным CLI и принят 2026-11-20 как проектная основа этапа 2: `proposal.md`, `design.md`, `specs/` (новые `identity-and-sessions`, `family-space`, `data-lifecycle`; изменения `core-api`, `chat-service`, `local-dev-stack`, `web-pwa`) и `tasks.md`. Задачи 1.1–1.6 отмечены после приёмки раздела 1; change не архивирован.
- `.env` игнорируется Git (`git check-ignore` подтверждает), в индексе его нет.
- В `tasks.md` отмечены все задачи 1.1–1.4, 2.1–2.4, 3.1–3.4, 4.1–4.4, 5.1–5.4, 6.1–6.4, 7.1–7.5, 8.1–8.4 и 9.1–9.4 — 37/37. Этапы 1–8 завершены и приняты владельцем; задачи 1.4 и 8.4 приняты 2026-11-20, приёмка 1.4 зафиксирована в разделе «Задача 1.4», 8.3 — в разделе «Задача 8.3», 8.4 — в разделе «Задача 8.4». Задачи 9.1–9.4 приняты владельцем 2026-11-20; открытых задач нет, change архивирован 2026-11-20. Перед началом 4.1 было 11/37 задач, перед 5.1 — 15/37, перед 5.2 — 16/37, перед 5.3 — 17/37, перед приёмкой 5.4 — 18/37, перед приёмкой 6.1 — 19/37, перед приёмкой 6.2 — 20/37, перед приёмкой 6.3 — 21/37, перед приёмкой 6.4 — 22/37, перед приёмкой 7.1 — 23/37, перед приёмкой 7.2 — 24/37, перед приёмкой 7.3 — 25/37, перед приёмкой 7.4 — 26/37, перед приёмкой 7.5 — 27/37, перед приёмкой 8.1 — 28/37, перед приёмкой 8.2 — 29/37, перед приёмкой 8.3 — 30/37, перед выполнением 1.4 — 31/37, перед приёмкой 1.4 и 8.4 — 32/37.

### Этап 2 — продуктовая модель доступа v0.6 и OpenSpec (документация принята 2026-11-20)

- Владелец официально принял 20.11.2026 продуктовую модель доступа v0.6, OpenSpec change `access-and-family-space` как проектную основу этапа 2, архитектурные решения ADR 0007–0012 и документально зафиксированные ограничения и открытые вопросы.
- Активный change — `access-and-family-space`; он не архивирован. Состав: `proposal.md`, `design.md`, новые capability `identity-and-sessions`, `family-space`, `data-lifecycle` и изменения четырёх существующих — `core-api`, `chat-service`, `local-dev-stack`, `web-pwa`.
- Приняты шесть ADR со статусом «принято 2026-11-20»: 0007 «Серверные сессии и CSRF-защита», 0008 «Argon2id и резервные коды», 0009 «Первоначальный мастер и локальная модель угроз», 0010 «Восстановление доступа и передача владения», 0011 «Проверка сессий Chat через Core API», 0012 «Жизненный цикл аккаунтов, экспорт и удаление». Индекс обновлён. ADR 0001–0005 сохраняют статус «предложено», ADR 0006 — «принято».
- Проверенный объём спецификаций: 38 требований и 95 сценариев — `identity-and-sessions` 9/23, `family-space` 8/19, `data-lifecycle` 9/19, `core-api` 4/12, `chat-service` 3/10, `local-dev-stack` 1/3, `web-pwa` 4/9. Ранее заявленные 38 и 95 подтверждены пересчётом.
- На момент документальной фиксации в `tasks.md` было 72 задачи, отмечено 0. Ни одна задача не была выполнена и не отмечена; change не архивирован.
- На момент документальной фиксации этапа 2 реализация не была начата: кода, миграций, HTTP-маршрутов, экранов, тестов и приёмки функций не было. Текущее состояние раздела 1 — в разделе «Раздел 1 — схема и миграции Core API».
- В рамках этой документальной фиксации не изменялись бизнес-код, миграции, `compose.yaml`, gateway и PWA. `git status --short` содержал только документацию, ADR 0007–0012 и каталог активного change.
- Фактически выполненные проверки — PASS: `openspec validate --all --strict --no-interactive` (6 passed, 0 failed), `docker compose config --quiet` (exit 0), `git diff --check` (exit 0), пересчёт требований, сценариев и задач, сверка статусов ADR, проверка локальных Markdown-ссылок в затронутых документах (0 отсутствующих), сверка сроков 720 часов, 24/48 часов и 7/30 дней, проверка отсутствия секретов, персональных данных и временных файлов, проверка неизменности исполняемого кода и инфраструктуры.
- Ограничения и нерешённые вопросы: точка принудительной проверки loopback для мастера настройки **закрыта ADR 0013 (2026-11-21)**: принята явная граница доверия с проверками `Host`/`Origin`/CSRF на Core API и источником истины в PostgreSQL, proxy-заголовки не читаются; остаточное ограничение доверенной сети Compose зафиксировано в ADR и `docs/TECH_DEBT.md`. Открыты: retention обезличенных событий аудита; версия JSON-формата экспорта; ротация сервисного секрета Chat → Core; удаление осиротевших S3-объектов; окончательные параметры Argon2id после замера; проверка обезличивания на реальной таблице публикаций этапа 3; отдельное решение по WebSocket; модерация материалов исключённого автора; сроки удаления данных из резервных копий. Полные формулировки и этапы разрешения — `design.md` («Risks / Open Questions») и `docs/TECH_DEBT.md` («Открытые вопросы этапа 2»).
- Документальная приёмка зафиксирована одним локальным коммитом `docs: accept FamilySpace access model v0.6 and OpenSpec`; `git push` не выполнялся. Принятие документации не означает реализацию или работоспособность функций этапа 2.

### Раздел 2 — первоначальная настройка и граница доверия (реализован, проверен и принят владельцем 2026-11-21)

- Принят ADR 0013 «Граница доверия первоначальной настройки» (2026-11-21), заменяющий ADR 0009. Запись 0009 не переписывалась и сохраняет историю блокирующего вопроса; индекс `docs/adr/README.md`, `design.md` (решение и Risks), `docs/ARCHITECTURE.md` §5.2 и `docs/TECH_DEBT.md` обновлены. Решение: сетевая граница — единственная публикация `127.0.0.1:8080` (порт на `::1` и LAN не публикуется); HTTP-граница — точный allowlist `Host`, обязательный `Origin`, доавторизационная CSRF-пара и строгий JSON на Core API; источник истины о завершённой настройке — PostgreSQL; `X-Forwarded-For`, `Forwarded` и `X-Real-IP` не читаются. Остаточное ограничение — процесс в доверенной сети Compose может подделать заголовки — принято владельцем как ограничение модели, а не дефект.
- Код Core API: `internal/password` (Argon2id PHC, параметры ADR 0008, семафор параллельных хешей), `internal/csrf` (`Issue`/`Verify`, 15 минут, HMAC-SHA256 на ключе процесса), `internal/setup` (`Normalize`, `Configured`, `CreateOwner`, `CreateSession`), `internal/httpapi/setup.go` и `setup_access.go` (три маршрута, guards, allowlist, лимитер), регистрация в `api.go` через `Deps.Setup`. Добавлена зависимость `golang.org/x/crypto v0.58.0` (Argon2id); роутер, ORM и новые слои не появились.
- Контракт: `GET /v1/setup/status` → 200 `setup_required`; `GET /v1/setup/csrf` → 200 `csrf_token` и cookie `fs_csrf`; `POST /v1/setup` с `csrf_token`, `login`, `display_name`, `password` → 201 и cookie `fs_session`. Порядок проверок: `Host` → состояние настройки из PostgreSQL → `Origin` → `Content-Type` → лимит попыток → тело → CSRF → валидация данных. Коды: 404 `not_found` (недопустимый `Host`, настройка завершена, проигравший конкурентный запрос), 403 `origin_not_allowed`/`csrf_invalid`, 415 `unsupported_media_type`, 413 `request_too_large`, 400 `invalid_request`, 409 `setup_conflict`, 429 `rate_limited` с `Retry-After`, 503 `unavailable`. Все ответы с `Cache-Control: no-store`.
- Валидация: логин нормализуется (`trim`, нижний регистр) и соответствует `^[a-z0-9._-]{3,64}$`; имя — 1–100 символов без управляющих; пароль не обрезается, 12–1024 символа; неизвестные JSON-поля отклоняются; тело ≤ 8 КиБ. Пароль хешируется Argon2id; пароль, хеш и токен сессии не попадают в ответы и журналы.
- Транзакция `CreateOwner`: проверка отсутствия действующего пространства, INSERT аккаунта, пространства, членства слота 1 (`author_alias` = «Участник 1»), UPDATE `spaces.owner_membership_id` — одна транзакция. Конкурентное создание отсекается частичным уникальным индексом `spaces_one_active_key`; отказ не оставляет строк. `owner_membership_id` связан составным внешним ключом с членством того же пространства. `Configured` считает пространство существующим при любом состоянии, кроме `purged`, поэтому `pending_deletion` и `purging` мастер не открывают.
- CSRF и лимит: cookie `fs_csrf`/`fs_session` — `HttpOnly`, `SameSite=Lax`, `Path=/`, без `Domain`, `Secure` при HTTPS; CSRF-ключ и окно 5 попыток за 15 минут живут в памяти процесса. После перезапуска ранее выданная CSRF-пара недействительна, окно попыток начинается заново; состояние настройки от памяти не зависит. Лимит считается по адресу прямого соединения; `X-Forwarded-For` не создаёт отдельные окна.
- Интеграционные тесты на реальной PostgreSQL 18.7 в изолированных схемах `fs_it_<16 hex>` (build tag `integration`, без заглушки СУБД): `setup_integration_test.go` — одна транзакция и инварианты, конкурентное создание, откат при отказе, 404 после настройки, `pending_deletion`/`purging`, лимит и восстановление, строгий JSON, отсутствие секретов в ответах и журналах, дубликат логина, недоступность базы, источник истины в БД; `setup_security_integration_test.go` — матрица `Host`/`Origin`, несколько `Origin`, CSRF без cookie и с чужим токеном, поддельные proxy-заголовки, `Host` из query. Полный интеграционный набор — PASS, пакет `internal/integration` 7,99 с, все пакеты `ok`.
- Реальные HTTP-проверки через gateway `127.0.0.1:8080` на рабочем стеке (рабочая база осталась пустой: spaces/accounts/memberships/sessions = 0): `setup/status` 200; чужой `Host`, `127.0.0.1:8081`, `[::1]:8080` → 404; POST без `Origin`, с `Origin: http://evil.example`, с `Origin: null` → 403 `origin_not_allowed`; `Content-Type: text/plain` → 415; без CSRF-cookie → 403 `csrf_invalid`; чужой токен при своей cookie → 403 `csrf_invalid`; неизвестное поле → 400; невалидные логин/пароль → 400 с причиной; тело > 8 КиБ → 413; шестая попытка POST за 15 минут → 429 с `Retry-After: 879`. Поддельные `X-Forwarded-For`, `Forwarded`, `X-Real-IP` не изменили ответы; после перезапуска Core API окно лимита сброшено, `status` снова 200.
- Сетевая граница: `Get-NetTCPConnection -LocalPort 8080` — только `127.0.0.1`; запрос на физический LAN-адрес `192.168.0.19:8080` — соединение отклонено (`curl` exit 7, TCP «конечный компьютер отверг запрос»). Порт на `::1` не публикуется и в allowlist не заявлен.
- Dev-профиль: через Vite `http://127.0.0.1:5173/api/v1/setup/status` без настройки — 404 (Vite сохраняет `Host: 127.0.0.1:5173`, allowlist не расширен автоматически). После явного `CORE_SETUP_DEV_ORIGIN=http://127.0.0.1:5173` — 200, POST с `Origin: http://127.0.0.1:5173` проходит проверку origin (отвечает `csrf_invalid`), запросы через `8080` продолжают работать. После снятия переменной и пересоздания `core-api` — снова 404; `web-dev` остановлен, рабочая конфигурация восстановлена.
- E2E успешной настройки выполнен на отдельном временном Compose-проекте `fs-setup-e2e` (override вне репозитория, порт `127.0.0.1:18080`, отдельные тома). Конкурентные запросы: один 201 `configured`, второй 404 `not_found`; в базе ровно spaces=1, accounts=1, memberships=1, sessions=1; владелец `active`, членство слота 1 `active`, `owner_membership_id` указывает на него, пространство совпадает, `author_alias` = «Участник 1», `password_hash` — Argon2id PHC. Победитель получил `fs_session` (Max-Age 2592000, HttpOnly, SameSite=Lax), CSRF-cookie очищена; в теле нет пароля, хеша и токена сессии. После настройки все три маршрута — 404, в том числе после перезапуска `core-api`; журнал не содержит пароля, `argon2id`, `fs_session=` и `csrf_token`. Временный проект удалён с его томами и сетью; рабочее пространство и его тома не затрагивались.
- Проверки 2026-11-21 — PASS: fail-fast в закреплённом `golang:1.26.11-trixie` `docker compose run --rm --no-deps core-integration-test sh -ec 'test -z "$(gofmt -l .)" && go vet ./... && go vet -tags=integration ./... && go test -count=1 ./... && go mod verify'` (exit 0, `gofmt` без вывода, все пакеты `ok`, `all modules verified`); полный `docker compose run --rm core-integration-test` (exit 0); `docker compose config --quiet` (0); smoke 9/9 PASS; `openspec validate --all --strict --no-interactive` (6 passed, 0 failed); `git diff --check` (0, только предупреждения Git о LF/CRLF). Временных схем `fs_it_%`/`fs_probe_%` после прогонов — 0.
- Границы: checkbox 2.1–2.4 в `tasks.md` отмечены после приёмки владельцем 2026-11-21; подтверждённый прогресс — 10/72. Сессия после настройки — минимальная выдача из design-flow (scope `full`, 30 дней, CSRF сессии в теле); вход, продление, отзыв и остальная модель сессий — задачи 3.x. `TestRunCompletesActiveRequestOnShutdown` не изменялся и не ослаблялся. Приёмка зафиксирована локальным коммитом `feat(core): accept initial setup tasks 2.1-2.4`; `git push` не выполнялся, change не архивирован.
- Приёмка владельцем 2026-11-21: раздел 2 принят целиком. Перед приёмкой повторно пройдены fail-fast Go-проверки (gofmt, `go vet`, `go vet -tags=integration`, unit-тесты, `go mod verify`), полный интеграционный набор на PostgreSQL 18.7, `docker compose config --quiet`, smoke 9/9, `openspec validate --all --strict --no-interactive` (6 passed), `git diff --check`; подтверждены `CORE_SETUP_DEV_ORIGIN` по умолчанию пуст и отказ origin dev-сервера без явной настройки, статус ADR 0013 и неизменность ADR 0009. Ограничения сохранены: LAN с другого устройства не проверялся, CSRF-ключ и окно лимита находятся в памяти процесса.

### Раздел 1 — схема и миграции Core API (реализован, проверен и принят владельцем 2026-11-20)

- Добавлены четыре forward-only миграции после `00001_baseline.sql`: `00002_spaces_accounts_memberships.sql`, `00003_sessions_recovery.sql`, `00004_invitations_transfers.sql`, `00005_export_purge_audit.sql`. Созданы 11 доменных таблиц: `spaces`, `accounts`, `memberships`, `sessions`, `recovery_codes`, `recovery_grants`, `invitations`, `ownership_transfers`, `export_artifacts`, `purge_objects`, `audit_events`. Baseline не изменялась; Down-секции не содержат разрушающих операций.
- Единственность и роли обеспечены частичными уникальными индексами: `spaces_one_active_key` на `((true)) WHERE state <> 'purged'`, `memberships_space_slot_active_key` на `(space_id, slot) WHERE state = 'active'`, `memberships_account_active_key` на `(account_id) WHERE state = 'active'`, `invitations_space_active_key` и `ownership_transfers_space_pending_key`. Предикаты не используют `now()`; активность приглашения хранится в `state`.
- Владелец пространства: циклическая связь решена без отложенных ограничений. `spaces.owner_membership_id` ссылается составным внешним ключом `(owner_membership_id, id)` на `memberships (id, space_id)`, поэтому указатель не может ссылаться на отсутствующее членство или членство чужого пространства. Создание пространства, аккаунта, членства и установка указателя выполняются одной транзакцией (INSERT пространства с NULL → INSERT членства → UPDATE указателя); rollback не оставляет частичных строк.
- Сессии, коды и grants: `sessions` (`scope` `full`/`export_only`), `recovery_codes`, `recovery_grants`; в базе хранятся только 32-байтные SHA-256 хеши с уникальными индексами, дочерние строки удаляются каскадно вместе с аккаунтом. Сырые токены, коды и пароли в схеме не хранятся.
- Приглашения и передача: состояния и временные метки согласованы CHECK-ограничениями; `used`/`revoked`/`expired` не могут иметь противоречивых отметок; членства передачи обязаны принадлежать пространству.
- Экспорт, очистка и аудит: `export_artifacts` с контрактом `state`/`downloaded_at`; `purge_objects` с PK `(space_id, object_key)`; `audit_events` без столбцов для паролей, хешей, токенов, кодов, IP и user agent. Для `metadata jsonb` добавлено минимальное структурное ограничение: плоский объект со скалярными значениями и без ключей, похожих на секреты или личные идентификаторы. Значения metadata схемой не проверяются — это остаётся требованием к слою записи аудита (9.3–9.4).
- Контракт общей истории проверен на временной таблице `fs_it_shared_entries` в изолированной схеме: `author_id uuid NULL REFERENCES accounts(id) ON DELETE SET NULL`, `author_alias text NOT NULL`; после удаления аккаунта `author_id IS NULL`, `author_alias` и тело записи сохранены. Реальных таблиц публикаций не создано.
- Проверки Go — PASS при приёмке, fail-fast одной командой в закреплённом `golang:1.26.11-trixie`: `docker compose run --rm --no-deps core-integration-test sh -ec 'test -z "$(gofmt -l .)" && go vet ./... && go vet -tags=integration ./... && go test -count=1 ./... && go mod verify'` — exit 0, `gofmt` без вывода, все пакеты `ok`, `all modules verified`. Замечание ревью учтено: предыдущий прогон был объединён через `;`, поэтому код возврата принадлежал последней команде; проверка повторена с остановкой на первой ошибке. Полный интеграционный набор `docker compose run --rm core-integration-test` пройден семь раз: шесть прогонов успешны, в одном однократно упал существующий тайминг-зависимый тест `TestRunCompletesActiveRequestOnShutdown` пакета `internal/server` (вне изменений раздела 1); после этого пакет прошёл в 5-кратном повторе и в четырёх следующих полных прогонах. Пакет `internal/integration` — 4,3–5,0 с, PostgreSQL 18.7.
- Применение на пустой схеме: `applied: 5` (baseline и четыре новые версии), 12 таблиц, версии 0–5; повторный запуск — `applied: 0`, состав таблиц и `goose_db_version` не изменились; созданные до повторного запуска данные сохранились. `public` в изолированной проверке не изменялся.
- Обычный путь `migrate-core`: первый запуск в рабочей базе `familyspace` — `applied: 4`; повторный — `applied: 0`; в `public` 12 таблиц и версии 0–5. База `familyspace_chat` содержит только `goose_db_version`; роль Core API по-прежнему не подключается к Chat. Core API пересобран и перезапущен, `/api/v1/status` и `/chat/v1/status` — 200, smoke — 9/9 PASS. Временных схем `fs_it_%`/`fs_probe_%` — 0, тома сохранены, новых опубликованных портов нет (только `127.0.0.1:8080`).
- Конкурентные проверки: две вставки действующего пространства, занятие слота 2, два членства одного аккаунта, два активных приглашения и две pending-передачи — в каждом случае ровно одна успешная транзакция, остальные отклонены SQLSTATE `23505` с ожидаемым именем ограничения; финальное состояние таблиц проверено.
- Ограничения и границы: состояние членства-владельца (`active`) и обязательность заполнения указателя для действующего пространства обеспечиваются транзакциями задач 2.2 и 6.2, а не схемой; минимальный срок 720 часов остаётся прикладным правилом задач 6.4, 8.1 и 8.2; ровно одна выдача артефакта экспорта — условным UPDATE задачи 7.2; сохранение `purge_objects.deleted_at` — идемпотентной записью задачи 8.6; полная защита значений `audit_events.metadata` — слоем записи 9.3–9.4. Перечисление состояний `recovery_grants` (`active`/`used`/`expired`) и длина 32 байта для всех хешей токенов выведены из design и ADR 0007/0008 (design не перечисляет состояния grant явно) и утверждены владельцем при приёмке 2026-11-20 без отдельного ADR. Ни один из этих пунктов не считается реализованным схемой.
- Приёмка владельцем 2026-11-20: раздел 1 принят целиком; checkbox 1.1–1.6 отмечены в `tasks.md` без изменения текста задач, подтверждённый прогресс — 6/72. Приёмка зафиксирована отдельным локальным коммитом `feat(core): implement stage 2 schema and accept tasks 1.1-1.6`; `git push` не выполнялся, change не архивирован.
- Нестабильный `TestRunCompletesActiveRequestOnShutdown` зафиксирован в `docs/TECH_DEBT.md` как технический риск: причина не установлена, тест не изменялся.

### Архивация change (2026-11-20)

- Исходное состояние перед архивацией: `tasks.md` — 37 `[x]`, 0 `[ ]`; активен только `bootstrap-familyspace`; рабочий каталог чистый, `git diff --check` без замечаний; коммит приёмки `e097c173c063a4ef9797778fc62e0ffb97241fde` присутствует в истории (`docs: complete bootstrap-familyspace acceptance 37 of 37`).
- Delta specs содержали только `## ADDED Requirements` (45 требований: `core-api` 13, `local-dev-stack` 11, `web-pwa` 8, `media-storage` 7, `chat-service` 6); `openspec/specs/` до архивации была пуста, поэтому конфликтов и потери существующих спецификаций не было.
- Проверки до архивации — PASS: `openspec validate --all --strict` (1 passed), `docker compose config --quiet`, `git diff --check`, чистота рабочего дерева.
- Команда: `openspec archive bootstrap-familyspace --yes` — код завершения 0. CLI предупредил о размере change («more than 10 deltas», non-blocking) и применил `+45 / ~0 / -0` требований.
- Результат: change перенесён в `openspec/changes/archive/2026-11-20-bootstrap-familyspace/` с сохранением `proposal.md`, `design.md`, `tasks.md` (все 37 задач отмечены), `.openspec.yaml` и всех delta specs; исходный каталог `openspec/changes/bootstrap-familyspace/` удалён. Других changes и спецификаций не было.
- Основные спецификации созданы: `openspec/specs/core-api/spec.md`, `local-dev-stack`, `web-pwa`, `media-storage`, `chat-service` — 45 требований и 89 сценариев, порядок и состав требований совпадают с delta specs.
- Проверки после архивации — PASS: `openspec validate --all --strict` (5 passed), `openspec list` — активных changes нет, `git diff --check`; удалённые и новые файлы проверены полным diff, секретов и временных артефактов нет.
- Архивация выполнена официальным CLI; файлы вручную не перемещались. Архитектурные решения и исходный код не изменялись.

### Задача 1.4 — README: требования и первичная настройка (принята владельцем 2026-11-20)

- В `README.md` сохранён раздел «Требования и первичная настройка»: поддерживаемая среда и требования (Docker Desktop, Docker Compose v2 как плагин, Git), отсутствие необходимости ставить Go, Node.js, PostgreSQL и S3-сервер на хост, подразделы «Первичная настройка» (копирование `.env.example` без перезаписи существующего `.env`, запуск `docker compose up --build -d --wait` и `docker compose ps -a`, адрес приложения), «Остановка» и «Запуск без `.env`».
- Дублирующих инструкций нет: полный набор команд вынесен в отдельный раздел «Полный стек Docker Compose» (задача 8.4), который ссылается на первичную настройку вместо повторения тех же команд.
- Без `.env`: в изолированном временном каталоге (копия `compose.yaml`, `.env` отсутствует) `docker compose --project-directory <temp> config --quiet` завершился с кодом 1; вывод называет отсутствующие переменные и для каждой содержит команду копирования, например `Не задан CORE_DB_PASSWORD. Скопируйте .env.example в .env командой Copy-Item .env.example .env`.
- Настройка без Go/Node на хосте: при PATH без каталогов `Go\bin` и `nodejs` команды `docker compose config --quiet` и `docker compose --profile dev config --quiet` в корне репозитория завершились с кодом 0; документированные команды первичной настройки вызывают только `docker compose` и `git`, сборка и запуск выполняются в контейнерах.
- Готовность шаблона: в том же изолированном каталоге после копирования `.env.example` в `.env` команда `docker compose config --quiet` завершилась с кодом 0 — шаблон содержит все обязательные переменные.
- Проверка на запущенном стеке: `docker compose ps -a` — `postgres`, `storage`, `core-api`, `chat`, `gateway` в состоянии `healthy`, `migrate-core`, `migrate-chat`, `storage-init` — `exited (0)`; `curl.exe -i http://127.0.0.1:8080/` — 200 `text/html`, `/api/v1/status` — 200 `application/json`, `/chat/v1/status` — 200 `application/json`.
- `tasks.md`: checkbox 1.4 отмечен без изменения текста задачи. Задача принята владельцем 2026-11-20; после одновременной приёмки 1.4 и 8.4 подтверждённый прогресс — 33/37. Временный каталог после проверки удалён.

**Приёмка 2026-11-20.** Владелец принял задачу 1.4. Требования и первичная настройка сохранены в README отдельным разделом; `.env.example` копируется без перезаписи существующего `.env`; отсутствующий `.env` даёт понятную ошибку с командой копирования. Выполнение `docker compose config --quiet` без Go и Node в PATH подтверждено. Полный запуск из чистого состояния без Go и Node в PATH при фиксации приёмки не повторялся: подтверждены только конфигурационные проверки текущего дерева (`docker compose config --quiet`, `docker compose --profile dev config --quiet`), а результаты работы на запущенном стеке выше относятся к сессии реализации. Код, Compose и README в рамках этой приёмки не изменялись.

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
- Реальная проверка F: `docker compose ps` показывает только внутренние порты, `docker compose port core-api 8080`, `postgres 5432` и `storage 8333` не возвращают публикацию. На момент 5.2 gateway не был реализован (образ реализован в 8.1, подключение в Compose — 8.2), внешний `/api/readyz` не проверялся и недоступность снаружи утверждается только для отсутствия опубликованных портов.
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
- Ограничения на момент 6.1: Chat не был подключён к Compose, Dockerfile и миграций не было; база `familyspace_chat` и роль `familyspace_chat` существовали с этапа 2.1, но Chat их не использовал, реальная проверка PostgreSQL не выполнялась. Подключение и миграции реализованы в 6.2, Dockerfile и постоянный сервис — в 6.3; интеграционные тесты и README остаются за 6.4, gateway не настроен.
- Задача 6.1 отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 20/37.

### Задача 6.2 — база Chat и миграции (принята владельцем 2026-11-20)

- `backend/chat/internal/database`: собственный пул `github.com/jackc/pgx/v5/pgxpool` версии `v5.13.0` создаётся по `CHAT_DATABASE_DSN` без установки соединения и закрывается после остановки HTTP-сервера. Проверка готовности выполняет `SELECT 1` с ограничением 2 с; любой отказ сводится к `PostgreSQL недоступен` без DSN, роли, хоста, имени базы и SQL-диагностики. Некорректная строка подключения — fail-fast; `CORE_DATABASE_DSN` не читается и не используется.
- Readiness: `health.Pending("database")` заменён реальной проверкой; `/readyz` и `/v1/status` используют один `Checker`, `/healthz` не зависит от базы. Подтверждено: доступная база — 200 `ok`; недоступная база или неверный пароль — 503 `degraded` с `database: failed`; после восстановления — снова 200 без перезапуска процесса. Состояние `not_integrated` в рабочих ответах Chat больше не появляется.
- Миграции: `backend/chat/internal/migrate` на `github.com/pressly/goose/v3 v3.30.1` как библиотеке; каталог `backend/chat/migrations` читается через `os.DirFS`, `--dir` по умолчанию `/app/migrations`, `--lock-timeout` по умолчанию 30 с и принимается только положительным. Сессионная advisory-блокировка goose с идентификатором `4097083626` удерживается на всей критической секции и освобождается при завершении. Ошибки называют версию и файл миграции, но не DSN, пароль или адрес. Baseline `00001_baseline.sql` содержит `SELECT 1` и доменных таблиц не создаёт.
- CLI: подкоманды `chat serve` и `chat migrate`; `serve` миграции не применяет. Временный `migrate-chat` в Compose работает с ролью и базой `familyspace_chat`, собирает DSN из `CHAT_DB_PASSWORD`, ждёт `postgres: service_healthy`, не публикует порты, `restart: "no"`. На момент 6.2 использовалась временная схема: закреплённый Go-образ и read-only монтирование `backend/chat`, профиль `chat-migrate`; запуск — `docker compose run --rm migrate-chat`. В 6.3 эта схема заменена постоянным runtime-образом `familyspace-chat:local` и сервисом `chat`.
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
- Ограничения на момент 6.2: `migrate-chat` был временной схемой без runtime-образа и постоянного сервиса; в 6.3 заменён общим образом `familyspace-chat:local` и постоянным сервисом `chat`. Полного интеграционного набора и документации Chat нет (6.4); gateway не настроен (этап 8); доменных таблиц и функций переписки нет. Рабочая `familyspace_chat` содержит только служебную `goose_db_version`.
- Задача 6.2 отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 21/37.

### Задача 6.3 — Dockerfile Chat и постоянный сервис в Compose (принята владельцем 2026-11-20)

- `backend/chat/Dockerfile` собран по образцу Core API: builder `golang:1.26.11-trixie@sha256:cff05dd6…`, runtime `gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872…`; `go.mod` и `go.sum` копируются до исходников, выполняется `go mod download && go mod verify`; сборка `CGO_ENABLED=0 GOFLAGS=-mod=readonly go build -trimpath -buildvcs=false` с `-ldflags -X main.version -X main.commit`; бинарник — `/usr/local/bin/chat`, миграции — `/app/migrations`, `WORKDIR /app`, `EXPOSE 8080`, `ENTRYPOINT ["/usr/local/bin/chat"]`, `CMD ["serve"]`. В образе нет shell, curl, wget, исходников, `go.mod`/`go.sum`, `.env` и инструментов сборки; процесс работает от uid/gid 65532.
- Подкоманда `chat healthcheck --url …` использует отдельный пакет `internal/healthcheck`: 200 → exit 0; любой другой код, отказ соединения и таймаут → exit 1; некорректные аргументы → exit 2. Собственный таймаут проверки — 5 с, он меньше `timeout` Docker (10 с); `CHAT_DATABASE_DSN` не требуется. Ошибки не содержат DSN, пароля и параметров подключения.
- `compose.yaml`: anchor `x-chat-image` — один образ `familyspace-chat:local` для `migrate-chat` и `chat`, context `./backend/chat`, build args `CHAT_VERSION`/`CHAT_COMMIT` со значениями по умолчанию `dev`/`unknown`. `migrate-chat` — `command: ["migrate"]`, только `CHAT_DATABASE_DSN` (база и роль `familyspace_chat`), `postgres: service_healthy`, `restart: "no"`, без портов, монтирований и S3-переменных; временная схема с Go-образом и профиль `chat-migrate` удалены. `chat` — `serve`, зависит только от `migrate-chat: service_completed_successfully`, не зависит от `core-api` и `migrate-core`, порт 8080 не публикуется, `stop_grace_period: 15s`, `restart: unless-stopped`, healthcheck в exec-form `/usr/local/bin/chat healthcheck --url http://127.0.0.1:8080/readyz` с `interval 5s`, `timeout 10s`, `retries 12`, `start_period 10s` — как у Core API.
- Сборка `docker compose build chat migrate-chat` — успешна, `go mod verify` вернул `all modules verified`; образ `familyspace-chat:local` = `sha256:c79205b6c368ddd29a6e6b78b7b172409719b7af2542bf8e1ac9c344120f1a5a`, размер 22,6 МБ. Контейнеры `familyspace-chat-1` и `familyspace-migrate-chat-1` используют этот же image ID. Сборка с `CHAT_VERSION=local` и `CHAT_COMMIT=7005f82` дала `/v1/info` → `{"service":"chat","version":"local","commit":"7005f82"}`, то есть значения из build args, а не `dev/unknown`.
- Проверки runtime: `ENTRYPOINT`, `CMD`, `User=65532`, `WorkingDir=/app`, `Expose 8080`; в образе присутствуют `/usr/local/bin/chat` и `/app/migrations/00001_baseline.sql`; `/bin/sh`, `bash`, `curl`, `wget` отсутствуют. Подкоманда `migrate` без `--dir` читает `/app/migrations` из образа.
- Фактический порядок `docker compose up -d chat`: `postgres` healthy → `migrate-chat` started → exited 0 → `chat` started → Docker health `healthy`. Повторный `docker compose run --rm --no-deps migrate-chat` — exit 0, `applied: 0`; в рабочей `familyspace_chat` остаётся только `goose_db_version` с версиями 0 и 1 (1 таблица в `public`), история `familyspace` не изменилась.
- Отказ миграции блокирует старт (изолированный проект `fs-chat63-fail` с заведомо неверным паролем только у `migrate-chat`): `migrate-chat` — exit 1 с безопасным `PostgreSQL недоступен`, `docker compose up` — exit 1, контейнер `chat` остался в состоянии `created` с нулевым `StartedAt` и не стартовал. Временный проект и его том удалены.
- HTTP из сети Compose (`http://chat:8080`, без публикации портов): `/healthz` 200; `/readyz` 200 `database: ok`; `/v1/status` 200 `status: ok`; `/v1/info` 200 `service: chat`; `/chat/v1/info` — JSON 404; `POST /v1/info` — JSON 405 с `Allow: GET`. У всех ответов `Content-Type: application/json; charset=utf-8`.
- Отказ базы (изолированный проект: `ALTER DATABASE … ALLOW_CONNECTIONS false` и завершение соединений): `/healthz` 200, `/readyz` и `/v1/status` 503 с `database: failed` и `PostgreSQL недоступен`; Docker health через ~40 с стал `unhealthy`, контейнер остался `running`, `restarts=0`; после возврата подключений — снова 200 и Docker `healthy` без перезапуска (`StartedAt` не изменился).
- Независимость: `docker compose stop chat` — Chat остановлен за 0,4 с, exit 0; Core API остался `running`/`healthy` с тем же ID, `StartedAt` и `restarts=0`, `/healthz`, `/readyz` и `/v1/status` отвечали 200 с `database: ok`, `storage: ok`; PostgreSQL и SeaweedFS не пересоздавались (те же ID и `StartedAt`). `docker compose start chat` вернул Chat в `healthy` в том же контейнере, без пересоздания.
- Завершение: журнал Chat содержит `получен сигнал остановки` (`shutdown_timeout: 10s`), `HTTP-сервер остановлен`, `сервис остановлен`, итоговый exit code 0; пул закрывается после возврата `Run`. Корректное завершение активного запроса и соблюдение таймаута остановки подтверждены тестами `internal/server` (`TestRunCompletesActiveRequestOnShutdown`, `TestRunHonoursShutdownTimeout`): 10 с меньше `stop_grace_period: 15s`.
- Безопасность и сохранность: в окружении Chat и `migrate-chat` только `CHAT_DATABASE_DSN` (плюс базовые `PATH`, `SSL_CERT_FILE`), `CORE_DATABASE_DSN` и `S3_*` отсутствуют; по `pg_stat_activity` Chat подключается только к `familyspace_chat` ролью `familyspace_chat`, Core API — только к `familyspace`; в журналах `chat`, `migrate-chat`, `core-api` нет `postgres://`, `CHAT_DATABASE_DSN=` и S3-секретов; порты Chat, PostgreSQL и хранилища не опубликованы. Тома `familyspace_pgdata` и `familyspace_storagedata` сохранены, `docker compose down -v` не выполнялся.
- Проверки — PASS: `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...`, `go mod verify` в `backend/chat`; в закреплённом Linux Go-образе — `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `go mod verify`; в `backend/core` — `go vet ./...`, `go test -count=1 ./...`; `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check`.
- Gateway-зависимые требования 6.3 (`/chat/v1/info` через gateway, 502 на `/chat/v1/*` при остановке Chat) — **SKIP — перенесены в этап 8**: постоянный gateway в проекте отсутствует. Прямые ответы Chat через сеть Compose подтверждены отдельно и не выдаются за проверку gateway. С согласия владельца 2026-11-20 критерии 6.3 уточнены в `tasks.md`, а проверки через gateway перенесены в 8.1–8.2 без ослабления требований.
- Ограничения на момент 6.3: интеграционный тест готовности и изоляции Chat против реальной базы и README Chat оставались задачей 6.4 (реализованы и приняты владельцем в 6.4); доменных таблиц и функций переписки нет; постоянный gateway отсутствует.
- Приёмка 2026-11-20: проверки повторены и подтверждены — Go-проверки Chat (включая `go test -race` в закреплённом Linux-образе) и Core API, `docker compose config --quiet`, `openspec validate --all --strict`, `git diff --check`; общий image ID у `chat` и `migrate-chat`, `migrate-chat` exit 0 с `applied: 0` без изменения схемы, Chat `healthy`, 200 на `/v1/info` и `/v1/status`, JSON 404 на прямой `/chat/v1/info`, Core API, PostgreSQL и SeaweedFS `healthy`, порты не опубликованы, секретов в журналах и ответах нет. Gateway-проверки (HTTP 200 через gateway и 502 при остановке Chat) — SKIP, перенесены в 8.1–8.2. Задача 6.3 отмечена в `tasks.md` и принята владельцем 2026-11-20; подтверждённый прогресс — 22/37.

### Задача 6.4 — интеграционные тесты Chat и README (принята владельцем 2026-11-20)

- `backend/chat/internal/integration` — собственный набор против реальной PostgreSQL, без общей библиотеки с Core API: `doc.go` (пакет собирается без тестов), `helpers_integration_test.go` (DSN, роль, временные схемы, снимки `public`, TCP-релей), `migrate_integration_test.go`, `readiness_integration_test.go`, `roles_integration_test.go`, `config_integration_test.go`, `core_api_integration_test.go`. Build tag `integration`; обычный `go test ./...` пакет не компилирует (`[no test files]`) и PostgreSQL не требует. Отсутствие `CHAT_DATABASE_DSN` или `CORE_API_URL` — падение теста с названием параметра, а не `t.Skip`. Моки СУБД, SQLite и подмена SQL-результатов отсутствуют.
- Сценарий A (миграции на чистой схеме): каждый тест создаёт уникальную схему `fs_chat_it_<16 hex>`, проверяет её отсутствие до создания, владельца `familyspace_chat` и фактический `search_path`; применяется production-каталог `backend/chat/migrations` через существующий `internal/migrate.Run`, каталог не копировался. Первый запуск: в схеме только `goose_db_version`, записи `version=0 applied=true` и `version=1 applied=true`, доменных таблиц нет, `public` и рабочая `public.goose_db_version` не изменились. Повторный запуск: `"applied":0`, записи версий и состав объектов схемы полностью совпали с состоянием до запуска. `t.Cleanup` удаляет только схему текущего теста после проверки шаблона имени и владельца (`DROP SCHEMA ... CASCADE` с экранированием `pgx.Identifier`) и подтверждает её отсутствие; `public` не очищается.
- Сценарий B (готовность на реальной PostgreSQL 18.7): один `database.DB` и один `httpapi.NewHandler` на всё время теста, HTTP через `httptest`, `pgxpool` направлен через прозрачный TCP-релей в тестовом процессе. Реле не формирует SQL-ответов: при паузе активные соединения разрываются, новые принимаются и сразу закрываются; SQL выполняет настоящая база. Измеренные переходы на одном процессе: `/readyz` 503 `degraded` (`database: failed`, `detail: PostgreSQL недоступен`) через ~1,3 мс → 200 `ok` через ~5,7 мс → 503 через ~0,3 мс → 200 через ~5,3 мс. `/v1/status` повторяет ту же матрицу и статус `degraded`/`ok`; `/healthz` во всех состояниях 200; `/v1/info` во всех состояниях 200. В ответах ровно одна проверка `database`, состояние `not_integrated` отсутствует; при отказе есть безопасная причина, при успехе — без детали. SQL через тот же релей вернул `current_database()=familyspace_chat`, `current_user=familyspace_chat`; в телах и журнале нет DSN и пароля.
- Сценарий C (изоляция баз): роль `familyspace_chat` подключается к `familyspace_chat` (`SELECT 1`, `current_database()`, `current_user`); подключение той же ролью к `familyspace` отклонено PostgreSQL с SQLSTATE `42501` и `permission denied for database "familyspace"`. Права проверены ответами сервера: `has_database_privilege` — `familyspace_chat` → `familyspace_chat` true, → `familyspace` false, `familyspace_core` → `familyspace` true, → `familyspace_chat` false; `aclexplode` показывает 0 прав `CONNECT` у `PUBLIC` на обеих базах. Конфигурация Chat читает только `CHAT_DATABASE_DSN`: тест подставляет в `CORE_DATABASE_DSN` заведомо неверное значение, считает обращения к параметрам и подтверждает, что `CORE_DATABASE_DSN` не читался, а проверенная строка ведёт в `familyspace_chat`. Отказ роли Core API к базе Chat дополнительно подтверждён реальным подключением в наборе Core API (4.3), здесь — правами PostgreSQL.
- Сценарий D (независимость сервисов): тест снимает `/healthz`, `/readyz`, `/v1/status`, `/v1/info` работающего Core API (прямо в сети Compose, без gateway), выполняет реальную работу Chat (временная схема, миграции, чтение служебной таблицы, удаление схемы) и повторяет снимок. До и после: `health: ok`, `/readyz` 200 `database: ok` + `storage: ok`, `/v1/status` 200 `ok` с теми же проверками, `/v1/info` 200 `service: core-api`; снимки совпали. Контейнер `core-api` за прогоны не перезапускался: id `d93ed380…`, `StartedAt 2026-11-19T23:23:21Z`, `restarts=0`.
- Сценарий E (сохранность и очистка): тесты не выполняют `docker compose down -v`, не останавливают `postgres` и `storage`, не удаляют базы, роли, контейнеры и тома, не меняют пароли. После прогонов временных схем `fs_chat_it_%` — 0 и `fs_it_%` — 0; `familyspace.goose_db_version` — те же 2 записи с прежними `tstamp` (2026-11-19 13:22:15…), `familyspace_chat.goose_db_version` — те же 2 записи (2026-11-20 00:08:31…); тома `familyspace_pgdata` и `familyspace_storagedata` на месте.
- `compose.yaml`: добавлен test-only сервис `chat-integration-test` — профиль `test`, закреплённый `golang:1.26.11-trixie@sha256:cff05dd6…`, `working_dir: /src`, `./backend/chat:/src:ro`, только `CHAT_DATABASE_DSN` (роль и база `familyspace_chat`), `CORE_API_URL=http://core-api:8080`, `GOFLAGS=-mod=readonly`, `depends_on: postgres: service_healthy`, `restart: "no"`, без портов и томов, команда `go test -tags=integration -count=1 -timeout=3m ./...`. Runtime-образ Chat не изменён. Запуск: `docker compose run --rm chat-integration-test` — exit 0, полный набор, пакет `internal/integration` 0,22–0,27 с; адресный запуск readiness через `-run` — PASS.
- Обнаружено и устранено при реализации: зависимость `chat-integration-test` от `core-api: service_healthy` заставляла `docker compose run` каждый раз заново запускать one-shot `migrate-core` и `storage-init` (первый экспериментальный прогон их пересоздал и перезапустил; повторные запуски — только запускал). В итоговой конфигурации зависимость только от `postgres`; после исправления id и `StartedAt` контейнеров `migrate-core` (`54b2ec…`, 01:06:01Z) и `storage-init` (`354e68…`, 01:06:01Z) между прогонами не менялись. Требование «one-shot не перезапускается без необходимости» выполняется; Core API проверяется HTTP-запросами к уже поднятому стеку, поэтому перед прогоном нужен `docker compose up -d`.
- README: добавлен раздел `## Chat` (две базы и роли, переменные и порядок запуска, сборка образа и версия/коммит, Docker health, служебные маршруты и прямой JSON 404, модульные и интеграционные тесты, поведение при отказе PostgreSQL, безопасная диагностика, ограничения до gateway), обновлены абзац интеграционных тестов Core API, вводный порядок запуска стека и таблица версий (`backend/chat/go.mod`, pgx и goose для Chat). Все команды раздела выполнены в PowerShell на текущем стеке: `docker compose run --rm migrate-chat` — exit 0, `"applied":0`; `docker compose up -d chat` — Chat `healthy`; `docker compose ps -a chat migrate-chat` — `chat running (healthy)`, `migrate-chat Exited (0)`; `chat healthcheck` изнутри контейнера — exit 0; `docker inspect` — `healthy`; HTTP из сети Compose (`$chatCurl` на образе хранилища) — `/healthz` 200, `/readyz` 200 `database: ok`, `/v1/info` 200 `service: chat`, `/v1/status` 200 `ok`, прямой `/chat/v1/info` — 404 `not_found`; чтение `goose_db_version` — 2 записи; сборка `docker compose build chat migrate-chat` с `CHAT_VERSION=local`, `CHAT_COMMIT=73ad4a7` и пересоздание `chat` дали `/v1/info {"version":"local","commit":"73ad4a7"}`; модульные тесты, `go vet`, `go mod verify`, `go test -race` в закреплённом образе — exit 0; адресный интеграционный тест — PASS. Пересборка образа пересоздала `chat` и `migrate-chat` (ожидаемо); данные не изменились.
- Ручная проверка отказа PostgreSQL (общий `postgres`, как описано в README): после `docker compose stop postgres` Chat остался `running`, `/readyz` и `/v1/status` — 503 `degraded` с `database: failed`, `/healthz` — 200, `restarts=0`, `StartedAt` не изменился; после `docker compose start postgres` и `healthy` — снова 200 без перезапуска Chat; Core API также деградировал и восстановился без перезапуска (`d93ed380…`, `StartedAt` не изменился). Контейнер `postgres` сохранён, менялся только его `StartedAt` из-за штатной остановки; данные и история миграций не изменились.
- Проверки — PASS: `gofmt -l .` (пусто), `go vet -tags=integration ./...`, `go test -count=1 ./...`, `go vet ./...`, `go mod verify` (`all modules verified`), `go test -race -count=1 ./...` в закреплённом `golang:1.26.11-trixie`; `docker compose run --rm chat-integration-test` (полный набор пройден четыре раза, включая финальную конфигурацию и финальную версию тестов, exit 0); адресный прогон readiness; `go test -count=1 ./...` и `go vet ./...` в `backend/core`; `docker compose config --quiet`; `openspec validate --all --strict` (1 passed); `git diff --check`; проверка отсутствия значений паролей и ключей из `.env` в diff и новых файлах — совпадений нет.
- Ограничения: проверки `/chat/v1/*` через gateway и HTTP 502 остаются в 8.1–8.2 — на момент 6.4 gateway не был реализован (образ реализован в 8.1), прямые HTTP-проверки в сети Compose не выдаются за проверку gateway; функциональности переписки и доменных таблиц нет; Docker health `unhealthy` при отказе базы измерялся в 6.3, в 6.4 подтверждена конфигурация healthcheck и поведение HTTP без перезапуска; `chat-integration-test` требует поднятого стека для проверки Core API.
- Задача 6.4 отмечена в `tasks.md` (описание не изменено) и принята владельцем 2026-11-20; подтверждённый прогресс — 23/37. На тот момент задача 1.4 оставалась открытой (выполнена 2026-11-20).

### Этап 6 — Chat: отдельный сервис (принят владельцем 2026-11-20)

| Задача | Состояние |
| --- | --- |
| 6.1 — каркас Go Chat | Принята |
| 6.2 — база Chat, миграции и изоляция | Принята |
| 6.3 — Dockerfile и постоянный сервис в Compose | Принята |
| 6.4 — интеграционные тесты и README Chat | Принята |

Итог этапа:

- Chat собирается и работает как отдельный Go-модуль, образ и процесс с собственным внутренним портом `8080`.
- Собственная база `familyspace_chat`, собственная роль и собственная история миграций; отказ роли в доступе к чужой базе подтверждён реальными ответами PostgreSQL.
- `migrate-chat` применяет миграции отдельным шагом до старта `chat`; автоматического применения внутри `serve` нет.
- Готовность зависит от реальной доступности PostgreSQL, состояние `not_integrated` в рабочей сборке отсутствует; отказ и восстановление базы не требуют перезапуска процесса.
- Интеграционный набор против реальной PostgreSQL 18.7 проверяет миграции, готовность, изоляцию баз и независимость Core API; документированные команды README выполнены.
- Проверки `/chat/v1/*` через gateway и HTTP 502 при остановленном Chat перенесены в задачи 8.1–8.2: на момент закрытия этапа 6 постоянный gateway отсутствовал (образ реализован в 8.1, подключение в Compose — 8.2), прямые HTTP-проверки в сети Compose не выдаются за проверку gateway.

Функциональность переписки, доменные таблицы сообщений и аутентификация этим этапом не реализованы.

### Задача 7.1 — каркас React + TypeScript (принята владельцем 2026-11-20)

- Стек согласован владельцем 2026-11-20: pnpm 12.21.0 и TypeScript 7.0.2 — основные версии, TypeScript 6 — только временный совместимый JS API для `typescript-eslint`. Возврат на pnpm 10 или TypeScript 5 не выполняется.
- `web/` создан официальным генератором `create-vite@7` (шаблон `react-ts`), а не ручными файлами, и очищен от демонстрационного содержимого. Структура: `.gitignore`, `eslint.config.js`, `index.html`, `package.json`, `pnpm-lock.yaml`, `pnpm-workspace.yaml`, `tsconfig.json`, `tsconfig.app.json`, `tsconfig.node.json`, `vite.config.ts`, `src/main.tsx`, `src/App.tsx`, `src/index.css`, `src/vite-env.d.ts`. Каталогов `public/` и `src/assets/`, файлов `App.css` и шаблонного `README.md` нет; счётчика, логотипов Vite/React и внешних ссылок нет. `index.html` — `lang="ru"`, `title` `FamilySpace`, без иконки `/vite.svg`.
- Приложение монтируется в `#root` через `createRoot`: `src/main.tsx` подключает `StrictMode` и `App`, `App` — статичный placeholder с заголовком `FamilySpace`. На момент приёмки 7.1 клиента API и экрана `SystemStatus` ещё не было — они добавлены в 7.2; маршрутов, gateway и service worker по-прежнему нет: это задачи 7.3 и 8.1.
- Версии зафиксированы точно, без `^` и `~`: React и React DOM `19.3.1`, Vite `7.3.8`, `@vitejs/plugin-react` `5.2.0`, ESLint `10.15.0`, `@eslint/js` `10.0.1`, `typescript-eslint` `8.73.0`, `eslint-plugin-react-hooks` `7.1.1`, `eslint-plugin-react-refresh` `0.5.8`, `globals` `17.14.0`, `@types/react` и `@types/react-dom` `19.3.0`, Vitest `5.1.1`, jsdom `31.0.1`, `@testing-library/react` `16.3.3`, `@testing-library/dom` `10.4.2`.
- TypeScript 7 используется как основной компилятор, TypeScript 6 — как API для линтера. Роли пакетов: `@typescript/native` = `npm:typescript@7.0.2` даёт `tsc` 7.0.2 для `pnpm typecheck` и `pnpm build`; `typescript` = `npm:@typescript/typescript6@6.0.2` даёт `tsc6` (бинарь представляется версией 6.0.3) и JS API, который использует `typescript-eslint` при `pnpm lint`. Причина временной схемы: установленный `typescript-eslint` 8.73 ещё не поддерживает TypeScript 7 API и с TS 7 завершается ошибкой `typescript-eslint does not support TS 7.0`. Условие упрощения зафиксировано в `design.md`: после официальной поддержки TS 7 в используемом `typescript-eslint` алиасы удаляются, и `typecheck`, `lint`, `test`, `build` должны пройти на одной версии.
- Скрипты: `dev`, `build` (`tsc -b && vite build`), `lint` (`eslint .`), `preview`, `typecheck` (`tsc -b`), `test` (`vitest run --passWithNoTests` на момент 7.1). Пустой набор тестов в 7.1 разрешён явно; `--passWithNoTests` не скрывает падающие тесты (это проверено негативным контролем) и снят в 7.2 при появлении первых тестов.
- `pnpm-workspace.yaml` содержит `allowBuilds: esbuild: true` — обязательное условие pnpm 12, иначе установка падает с `ERR_PNPM_IGNORED_BUILDS`. Политики pnpm 12 не отключены: `minimumReleaseAge` оставлен по умолчанию, поле `pnpm` в `package.json` не используется.

**Проверки на хосте (Windows, Node v24.22.3, pnpm 12.21.0)** — все PASS: `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` (exit 0), `corepack pnpm typecheck` (exit 0), `corepack pnpm lint` (exit 0), `corepack pnpm test` (exit 0, `No test files found`), `corepack pnpm build` (exit 0), `corepack pnpm exec tsc --version` → `7.0.2`, `corepack pnpm exec tsc6 --version` → `6.0.3`. Негативные контроли: ошибка типа — exit 1 с `TS2322`, ошибка ESLint — exit 1 с двумя errors, падающий тест Vitest — exit 1 (`1 failed | 1 passed`); файлы после контроля восстановлены.

**Docker-проверки без глобальных Node и pnpm** — источник `node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54`, `linux/amd64`, Debian 12 bookworm; внутри `node v24.22.3`, `npm 11.19.1`, `corepack 0.36.0`; pnpm 12.21.0 запускается через Corepack по `packageManager` из `web/package.json` и скачивается в контейнер при первом вызове. Каталог `C:\Users\Андрей\Desktop\Разработка\FamilySpace\web` (путь с кириллицей) смонтирован в `/src:ro`, содержимое скопировано в `/work` без `node_modules` и `dist`, поэтому хостовые артефакты не перезаписаны. В контейнере — PASS с exit 0: проверка версий Node и pnpm, `pnpm install --frozen-lockfile --strict-peer-dependencies` (проверка supply-chain политик по 295 записям, 225 пакетов, 10,1 с), повторная frozen-установка (14 мс), `tsc --version` 7.0.2, `tsc6 --version` 6.0.3, `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm build`; `dist/` — 236K, три файла (`index.html`, CSS, JS).

**Lock-файл** — `packageManager` в `web/package.json` равен `pnpm@12.21.0+sha512.66fd82…` и совпадает с версией pnpm, которой выполнялись установки; `pnpm-lock.yaml` имеет `lockfileVersion: '9.0'`, SHA-256 `1fef477c642f6418e9b911fa36e57213e77e605f6bceeadfc953ec068b40a31a`; `--frozen-lockfile` проходит и на хосте, и в контейнере, повторная установка не меняет SHA-256 (совпадение до и после); `--strict-peer-dependencies` конфликтов не обнаружил; все прямые зависимости закреплены точными версиями.

**Dev-сервер** — Vite 7.3.8 запущен в контейнере того же образа (`--host 0.0.0.0 --port 5173`, публикация `127.0.0.1:5173`), установка выполнена из lock-файла. Подтверждено по HTTP: `GET /` — 200 `text/html`, `lang="ru"`, `title` `FamilySpace`, `#root` и `/src/main.tsx`; `/src/main.tsx` и `/src/App.tsx` отдаются как трансформированные ES-модули, `App` содержит `h1` с текстом `FamilySpace`; правка `App.tsx` в контейнере вызвала запись `[vite] (client) hmr update /src/App.tsx`, изменённый модуль был отдан, затем правка отменена, исходный файл на хосте не изменился. Запросы `/vite.svg` и `/src/assets/react.svg` возвращают 200 `text/html` — это SPA-fallback Vite, а не файлы: демонстрационных ассетов нет.

**Ограничения**

- Визуальная проверка и консоль браузера — SKIP: расширение браузера не сопряжено (`connected: false`, `pairingState: unpaired`). Монтирование React подтверждено только отдачей модулей и HMR, а не рендером в браузере. Ограничение признано неблокирующим при приёмке 2026-11-20.
- `jsdom` 31.0.1 требует Node `^22.22.2 || ^24.15.0 || >=26`; закреплённый образ 24.22.3 удовлетворяет, более старый Node тесты не запустит.
- `@typescript/native` содержит платформенный бинарник (`@typescript/typescript-linux-x64` в Linux), поэтому `node_modules` не переносится между хостом и контейнером: проверки выполняются раздельно, каждый раз из lock-файла.
- Схема TypeScript 7 + 6 временная и зависит от поддержки TS 7 в `typescript-eslint`.
- На момент 7.1 PWA-манифеста и service worker не было (7.3), клиента API и экрана состояния не было — они добавлены в 7.2; gateway нет (8.1).

**Приёмка 2026-11-20.** Владелец принял задачу 7.1. Логика 7.1 не изменялась; при подготовке коммита удалена только лишняя пустая строка в конце `web/src/App.tsx`, которую отмечал `git diff --check`. Проверки повторены при приёмке на хосте (Windows, Node v24.22.3, pnpm 12.21.0) — PASS: `corepack pnpm typecheck` (exit 0), `corepack pnpm lint` (exit 0), `corepack pnpm test` (exit 0, `No test files found`), `corepack pnpm build` (exit 0, Vite 7.3.8, 29 модулей, `dist/` — HTML, CSS и JS). Docker-воспроизводимость при приёмке повторно не проверялась — действующими остаются результаты реализации выше. Негативные контроли и `tsc`/`tsc6` версии подтверждены при реализации. Визуальная проверка в браузере — SKIP (неблокирующее ограничение). При приёмке также выполнены `openspec validate --all --strict`, `git diff --check`, `git diff --cached --check` и проверка отсутствия секретов и артефактов сборки в индексе. Checkbox 7.1 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; подтверждённый прогресс — 24/37.

### Задача 7.2 — клиент API и экран `SystemStatus` (реализована и принята владельцем 2026-11-20)

- Клиент публичной сводки разделён по ответственности: `web/src/api/status.types.ts` — типы контракта, `web/src/api/status.parse.ts` — runtime-валидация JSON, `web/src/api/status.ts` — URL, `fetch`, отмена и маппинг HTTP/JSON в состояние экрана. Это соответствует правилу в `AGENTS.md` §8. Запросы идут на стандартном `fetch` с относительными адресами `CORE_STATUS_URL = '/api/v1/status'` и `CHAT_STATUS_URL = '/chat/v1/status'`. Новых зависимостей нет: Axios, TanStack Query, Redux, Zustand и React Router не добавлялись. Хосты, порты, `/healthz` и `/readyz` клиент не использует; на момент 7.2 gateway отсутствовал, поэтому реальный HTTP через него тогда не проверялся (проверен в 8.2).
- Один код запроса обслуживает оба сервиса. Тело ответа разбирается с проверкой фактического контракта: `status` допускает `ok`/`degraded`, `checks` обязателен и является массивом, у каждой проверки `name` — непустая строка, `state` — `ok`/`failed`/`not_integrated`, необязательный `detail` — строка; `version` необязателен, но если присутствует — строка. Лишние поля игнорируются, произвольный JSON за состояние не выдаётся. `commit` не ожидается.
- Матрица HTTP → UI: `200` + `ok` → `ok`; `503` + `degraded` → `degraded`; `502` и любой другой код → `unreachable` с кодом в тексте; сетевой отказ → `unreachable`; невалидный JSON/HTML → `unreachable`; `200` + `degraded` и `503` + `ok` → `unreachable` («ответ не соответствует контракту API»). Тело ошибки, stack trace и внутренние детали не выводятся. `not_integrated` сохраняется как непройденная проверка и не считается успехом.
- Отмена: каждый запрос получает собственный `AbortController`; при размонтировании (и повторном запуске эффекта в `StrictMode`) запрос отменяется, а устаревший ответ не обновляет состояние. Отмена пробрасывается клиентом как исключение, а не превращается в `unreachable`. Периодического опроса, таймеров и автоповторов нет.
- Экран разделён по официальной модели React (react.dev: «Thinking in React», «Importing and Exporting Components», «Reusing Logic with Custom Hooks»): `web/src/components/SystemStatus.tsx` — только композиция экрана (заголовок `FamilySpace`, «Состояние системы», сетка двух областей); `web/src/components/ServiceStatusPanel.tsx` — область одного сервиса с `aria-labelledby`, статусами «Проверка состояния…», «Сервис работает», «Сервис деградировал», «Сервис недоступен», версией и причиной отказа; `web/src/components/StatusCheckList.tsx` — список проверок с названием, состоянием и безопасным `detail`; `web/src/hooks/useServiceStatus.ts` — кастомный хук с запросом, `AbortController` и состоянием `loading | ok | degraded | unreachable`. Каждый компонент и хук в своём файле, словари подписей лежат в компоненте, который их рендерит. Заголовок области и `aria-labelledby` связаны через `useId`, а текст состояния — постоянный live region `role="status"` с именем области через `aria-labelledby` (MDN ARIA), поэтому смена «Проверка состояния…» → результат объявляется скринридером вместе с названием сервиса. Это соответствует правилу в `AGENTS.md` §8. Отказ одного сервиса не скрывает и не блокирует второй. Стили — только в `web/src/index.css`; анимаций, графиков и сторонней UI-библиотеки нет. `App.tsx` заменяет placeholder 7.1 на этот экран.
- Скрипт `test` изменён с `vitest run --passWithNoTests` на `vitest run`. Негативные контроли: прогон без найденных тестов (`vitest run --exclude "**/*.test.{ts,tsx}"`) — exit 1 и `No test files found`; временный намеренно падающий тест — exit 1 (`1 failed | 31 passed`), файл после контроля удалён. `typecheck` и `lint` не ослаблялись.

**Фактические тесты (31: 11 транспорта + 11 парсера + 9 экрана)**

- Очистка Testing Library регистрируется один раз в `web/src/test/setup.ts` и подключается через `test.setupFiles` в `web/vite.config.ts` — официальный рецепт Testing Library для Vitest без `globals`; в самом тестовом файле остались только `vi.unstubAllGlobals` и `vi.restoreAllMocks`.
- `web/src/api/status.test.ts` — пути `/api/v1/status` и `/chat/v1/status`; отсутствие запросов к `/healthz` и `/readyz` (набор URL равен ровно двум путям); `200 ok`; `503 degraded` с `detail`; `502`; сетевой отказ; HTML вместо JSON без раскрытия тела; неожиданный `500`; `200` + `degraded`; `503` + `ok`; проброс `AbortError`.
- `web/src/api/status.parse.test.ts` — разбор `ok`, `degraded` с `detail` и `not_integrated`; неизвестные поля игнорируются; отказ для невалидного JSON/HTML, не-объекта, недопустимого `status`, отсутствующего или не-массива `checks`, некорректных `name`/`state`/`detail`, нестроковой `version`.
- `web/src/components/SystemStatus.test.tsx` — A: обе области в `loading`, у каждой live region `role="status"`; B: оба сервиса работают, версии `local`/`dev` и проверки, состояние Core API найдено по роли `status`; C: `503 degraded` Core API при успешном Chat; D: `503 degraded` Chat при успешном Core API; E: `502` только у Chat при успешном Core API; F: полная недоступность без падения страницы; G: независимое завершение — Core API обновился, Chat остался в `loading`, затем обновился; H: размонтирование отменяет оба запроса (сигналы `aborted`, обновлений и ошибок консоли нет); дополнительно `StrictMode` — 4 вызова, 2 отменены, итог корректен.

**Проверки 2026-11-20 — все PASS**

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — exit 0, pnpm 12.21.0, lock-файл не изменён.
- `corepack pnpm typecheck` — exit 0 (`tsc` 7.0.2).
- `corepack pnpm lint` — exit 0.
- `corepack pnpm test` — exit 0, 3 файла, 31 тест.
- `corepack pnpm build` — exit 0, Vite 7.3.8, 35 модулей, `dist/` — 240K.
- Docker без Node на хосте (новый прогон на финальном дереве): закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92…`, `linux/amd64`; копия `web/` без `node_modules` и `dist`; `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` (295 записей supply-chain, 225 пакетов), `typecheck`, `lint`, `test` (3 файла, 31 тест), `build` (35 модулей, `dist/` 240K) — exit 0.
- Визуальная проверка — PASS: dev-страница открыта во встроенном браузере OpenCode (`http://localhost:5173/`); без gateway оба сервиса показывают `unreachable` с HTTP 404, ошибок React в консоли нет. Production-сборка проверена headless Chrome с временным mock-сервером вне репозитория: `ok` (оба работают, версии `local`), `degraded` (Chat: `database: не пройдена — PostgreSQL недоступен` при работающем Core API), `unreachable` (Chat 502 при работающем Core API), полная недоступность (оба 502), `loading` («Проверка состояния…»). Скриншоты добавлены в `docs/screenshots/` (`system-status-*.png`, обзор — `system-status-overview.png`).
- Корень: `docker compose config --quiet` — exit 0; `openspec validate --all --strict` — 1 passed; `git diff --check` — exit 0. Для untracked-файлов отдельно проверены BOM (нет), CRLF (нет, LF), хвостовые пробелы (0) и завершающий перевод строки.
- Безопасность: в `web/src` нет `dangerouslySetInnerHTML`, `innerHTML`, `POSTGRES_*`, `S3_*`, `CORE_DATABASE_DSN`, `CHAT_DATABASE_DSN`, `postgres://`, адресов `core-api:8080`/`chat:8080`; значения 9 переменных из локального `.env` (значения не печатались) не найдены в 3 файлах `dist/`; URL в клиенте — только два относительных пути. В бандле `dist/` строки `innerHTML` и `dangerouslySetInnerHTML` встречаются только внутри кода React DOM (обработка этого свойства), пользовательского HTML и секретов там нет.

**Ограничения**

- Gateway не реализован на момент 7.2 (образ и маршруты реализованы в 8.1, подключение в Compose — 8.2): адреса `/api/v1/status` и `/chat/v1/status` проверены unit-тестами с подменой `fetch`, реальный HTTP через Caddy не выполнялся.
- Клиент API оставлен на стандартном `fetch`: для одного экрана и двух запросов библиотека не добавлялась. Согласовано, что при появлении нескольких экранов, общего серверного состояния и мутаций выполняется отдельный переход на TanStack Query; направление зафиксировано в `design.md`.
- Встроенное расширение browse остаётся не сопряжённым (`connected: false`, `pairingState: unpaired`); визуальная проверка выполнена через встроенный браузер OpenCode и headless Chrome, а не через расширение. Реальный gateway на момент 7.2 отсутствовал: production-страница проверена с временным mock-сервером, который не входит в репозиторий.
- На момент приёмки 7.2 service worker ещё не был реализован (появился в 7.3), поэтому офлайн-поведение и `navigateFallbackDenylist` тогда не проверялись. Это историческое ограничение 7.2; в 7.3 поведение реализовано и проверено (см. раздел задачи 7.3).

**Приёмка 2026-11-20.** Владелец принял задачу 7.2. Функциональность не переписывалась. Проверки повторены на финальном дереве на хосте (Windows, Node v24.22.3, pnpm 12.21.0) — PASS: `install --frozen-lockfile --strict-peer-dependencies` (exit 0, lock-файл не изменён), `typecheck`, `lint`, `test` (3 файла, 31 тест), `build` (Vite 7.3.8, 35 модулей). Docker-прогон в закреплённом `node:24.22.3-bookworm-slim` — PASS теми же командами. Корень: `docker compose config --quiet`, `openspec validate --all --strict` (1 passed), `git diff --check` и `git diff --cached --check` — PASS; значения серверных переменных из `.env` в `dist/` не найдены. Checkbox 7.2 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; подтверждённый прогресс — 25/37.

### Задача 7.3 — манифест, иконки и service worker (реализована, проверена и принята владельцем 2026-11-20)

**Реализованное поведение**

- PWA собрана официальным `vite-plugin-pwa` версии `2.0.0` (точная версия без `^`/`~`). Выбор обоснован проверенными фактами пакета: peer-диапазон `vite ^3 || ^4 || ^5 || ^6 || ^7 || ^8` включает используемый Vite `7.3.8`, `engines.node >= 20.19.0` включает Node `24.22.3`, поддерживаемая стратегия `generateSW` и `registerType: 'autoUpdate'` совпадают с `design.md`. Дополнительно объявлен `workbox-window` `7.4.1` — обязательный peer плагина, который импортирует виртуальный модуль регистрации; без него `vite build` не разрешал импорт. `workbox-build` `7.4.1` приходит транзитивной зависимостью плагина. `allowBuilds` не менялся (только `esbuild`), `strictDepBuilds`, `minimumReleaseAge` и `--strict-peer-dependencies` не отключались; установка с замороженным lock-файлом завершается exit 0, новых разрешённых сборок не потребовалось.
- Конфигурация вынесена в `web/pwa.config.ts` и подключена в `web/vite.config.ts`: `strategies: 'generateSW'`, `registerType: 'autoUpdate'`, `injectRegister: null`, `devOptions.enabled: false`, `navigateFallback: 'index.html'`, `navigateFallbackDenylist: [/^\/(?:api|chat)(?:\/|$)/]`, `runtimeCaching: []`, `globPatterns: ['**/*.{js,css,html}']`. Манифест и иконки попадают в precache автоматически, runtime-маршрутов кэширования нет ни для одного запроса.
- Регистрация service worker выполняется одним официальным способом: `virtual:pwa-register` → `registerSW({ immediate: true })` из `web/src/main.tsx` под `import.meta.env.PROD`. Второй регистрации нет: в `dist/index.html` отсутствует `registerSW.js`, ровно одна ссылка на `manifest.webmanifest`, ни одного inline-скрипта регистрации. Scope регистрации — `/`, контроллер — `/sw.js`.
- Манифест: `name`/`short_name` — FamilySpace, `lang` — ru, `start_url` и `scope` — `/`, `display` — `standalone`, `theme_color` — `#1f2933`, `background_color` — `#f5f7fa` (оба совпадают с `web/src/index.css`). Иконки: `/icons/familyspace-192.png` (192×192, `any`), `/icons/familyspace-512.png` (512×512, `any`), `/icons/familyspace-maskable-512.png` (512×512, `maskable`). В `index.html` добавлены `theme-color` и `<link rel="icon">` на существующий PNG; манифест доступен по HTTP как `application/manifest+json`.
- Иконки — оригинальный локальный знак FamilySpace: белый дом с сердцем-окном на фоне `#1f2933`. Файлы созданы как настоящие PNG 8-bit RGBA (не переименованный SVG), сторонних логотипов, платных ассетов и внешних ссылок нет. Maskable-иконка имеет полноразмерный фон без прозрачности; программная проверка пикселей: 0 прозрачных пикселей, максимальное расстояние содержимого от центра 167,4 px при безопасном радиусе 204,8 px, 0 пикселей содержимого вне безопасной зоны.
- `dist/` production-сборки: `index.html`, `manifest.webmanifest`, `sw.js`, `workbox-9c191d2f.js`, чанки `assets/virtual_pwa-register-*.js` и `assets/workbox-window.prod.es5-*.js`, CSS, JS приложения и три иконки; precache — 9 записей (html, css, js, иконки, манифест), внешних адресов нет.

**Автоматические проверки**

- `web/src/pwa/pwa.config.test.ts` (7 тестов): обязательные поля манифеста, цвета, состав и `purpose` иконок, `generateSW`/`autoUpdate`/`devOptions.enabled: false`/`injectRegister: null`, navigation fallback на `index.html`, отсутствие runtime-кэширования, а также матрица denylist: все 10 путей `/api`, `/api/`, `/api/v1/status`, `/api/v1/info`, `/api/unknown`, `/chat`, `/chat/`, `/chat/v1/status`, `/chat/v1/info`, `/chat/unknown` исключены, а `/`, `/index.html`, `/icons/familyspace-192.png`, `/some/client/route` и `/api-docs` — нет.
- `web/src/pwa/icons.test.ts` (4 теста): PNG-сигнатура, `IHDR`, 8-bit RGBA, отсутствие interlace, фактические размеры 192/512/512 и совпадение с полем `sizes` манифеста.
- `web/scripts/verify-dist.mjs` (команда `pnpm verify:dist`, 48 проверок результата сборки): ссылка на манифест и `theme-color` в `dist/index.html`, отсутствие HTML-регистрации, поля манифеста и существование каждой иконки в `dist/` с проверкой фактических размеров по заголовку PNG, наличие `sw.js` и Workbox-модуля, `skipWaiting`/`clientsClaim`/`cleanupOutdatedCaches`, navigation fallback и встроенный denylist, отсутствие `/api` и `/chat` в precache и runtime-стратегий (`NetworkFirst`, `CacheFirst`, `StaleWhileRevalidate`, `NetworkOnly`), совпадение цветов манифеста с собранным CSS.

**Браузерные проверки (headless Chrome 157.0.8103.79, playwright-core 1.65.1, временный HTTP/mock-сервер вне репозитория) — 29 проверок PASS**

- A. Первоначальная загрузка: страница 200, зарегистрирован ровно один service worker (`/sw.js`, scope `/`, `activated`), страница им контролируется; оба сервиса показывают успех по mock-ответам; манифест доступен по HTTP и разобран Chrome без ошибок (`Page.getAppManifest`); три иконки отданы как `image/png`; precache заполнен 9 записями без путей `/api` и `/chat`; ошибок в консоли нет.
- B. Офлайн-оболочка: при офлайн-перезагрузке HTML отдан service worker (`fromServiceWorker`), React-оболочка отрисована, оба блока показывают «Сервис недоступен»; клиентский маршрут `/some/client/route` в офлайне получает оболочку с кодом 200.
- C. API без сети: все 10 `fetch`-запросов завершились сетевой ошибкой (`TypeError: Failed to fetch`), HTML-ответов нет; navigation-запросы к `/api/v1/status`, `/chat/v1/status`, `/api/`, `/chat` завершились `net::ERR_INTERNET_DISCONNECTED`, то есть denylist не даёт подменить их оболочкой.
- D. API уже отвечал успешно: до отключения сети оба API вернули `200 ok`; в CacheStorage пути `/api` и `/chat` отсутствуют, `caches.match` их не находит; после отключения сети те же запросы снова падают сетевой ошибкой, а экран показывает «Сервис недоступен», а не последнее успешное состояние.
- E. Обновление: собрана вторая версия оболочки, `registration.update()` обнаружил её, новая версия применилась автоматически (`autoUpdate`: перезагрузка страницы без ручной очистки кэша), после чего оболочка открывается офлайн уже в новой версии.
- F. Dev: страница Vite dev-сервера в чистом профиле (порт 5174) не имеет ни одной регистрации service worker и не запрашивает `/sw.js`; в консоли только ожидаемые без gateway ответы 404 на `/api` и `/chat`.

**Проверки на хосте (Windows, Node v24.22.3, pnpm 12.21.0) — все PASS**

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — exit 0 (единственное предупреждение peer — ранее зафиксированная схема TypeScript 7 + 6 для `typescript-eslint`, не связанная с 7.3).
- `corepack pnpm typecheck` — exit 0; `corepack pnpm lint` — exit 0.
- `corepack pnpm test` — exit 0, 5 файлов, 42 теста (31 тест 7.2 сохранён + 11 новых).
- `corepack pnpm build` — exit 0, Vite 7.3.8, 38 модулей, `dist/` 324K, 9 записей precache.
- `corepack pnpm verify:dist` — exit 0, 48 проверок.
- Docker без Node на хосте: закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92…`, `linux/amd64`, копия `web/` без `node_modules` и `dist` — PASS `install --frozen-lockfile --strict-peer-dependencies`, `typecheck`, `lint`, `test` (42), `build`, `verify:dist` (48); состав `dist/` совпал с хостовым (те же имена файлов, 324K).
- Корень: `docker compose config --quiet` — exit 0; `openspec validate --all --strict` — 1 passed; `git diff --check` — exit 0; `git status --short` содержит только `web/`.
- Секреты: 9 значений серверных переменных из локального `.env` (значения не печатались) в `dist/` не найдены; в `dist/` нет `postgres://`, имён DSN, `S3_*`-ключей и адресов `core-api:8080`/`chat:8080`.

**Ограничения**

- На момент 7.3 реальный gateway отсутствовал (образ реализован в 8.1, подключение в Compose — 8.2): браузерные проверки выполнены с временным HTTP/mock-сервером вне репозитория, который отдаёт `dist/` и JSON `/api/v1/status` и `/chat/v1/status`. Это доказывает поведение service worker, но не поведение Caddy и не реальный HTTP через gateway.
- Mock-сервер отдаёт ответы API с `Cache-Control: no-store`, чтобы HTTP-кэш браузера не маскировал поведение service worker; защита от кэширования проверяется именно на уровне SW (precache, CacheStorage, runtime-маршруты).
- `navigateFallbackDenylist` по контракту Workbox влияет только на navigation-запросы; отсутствие кэширования обычных `fetch`-запросов к API подтверждено отдельно (пустой `runtimeCaching`, содержимое CacheStorage, сетевые ошибки в офлайне).
- Обновление service worker проверено принудительным `registration.update()`; штатное обнаружение обновления браузером (при навигации) отдельно не измерялось.
- Проверка на смартфоне, установка PWA на устройство, Lighthouse-аудит и публикация не выполнялись.

**Повторные проверки при приёмке 2026-11-20 (Windows, Node v24.22.3, pnpm 12.21.0)**

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — exit 0; SHA-256 `pnpm-lock.yaml` до и после установки совпал, lock-файл не изменён.
- `corepack pnpm typecheck` — exit 0; `corepack pnpm lint` — exit 0.
- `corepack pnpm test` — exit 0, 5 файлов, 42 теста.
- `corepack pnpm build` — exit 0, Vite 7.3.8, 38 модулей, precache 9 записей (229,88 KiB); сгенерированы `dist/sw.js` и `dist/workbox-9c191d2f.js`.
- `corepack pnpm verify:dist` — exit 0, 48 проверок пройдено, 0 провалено.
- Браузерные сценарии A–F повторены на текущей сборке в headless Chrome с тем же временным HTTP/mock-сервером вне репозитория — 29 PASS, 0 FAIL. `dist/` побайтово совпал с копией, которую отдавал mock-сервер (сравнение SHA-256 всех файлов), поэтому результаты относятся к проверяемому дереву. Сценарий E, как и при реализации, использует принудительный `registration.update()`.
- PWA-файлы: `dist/sw.js` и `dist/manifest.webmanifest` присутствуют; иконки в `dist/icons/` — 192×192, 512×512 и maskable 512×512, 32-битный ARGB PNG; `runtimeCaching: []`; API-пути отсутствуют в precache; в `dist/index.html` нет HTML-регистрации service worker. Это же проверено `verify:dist` и модульными тестами.
- Корень: `docker compose config --quiet` — exit 0; `openspec validate --all --strict` — 1 passed; `git diff --check` — exit 0.
- Секреты: значения `POSTGRES_PASSWORD`, `CORE_DB_PASSWORD`, `CHAT_DB_PASSWORD`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_ENDPOINT`, `S3_BUCKET` из локального `.env` (значения не печатались) в `dist/` не найдены; строки `postgres://`, `CORE_DATABASE_DSN`, `CHAT_DATABASE_DSN`, `S3_SECRET_KEY`, `S3_ACCESS_KEY`, `core-api:8080`, `chat:8080` — 0 совпадений. `.env` игнорируется Git и в индексе отсутствует; `dist/` и `node_modules/` не отслеживаются.
- Docker-воспроизводимость при приёмке не перезапускалась: действующими остаются результаты реализации выше (закреплённый `node:24.22.3-bookworm-slim`, те же команды, 42 теста и 48 проверок).

**Статус**

- Checkbox 7.3 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; подтверждённый прогресс — 26/37. Задача 7.3 принята владельцем. Историческое состояние на момент приёмки 7.3: задачи 7.4 и 7.5 открыты и не начаты; этап 7 не завершён.

### Задача 7.4 — публичная конфигурация API и отсутствие секретов (реализована, проверена и принята владельцем 2026-11-20)

**Публичная конфигурация**

- Базовые префиксы API вынесены из исходников в конфигурацию времени сборки: `VITE_CORE_API_PREFIX` (по умолчанию `/api/v1`) и `VITE_CHAT_API_PREFIX` (по умолчанию `/chat/v1`). Значения читаются через официальный `import.meta.env` в `web/src/api/config.ts`; итоговые адреса — `<prefix>/status`, поэтому без переменных сохраняются `/api/v1/status` и `/chat/v1/status`. Значения по умолчанию заданы константами и не зависят от наличия `.env`. Типы публичных переменных объявлены в `web/src/vite-env.d.ts` по официальной инструкции Vite, `strictImportMetaEnv` запрещает чтение необъявленных ключей — серверную переменную нельзя получить из клиентского кода даже по ошибке (проверено: `import.meta.env.S3_SECRET_KEY` не компилируется).
- Проверка значения вынесена в `web/src/api/publicPrefix.ts` без чтения окружения и используется и клиентом, и `web/vite.config.ts`. Разрешён только относительный путь от корня origin: отсутствующее значение заменяется стандартным; абсолютный URL, протокол-относительный `//host`, внешний origin, путь без ведущего `/`, пустая строка, `?`, `#`, `\`, пробелы, управляющие символы, `..` и двойной `/` отклоняются; завершающие `/` удаляются без двойного слеша.
- Некорректный префикс останавливает сборку: `vite.config.ts` читает публичные значения через `loadEnv(mode, process.cwd(), 'VITE_')` и проверяет их до сборки, после чего завершается ошибкой, в которой названа только переменная и форма ожидаемого значения; само значение не выводится. Те же правила выполняются при загрузке модуля в клиенте, поэтому некорректная конфигурация не превращается в запрос на внешний адрес.
- Серверные переменные в клиент не передаются: в `web/src` нет `process.env`, чтения `POSTGRES_*`, DSN и `S3_*`. Новых библиотек состояния, запросов и конфигурации нет; `fetch`, React 19, TypeScript 7, Vite 7 и PWA-стек сохранены. Backend, gateway, Compose и ADR не изменялись.

**Проверка отсутствия секретов**

- `web/scripts/verify-secrets.mjs` (команда `pnpm verify:secrets`) рекурсивно читает все файлы `dist/`, значения 11 известных серверных переменных из `.env` и `.env.example` и 17 известных маркеров (`postgres://`, `postgresql://`, имена DSN и S3-переменных, `VITE_*`-варианты серверных имён, внутренние адреса `core-api:8080`, `chat:8080`, `postgres:5432`, `storage:8333`). Файлы окружения разбирает официальный `util.parseEnv` (Node 24): `export`, кавычки, многострочные значения и хвостовые комментарии не приводят к пропуску значения.
- Значения не печатаются ни при успехе, ни при совпадении: вывод содержит пути, имена переменных и маркеров, количество проверенных файлов/значений/маркеров/совпадений. Значения короче 4 символов пропускаются с явным перечислением имён; отсутствующие переменные перечисляются. Отсутствие `.env` — явный `SKIP` для локальных значений, при этом `.env.example` проверяется всегда; отсутствие `dist`, явно указанного файла окружения или пустой `dist` — exit 1.
- Негативный контроль: временный каталог вне репозитория с фиктивным `CORE_DB_PASSWORD=<уникальный маркер>` и маркером в `dist/assets/index.js` — сканер вернул exit 1, назвал переменную и файл, значение маркера в выводе отсутствует; после удаления маркера — exit 0, `совпадений: 0`, каталог удалён. То же автоматизировано в Vitest (`web/src/test/verifySecrets.test.ts`, 6 тестов, окружение `node` через `// @vitest-environment node`), временные каталоги удаляются в `afterEach`; отдельный тест проверяет запись `export CORE_DB_PASSWORD="…" # комментарий`.

**Реальные production-сборки**

- Сценарий A (стандартные значения, публичные переменные не заданы): `pnpm build` — exit 0, 40 модулей, precache 9 записей; `pnpm verify:dist` — 48 проверок; `pnpm verify:secrets` — exit 0, 11 файлов, 18 проверок значений (9 уникальных), 17 маркеров, 0 совпадений. Браузерная проверка в headless Chrome с временным mock-сервером вне репозитория (12 PASS): страница запросила ровно `/api/v1/status` и `/chat/v1/status`, обе области показали «Сервис работает» с версиями `local`/`dev`, Core API показал `storage`, Chat — нет; внешних запросов 0; service worker контролирует страницу, `/api` и `/chat` в офлайне не подменяются оболочкой.
- Сценарий B (менялось только окружение сборки, исходники не правились): `VITE_CORE_API_PREFIX=/test-core/v1`, `VITE_CHAT_API_PREFIX=/test-chat/v1`; `pnpm build` — exit 0; `verify:dist` — 48; `verify:secrets` — exit 0. Браузерная проверка (16 PASS): mock получил ровно `/test-core/v1/status` и `/test-chat/v1/status`, старые `/api/v1/status` и `/chat/v1/status` не запрашивались, ответы попали в правильные области, внешних запросов 0. После проверки выполнена стандартная сборка, `verify:dist` и `verify:secrets` пройдены повторно.
- Некорректная конфигурация: сборки с `VITE_CORE_API_PREFIX=https://example.com/api`, `VITE_CHAT_API_PREFIX=//external.example/chat`, `api/secret-prefix` и `/chat/../admin` завершились exit 1 с сообщением, называющим переменную и не содержащим значение; пустая строка отклоняется unit-тестом.
- Обе production-сборки не содержат значений серверных переменных из локального `.env` (9 значений) и демонстрационных из `.env.example` (9 значений); изменение публичных префиксов не добавило серверных параметров. Публичные префиксы в JS присутствуют — это ожидаемо.
- Различие доказательств: браузерные проверки A/B при реализации подтверждали фактические HTTP-запросы страницы через временный mock-сервер; отдельно проверялся собранный JS и работали unit-тесты. При приёмке 2026-11-20 браузерные сценарии не перезапускались, поэтому новые доказательства ограничены сборкой, анализом артефактов и unit-тестами, а не полноценной браузерной проверкой.

**Тесты, PWA и границы**

- Тестов стало 75 (42 теста 7.3 сохранены без ослабления): 27 новых в `web/src/api/config.test.ts` (значения по умолчанию, каждый префикс отдельно, оба вместе, сборка URL, завершающий `/`, внешний origin, пустая строка, `?`/`#`/`\`/`..`, нестроковые значения, отсутствие значения в сообщении, ошибки при импорте конфигурации) и 6 в `web/src/test/verifySecrets.test.ts`.
- PWA 7.3 не изменялась: `strategies: 'generateSW'`, `registerType: 'autoUpdate'`, одна регистрация через `virtual:pwa-register`, `devOptions.enabled: false`, precache оболочки, `runtimeCaching: []`, denylist `/api` и `/chat`; `pnpm verify:dist` проходит на обеих сборках (48 проверок), `web/pwa.config.ts` не менялся.
- Граница ответственности SW: denylist по-прежнему покрывает только `/api` и `/chat`. При демонстрационных префиксах `/test-core/v1` и `/test-chat/v1` navigation-запросы к ним в офлайне получают оболочку (200 HTML) — это подтверждено браузерной проверкой и не является изменением контракта gateway; обычные `fetch`-запросы API не кэшируются. Публичный контракт маршрутов не расширялся; при реальном использовании других префиксов потребуется согласованное изменение denylist и gateway.
- В `web/package.json` добавлена dev-зависимость `@types/node` `24.19.2` — типы Node API для теста, который запускает сканер отдельным процессом; другой подходящей зависимости в проекте нет. `pnpm-lock.yaml` изменён только этим пакетом (`undici-types`) и связанными peer-снимками Vite; `--frozen-lockfile` проходит.

**Проверки при реализации 2026-11-20 — все PASS**

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — exit 0.
- `corepack pnpm typecheck` — exit 0; `corepack pnpm lint` — exit 0.
- Негативный контроль типов: временный файл с `import.meta.env.S3_SECRET_KEY` — `TS2339: Property 'S3_SECRET_KEY' does not exist on type 'ImportMetaEnv'`, файл удалён, повторный `typecheck` — exit 0.
- `corepack pnpm test` — exit 0, 7 файлов, 75 тестов.
- `corepack pnpm build` — exit 0 (стандартная и custom-конфигурация; финальная сборка — стандартная).
- `corepack pnpm verify:dist` — exit 0, 48 проверок (обе сборки).
- `corepack pnpm verify:secrets` — exit 0, 11 файлов, 18 проверок значений (9 уникальных), 17 маркеров, 0 совпадений.
- Негативный контроль сканера — exit 1 с безопасным выводом; положительный — exit 0.
- Корень: `docker compose config --quiet` — exit 0; `openspec validate --all --strict` — 1 passed; `git diff --check` — exit 0.
- Docker-воспроизводимость (повторный прогон на итоговом дереве): закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92…`, копия `web/` без `node_modules` и `dist`, `.env.example` из корня; без глобального Node на хосте выполнены `install --frozen-lockfile --strict-peer-dependencies`, `typecheck`, `lint`, `test` (75), `build`, `verify:dist` (48), `verify:secrets` (9 значений из `.env.example`) — все exit 0; локальный `.env` в контейнер не копировался, поэтому сканер вывел для него `SKIP` и проверил `.env.example`.

**Повторные проверки при приёмке 2026-11-20 — все PASS**

Хост: Windows, Node v24.22.3, pnpm 12.21.0. Проверки выполнены на финальном дереве после обновления документации.

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — exit 0; SHA-256 `pnpm-lock.yaml` до и после (`68C0A775…`) совпал, lock-файл не изменён.
- `corepack pnpm typecheck` — exit 0; `corepack pnpm lint` — exit 0.
- `corepack pnpm test` — exit 0, 7 файлов, 75 тестов.
- `corepack pnpm build` — exit 0, Vite 7.3.8, 40 модулей, precache 9 записей (230,63 KiB).
- `corepack pnpm verify:dist` — exit 0, 48 проверок пройдено, 0 провалено.
- `corepack pnpm verify:secrets` — exit 0, 11 файлов, 18 проверок значений (9 уникальных), 17 маркеров, 0 совпадений.
- Default production-сборка: в `dist/` присутствуют публичные префиксы `/api/v1` и `/chat/v1` и сегмент `/status`; итоговые адреса — `/api/v1/status` и `/chat/v1/status`. Подтверждение — анализ собранного JS и unit-тесты; браузерные запросы при приёмке не перезапускались.
- Custom production-сборка (менялось только окружение, исходники не правились): `VITE_CORE_API_PREFIX=/test-core/v1`, `VITE_CHAT_API_PREFIX=/test-chat/v1`; `build` — exit 0, `verify:dist` — 48, `verify:secrets` — 0 совпадений; в JS присутствуют `/test-core/v1` и `/test-chat/v1`, старых `/api/v1/status` и `/chat/v1/status` нет.
- Некорректная конфигурация: `VITE_CORE_API_PREFIX=https://example.com/api` и `VITE_CHAT_API_PREFIX=/chat/../admin` — `build` exit 1, сообщение называет переменную и не содержит значение. Пустая строка в `VITE_CORE_API_PREFIX` также передана в окружение сборки и отклонена — exit 1 с названием переменной.
- Негативный контроль TypeScript: временный файл с `import.meta.env.S3_SECRET_KEY` — `typecheck` exit 1, `TS2339`; файл удалён, повторный `typecheck` — exit 0.
- Негативный контроль сканера: `vitest run src/test/verifySecrets.test.ts` — exit 0, 6 тестов; тест с фиктивным маркером подтверждает ненулевой exit сканера и отсутствие значения маркера в выводе, положительный сценарий — exit 0.
- Стандартная сборка восстановлена: `build` — exit 0, `verify:dist` — 48, `verify:secrets` — 0 совпадений; следов `/test-core` и `/test-chat` в JS нет.
- Docker-воспроизводимость: `node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54`; копия `web/` без `node_modules` и `dist`, только `.env.example`; `install --frozen-lockfile --strict-peer-dependencies`, `typecheck`, `lint`, `test` (75), `build`, `verify:dist` (48), `verify:secrets` (9 значений, 0 совпадений) — все exit 0; локальный `.env` в контейнер не копировался.
- Корень: `docker compose config --quiet` — exit 0; `openspec validate --all --strict` — 1 passed, 0 failed; `git diff --check` — exit 0.
- Браузерные сценарии A/B при приёмке — SKIP: не перезапускались; действующими остаются результаты реализации, новые доказательства ограничены сборкой, артефактами и unit-тестами.

**Ограничения**

- На момент 7.4 реальный gateway отсутствовал (образ реализован в 8.1, подключение в Compose — 8.2): браузерные проверки выполнены с временным mock-сервером вне репозитория, который отдаёт `dist/` и JSON по проверяемым путям. Это не проверка Caddy и не реальный HTTP через gateway.
- Пустая строка на этапе сборки при реализации отдельно не запускалась (оболочка Windows не задаёт пустую переменную процессу), случай покрыт unit-тестами `resolveApiPrefix` и импорта конфигурации; при приёмке 2026-11-20 пустая строка передана в окружение сборки и отклонена — exit 1 с названием переменной. Остальные некорректные значения проверены реальными сборками.
- `navigateFallbackDenylist` не покрывает произвольные публичные префиксы вне `/api` и `/chat`: это ограничение существующего контракта PWA/gateway, зафиксированное выше, а не изменение поведения 7.3.
- `util.parseEnv` не выполняет `${VAR}`-подстановки: значение с такой ссылкой осталось бы литеральной строкой. В текущих `.env` и `.env.example` подстановок нет; при их появлении сканер потребует отдельной проверки.
- `.mjs`-скрипты (`web/scripts/verify-secrets.mjs` и существующий `verify-dist.mjs`) не входят в текущую область ESLint (`eslint .` настроен на TS-исходники и конфигурацию); их поведение проверяется Vitest-тестами и фактическим запуском.
- Локальный `.env` содержит те же значения, что `.env.example`; сканер проверил оба файла, но различие локальных и демонстрационных значений на этой машине отсутствует.
- Браузерные сценарии A/B после правок типов, `loadEnv` и разбора `.env` не перезапускались: клиентский рантайм-код и адреса не менялись. При приёмке 2026-11-20 они также не повторялись; custom-сборка повторно проверена (`build` exit 0, `verify:secrets` exit 0, `/test-core/v1` и `/test-chat/v1` присутствуют в JS), затем стандартная сборка восстановлена и проверена (`verify:dist` — 48, `verify:secrets` — 0 совпадений).

**Статус**

- Задача 7.4 реализована, проверена и принята владельцем 2026-11-20; checkbox 7.4 отмечен в `tasks.md` без изменения текста задачи, подтверждённый прогресс — 27/37. На момент приёмки 7.4 задача 7.5 не была начата; README клиента реализован и принят в 7.5. Перечисленные ограничения не создают новых задач в `tasks.md`.

### Задача 7.5 — README клиента PWA (реализована, проверена и принята владельцем 2026-11-20)

**Реализация**

- Изменён только корневой `README.md`: добавлен раздел `## Клиент PWA (React + TypeScript)`, уточнена вводная фраза о требованиях и абзац о Node.js/pnpm в разделе «Версии». Код, зависимости, Compose, backend, Chat, gateway и OpenSpec-спецификации не изменялись.
- Документированы требования (Node.js `24.22.3`, Corepack `0.36.0`, pnpm `12.21.0` по `packageManager`, схема TypeScript 7 + 6, Vite `7.3.8`, React `19.3.1`), установка с `--frozen-lockfile --strict-peer-dependencies` и шесть проверок клиента: `typecheck`, `lint`, `test`, `build`, `verify:dist`, `verify:secrets`.
- Описана работа в Docker без Node.js на хосте: закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92…`, монтирование репозитория только на чтение, копия `web/` без `node_modules` и `dist`, те же шесть команд и `verify:secrets --env /repo/.env.example`.
- Описаны Vite dev (порт 5173, без service worker) и production preview (порт 4173), их отличие от Caddy и отсутствие проксирования `/api` и `/chat` до задач 8.1–8.3.
- Описаны production service worker: `generateSW`, `autoUpdate`, 9 записей precache, `runtimeCaching: []`, запрет navigation-fallback для `/api` и `/chat`, безопасная процедура сброса регистрации service worker и CacheStorage, а также то, что hard reload не снимает регистрацию.
- Документированы две публичные переменные `VITE_CORE_API_PREFIX` (по умолчанию `/api/v1`) и `VITE_CHAT_API_PREFIX` (по умолчанию `/chat/v1`), адрес `<prefix>/status`, момент подстановки при сборке и запрет передачи серверных секретов через `VITE_*`.
- Добавлена безопасная диагностика клиента (таблица симптомов без вывода значений) и текущие на момент 7.5 ограничения: отсутствие подключённого gateway, профиль Compose `dev` в 8.3, denylist только для `/api` и `/chat`, отсутствие проверок на смартфоне, установки PWA и Lighthouse.
- Новых зависимостей, сервисов, маршрутов и файлов кода нет.

**Исторические проверки реализации**

По ранее представленному отчёту реализации 7.5 (при приёмке не перезапускались):

- Windows: Node `24.22.3`, Corepack `0.36.0`, pnpm `12.21.0`.
- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — PASS, lock-файл без изменений.
- `corepack pnpm typecheck` и `corepack pnpm lint` — PASS.
- `corepack pnpm test` — PASS, 75 тестов.
- `corepack pnpm build` — PASS, 40 модулей, precache 9 записей.
- `corepack pnpm verify:dist` — PASS, 48/48.
- `corepack pnpm verify:secrets` — PASS, 0 совпадений.
- Docker-only прогон без Node.js на хосте — PASS.
- Dev и preview — проверены по HTTP.
- Chrome 157 headless через CDP на production-сборке — проверены регистрация service worker, сброс регистрации и `Clear site data`, восстановление регистрации после перезагрузки.
- `openspec validate --all --strict` — PASS.

**Повторные проверки при приёмке 2026-11-20**

Хост: Windows, Node `v24.22.3`, Corepack `0.36.0`, pnpm `12.21.0`.

- `corepack pnpm install --frozen-lockfile --strict-peer-dependencies` — PASS, exit 0; SHA-256 `web/pnpm-lock.yaml` до и после — `68C0A7753B8E7642ED15843A982DBBEFBB770F5C8CE28D756006B602B71C6237`, lock-файл не изменён.
- `corepack pnpm typecheck` — PASS, exit 0 (`tsc -b`, TypeScript 7.0.2).
- `corepack pnpm lint` — PASS, exit 0.
- `corepack pnpm test` — PASS, exit 0, 7 файлов, 75 тестов.
- `corepack pnpm build` — PASS, exit 0, Vite `7.3.8`, 40 модулей, precache 9 записей (230,63 KiB), сгенерированы `dist/sw.js` и `dist/workbox-9c191d2f.js`.
- `corepack pnpm verify:dist` — PASS, exit 0, 48 проверок пройдено, 0 провалено.
- `corepack pnpm verify:secrets` — PASS, exit 0, 11 файлов, 18 проверок значений (9 уникальных), 17 маркеров, 0 совпадений.
- `docker compose config --quiet` — PASS, exit 0.
- `openspec validate --all --strict` — PASS, exit 0, 1 passed, 0 failed.
- `git diff --check` — PASS, exit 0.
- `git check-ignore -v .env` — PASS, `.env` игнорируется правилом `.gitignore:2`.
- README: все относительные ссылки на файлы существуют, якорные ссылки соответствуют заголовкам, документированные команды совпадают со скриптами `web/package.json`; значений паролей и ключей из `.env` в README нет (совпали только неконфиденциальные `POSTGRES_USER` и `S3_ENDPOINT`), работающий gateway не заявлен.
- Показатели совпали с ранее зафиксированными: 75 тестов, 48 проверок `verify:dist`, 0 совпадений секретов, 9 записей precache, 40 модулей.

**Ограничения**

- На момент 7.5 gateway не был реализован (образ собран в задаче 8.1, в Compose не подключён — 8.2–8.3): `/api/v1/*` и `/chat/v1/*` через общий адрес не отвечают, dev- и preview-серверы не заменяют Caddy.
- Профиль Compose `dev` с проксированием — задача 8.3; в 7.5 он не создавался.
- UI DevTools вручную не проверялся: сброс service worker проверялся через CDP, а не интерактивно в панели Application.
- Edge, смартфон, установка PWA на устройство и Lighthouse не проверены.
- Custom-префиксы вне `/api` и `/chat` не покрываются текущим navigation denylist service worker.
- Документированный интерактивный Docker TTY-сеанс при приёмке вручную не повторялся; действующим остаётся результат реализации.

### Этап 7 — PWA: React + TypeScript (принят владельцем 2026-11-20)

| Задача | Состояние |
| --- | --- |
| 7.1 — каркас React + TypeScript на Vite | Принята 2026-11-20 |
| 7.2 — клиент API и экран `SystemStatus` | Принята 2026-11-20 |
| 7.3 — манифест, иконки и service worker | Принята 2026-11-20 |
| 7.4 — публичная конфигурация API и проверка отсутствия секретов | Принята 2026-11-20 |
| 7.5 — README клиента PWA | Принята 2026-11-20 |

Этап 7 полностью завершён и принят владельцем 2026-11-20: клиент API, экран состояния стека, PWA-манифест, production service worker, публичная конфигурация API с проверкой отсутствия секретов и README клиента реализованы и проверены. Это не означает завершения всего bootstrap и не означает готовности клиентского API через gateway: на момент приёмки 7.5 gateway не был подключён в Compose (подключён, проверен и принят в 8.2), smoke и сквозные проверки стека — этап 9, пользовательских экранов социальной сети нет.

### Задача 8.1 — Gateway: PWA и Caddy (реализована, проверена и принята владельцем 2026-11-20)

**Реализация**

- `deploy/gateway/Dockerfile` — многоступенчатая сборка: стадия `web-build` на `node:24.22.3-bookworm-slim@sha256:dc26ae92…` (Corepack, `corepack pnpm install --frozen-lockfile --strict-peer-dependencies`, `corepack pnpm build`) собирает production-PWA и проверяет наличие `dist/index.html`, `dist/manifest.webmanifest` и `dist/sw.js`; runtime — `caddy:2.11.9@sha256:4851e54a…`. В итоговый образ копируются только `deploy/gateway/Caddyfile` и собранный `dist/` в `/srv`; исходников, `node_modules`, `.env` и инструментов сборки в нём нет.
- Контекст сборки — корень репозитория: новый корневой `.dockerignore` исключает `.git`, `.env`/`.env.*` на любой глубине, `node_modules`, `dist`, `coverage`, `*.tsbuildinfo`, журналы, локальные артефакты, а также `backend`, `tools`, `docs`, `openspec`, `README.md`, `PROJECT.md`, `STATE.md`, `AGENTS.md` и `compose.yaml`.
- `deploy/gateway/Caddyfile` слушает `:80` и построен на взаимоисключающих `handle`-блоках: `/api/v1` и `/api/v1/*` → `core-api:8080` с `uri strip_prefix /api`; `/chat/v1` и `/chat/v1/*` → `chat:8080` с `uri strip_prefix /chat`; остальные `/api`, `/api/*`, `/chat`, `/chat/*` — JSON 404 от gateway (`{"code":"not_found","message":"unknown api route"}` и `unknown chat route`); последний `handle` отдаёт статику из `/srv` с `try_files {path} /index.html`, поэтому SPA-fallback действует только вне API.
- Gateway удаляет внешние префиксы: сервисы получают `/v1/*` и не знают о внешнем контракте. Пробы `/healthz` и `/readyz` наружу не проксируются — они попадают в JSON 404 gateway.
- Core API доступен через `/api/v1/*`, Chat — через `/chat/v1/*`; внешний JSON-404 не подменяется HTML-оболочкой PWA.
- `compose.yaml` на момент 8.1 не изменялся: постоянного сервиса gateway, публикации `127.0.0.1:8080`, healthcheck и `depends_on` тогда не было — они добавлены в 8.2. `README.md` получил раздел «Gateway (Caddy)» с командой сборки, описанием маршрутов и командой `caddy validate`; Caddy `2.11.9` внесён в таблицу версий с digest; устаревшие утверждения об отсутствии gateway заменены на «образ собран, в Compose не подключён».

**Исторические проверки реализации (отчёт реализации 8.1; при приёмке не перезапускались)**

- Docker build gateway — PASS.
- `caddy validate` — PASS.
- HTTP-матрица через запущенный gateway — 21/21 PASS.
- Статические ресурсы и MIME-типы — PASS.
- 75 frontend-тестов — PASS.
- 48 проверок `dist` (`pnpm verify:dist`) — PASS.
- Сканер секретов — 0 совпадений.
- Деградация Core API: 200 → 503 → 200.
- PWA продолжает отвечать HTTP 200.
- Данные PostgreSQL и S3 сохранены.

**Повторные проверки при приёмке 2026-11-20**

- `docker build -f deploy/gateway/Dockerfile -t familyspace-gateway:task8-1 .` — PASS, exit 0; собран образ `sha256:028c4b66…`.
- `docker build --no-cache … -t familyspace-gateway:task8-1-fresh .` — PASS, exit 0; полная пересборка без кэша прошла, стадия PWA и runtime Caddy собраны заново.
- `docker run --rm -v …/Caddyfile:/etc/caddy/Caddyfile:ro caddy:2.11.9 caddy validate …` — PASS, exit 0, `Valid configuration`.
- `docker compose config --quiet` — PASS, exit 0.
- `openspec validate --all --strict` — PASS, exit 0, 1 passed, 0 failed.
- `git diff --check` — PASS, exit 0.
- `git check-ignore -v .env` — PASS, `.env` игнорируется правилом `.gitignore:2`.
- `tasks.md` — PASS: переключён только checkbox 8.1; 1.4, 8.2–8.4 и 9.1–9.4 остаются `[ ]`, 7.1–7.5 — `[x]`.
- `compose.yaml`, `backend/core`, `backend/chat` и `web` — PASS: в `git status --short` не изменены.
- HTTP-матрица 21/21 и 75 frontend-тестов при приёмке не перезапускались — SKIP; действующими остаются исторические результаты реализации.

**Ограничения на момент приёмки 8.1 (подключение в Compose и HTTP 502 закрыты в 8.2)**

- Gateway тогда не был включён в Compose: постоянного сервиса, публикации `127.0.0.1:8080`, healthcheck и `depends_on` не было — добавлены и проверены в 8.2.
- Внешние `/api/v1/*` и `/chat/v1/*` через общий адрес стека тогда не отвечали; в 8.2 они проверены через работающий gateway.
- Healthcheck Gateway, `depends_on` и HTTP 502 при остановленном Chat — задача 8.2; выполнены в 8.2.
- Несуществующий статический ресурс может получить HTML 200 из SPA-fallback — ограничение сохраняется.
- Caddy запускается от root: отдельный non-root пользователь в образе не настроен — ограничение сохраняется.
- Custom-префиксы API вне `/api` и `/chat` не покрыты navigation denylist PWA полностью — ограничение сохраняется.
- Браузерная установка PWA повторно не проверялась — ограничение сохраняется.

**Статус на момент приёмки 8.1**

- Прогресс был 29/37; задача 8.2 не была начата.
- Актуальное состояние — раздел задачи 8.2 ниже и раздел «Следующий шаг».
- Задача 1.4 оставалась открытой, активный OpenSpec change — `bootstrap-familyspace`.

### Задача 8.2 — Gateway в Compose (реализована, проверена и принята владельцем 2026-11-20)

**Реализация**

- В `compose.yaml` добавлен постоянный сервис `gateway`: образ `familyspace-gateway:local`, сборка из `deploy/gateway/Dockerfile` с контекстом — корень репозитория. Dockerfile и Caddyfile не переписывались: используется проверенный в 8.1 образ PWA + Caddy. Серверные переменные и секреты в сборку не передаются — у сервиса нет блока `environment`.
- Единственная публикация стека — `127.0.0.1:8080:80`; внутренний административный порт Caddy и внутренние порты сервисов на хост не публикуются.
- `depends_on`: `core-api: service_healthy` и `chat: service_healthy` — приложение поднимается после готовности обоих upstream. Уже запущенный gateway продолжает проксировать при их последующей деградации, потому что Caddy не выполняет активных health checks upstream (решение `design.md`, раздел 2).
- Healthcheck: `curl --fail --silent --show-error --max-time 4 http://127.0.0.1:80/ | grep -q 'id="root"'`; `curl` присутствует в образе Caddy на Alpine. `interval 5s`, `timeout 5s`, `retries 12`, `start_period 10s`. Проверяется выдача PWA по внутреннему порту 80; `/api` и `/chat` не затрагиваются.
- `stop_grace_period: 10s` (по `design.md`: gateway — 10 с, Go-сервисы — 15 с, PostgreSQL — 30 с), `restart: unless-stopped`.
- `README.md`: gateway добавлен в список сервисов, которые должны быть `healthy`; адрес `http://127.0.0.1:8080` описан как единственный опубликованный порт стека вместо прежней оговорки «начнёт отвечать после подключения gateway».

**Порядок запуска**

- Фактическая последовательность: `postgres` и `storage` — `healthy` → `storage-init`, `migrate-core`, `migrate-chat` — `exited (0)` → `core-api` и `chat` — `healthy` → `gateway` — `healthy`.

**Исторические результаты отчёта реализации (при приёмке не перезапускались)**

- HTTP-матрица через работающий gateway — **16/16 PASS**: успешные 200 на `/`, `/api/v1/status`, `/chat/v1/status` и остальных проверенных маршрутах обоих сервисов через единый origin; JSON-404 на `/api/does-not-exist` и `/chat/does-not-exist`; пробы `/healthz` и `/readyz` снаружи не опубликованы.
- Отказ Chat — `200 → 502 → 200` без перезапуска Gateway и Core API: при остановленном Chat работающий gateway отвечает HTTP 502 на `/chat/v1/*`, а `/api/v1/status` и остальные маршруты Core API продолжают работать.
- Деградация Storage — `200 → 503 → 200` на публичных маршрутах Core API без перезапуска gateway.
- Graceful shutdown Core API — активный запрос завершён после SIGTERM, процесс завершился с кодом 0 за **3,08 секунды** (меньше `stop_grace_period: 15s`).
- Сохранность данных — тома `familyspace_pgdata` и `familyspace_storagedata` на месте; `docker compose down -v` не выполнялся.
- Публикация портов и секреты — кроме `127.0.0.1:8080` на хост ничего не опубликовано; в сервисе gateway нет серверных переменных, DSN и ключей, в журналах gateway нет секретов.
- Проверки реализации: `docker compose up -d --wait` — первый запуск завершился FAIL, потому что во время ожидания перезапустился Docker Desktop; после повторного запуска `--wait` завершился успешно, `docker compose ps -a` показал ожидаемые состояния. Этот сбой относится к окружению, а не к конфигурации стека, и не маскируется: повторы выполнены и подтверждены.

**Повторные проверки при приёмке 2026-11-20 (выполнены в этой сессии)**

- `docker compose config --quiet` — PASS, exit 0.
- `docker compose ps -a` — PASS: `gateway`, `core-api`, `chat`, `postgres`, `storage` — `Up ... (healthy)`; `migrate-core`, `migrate-chat`, `storage-init` — `Exited (0)`.
- Публикация портов — PASS: единственный опубликованный порт стека — `127.0.0.1:8080->80/tcp` у `gateway`; у `core-api`, `chat`, `postgres` и `storage` только внутренние порты. `docker compose config` подтверждает ровно один проброс с `host_ip: 127.0.0.1`.
- Секреты в gateway — PASS: у сервиса нет блока `environment`; окружение контейнера `familyspace-gateway-1` содержит только `PATH`, `CADDY_VERSION=v2.11.9`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME` — DSN, паролей, `S3_*` и `VITE_*` нет.
- `depends_on` и завершение — PASS: `core-api: service_healthy`, `chat: service_healthy`, `stop_grace_period: 10s` (по `design.md`).
- `GET /` — PASS, 200 `text/html; charset=utf-8` (оболочка PWA).
- `GET /api/v1/status` — PASS, 200 `application/json`, `status: ok`, проверки `database: ok` и `storage: ok`.
- `GET /chat/v1/status` — PASS, 200 `application/json`, `status: ok`, проверка `database: ok`.
- `GET /api/does-not-exist` — PASS, 404 `application/json`, `{"code":"not_found","message":"unknown api route"}`.
- `GET /chat/does-not-exist` — PASS, 404 `application/json`, `{"code":"not_found","message":"unknown chat route"}`.
- `openspec validate --all --strict` — PASS, `1 passed, 0 failed`.
- `git diff --check` — PASS, exit 0 (только предупреждение Git о нормализации LF→CRLF для `compose.yaml`, существовавшее до задачи; пробельных ошибок нет).
- Испытания 502, 503 и graceful shutdown при приёмке не повторялись — SKIP; действующими остаются исторические результаты отчёта реализации выше. Разрушительные действия ради повтора не выполнялись: контейнеры не останавливались, тома не удалялись.

**Ограничения**

- Caddy запускается от root: отдельный non-root пользователь в образе не настроен (наследуется из 8.1).
- Healthcheck gateway проверяет только выдачу статики и не зависит от upstream: при отказе Core API или Chat контейнер остаётся `healthy`, а 502/503 отдаёт прокси. Docker health в этом случае не отражает деградацию зависимости.
- Неизвестный статический путь получает HTML 200 из SPA-fallback — ограничение gateway, не API.
- Тело HTTP 502, которое возвращает Caddy при недоступном upstream, пустое: клиент различает отказ по коду, машиночитаемого `code` в теле нет.
- Custom-префиксы API вне `/api` и `/chat` не покрыты navigation denylist PWA полностью.

**Статус на момент приёмки 8.2**

- Checkbox 8.2 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; подтверждённый прогресс — **30/37**.
- Задачи 8.1 и 8.2 приняты владельцем; на момент приёмки 8.2 этап 8 **не был завершён** — задачи 8.3–8.4 не были начаты. Задача 8.3 реализована, проверена и принята владельцем позднее 2026-11-20; актуальное состояние — раздел «Задача 8.3» ниже и раздел «Следующий шаг».
- На момент приёмки 8.2 задача 1.4 оставалась открытой (выполнена 2026-11-20); этап 9 (smoke и сквозные проверки) не начат.

### Задача 8.3 — Dev-профиль Vite в Docker Compose (реализована, проверена и принята владельцем 2026-11-20)

**Реализация**

- `compose.yaml`: сервис `web-dev` входит исключительно в Compose-профиль `dev` (`profiles: ["dev"]`). Базовый `docker compose up` его не создаёт и не запускает: `docker compose config --services` перечисляет 8 сервисов, `docker compose --profile dev config --services` — 9 (добавляется `web-dev`).
- Образ — закреплённый `node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54`; pnpm `12.21.0` запускается через Corepack по `packageManager` из `web/package.json`. Команда: `corepack pnpm install --frozen-lockfile --strict-peer-dependencies`, затем `exec ./node_modules/.bin/vite --host 0.0.0.0 --port 5173 --strictPort`; `exec` передаёт сигналы остановки самому Vite.
- Исходники монтируются bind-mount'ом (`./web:/app`), а зависимости и кэш Corepack вынесены в отдельные тома `web_node_modules:/app/node_modules` и `web_corepack:/opt/corepack` (`COREPACK_HOME`). Windows-зависимости хоста не смешиваются с Linux-зависимостями контейнера, а скачанная pnpm переживает пересоздание контейнера.
- Публикация — только `127.0.0.1:5173:5173` (loopback). Внутренние порты PostgreSQL, Storage, Core API, Chat и административный порт Caddy на хост не публикуются; базовый gateway остаётся на `127.0.0.1:8080`.
- `depends_on: gateway: service_healthy`: Vite стартует после готовности gateway, поэтому прокси сразу видит upstream. Healthcheck Vite — `node -e "fetch('http://127.0.0.1:5173/' …)"` с `start_period: 120s` на первый запуск с установкой зависимостей; `stop_grace_period: 10s`.
- Проксирование `/api` и `/chat` идёт в `gateway:80` через серверный флаг `FS_DEV_PROXY_TARGET=http://gateway:80`. Путь не переписывается (`rewrite` отсутствует): внешние префиксы удаляет Caddy, поэтому маршрутизация dev и production совпадает.
- Границы маршрутов точные: `^/api(?:/|$)` и `^/chat(?:/|$)`. Функция `resolveDevProxy` в `web/devProxy.ts` покрыта тестами: `/api`, `/api/`, `/api/v1/status`, `/api/does-not-exist`, `/chat`, `/chat/`, `/chat/v1/status`, `/chat/does-not-exist` проксируются, а `/apix`, `/api-docs`, `/chat-other`, `/chatx` и `/` — нет.
- Флаги конфигурации серверные: `FS_DEV_PROXY_TARGET` и `FS_DEV_WATCH_POLLING` не имеют префикса `VITE_` и поэтому не подставляются в браузерный код; внутренний адрес `gateway:80` остаётся только в конфигурации dev-сервера.
- Опрос файлов включается только в dev-контейнере: `FS_DEV_WATCH_POLLING=1` → `server.watch = { usePolling: true, interval: 300 }`. Локальный `pnpm dev` на хосте флага не получает и работает на нативных событиях.
- HMR без перезагрузки страницы реализован через этот же dev-сервер; service worker в dev не регистрируется (`devOptions.enabled: false` в PWA-конфигурации и `registerSW` только под `import.meta.env.PROD`).
- Обычный `pnpm dev` без специального флага сохраняет прежнее поведение: `resolveDevProxy(undefined)` возвращает `undefined`, прокси не создаётся.

**Повторные проверки 2026-11-20 (выполнены в этой сессии)**

- `docker compose config --quiet` — PASS, exit 0.
- `docker compose --profile dev config --quiet` — PASS, exit 0.
- `docker compose config --services` — PASS: 8 сервисов, `web-dev` отсутствует.
- `docker compose --profile dev config --services` — PASS: 9 сервисов, `web-dev` присутствует.
- `docker compose ps -a` — PASS: `gateway`, `core-api`, `chat`, `postgres`, `storage` — `running (healthy)`; `migrate-core`, `migrate-chat`, `storage-init` — `exited (0)`; `web-dev` — `exited (143)` (остановлен, профиль не активен).
- `GET http://127.0.0.1:8080/` — PASS, 200 `text/html` (оболочка PWA).
- `GET http://127.0.0.1:8080/api/v1/status` — PASS, 200 JSON, `status: ok`, `database: ok`, `storage: ok`.
- `GET http://127.0.0.1:8080/chat/v1/status` — PASS, 200 JSON, `status: ok`, `database: ok`.
- `GET http://127.0.0.1:8080/api/v1/info` и `/chat/v1/info` — PASS, 200 JSON с `commit: e6a4acd`, то есть отвечают именно запущенные сервисы текущего HEAD.
- `GET http://127.0.0.1:8080/api/does-not-exist` и `/chat/does-not-exist` — PASS, 404 `application/json` (`unknown api route` / `unknown chat route`).
- Обычный `pnpm dev` без флага — PASS: `vite` 7.3.8 на `127.0.0.1:5199`; `/`, `/api/v1/status` и `/chat/v1/status` вернули 200 `text/html` (SPA-fallback), прокси не включён; после проверки процесс остановлен, порт освобождён.
- `corepack pnpm typecheck` — PASS, exit 0.
- `corepack pnpm lint` — PASS, exit 0.
- `corepack pnpm test` — PASS, exit 0, 8 файлов, 78 тестов; тесты `web/src/test/devProxy.test.ts` проходят.
- `corepack pnpm build` — PASS, exit 0, Vite 7.3.8, 40 модулей, precache 9 записей (230,63 KiB), `dist/sw.js` и `dist/workbox-9c191d2f.js` сгенерированы.
- `corepack pnpm verify:dist` — PASS, exit 0, 48 проверок пройдено, 0 провалено.
- `corepack pnpm verify:secrets` — PASS, exit 0, 11 файлов, 18 проверок значений (9 уникальных), 17 маркеров, 0 совпадений.
- `openspec validate --all --strict` — PASS, 1 passed, 0 failed.
- `git diff --check` — PASS, exit 0 (только предупреждение Git о нормализации LF→CRLF для `compose.yaml` и `web/vite.config.ts`, существовавшее до задачи).
- Окружение контейнера `web-dev` — PASS: только `FS_DEV_PROXY_TARGET`, `FS_DEV_WATCH_POLLING`, `CI`, `COREPACK_*`, `PATH`, `NODE_VERSION`, `YARN_VERSION`; DSN, паролей и `S3_*` нет. Публикация портов — ровно `127.0.0.1:5173`.

**Исторические результаты отчёта реализации 8.3 (при приёмке не перезапускались)**

- Dev-profile startup `docker compose --profile dev up -d --wait` — исторический PASS.
- HTTP-матрица через `127.0.0.1:5173` — исторический PASS 11/11: `/` 200 HTML; `/api/v1/info` и `/api/v1/status` 200 JSON Core API; `/chat/v1/info` и `/chat/v1/status` 200 JSON Chat; `/api/does-not-exist` и `/chat/does-not-exist` 404 JSON; прочие маршруты матрицы.
- Браузерные запросы Core API и Chat через dev-страницу — исторический PASS.
- React SystemStatus с реальными ответами через прокси — исторический PASS.
- HMR без перезагрузки страницы при изменении frontend-файла — исторический PASS.
- Отказ и восстановление Chat через dev-прокси: `200 → 502 → 200` — исторический PASS.

**Безопасность**

- Dev-порт опубликован только на loopback `127.0.0.1:5173`; из локальной сети dev-сервер недоступен.
- DSN, пароли PostgreSQL и S3-ключи в `web-dev` не передаются: сервис получает только `FS_DEV_*`, `CI` и `COREPACK_*`.
- Серверный адрес `gateway:80` не встраивается в браузерный код: переменная без префикса `VITE_` не попадает в сборку, а сканер `pnpm verify:secrets` не нашёл значений серверных переменных в `dist/`.
- Внутренние порты PostgreSQL, Storage, Core API и Chat не опубликованы; единственный постоянный внешний адрес — `127.0.0.1:8080`, dev-адрес существует только при активном профиле `dev`.
- Production остаётся независимым от dev-профиля: без профиля `web-dev` не создаётся, gateway и сервисы работают как в 8.2.

**Сохранность данных**

- Тома `familyspace_pgdata`, `familyspace_storagedata` на месте; добавлены только новые тома `familyspace_web_node_modules` и `familyspace_web_corepack`.
- История миграций не изменилась по отчёту реализации; при приёмке чтение `goose_db_version` в `familyspace` и `familyspace_chat` вернуло те же версии 0 и 1.
- Бакет доступен и приватен по отчёту реализации (`storage-init --check` и `--check-anonymous`); при приёмке проверки бакета не перезапускались.
- `docker compose down -v` не выполнялся, тома и пользовательские данные не удалялись.

**Ограничения**

- Polling файлов с интервалом 300 мс увеличивает нагрузку CPU в dev-контейнере.
- Первый запуск требует скачивания pnpm через Corepack и установки зависимостей по lock-файлу; поэтому `start_period` healthcheck — 120 с.
- Неудачная установка зависимостей при `restart: unless-stopped` может вызвать цикл перезапусков контейнера.
- Healthcheck Vite проверяет только выдачу страницы и не отражает состояние API: при отказе Core API или Chat контейнер остаётся `healthy`, а ошибку возвращает прокси.
- HMR проверен на Windows; другие операционные системы не тестировались.
- Во время реализации на ID контейнеров повлияли независимые внешние коммиты `4823bc1` (Core API) и `e6a4acd` (Chat); они не относятся к 8.3 и в коммит задачи не включены.

**Статус**

- Checkbox 8.3 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; подтверждённый прогресс — **31/37**.
- Задача 8.3 принята владельцем 2026-11-20. На момент приёмки задача 8.4 не была начата; она реализована, проверена и принята владельцем позднее 2026-11-20 (раздел «Задача 8.4»), после чего этап 8 завершён полностью.

### Задача 8.4 — полный набор команд README (принята владельцем 2026-11-20)

**Что добавлено**

- README получил раздел «Полный стек Docker Compose»: проверка конфигурации, сборка с версией и коммитом, проверка доступности трёх маршрутов, журналы и чтение журналов one-shot сервисов, остановка и повторный запуск с таблицей сохранности данных, dev-профиль Vite, exec-доступ к PostgreSQL, проверки хранилища, healthcheck без shell, сброс данных с предупреждением и таблица типичных проблем.
- Первичная настройка выделена в отдельный раздел «Требования и первичная настройка» (задача 1.4); одинаковые команды в двух разделах не дублируются — полный раздел ссылается на первичную настройку.
- Замечания ревью устранены: заголовок «Требования и первичная настройка» сохранён, а не заменён разделом о полном стеке; формулировка о проверке секретов приведена к фактически выполненной (сравнение значений, а не только имён переменных).

**Проверки, выполненные в сессии реализации 8.4**

- `docker compose config --quiet`, `docker compose --profile dev config --quiet` — PASS, exit 0.
- `docker compose ps -a` — PASS: `postgres`, `storage`, `core-api`, `chat`, `gateway` — `healthy`, `migrate-core`, `migrate-chat`, `storage-init` — `exited (0)`; `web-dev` — `exited (143)` после остановки dev-профиля.
- `curl.exe` на `/`, `/api/v1/status`, `/chat/v1/status` через `127.0.0.1:8080` — PASS 200/200/200, `text/html` и `application/json`.
- `docker compose exec -T postgres psql ... -c "SELECT 1;"` — PASS, возвращено `1`; чтение `goose_db_version` — PASS, две записи (версии 0 и 1).
- `docker compose exec -T core-api /usr/local/bin/core healthcheck --url http://127.0.0.1:8080/readyz` и та же команда для `chat` — PASS, exit 0.
- `docker compose run --rm storage-init --check` и `--check-anonymous` — PASS, exit 0, «бакет доступен» и «анонимный доступ запрещён».
- `docker compose logs --tail=100 gateway core-api chat`, `... postgres storage`, `... migrate-core migrate-chat storage-init`, `docker compose logs --no-color --tail=20 core-api` — PASS, exit 0.
- `openspec validate --all --strict` — PASS, 1 passed, 0 failed; `git diff --check` — PASS.

**Проверка секретов (исправленная формулировка)**

- Проверено сравнением значений, а не только имён переменных: значения `POSTGRES_PASSWORD`, `CORE_DB_PASSWORD`, `CHAT_DB_PASSWORD`, `S3_ACCESS_KEY`, `S3_SECRET_KEY` из `.env` искались подстрокой в полном выводе `docker compose --profile dev logs --no-color --tail=100000` (96 201 символ) и в `README.md`. Совпадений — 0 по всем пяти переменным и в журналах, и в README; строк `postgres://` в журналах — 0, то есть DSN в журнал не попадает. Значения при проверке не выводились.
- Локальный `.env` совпадает по содержимому с `.env.example`, поэтому проверены демонстрационные `local-only` значения: утверждение ограничено ими и не доказывает отсутствие утечки произвольных сторонних секретов.
- Не проверялись: журналы контейнеров, которых уже нет, и содержимое `dist/` фронтенда (последнее закрывается сканером `pnpm verify:secrets` из задач 7.3–7.4).

**Полный цикл остановки и запуска (выполнен в сессии реализации 8.4)**

- `docker compose --profile dev down` — PASS, exit 0; контейнеры и сеть удалены, тома `familyspace_pgdata` и `familyspace_storagedata` сохранили исходную дату создания `2026-11-19T12:05:31Z`.
- `docker compose up -d --wait` — PASS, exit 0: `postgres`, `storage`, `core-api`, `chat`, `gateway` — `healthy`, `migrate-core`, `migrate-chat`, `storage-init` — `exited (0)`. После запуска `goose_db_version` в `familyspace` и `familyspace_chat` содержит те же версии 0 и 1, `/` и `/api/v1/status` через `127.0.0.1:8080` — 200, `storage-init --check` — «бакет доступен».
- `docker compose --profile dev up -d --wait` — PASS, exit 0: `web-dev` `healthy`; через `127.0.0.1:5173` `/` — 200 `text/html`, `/api/v1/status` и `/chat/v1/status` — 200 `application/json`. После проверки `docker compose stop web-dev`; остальные сервисы не затронуты.

**Найденный дефект процедуры и его документирование**

- Первый запуск dev-профиля в сессии реализации завершился ошибкой `failed to set up container networking: network ... not found`: остановленный ранее `web-dev` остался от удалённой сети, потому что обычный `docker compose down` без профиля профильные контейнеры не удаляет. Причина установлена до повторного запуска; `docker compose --profile dev up -d --wait --force-recreate web-dev` прошёл успешно, после чего полный цикл с `docker compose --profile dev down` выполнен без ошибок.
- В README добавлены строка диагностики «`web-dev` не стартует: `network ... not found`» и замечание в разделе dev-профиля: полное удаление контейнеров профиля — `docker compose --profile dev down`, пересоздание одного контейнера — `--force-recreate web-dev`.

**Не перезапускалось при фиксации приёмки**

- Разрушительный `docker compose down -v` в изолированном Compose-проекте `fs84reset` относится к сессии реализации 8.4 и при приёмке не повторялся; в рабочем проекте `down -v` не выполнялся, тома и данные не удалялись.
- HTTP-проверки gateway (`/`, `/api/v1/status`, `/chat/v1/status`), чтение `goose_db_version` через `exec`, проверки хранилища `--check` и `--check-anonymous`, журналы сервисов, полный цикл `down` → `up -d --wait` и перезапуск dev-профиля — результаты сессии реализации; при фиксации приёмки они не повторялись.
- При фиксации приёмки повторно пройдены только `docker compose config --quiet`, `docker compose --profile dev config --quiet`, `openspec validate --all --strict` и `git diff --check`.

**Приёмка 2026-11-20**

- Владелец принял задачу 8.4. README содержит полную документацию Docker Compose: запуск, остановка и повторный запуск, журналы, dev-профиль, exec-доступ, диагностика и сброс данных; первичная настройка вынесена в отдельный раздел 1.4 без дублирования команд.
- Остановка одного dev-контейнера описана как `docker compose stop web-dev`; `docker compose --profile dev down` описан как полное удаление контейнеров профиля, затрагивающее соответствующий стек, а не только Vite. Предупреждение о разрушительном `down -v` сохранено вместе с таблицей сохранности данных.
- HTTP-проверки gateway и dev-прокси, сохранение томов PostgreSQL и SeaweedFS подтверждены в сессии реализации; при приёмке они не перезапускались, поэтому выдаются за исторические результаты, а не за новый прогон.
- Проверка секретов выполнена сравнением значений `.env` с журналами и README (0 совпадений). Локальный `.env` совпадает с `.env.example`, поэтому проверены демонстрационные `local-only` значения; отсутствие утечки произвольных сторонних секретов этим не доказано.
- Обнаруженный дефект с устаревшей сетью остановленного `web-dev` и подтверждённый способ восстановления зафиксированы в README и в разделе выше.
- Ограничения: `down -v` проверялся только в изолированном проекте `fs84reset`; markdown-линтер в репозитории отсутствует, поэтому README проверен чтением, проверкой ссылок и результатами выполнения документированных команд в сессии реализации; браузерные проверки в 8.4 не входят.

**Статус**

- Checkbox 8.4 отмечен в `tasks.md` 2026-11-20 без изменения текста задачи; checkbox 1.4 уже был отмечен. Задачи 1.4 и 8.4 приняты владельцем 2026-11-20 одновременно; подтверждённый прогресс — **33/37**, этап 8 завершён полностью, открыты только 9.1–9.4.

### Этап 8 — Gateway и полный стек (принят владельцем 2026-11-20)

| Задача | Состояние |
| --- | --- |
| 8.1 — Gateway: PWA и Caddy | Принята 2026-11-20 |
| 8.2 — Gateway в Compose | Принята 2026-11-20 |
| 8.3 — Dev-профиль Vite в Docker Compose | Принята 2026-11-20 |
| 8.4 — полный набор команд README | Принята 2026-11-20 |

Итог этапа:

- Единственный постоянный внешний порт стека — `127.0.0.1:8080`; PWA и оба API отвечают за одним origin, внешние префиксы удаляет Caddy.
- Gateway подключён в Compose с healthcheck и зависимостью от `healthy` Core API и Chat; при остановленном Chat `/chat/v1/*` отвечает 502, а маршруты Core API продолжают работать.
- Dev-профиль `dev` добавляет Vite на `127.0.0.1:5173` с проксированием `/api` и `/chat` в gateway; базовый стек без профиля не меняется.
- README описывает полный цикл эксплуатации; первичная настройка выполняется без Go, Node.js, PostgreSQL и S3-сервера на хосте.
- Данные PostgreSQL и SeaweedFS сохраняются при обычных остановке и перезапуске; разрушительный `down -v` описан с предупреждением.
- Smoke и сквозные проверки полного стека этим этапом не реализованы — они выполнены в этапе 9 (см. раздел «Этап 9»).

### Этап 9 — Smoke и сквозные проверки (принят владельцем 2026-11-20)

| Задача | Состояние |
| --- | --- |
| 9.1 — Go-команда `tools/cmd/smoke` | Принята 2026-11-20 |
| 9.2 — README «Проверки» | Принята 2026-11-20 |
| 9.3 — сквозная проверка с чистого состояния | Принята 2026-11-20 |
| 9.4 — `STATE.md` по фактическим результатам | Принята 2026-11-20 |

Итог этапа: все задачи 9.1–9.4 приняты владельцем; `bootstrap-familyspace` выполнен полностью (37/37) и архивирован 2026-11-20 (см. «Архивация change»).

**9.1 — smoke.** `tools/cmd/smoke` — отдельная Go-команда на стандартной библиотеке, без новых зависимостей. Проверяет 9 внешних маршрутов gateway: `/` и `/status` (200, HTML), `/api/v1/info` и `/api/v1/status` (200, JSON, `service`, `version`, `commit`, `status: ok`, проверки `database`/`storage`), `/chat/v1/info` и `/chat/v1/status` (те же поля для Chat), JSON-404 с `code: not_found` на `/api/does-not-exist`, `/chat/does-not-exist` и `/api/healthz`. Поддерживает `-url` (по умолчанию `SMOKE_BASE_URL`, иначе `http://127.0.0.1:8080`), `-timeout` и коды завершения 0/1/2. В Compose добавлен test-профильный сервис `smoke` с внутренним адресом `http://gateway:80`; без Go на хосте запуск — `docker compose run --rm smoke`.

Исторические результаты сессии реализации:

- исправный стек — 9/9 PASS, exit 0;
- `docker compose stop chat` — gateway отвечает 502 на `/chat/v1/*`, Core API продолжает работать; smoke 7/9, exit 1;
- `docker compose start chat` и переход в `healthy` — снова 9/9 PASS;
- `docker compose stop storage` — `/api/v1/status` 503 `degraded` (`storage: failed`), smoke 8/9, exit 1;
- `docker compose start storage` и переход в `healthy` — снова 9/9 PASS.

**9.2 — документация.** В `README.md` добавлен раздел «Проверки»: smoke, Go unit/vet/`go mod verify` трёх модулей, интеграционные тесты Core API и Chat, клиентские команды и `verify:dist`/`verify:secrets`, `docker compose config --quiet`, `openspec validate --all --strict`; предусмотрен запуск без Go и Node.js на хосте. Исторические результаты: клиент — 78 тестов PASS, 48 проверок dist PASS, 0 совпадений секретов; тот же клиентский набор пройден в контейнере `node:24.22.3` без Node.js на хосте.

**9.3 — сквозная проверка.** Изолированный Compose-проект `fs9e2e`: собственные образы `familyspace-*:e2e`, контейнеры, сеть `fs9e2e_default`, тома `fs9e2e_pgdata`/`fs9e2e_storagedata` и порт `127.0.0.1:18081`; `.env` подготовлен копией `.env.example` во временном каталоге. `down -v` применялся только к `fs9e2e` после проверки project label. Основной Compose-проект не удалялся и не пересоздавался, но Chat и Storage временно останавливались для негативных проверок 9.1 и затем восстанавливались.

Исторические результаты сессии реализации: `up --build -d --wait` exit 0, 5 сервисов `healthy` и 3 one-shot `exited (0)`; миграции обеих баз — версии 0,1; маршруты gateway 9/9; smoke 9/9 PASS; интеграционные тесты Core API и Chat PASS; e2e-ресурсы удалены. Рабочие тома `familyspace_pgdata` и `familyspace_storagedata` сохранили CreatedAt `2026-11-19T12:05:31Z` и данные goose 0,1; повторный разрушительный `down -v` при фиксации приёмки не выполнялся.

Повторено при фиксации приёмки 2026-11-20: `docker compose config --quiet`, `docker compose --profile test config --quiet`, `gofmt`/`go vet`/`go test` модуля `tools`, `openspec validate --all --strict`, `git diff --check`, smoke на исправном стеке (9/9 PASS, exit 0), проверка наличия файлов этапа 9 и подсчёт checkbox — 36 `[x]`, 1 `[ ]`. Негативные сценарии Chat/Storage, интеграционные тесты и e2e при фиксации не перезапускались: их результаты относятся к сессии реализации, а файлы реализации с тех пор не менялись; изменения приёмки — только `tasks.md` и `STATE.md`.

**9.4 — фиксация.** `STATE.md` обновлён по фактическим результатам и фиксирует завершение всех 37 задач; задача принята владельцем 2026-11-20. `PROJECT.md` проверен и оставлен без изменений: этап 9 не меняет согласованный стек и архитектурные решения, а production S3-провайдер не выбран.

Повторено при финальной фиксации 2026-11-20: `git diff --check`, `docker compose config --quiet`, `openspec validate --all --strict`, подсчёт checkbox — 37 `[x]`, 0 `[ ]`, проверка отсутствия секретов и посторонних файлов, просмотр полного diff. Разрушительный `down -v` не выполнялся, Docker-тома не удалялись.

**Ограничения.** Smoke проверяет только внешний контракт, но не бизнес-сценарии. E2E собран с `version=dev` и `commit=unknown`, так как `.env.example` не задаёт version-переменные. `docker compose run smoke` не пересобирает образ при изменении `tools/` — нужен флаг `--build`. HTTPS, production-развёртывание и смена реального S3-провайдера не проверялись.

### Инфраструктура и хранилище (проверено 2026-11-19)

- PostgreSQL 18.7 и SeaweedFS 4.54 работают в Compose и находятся в состоянии `healthy`; `storage-init --check` и `--check-anonymous` подтверждают доступность бакета и запрет анонимного доступа.
- Дефект подстановки S3-ключей в `s3.json` устранён: `deploy/storage/render-s3-config.sh` экранирует `"`, `\`, `&`, переводы строк, табуляцию и управляющие символы. Регрессионный тест `deploy/storage/render-s3-config-test.sh` проходит в образе хранилища; приёмочная проверка с ключами `k"e\y&x` и `s"e\c&r` дала валидный JSON с точными значениями, стек после пересоздания `storage` остаётся `healthy`.

### Контракт готовности (согласован 2026-11-19, ADR 0006)

- 200 на `/readyz` возможен только при наличии хотя бы одной интегрированной и пройденной проверки; `not_integrated` не считается успехом и всегда виден в ответе.
- Этап 3 — 503; после задачи 4.1 — 200 только при доступной PostgreSQL; этап 5 — 200 только при доступных PostgreSQL и бакете. Итоговый контракт требует обе зависимости.
- Решение зафиксировано в `docs/adr/0006-staged-readiness-contract.md`, спецификации `core-api` и задачах 4.1, 4.2, 5.2.

## Не подтверждено

- Другие S3-провайдеры фактически не тестировались; миграция объектов между провайдерами не выполнялась.
- Chat: этап 6 (задачи 6.1–6.4) принят владельцем 2026-11-20. Маршрут `/chat/v1/*` через gateway в Compose и реальный HTTP 502 при остановленном Chat подтверждены в 8.2; полный smoke стека реализован в этапе 9 (см. раздел «Этап 9»). Функциональность переписки не реализована, доменных таблиц нет.
- PWA-оболочка реализована и принята (7.3): production service worker, манифест и офлайн-загрузка проверены в headless Chrome с временным mock-сервером. HTTP-оболочка и оба API через реальный gateway в Compose подтверждены в 8.2 (200/404 по матрице); smoke-проверки полного стека реализованы в этапе 9 (см. раздел «Этап 9»); установка на устройство, Lighthouse и production-развёртывание не подтверждены.
- Задача 7.4 реализована, проверена и принята владельцем 2026-11-20: публичные префиксы API настраиваются через `VITE_CORE_API_PREFIX` и `VITE_CHAT_API_PREFIX`, некорректные значения останавливают сборку, а сканер `pnpm verify:secrets` подтверждает отсутствие серверных значений в обеих production-сборках. Реальный gateway на момент 7.4 не проверялся (образ реализован в 8.1, HTTP через Compose — 8.2); браузерные сценарии A/B при приёмке не перезапускались; префиксы вне `/api` и `/chat` не покрываются denylist SW для navigation-запросов; `util.parseEnv` не выполняет `${VAR}`-подстановки; `.mjs`-скрипты вне области ESLint.
- Задача 7.5 реализована, проверена и принята владельцем 2026-11-20: README содержит раздел клиента PWA (требования, установка, шесть проверок, Docker без Node.js, dev и preview, service worker и его сброс, публичная конфигурация, диагностика, ограничения); документированные команды проверены при приёмке. Реальный gateway на момент 7.5, профиль Compose `dev`, интерактивная проверка DevTools, Edge, смартфон, установка PWA и Lighthouse не подтверждены — см. ограничения раздела 7.5. Ограничение «профиля `dev` нет» закрыто в 8.3: профиль реализован, проверен и принят владельцем 2026-11-20.
- Задачи 7.1–7.5 приняты владельцем 2026-11-20; этап 7 завершён (на момент приёмки 7.5 прогресс был 28/37). Визуальная проверка 7.2 выполнена через встроенный браузер OpenCode (dev-страница без gateway: HTTP 404 в обеих областях, ошибок React нет) и headless Chrome с временным mock-сервером вне репозитория; расширение browse не сопряжено. Реальный HTTP 502 через gateway, который тогда не подтверждался, подтверждён в 8.2.
- Задача 8.1 реализована, проверена и принята владельцем 2026-11-20: образ `familyspace-gateway` (PWA + Caddy) собирается, `caddy validate` проходит, маршруты `/api/v1/*`, `/chat/v1/*`, JSON 404 и SPA-fallback реализованы. Работа gateway в Compose, публикация `127.0.0.1:8080`, healthcheck, `depends_on` и HTTP 502 при остановленном Chat на момент 8.1 не подтверждались — подтверждены в 8.2 (см. соответствующий раздел); smoke полного стека реализован в этапе 9 (см. раздел «Этап 9»).
- Задача 8.3 реализована, проверена и принята владельцем 2026-11-20: профиль `dev` с Vite на `127.0.0.1:5173`, проксирование `/api` и `/chat` в gateway без переписывания пути, точные границы префиксов, серверные флаги и раздельные тома зависимостей. При приёмке повторно проверены конфигурация Compose, HTTP через `127.0.0.1:8080`, обычный `pnpm dev` без флага, frontend-тесты, сборка, `verify:dist`, `verify:secrets`, `openspec validate --all --strict` и `git diff --check`; HTTP-матрица 11/11 через `5173`, браузерные запросы, SystemStatus, HMR и сценарий Chat `200 → 502 → 200` остаются историческими результатами отчёта реализации и при приёмке не перезапускались.
- Задачи 1.4 (раздел «Требования и первичная настройка») и 8.4 (полный набор команд README) реализованы, проверены и приняты владельцем 2026-11-20; прогресс — 33/37, этапы 1–8 закрыты. Проверка секретов в 8.4 выполнена сравнением значений `.env` с журналами и README (0 совпадений) и ограничена демонстрационными `local-only` значениями. Разрушительный `down -v` проверялся только в изолированном проекте `fs84reset` в сессии реализации и при приёмке не повторялся; в рабочем проекте не выполнялся. Полный запуск из чистого состояния без Go и Node в PATH при приёмке 1.4 не повторялся — подтверждены конфигурационные проверки; smoke полного стека реализован в этапе 9 (см. раздел «Этап 9»).
- Этап 9: 9.1–9.4 приняты владельцем 2026-11-20; `bootstrap-familyspace` выполнен полностью (37/37) и архивирован 2026-11-20. Ограничения: smoke проверяет только внешний контракт; негативные сценарии, интеграционные тесты и e2e при финальной фиксации не перезапускались; HTTPS, production-развёртывание и смена реального S3-провайдера не проверялись.

## Следующий шаг

> Разделы 1 и 2 change `access-and-family-space` приняты владельцем: раздел 1 — 2026-11-20, раздел 2 — 2026-11-21; задачи 1.1–1.6 и 2.1–2.4 отмечены в `tasks.md`, прогресс — 10/72. Остальные задачи открыты.

Следующий шаг — раздел 3 (пароли, сессии, CSRF и лимиты входа) по `tasks.md`; он не начат. Раздел 3 не входит в приёмку 2.1–2.4 и требует отдельного согласования. Push и архивация change без отдельного разрешения не выполняются.

Файлы этапа 9 — `README.md`, `compose.yaml`, `tools/cmd/smoke/`, `STATE.md` и `tasks.md` — вошли в локальные коммиты `3b215eb` и `e097c17` (приёмка 37/37); `git push` не выполнялся. Архивация `bootstrap-familyspace` и обновление `STATE.md`, `PROJECT.md` и ссылок в `docs/ARCHITECTURE.md` зафиксированы отдельным локальным коммитом `chore: archive completed bootstrap-familyspace`; `git push` не выполнялся. Production S3-провайдер не выбран, выбор будущего размещения остаётся открытым.

## Правило обновления

После каждого проверенного этапа фиксировать выполненное, подтверждающие результаты, оставшиеся вопросы и следующий шаг. Не отмечать реализацию или тесты выполненными по одному лишь обсуждению, наличию документации или отмеченному checkbox.
