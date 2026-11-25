// HTTP-транспорт Core API.
//
// Транспорт отвечает за: относительный путь собственного origin, cookie
// сессии (`HttpOnly`, отправляется браузером), заголовок CSRF, тип контента,
// отмену запроса и единый разбор ошибок. Он не хранит токены и не знает
// экранов.

import { coreApiPath } from './config'
import { recoverSessionCSRF } from './csrf'
import {
  expireSession,
  getSessionCSRF,
  sessionGeneration,
  sessionSignal,
  setSessionCSRF,
} from './session'

/** Ошибка HTTP-ответа с машинным кодом конверта Core API. */
export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

/** Сетевое соединение не установлено: ответа сервера нет. */
export class NetworkError extends Error {
  constructor() {
    super('Сервис недоступен: сетевая ошибка')
    this.name = 'NetworkError'
  }
}

/** Ответ получен, но его формат не соответствует контракту. */
export class ProtocolError extends Error {
  constructor(message = 'Сервис недоступен: некорректный ответ API') {
    super(message)
    this.name = 'ProtocolError'
  }
}

export type ApiMethod = 'GET' | 'POST' | 'DELETE'

export interface ApiRequestOptions {
  method?: ApiMethod
  /** Тело отправляется как JSON. `undefined` означает отсутствие тела. */
  body?: unknown
  /** Добавляет X-CSRF-Token из памяти текущей сессии. */
  csrf?: boolean
  /** 401 очищает защищённое состояние и переводит к входу. */
  expiryOn401?: boolean
  signal?: AbortSignal
  responseType?: 'json' | 'blob' | 'none'
}

function combineSignals(signal: AbortSignal | undefined): AbortSignal {
  const session = sessionSignal()
  if (signal === undefined) return session
  return AbortSignal.any([signal, session])
}

function isAbort(error: unknown): boolean {
  return (
    typeof error === 'object' &&
    error !== null &&
    (error as { name?: unknown }).name === 'AbortError'
  )
}

function parseErrorEnvelope(body: string): { code: string; message: string } | null {
  let value: unknown
  try {
    value = JSON.parse(body)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const record = value as Record<string, unknown>
  const code = typeof record.code === 'string' ? record.code : null
  const message = typeof record.message === 'string' ? record.message : null
  if (code === null || message === null) return null
  return { code, message }
}

/**
 * Выполняет запрос к Core API.
 *
 * Путь указывается относительно префикса Core API, например `/auth/login`.
 * При 401 защищённого запроса сессия помечается истёкшей: вызывающая сторона
 * получает ApiError, а приложение переходит к входу.
 */
export async function apiRequest(
  path: string,
  options: ApiRequestOptions = {},
): Promise<unknown> {
  const method = options.method ?? 'GET'
  const headers: Record<string, string> = { Accept: 'application/json' }

  if (options.csrf === true) {
    const token = getSessionCSRF()
    if (token === null) {
      throw new ApiError(
        0,
        'csrf_unavailable',
        'Защитный токен ещё не восстановлен. Повторите проверку.',
      )
    }
    headers['X-CSRF-Token'] = token
  }

  let body: string | undefined
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(options.body)
  }

  let response: Response
  try {
    response = await fetch(coreApiPath(path), {
      method,
      headers,
      body,
      credentials: 'same-origin',
      cache: 'no-store',
      signal: combineSignals(options.signal),
    })
  } catch (error) {
    if (isAbort(error) || options.signal?.aborted || sessionSignal().aborted) {
      throw error
    }
    throw new NetworkError()
  }

  if (!response.ok) {
    const text = await response.text().catch(() => '')
    const envelope = parseErrorEnvelope(text)
    if (response.status === 401 && options.expiryOn401 === true) {
      expireSession()
    }
    if (response.status === 403 && envelope?.code === 'csrf_invalid') {
      // Токен мог устареть после перехода старой сессии. Обновляем его, но
      // операцию не повторяем: неизвестно, была ли она выполнена. Ответ,
      // начатый для прежней сессии, к новой не применяется.
      const generation = sessionGeneration()
      try {
        const token = await recoverSessionCSRF()
        if (generation === sessionGeneration()) setSessionCSRF(token)
      } catch {
        // Ошибка обновления не заменяет исходный отказ операции.
      }
    }
    throw new ApiError(
      response.status,
      envelope?.code ?? 'unexpected_response',
      envelope?.message ?? `Сервис недоступен: HTTP ${response.status}`,
    )
  }

  if (options.responseType === 'none' || response.status === 204) {
    return null
  }
  if (options.responseType === 'blob') {
    return response.blob()
  }

  const text = await response.text()
  let value: unknown
  try {
    value = text === '' ? null : JSON.parse(text)
  } catch {
    throw new ProtocolError()
  }
  return value
}

/** Безопасный текст ошибки для встроенного alert. */
export function describeError(error: unknown): {
  kind: 'unauthorized' | 'forbidden' | 'conflict' | 'rate' | 'unavailable' | 'error'
  message: string
} {
  if (error instanceof NetworkError) {
    return {
      kind: 'unavailable',
      message: 'Нет ответа от сервиса. Результат запроса неизвестен; проверьте состояние перед повтором.',
    }
  }
  if (error instanceof ProtocolError) {
    return {
      kind: 'unavailable',
      message: 'Сервис вернул некорректный ответ. Результат запроса неизвестен; проверьте состояние.',
    }
  }
  if (error instanceof ApiError) {
    if (error.code === 'csrf_unavailable') {
      return { kind: 'unavailable', message: error.message }
    }
    if (error.code === 'csrf_invalid') {
      return {
        kind: 'conflict',
        message: 'Защитный токен обновлён. Повторите действие.',
      }
    }
    if (error.code === 'reauth_required') {
      return { kind: 'unauthorized', message: error.message }
    }
    if (error.status === 401) {
      if (error.code === 'invalid_credentials') {
        return { kind: 'error', message: 'Неверный логин или пароль.' }
      }
      if (error.code === 'invalid_recovery_code') {
        return { kind: 'error', message: 'Резервный код недействителен.' }
      }
      if (error.code === 'recovery_invalid') {
        return {
          kind: 'error',
          message: 'Процедура восстановления недействительна. Начните заново с резервного кода.',
        }
      }
      return { kind: 'unauthorized', message: 'Сессия истекла. Войдите снова.' }
    }
    if (error.status === 403) {
      return { kind: 'forbidden', message: 'Недостаточно прав.' }
    }
    if (error.status === 409) {
      return { kind: 'conflict', message: error.message }
    }
    if (error.status === 429) {
      return {
        kind: 'rate',
        message: 'Слишком много попыток. Повторите позже.',
      }
    }
    if (error.status === 413) {
      return { kind: 'error', message: error.message }
    }
    if (error.status === 502 || error.status === 503 || error.status === 504) {
      return {
        kind: 'unavailable',
        message: 'Сервис недоступен. Результат запроса не подтверждён; проверьте состояние.',
      }
    }
    if (error.status >= 500) {
      return {
        kind: 'unavailable',
        message: 'Сервис недоступен. Результат запроса не подтверждён; проверьте состояние.',
      }
    }
    // Ошибки валидации Core API содержат безопасную причину на русском языке.
    if (error.status === 400) {
      return { kind: 'error', message: error.message }
    }
    return { kind: 'error', message: error.message }
  }
  return {
    kind: 'unavailable',
    message: 'Сервис недоступен. Результат запроса не подтверждён; проверьте состояние.',
  }
}
