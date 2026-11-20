# Скриншоты экрана состояния

Снимки экрана `SystemStatus` из задачи 7.2 (React + TypeScript PWA), сделаны 2026-11-20.

| Файл | Состояние |
| --- | --- |
| [system-status-loading.png](system-status-loading.png) | запросы выполняются, обе области показывают «Проверка состояния…» |
| [system-status-ok.png](system-status-ok.png) | Core API и Chat работают, версии и проверки отображаются |
| [system-status-degraded.png](system-status-degraded.png) | Core API работает, Chat деградировал: `database` не пройдена, причина «PostgreSQL недоступен» |
| [system-status-unreachable.png](system-status-unreachable.png) | Core API работает, Chat недоступен: HTTP 502 |
| [system-status-full-outage.png](system-status-full-outage.png) | оба сервиса недоступны: HTTP 502 |
| [system-status-overview.png](system-status-overview.png) | обзор всех пяти состояний |

## Условия съёмки

- Production-сборка `web/` (`corepack pnpm build`), статика отдаётся временным сервером вне репозитория.
- Временный mock-сервер отвечает на `/api/v1/status` и `/chat/v1/status`; gateway ещё не реализован (задачи 8.1–8.2).
- Headless Chrome, окно 1280×900, масштаб 1×.
- Данные демонстрационные: секретов, токенов, DSN и пользовательских данных на снимках нет.

Скриншоты иллюстрируют состояния экрана, но не заменяют проверку реального gateway. HTTP-контракт клиента проверяется модульными тестами, а сквозная работа через gateway — в задачах 8.1–8.2 и 9.1.
