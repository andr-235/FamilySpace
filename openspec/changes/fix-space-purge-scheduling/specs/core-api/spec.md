# Spec Delta: core-api

## Purpose

Уточняет журналирование Core API для фоновой очистки пространства: закрытый перечень диагностических событий, допустимые поля, безопасные категории причин и ограничение частоты. Публичные HTTP-маршруты, формат ошибок и существующие записи о запуске, остановке и HTTP-запросах не изменяются.

## MODIFIED Requirements

### Requirement: Журналирование без секретов

Core API SHALL писать структурированные записи в стандартный поток вывода, включая запуск, остановку, каждый HTTP-запрос с методом, путём, кодом ответа и длительностью, а также причины отказа проверки готовности. Записи MUST NOT содержать паролей, токенов и значений строк подключения.

Диагностика фоновой очистки пространства SHALL использовать закрытый перечень событий: `space_purge_pass_started`, `space_purge_pass_finished`, `space_purge_pass_skipped`, `space_purge_retry_scheduled`, `space_purge_retry_exhausted`, `space_purge_incomplete`, `space_purge_scheduler_stopped`. Допустимые поля MUST ограничиваться `event`, `component`, `outcome`, `reason`, `trigger`, `attempt`, `delay_ms`, `duration_ms`, `purged`, `failed`, `transitioned`; `attempts` допустим только в `space_purge_retry_exhausted`. События MUST NOT содержать `space_id`, `account_id`, `membership_id`, `object_key`, `export_token`, DSN, учётные данные S3, содержимое экспортов, публикаций и персональные данные.

`reason` MUST быть закрытым значением из набора `purge_lock_busy`, `reconcile_lock_busy`, `postgres_unavailable`, `s3_unavailable`, `pass_timeout`, `partial_failure`, `data_inconsistency`, `context_cancelled`, `advisory_acquire_failed`, `advisory_acquire_unknown`, `advisory_unlock_failed`, `advisory_unlock_false`, `advisory_connection_close_failed`, `advisory_cleanup_budget_exhausted`. Сырой текст инфраструктурной ошибки MUST NOT записываться в новые события очистки.

Каждый проход MUST иметь ровно одно событие `space_purge_pass_started` и ровно одно терминальное событие: `space_purge_pass_finished` для `no_work`/`succeeded`, `space_purge_pass_skipped` для `skipped_*`, `space_purge_incomplete` для `partial`/`retryable_failure`/`timeout`/`cancelled`/`permanent_failure`. `space_purge_retry_scheduled` MUST появляться не более одного раза на проход; `space_purge_retry_exhausted` — не более одного раза на эпизод; `space_purge_scheduler_stopped` — один раз на запуск `Run`. Неприменимые поля MUST опускаться.

Уровни MUST соответствовать исходу: `pass_started`, `pass_finished`, `scheduler_stopped` — `info`; `pass_skipped`, `retry_scheduled`, `retry_exhausted`, `incomplete` — `warn`, кроме `incomplete` с исходом `cancelled` — `info`. Существующие записи о запуске, остановке и HTTP-запросах MUST NOT дублировать новые события и MUST NOT выводить сырой `err.Error()` или идентификаторы очистки. События очистки MUST записываться не чаще одного раза на проход для каждого типа; события по отдельным пространствам и аккаунтам MUST NOT создаваться. Диагностика MUST NOT записываться в `audit_events` и MUST NOT изменять retention аудита.

#### Scenario: Запись HTTP-запроса

- **WHEN** клиент вызывает `GET /v1/info`
- **THEN** в лог попадает одна запись с методом, путём, кодом 200 и длительностью

#### Scenario: Отсутствие секретов в логе

- **WHEN** разработчик просматривает лог запуска и обработки запросов
- **THEN** в нём нет паролей и строк подключения

#### Scenario: Пропуск прохода по блокировке

- **WHEN** проход очистки не получил advisory-блокировку
- **THEN** пишется одно событие `space_purge_pass_skipped` с безопасной причиной `purge_lock_busy` или `reconcile_lock_busy` и без идентификаторов пространств и аккаунтов

#### Scenario: Успешный проход без работы

- **WHEN** проход получил блокировки, успешно проверил отсутствие работы и завершился `no_work`
- **THEN** пишутся `space_purge_pass_started` и `space_purge_pass_finished` с `outcome = no_work`, без `reason`

#### Scenario: Таймаут прохода

- **WHEN** проход завершился `timeout`
- **THEN** пишется `space_purge_incomplete` уровня `warn` с `reason = pass_timeout`

#### Scenario: Отмена контекста

- **WHEN** проход завершился `cancelled`
- **THEN** пишется `space_purge_incomplete` уровня `info` с `reason = context_cancelled`, а затем `space_purge_scheduler_stopped`

#### Scenario: Исчерпание cleanup-бюджета

- **WHEN** проход завершился `retryable_failure` или `partial` из-за `advisory_cleanup_budget_exhausted`
- **THEN** пишется `space_purge_incomplete` с безопасной причиной `advisory_cleanup_budget_exhausted`, без сырого текста ошибки и идентификаторов

#### Scenario: Постоянная ошибка без ускоренного повтора

- **WHEN** проход завершился `permanent_failure`
- **THEN** пишется `space_purge_incomplete` с `reason = data_inconsistency`, `space_purge_retry_scheduled` не пишется, а штатные проходы продолжаются

#### Scenario: Отсутствие дублирования событий

- **WHEN** проход завершился любым исходом
- **THEN** на проход приходится ровно одно терминальное событие, не более одного `retry_scheduled` и не более одного `retry_exhausted` на эпизод

#### Scenario: Старые обёртки не раскрывают данные

- **WHEN** проход завершился ошибкой и используется существующая обёртка журналирования
- **THEN** в журнал не попадают сырой `err.Error()`, `space_id`, `account_id`, `membership_id`, `object_key`, `export_token`, DSN и учётные данные S3

#### Scenario: Ошибка управления advisory-блокировкой

- **WHEN** захват, освобождение или закрытие исключённого соединения завершились `false`, ошибкой или неизвестным результатом
- **THEN** пишется безопасное событие с одной из причин `advisory_acquire_failed`, `advisory_acquire_unknown`, `advisory_unlock_failed`, `advisory_unlock_false`, `advisory_connection_close_failed` или `advisory_cleanup_budget_exhausted`, без сырого текста ошибки и идентификаторов

#### Scenario: Ошибка `accountpurge` без сырого текста

- **WHEN** `accountpurge` не смог освободить advisory-блокировку
- **THEN** существующее сообщение использует безопасное поле `reason`, а сырой `err.Error()` и `account_id` в журнал не попадают

#### Scenario: Частичная очистка

- **WHEN** проход очистил часть пространств и завершился ошибкой по другому
- **THEN** пишется `space_purge_incomplete` с агрегатами `purged` и `failed` и безопасной категорией причины, а сырой текст ошибки отсутствует

#### Scenario: Планирование повтора

- **WHEN** планируется ускоренная повторная попытка
- **THEN** пишется `space_purge_retry_scheduled` с номером попытки и задержкой в миллисекундах без идентификаторов объектов

#### Scenario: Исчерпание бюджета повторов

- **WHEN** ускоренные попытки исчерпаны
- **THEN** пишется одно событие `space_purge_retry_exhausted` с числом попыток и безопасной причиной

#### Scenario: Отсутствие событий в аудите

- **WHEN** выполняется любой проход очистки, включая пропуск и повтор
- **THEN** в `audit_events` не появляется новых записей, а retention аудита не изменяется
