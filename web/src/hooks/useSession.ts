import { useEffect, useState, useSyncExternalStore } from 'react'
import { ensureSessionLoaded } from '../api/auth'
import { getSessionSnapshot, subscribeSession, type SessionSnapshot } from '../api/session'

/** Загружает сессию один раз и отдаёт её текущее состояние. */
export function useSession(): SessionSnapshot {
  const snapshot = useSyncExternalStore(subscribeSession, getSessionSnapshot, getSessionSnapshot)

  useEffect(() => {
    void ensureSessionLoaded()
  }, [])

  return snapshot
}

/** Повторная загрузка сессии после недоступности Core API. */
export function retrySession(): void {
  void ensureSessionLoaded(true)
}

export type AsyncState<T> =
  | { status: 'loading' }
  | { status: 'ready'; value: T }
  | { status: 'error'; error: unknown }

/** Состояние браузера онлайн/офлайн. */
export function useOnlineStatus(): boolean {
  const [online, setOnline] = useState(() => navigator.onLine)
  useEffect(() => {
    const update = () => setOnline(navigator.onLine)
    window.addEventListener('online', update)
    window.addEventListener('offline', update)
    return () => {
      window.removeEventListener('online', update)
      window.removeEventListener('offline', update)
    }
  }, [])
  return online
}
