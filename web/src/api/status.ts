// Транспорт публичной сводки состояния сервисов.
//
// По умолчанию Core API публикуется как /api/v1/status, Chat — как
// /chat/v1/status; базовые префиксы задаются публичной конфигурацией сборки.
// Адреса относительные: запросы уходят на собственный origin, без имён хостов
// и портов. Пробы /healthz и /readyz наружу не публикуются и здесь не
// используются.

import { parseStatusPayload } from './status.parse'
import type { ServiceStatus } from './status.types'

export type {
  CheckState,
  ServiceState,
  StatusCheck,
  ServiceStatus,
} from './status.types'

export { CHAT_STATUS_URL, CORE_STATUS_URL } from './config'

const NETWORK_ERROR = 'Сервис недоступен: сетевая ошибка'
const INVALID_PAYLOAD_ERROR = 'Сервис недоступен: некорректный ответ API'
const CONTRACT_MISMATCH_ERROR = 'Сервис недоступен: ответ не соответствует контракту API'

function unreachable(reason: string): ServiceStatus {
  return { state: 'unreachable', version: null, checks: [], reason }
}

function isAbortError(error: unknown): boolean {
  return (
    typeof error === 'object' &&
    error !== null &&
    (error as { name?: unknown }).name === 'AbortError'
  )
}

/**
 * Запрашивает /v1/status одного сервиса и приводит ответ к состоянию экрана.
 *
 * HTTP 503 с валидным degraded — штатная деградация, а не сетевая ошибка.
 * Отмена запроса пробрасывается исключением, чтобы вызывающая сторона не
 * обновляла состояние после размонтирования.
 */
export async function fetchServiceStatus(
  url: string,
  signal?: AbortSignal,
): Promise<ServiceStatus> {
  let response: Response
  try {
    response = await fetch(url, {
      signal,
      headers: { Accept: 'application/json' },
    })
  } catch (error) {
    if (signal?.aborted || isAbortError(error)) {
      throw error
    }
    return unreachable(NETWORK_ERROR)
  }

  // 502 от gateway и любой неожиданный код — недоступность, а не успех.
  if (response.status !== 200 && response.status !== 503) {
    return unreachable(`Сервис недоступен: HTTP ${response.status}`)
  }

  let body: string
  try {
    body = await response.text()
  } catch (error) {
    if (signal?.aborted || isAbortError(error)) {
      throw error
    }
    return unreachable(NETWORK_ERROR)
  }

  const payload = parseStatusPayload(body)
  if (payload === null) {
    return unreachable(INVALID_PAYLOAD_ERROR)
  }

  if (response.status === 200 && payload.status === 'ok') {
    return { state: 'ok', version: payload.version, checks: payload.checks, reason: null }
  }

  if (response.status === 503 && payload.status === 'degraded') {
    return {
      state: 'degraded',
      version: payload.version,
      checks: payload.checks,
      reason: null,
    }
  }

  // HTTP 200 с degraded или 503 с ok — противоречие: успех не показывается.
  return unreachable(CONTRACT_MISMATCH_ERROR)
}
