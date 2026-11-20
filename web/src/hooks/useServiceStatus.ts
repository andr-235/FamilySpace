import { useEffect, useState } from 'react'
import { fetchServiceStatus, type ServiceStatus } from '../api/status'

/** Состояние области сервиса: запрос выполняется или уже завершён. */
export type ServiceViewState = { state: 'loading' } | ServiceStatus

const FALLBACK_ERROR = 'Сервис недоступен: непредвиденная ошибка'

/**
 * Запрашивает состояние одного сервиса при монтировании.
 *
 * Каждый вызов владеет собственным AbortController: размонтирование (включая
 * повторный запуск эффекта в StrictMode) отменяет запрос и запрещает
 * обновление состояния из устаревшего ответа.
 */
export function useServiceStatus(url: string): ServiceViewState {
  const [view, setView] = useState<ServiceViewState>({ state: 'loading' })

  useEffect(() => {
    const controller = new AbortController()
    let active = true

    fetchServiceStatus(url, controller.signal)
      .then((status) => {
        if (active) {
          setView(status)
        }
      })
      .catch(() => {
        if (!active || controller.signal.aborted) {
          return
        }
        setView({ state: 'unreachable', version: null, checks: [], reason: FALLBACK_ERROR })
      })

    return () => {
      active = false
      controller.abort()
    }
  }, [url])

  return view
}
