import { useCallback, useEffect, useState } from 'react'
import { fetchCurrentInvitation } from '../api/space'
import type { InvitationState } from '../api/space.types'
import type { AsyncState } from './asyncState'

interface StoredState {
  revision: number
  state: AsyncState<InvitationState | null>
}

/** Текущее приглашение с сервера: null означает, что действующего нет. */
export function useInvitationState(enabled = true): {
  state: AsyncState<InvitationState | null>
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

    fetchCurrentInvitation(controller.signal)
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
