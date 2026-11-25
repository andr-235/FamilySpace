import { useCallback, useEffect, useState } from 'react'
import { fetchOwnershipTransfer } from '../api/space'
import type { TransferState } from '../api/space.types'
import type { AsyncState } from './useSession'

interface StoredState {
  revision: number
  state: AsyncState<TransferState | null>
}

/** Действующая передача владения с сервера: null означает, что её нет. */
export interface TransferStateHandle {
  state: AsyncState<TransferState | null>
  refresh: () => void
}

export function useOwnershipTransfer(enabled = true): TransferStateHandle {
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

    fetchOwnershipTransfer(controller.signal)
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
