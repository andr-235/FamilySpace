# Tasks

## 1. Контракт

- [x] 1.1 Создать `DESIGN.md` в корне из `design.md`: YAML-блок с токенами, секции Overview, Colors, Typography, Layout, Elevation, Components, Modes and surfaces, States, Language and tone, Accessibility, Responsive Behavior, Known Gaps. Проверка: значения токенов, шкала типографики и правила совпадают с `design.md`; файл читается целиком без ссылок на несуществующие разделы.
- [x] 1.2 Проверить границы документа: нет SHALL/MUST-требований, нет пересказа ADR, поведение не описано заново. Проверка: `rg -n "SHALL|MUST" DESIGN.md` не даёт совпадений; в разделах про режимы, сроки и необратимые действия стоят ссылки на `docs/PRODUCT.md` §5 и delta specs.

## 2. Карта документов

- [x] 2.1 Добавить `DESIGN.md` одной строкой в `AGENTS.md` §12 без пересказа содержания. Проверка: `git diff -- AGENTS.md` содержит ровно одну добавленную строку, остальные правила не изменены.

## 3. Проверки

- [x] 3.1 Запустить `openspec validate --all --strict` — PASS, активный change валиден.
- [x] 3.2 Запустить `git diff --check` и `git status --short` — ошибок пробелов нет; изменены только `DESIGN.md`, `AGENTS.md` и каталог `openspec/changes/ui-design-contract`; `web/`, `backend/`, `compose.yaml` и зависимости не затронуты.

## Workflow follow-up

- Применение контракта к коду — шрифты, CSS-токены, цвета манифеста, экраны — выполняется в группе 11 «PWA» change `access-and-family-space`, а не здесь.
- Архивировать change после приёмки владельцем официальным CLI.
