import { useEffect, useState } from 'react'
import { fetchSetupAvailability, type SetupAvailability } from '../api/setup'
import type { AsyncState } from './asyncState'

/**
 * Проверка мастера первоначальной настройки. 404 означает завершённую
 * настройку, а не ошибку; сетевая ошибка — состояние недоступности.
 */
export function useSetupAvailability(enabled: boolean): AsyncState<SetupAvailability> {
  const [state, setState] = useState<AsyncState<SetupAvailability>>({ status: 'loading' })

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    let active = true

    fetchSetupAvailability(controller.signal)
      .then((value) => {
        if (active) setState({ status: 'ready', value })
      })
      .catch((error: unknown) => {
        if (!active || controller.signal.aborted) return
        setState({ status: 'error', error })
      })

    return () => {
      active = false
      controller.abort()
    }
  }, [enabled])

  return state
}
