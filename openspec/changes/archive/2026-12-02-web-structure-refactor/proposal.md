# Proposal: web-structure-refactor

## Why

Сверка `web/src` с официальной документацией React (Thinking in React, Importing and Exporting Components, Reusing Logic with Custom Hooks) и с собственными правилами `AGENTS.md` §8 показала расхождения в структуре: два файла содержат несколько компонентов, экран маршрута лежит в папке презентационных компонентов, корневой файл совмещает точку входа, баннеры и диспетчер экранов, один модуль хуков смешивает хук, тип и не-хук, а подписка на сеть реализована вне рекомендуемого `useSyncExternalStore`. Поведение приложения не меняется; цель — устранить отклонения до появления доменных экранов этапа 3, чтобы новые файлы не тиражировали ту же структуру.

## What Changes

- `SpaceScreen` разделён на экран и пять карточек в `src/screens/space/`.
- `CSRFRecoveryBanner` и `PendingDeletionBanner` вынесены в `src/components/`.
- Диспетчер экранов вынесен из `App.tsx` в компонент `ScreenOutlet`.
- Экран маршрута `/status` (`SystemStatus`) перенесён из `components/` в `screens/` вместе с тестом.
- `useOnlineStatus` вынесен в собственный хук и переписан на `useSyncExternalStore`.
- Общий тип `AsyncState` вынесен из `useSession.ts` в `src/hooks/asyncState.ts`; `MembersHandle` объявлен рядом с `useMembers`.
- Поведение, маршруты, тексты, API-контракты и набор тестов не меняются; новых зависимостей нет.
- `AccountScreen` не разделяется: это один компонент с одной ответственностью; вынос карточек потребовал бы передавать в них более десяти пропсов без выигрыша. Решение зафиксировано в `design.md`.

## Capabilities

### New Capabilities

Нет: изменение не меняет наблюдаемое поведение.

### Modified Capabilities

Нет: требования спецификаций не меняются. В `.openspec.yaml` установлено `skip_specs: true` — это чистый рефакторинг структуры.

## Impact

- **Код:** `web/src/App.tsx`, `web/src/screens/SpaceScreen.tsx`, новые `web/src/screens/space/*`, новый `web/src/screens/ScreenOutlet.tsx`, `web/src/screens/SystemStatus.tsx` (перенос), новые `web/src/components/CSRFRecoveryBanner.tsx` и `web/src/components/PendingDeletionBanner.tsx`, хуки `useSession`, `useMembers`, новые `asyncState.ts` и `useOnlineStatus.ts`, импорты `AsyncState` в шести хуках.
- **Тесты:** файлы тестов не переписываются; `SystemStatus.test.tsx` переезжает вместе с компонентом. Ожидается тот же результат — 17 файлов, 164 теста.
- **Вне scope:** поведение экранов, тексты, маршруты, `web/src/api`, backend, gateway, спецификации, `PROJECT.md`, `STATE.md`.

## Статус

Реализовано 2026-12-02 по прямому указанию владельца, опубликовано коммитом `50ce12a91055334813155bc14f6aa0220bacd45c` (`refactor(web): align client structure with component rules`). Повторные проверки в отдельной сессии: `pnpm typecheck`, `pnpm lint`, `pnpm build`, `verify:dist` и `verify:secrets` — PASS; `pnpm test` — 17 файлов, 164 теста PASS; HTTP E2E 96/96, браузерный прогон 36/36, дополнительная браузерная матрица 27/27; `openspec validate --all --strict` — 9 passed, 0 failed. Владелец принял все 14 задач 2026-12-02 и разрешил архивацию; change архивируется штатным CLI 2026-12-02. Спецификации не изменяются (`skip_specs: true`).

