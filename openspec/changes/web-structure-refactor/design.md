# Design: web-structure-refactor

## Context

Рефакторинг затрагивает только клиент FamilySpace (`web/src`) и не меняет поведение. Источники требований:

- `AGENTS.md` §8: один компонент — один файл, имя файла совпадает с именем компонента; `components/` — презентационные компоненты, `screens/` — экраны, `hooks/` — хуки `use*`; файл, где одновременно лежат несколько независимых компонентов, разделяется в том же изменении.
- react.dev, «Importing and Exporting Components»: один компонент на файл, имя файла = имя компонента, осмысленные имена, без анонимного `export default`.
- react.dev, «Thinking in React»: компонент отвечает за одно; при росте — декомпозиция.
- react.dev, «Reusing Logic with Custom Hooks»: хук в отдельном файле `use*`, `useSyncExternalStore` для внешнего стора.

Текущее состояние: `SpaceScreen.tsx` — 582 строки и 5 компонентов; `App.tsx` — 319 строк, 2 компонента и диспетчер экранов; `SystemStatus` — экран маршрута в `components/`; `useSession.ts` — хук, `AsyncState` и `retrySession`; `useOnlineStatus` — `useState` + подписка в Effect.

## Goals / Non-Goals

**Goals:**

- Один компонент — один файл для всех вынесенных сущностей; имена файлов совпадают с именами компонентов.
- Экраны маршрутов — в `screens/`, презентационные блоки и баннеры — в `components/`, хуки — в `hooks/`.
- Слои без обратных зависимостей: `components/` не импортирует `screens/`.
- Поведение, тексты, маршруты и API не меняются; все существующие тесты проходят без правок.
- `pnpm typecheck`, `pnpm lint`, `pnpm test` — PASS.

**Non-Goals:**

- Изменение продуктового поведения, разметки и текстов.
- Новые библиотеки, состояния, контексты или провайдеры.
- Разделение `AccountScreen` и `ServiceStatusPanel`/`StatusCheckList`.
- Изменение `openspec/specs`, `PROJECT.md`, `STATE.md`, backend и gateway.

## Decisions

### 1. Карточки экрана пространства — в `src/screens/space/`

Вынесены `MembersCard`, `PendingDeletionCard`, `InvitationCard`, `TransferCard`, `DeletionLinkCard` и общий тип `Note`. Причины: карточки одноразовые и принадлежат экрану, вызывают его действия (`cancelDeletion`, `createInvitation`, `initiateOwnershipTransfer`) и принимают его handle-типы. В `components/` их класть нельзя: тогда папка презентационных компонентов начнёт зависеть от экранных состояний и действий, а правило «`components/` не импортирует `screens/`» станет невыполнимым. Отдельная папка `space/` не смешивает карточки с самостоятельными экранами.

`PendingDeletion` переименован в `PendingDeletionCard`: имя отражает карточку и не путается с `PendingDeletionBanner`.

`Note` — один общий тип для трёх карточек вместо трёх копий. `MembersHandle` объявлен в `hooks/useMembers.ts` по образцу существующего `TransferStateHandle`, а не в экране.

Альтернатива «оставить в одном файле, это разрешено React» отклонена: нарушает явное правило проекта и повторяет исходную проблему при следующем росте экрана.

### 2. Диспетчер экранов — `src/screens/ScreenOutlet.tsx`

`renderScreen` был функцией внутри `App.tsx`. Он превращён в компонент `ScreenOutlet` в `screens/`: это компонент, поэтому имя файла с заглавной буквы; он живёт в слое экранов, потому что импортирует все экраны, и не может находиться в `components/` без обратной зависимости. `App` остаётся владельцем маршрутизации и сессии, но не содержит разметки чужих экранов.

Альтернатива «оставить `renderScreen` в `App`» отклонена: корневой файл должен оставаться точкой входа, а не реестром экранов.

### 3. Баннеры — в `src/components/`

`CSRFRecoveryBanner` и `PendingDeletionBanner` — самодостаточные презентационные блоки на `ModeBanner`, без импортов из `screens/`. Они переносятся как есть, без изменения разметки и поведения.

### 4. `SystemStatus` — в `src/screens/`

Маршрут `/status` — такой же экран, как остальные; он собирает данные через `useServiceStatus` и рендерит `main`. Переносится вместе с тестом; `ServiceStatusPanel` и `StatusCheckList` остаются в `components/`, потому что это презентационные блоки с единственным потребителем.

### 5. `useOnlineStatus` — отдельный файл на `useSyncExternalStore`

`useSession.ts` оставляет только сессию и `retrySession`. `useOnlineStatus` переезжает в `hooks/useOnlineStatus.ts` и реализуется через `useSyncExternalStore` с подпиской на `online`/`offline` и серверным снимком `true` — так рекомендует документация React для внешнего стора, и так уже сделан `usePathname` в `router.ts`. Начальное значение остаётся `navigator.onLine`; поведение баннера «Нет соединения» не меняется.

### 6. `AsyncState` — `src/hooks/asyncState.ts`

Тип используется шестью хуками и экранами; его дом — слой хуков, а не файл конкретного хука. Импорты обновляются механически.

### 7. `AccountScreen` не разделяется

Это один компонент с одной ответственностью («собственный аккаунт»). Карточки внутри — разметка, связанная с пятью независимыми группами состояния экрана; вынос потребовал бы 10+ пропсов и колбэков на каждую карточку без изменения поведения. Правило «один компонент — один файл» соблюдено, размер файла сам по себе нарушением не является.

## Risks / Trade-offs

- Перенос файлов может сломать относительные импорты — снимается `pnpm typecheck` и `pnpm test`.
- `useSyncExternalStore` меняет способ чтения `navigator.onLine`, а не результат; в jsdom начальное значение `true`, тесты сети не подменяют `navigator.onLine` — снимается прогоном тестов.
- Дублирование структуры папок (`screens/space/`) — принято, потому что карточки принадлежат экрану и не переиспользуются.

## Migration Plan

1. Хуки: `asyncState.ts`, `useOnlineStatus.ts`, `useMembers` с `MembersHandle`, обновление импортов.
2. Компоненты: два баннера.
3. Экраны: `screens/space/*`, тонкий `SpaceScreen`, `ScreenOutlet`, `App`.
4. Перенос `SystemStatus` и теста.
5. Проверки: `pnpm typecheck`, `pnpm lint`, `pnpm test`, `openspec validate --all --strict`.

Откат — обратный перенос файлов; данные и схема не затрагиваются.
