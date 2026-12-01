import { useCallback, useEffect, useState } from 'react'
import { fetchMembers } from '../api/space'
import type { Member } from '../api/space.types'
import type { AsyncState } from './asyncState'

interface StoredState {
  revision: number
  state: AsyncState<Member[]>
}

/** Действующий состав пространства с сервера; логины не запрашиваются. */
export function useMembers(enabled = true): {
  state: AsyncState<Member[]>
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

    fetchMembers(controller.signal)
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

/** Состояние состава пространства, общее для экрана и карточек. */
export type MembersHandle = ReturnType<typeof useMembers>
