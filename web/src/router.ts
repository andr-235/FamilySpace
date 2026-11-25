// Клиентский роутер на History API.
//
// Библиотека роутинга не добавляется: маршрутов этапа 2 немного, а gateway уже
// отдаёт index.html для клиентских путей. Модуль хранит текущий pathname и
// сообщает об изменениях подписчикам.

import { useSyncExternalStore } from 'react'

export type RouteName =
  | 'setup'
  | 'login'
  | 'recover'
  | 'invite'
  | 'overview'
  | 'account'
  | 'space'
  | 'member-remove'
  | 'transfer'
  | 'space-delete'
  | 'export'
  | 'status'
  | 'not-found'

const listeners = new Set<() => void>()
let pathname = normalize(window.location.pathname)

function normalize(path: string): string {
  if (path === '') return '/'
  const withoutTrailing = path.replace(/\/+$/, '')
  return withoutTrailing === '' ? '/' : withoutTrailing
}

function emit(): void {
  for (const listener of listeners) listener()
}

window.addEventListener('popstate', () => {
  pathname = normalize(window.location.pathname)
  emit()
})

export function parseMemberRemovalId(path: string): string | null {
  const match = /^\/space\/remove-member\/([0-9a-fA-F-]{36})$/.exec(path)
  return match === null ? null : match[1]
}

export function parseRoute(path: string): RouteName {
  if (parseMemberRemovalId(path) !== null) return 'member-remove'
  switch (path) {
    case '/setup':
      return 'setup'
    case '/login':
      return 'login'
    case '/recover':
      return 'recover'
    case '/invite':
      return 'invite'
    case '/':
      return 'overview'
    case '/account':
      return 'account'
    case '/space':
      return 'space'
    case '/transfer':
      return 'transfer'
    case '/space/delete':
      return 'space-delete'
    case '/export':
      return 'export'
    case '/status':
      return 'status'
    default:
      return 'not-found'
  }
}

export function navigate(to: string, options: { replace?: boolean } = {}): void {
  const target = normalize(to)
  if (target === pathname) return
  if (options.replace === true) {
    window.history.replaceState(null, '', target)
  } else {
    window.history.pushState(null, '', target)
  }
  pathname = target
  emit()
}

export function currentPathname(): string {
  return pathname
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function usePathname(): string {
  return useSyncExternalStore(subscribe, currentPathname, currentPathname)
}
