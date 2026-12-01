import { useCallback, useEffect, useState } from 'react'
import { fetchNotifications } from '../api/space'
import type { NotificationItem } from '../api/space.types'
import type { AsyncState } from './asyncState'

interface StoredState {
  revision: number
  state: AsyncState<NotificationItem[]>
}

/** Уведомления аккаунта с возможностью перезапросить после действия. */
export function useNotifications(enabled = true): {
  state: AsyncState<NotificationItem[]>
  refresh: () => void
} {
  const [revision, setRevision] = useState(0)
  const [stored, setStored] = useState<StoredState>({
    revision: 0,
    state: { status: 'loading' },
  })
  const refresh = useCallback(() => setRevision((value) => value + 1), [])

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    let active = true

    fetchNotifications(controller.signal)
      .then((value) => {
        if (active) setStored({ revision, state: { status: 'ready', value } })
      })
      .catch((error: unknown) => {
        if (!active || controller.signal.aborted) return
        setStored({ revision, state: { status: 'error', error } })
      })

    return () => {
      active = false
      controller.abort()
    }
  }, [enabled, revision])

  return {
    state: stored.revision === revision ? stored.state : { status: 'loading' },
    refresh,
  }
}
