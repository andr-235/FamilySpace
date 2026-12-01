# Tasks

## 1. Хуки и общие типы

- [x] 1.1 Вынести `AsyncState` в `web/src/hooks/asyncState.ts` и обновить импорты в шести хуках и потребителях
- [x] 1.2 Вынести `useOnlineStatus` в `web/src/hooks/useOnlineStatus.ts` и переписать на `useSyncExternalStore`; убрать его из `useSession.ts`
- [x] 1.3 Объявить `MembersHandle` в `web/src/hooks/useMembers.ts` и использовать его в карточках вместо локального типа экрана

## 2. Компоненты и диспетчер экранов

- [x] 2.1 Вынести `CSRFRecoveryBanner` в `web/src/components/CSRFRecoveryBanner.tsx`
- [x] 2.2 Вынести `PendingDeletionBanner` в `web/src/components/PendingDeletionBanner.tsx`
- [x] 2.3 Вынести диспетчер экранов в `web/src/screens/ScreenOutlet.tsx` и использовать его в `App.tsx`

## 3. Экран пространства

- [x] 3.1 Вынести `MembersCard`, `PendingDeletionCard`, `InvitationCard`, `TransferCard`, `DeletionLinkCard` и тип `Note` в `web/src/screens/space/`
- [x] 3.2 Оставить в `web/src/screens/SpaceScreen.tsx` только экран: состояние, заголовок, композиция карточек

## 4. Перенос экрана состояния

- [x] 4.1 Перенести `SystemStatus.tsx` и `SystemStatus.test.tsx` из `components/` в `screens/`, поправить относительные импорты

## 5. Проверки

- [x] 5.1 `corepack pnpm typecheck` — PASS
- [x] 5.2 `corepack pnpm lint` — PASS
- [x] 5.3 `corepack pnpm test` — 17 файлов, 164 теста PASS, правок тестов нет
- [x] 5.4 `openspec validate --all --strict --no-interactive` — PASS
- [x] 5.5 Проверить `git status` и diff: только `web/src` и артефакты change, без посторонних правок
