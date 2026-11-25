// Хранилище состояния сессии в памяти вкладки.
//
// Здесь нет localStorage, sessionStorage и IndexedDB: cookie `fs_session`
// принадлежит браузеру (HttpOnly), CSRF-токен живёт только в памяти и после
// перезагрузки восстанавливается через `GET /v1/auth/session/csrf`. Модуль не
// выполняет HTTP-запросов, поэтому не зависит от транспорта.

import type { Me } from './me.types'

export type SessionSnapshot =
  | { status: 'loading' }
  | { status: 'anonymous'; notice: string | null }
  | { status: 'authenticated'; me: Me; csrfError: string | null }
  | { status: 'unavailable'; message: string }

const listeners = new Set<() => void>()

let snapshot: SessionSnapshot = { status: 'loading' }
let csrfToken: string | null = null
let generation = 0
let controller = new AbortController()

function emit(): void {
  for (const listener of listeners) listener()
}

export function subscribeSession(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function getSessionSnapshot(): SessionSnapshot {
  return snapshot
}

/** Номер поколения сессии: устаревший ответ сверяется с ним вызывающей стороной. */
export function sessionGeneration(): number {
  return generation
}

/** Сигнал всех защищённых запросов; прерывается при выходе и истечении сессии. */
export function sessionSignal(): AbortSignal {
  return controller.signal
}

function abandonRequests(): void {
  controller.abort()
  controller = new AbortController()
  generation += 1
}

export function setSessionLoading(): void {
  snapshot = { status: 'loading' }
  emit()
}

export function setSessionAuthenticated(
  me: Me,
  csrf: string | null,
  csrfError: string | null = null,
): void {
  // Новая сессия делает недействительными ответы, начатые для предыдущей:
  // устаревшее восстановление CSRF не должно привязаться к новому аккаунту.
  generation += 1
  csrfToken = csrf
  snapshot = { status: 'authenticated', me, csrfError }
  emit()
}

export function setSessionAnonymous(notice: string | null = null): void {
  csrfToken = null
  abandonRequests()
  snapshot = { status: 'anonymous', notice }
  emit()
}

export function setSessionUnavailable(message: string): void {
  csrfToken = null
  abandonRequests()
  snapshot = { status: 'unavailable', message }
  emit()
}

/**
 * Обновляет данные текущей сессии после действия, не теряя CSRF-токен.
 * Используется после передачи владения другим участником или смены ролей.
 */
export function updateSessionMe(me: Me): void {
  if (snapshot.status !== 'authenticated') return
  snapshot = { status: 'authenticated', me, csrfError: snapshot.csrfError }
  emit()
}

/** Сохраняет восстановленный CSRF и снимает ошибку восстановления. */
export function setSessionCSRF(token: string): void {
  // Устаревший ответ не должен привязать токен к анонимной или новой сессии.
  if (snapshot.status !== 'authenticated') return
  csrfToken = token
  if (snapshot.csrfError !== null) {
    snapshot = { status: 'authenticated', me: snapshot.me, csrfError: null }
    emit()
  }
}

/** Ошибка восстановления CSRF не означает отзыв сессии. */
export function setSessionCSRFError(message: string): void {
  csrfToken = null
  if (snapshot.status === 'authenticated') {
    snapshot = { status: 'authenticated', me: snapshot.me, csrfError: message }
    emit()
  }
}

export function getSessionCSRF(): string | null {
  return csrfToken
}

/**
 * Истечение уже существующей сессии. Отличается от отсутствия сессии при
 * первой загрузке: сообщение «Сессия истекла» показывается только здесь.
 */
export function expireSession(): void {
  if (snapshot.status !== 'authenticated') return
  setSessionAnonymous('Сессия истекла. Войдите снова.')
}

/**
 * Локальный отказ от сессии без серверного вызова. Оставлен для аварийного
 * сброса состояния, когда серверный CSRF восстановить не удалось.
 */
export function discardLocalSession(): void {
  setSessionAnonymous(null)
}
