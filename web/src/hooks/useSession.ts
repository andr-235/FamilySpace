import { useEffect, useSyncExternalStore } from 'react'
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
