# Spec Delta

## Purpose

Дополняет контракт локального стека этапа 2: внутренние маршруты сервисов не публикуются через gateway и не попадают в SPA-fallback.

## ADDED Requirements

### Requirement: Внутренние маршруты не публикуются

Gateway MUST отклонять запросы к `/_internal/*`, `/api/_internal/*` и `/chat/_internal/*` ответом JSON 404 и MUST NOT проксировать их в Core API или Chat. Внутренние маршруты MUST быть доступны только внутри сети Compose. Обработка внутренних путей MUST происходить до SPA-fallback и до правил проксирования `/api/*` и `/chat/*`.

#### Scenario: Внутренний маршрут через gateway

- **WHEN** клиент запрашивает `/_internal/v1/sessions/validate` через gateway
- **THEN** он получает JSON 404 и запрос не достигает Core API

#### Scenario: Внутренний маршрут под внешним префиксом

- **WHEN** клиент запрашивает `/api/_internal/v1/sessions/validate` или `/chat/_internal/v1/sessions/validate` через gateway
- **THEN** он получает JSON 404 и запрос не проксируется в сервис

#### Scenario: Внутренний вызов из сети Compose

- **WHEN** Chat обращается к `http://core-api:8080/_internal/v1/sessions/validate` внутри сети Compose с сервисным секретом
- **THEN** запрос достигает Core API, потому что ограничение действует на gateway, а не на внутреннюю сеть
