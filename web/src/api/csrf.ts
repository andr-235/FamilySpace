// Восстановление сессионного CSRF после перезагрузки (ADR 0014).
//
// Маршрут возвращает стабильный производный токен для действующей cookie
// сессии. Токен остаётся только в памяти вкладки; запрос не создаёт сессию и
// не продлевает абсолютный срок.

import { coreApiPath } from './config'

/** Ошибка восстановления CSRF: недействительная сессия, отказ или протокол. */
export class CSRFError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'CSRFError'
    this.status = status
    this.code = code
  }
}

function envelope(body: string): { code: string; message: string } | null {
  let value: unknown
  try {
    value = JSON.parse(body)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const record = value as Record<string, unknown>
  if (typeof record.code !== 'string' || typeof record.message !== 'string') return null
  return { code: record.code, message: record.message }
}

/**
 * Запрашивает производный CSRF текущей сессии. Бросает CSRFError, чтобы
 * вызывающая сторона отличала 401 от сетевой ошибки и 503.
 */
export async function recoverSessionCSRF(signal?: AbortSignal): Promise<string> {
  let response: Response
  try {
    response = await fetch(coreApiPath('/auth/session/csrf'), {
      method: 'GET',
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
      cache: 'no-store',
      signal,
    })
  } catch (error) {
    if (error instanceof DOMException && error.name === 'AbortError') throw error
    if (signal?.aborted === true) throw error
    throw new CSRFError(0, 'network', 'Сервис недоступен: сетевая ошибка')
  }

  if (!response.ok) {
    const text = await response.text().catch(() => '')
    const parsed = envelope(text)
    throw new CSRFError(
      response.status,
      parsed?.code ?? 'unexpected_response',
      parsed?.message ?? `Сервис недоступен: HTTP ${response.status}`,
    )
  }

  let value: unknown
  try {
    value = await response.json()
  } catch {
    throw new CSRFError(0, 'protocol', 'Сервис вернул некорректный CSRF-ответ')
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new CSRFError(0, 'protocol', 'Сервис вернул некорректный CSRF-ответ')
  }
  const token = (value as Record<string, unknown>).csrf_token
  if (typeof token !== 'string' || token === '') {
    throw new CSRFError(0, 'protocol', 'Сервис вернул некорректный CSRF-ответ')
  }
  return token
}
