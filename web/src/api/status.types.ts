// Типы публичной сводки /v1/status.
//
// Здесь только контракт: состояния проверок и сервиса. Транспорт и runtime-
// валидация живут в соседних модулях.

/** Состояние проверки зависимости, как его отдаёт /v1/status. */
export type CheckState = 'ok' | 'failed' | 'not_integrated'

/** Состояние сервиса, которое можно показать на экране. */
export type ServiceState = 'ok' | 'degraded' | 'unreachable'

export interface StatusCheck {
  name: string
  state: CheckState
  /** Безопасное описание отказа от сервера; null, если детали нет. */
  detail: string | null
}

export interface ServiceStatus {
  state: ServiceState
  version: string | null
  checks: StatusCheck[]
  /** Причина недоступности; null для состояний ok и degraded. */
  reason: string | null
}

/** Разобранное тело /v1/status; используется парсером и клиентом. */
export interface StatusPayload {
  status: 'ok' | 'degraded'
  version: string | null
  checks: StatusCheck[]
}
