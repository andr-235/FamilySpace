// Транспорт учётной записи и загрузка серверной сессии.
//
// Пароль и CSRF-токены не сохраняются: пароль уходит одним JSON-телом, токен
// живёт в памяти модуля сессии.

import { ApiError, ProtocolError, apiRequest, describeError } from './http'
import { CSRFError, recoverSessionCSRF } from './csrf'
import { parseMe, parseSessionPayload } from './me.parse'
import type { Me, SessionPayload } from './me.types'
import {
  getSessionCSRF,
  getSessionSnapshot,
  sessionGeneration,
  setSessionAnonymous,
  setSessionAuthenticated,
  setSessionCSRF,
  setSessionCSRFError,
  setSessionLoading,
  setSessionUnavailable,
  updateSessionMe,
} from './session'

let bootstrapPromise: Promise<void> | null = null

/** Доавторизационная CSRF-пара: cookie ставит сервер, токен живёт в памяти. */
export async function fetchPreAuthCSRF(path: '/auth/csrf' | '/setup/csrf'): Promise<string> {
  const value = await apiRequest(path)
  if (typeof value !== 'object' || value === null) {
    throw new ProtocolError('Сервис вернул некорректную CSRF-пару')
  }
  const token = (value as Record<string, unknown>).csrf_token
  if (typeof token !== 'string' || token === '') {
    throw new ProtocolError('Сервис вернул некорректную CSRF-пару')
  }
  return token
}

async function loadSession(): Promise<void> {
  const generation = sessionGeneration()
  setSessionLoading()
  let me: Me | null
  try {
    const value = await apiRequest('/me')
    me = parseMe(value)
  } catch (error) {
    if (generation !== sessionGeneration()) return
    if (error instanceof ApiError && error.status === 401) {
      setSessionAnonymous(null)
      return
    }
    setSessionUnavailable(describeError(error).message)
    return
  }
  if (generation !== sessionGeneration()) return
  if (me === null) {
    setSessionUnavailable('Сервис вернул некорректный ответ.')
    return
  }

  // После F5 сессия действительна, но CSRF утрачен. Восстановление не
  // создаёт сессию; 401 означает отзыв, остальные ошибки — недоступность.
  try {
    const csrf = await recoverSessionCSRF()
    if (generation !== sessionGeneration()) return
    setSessionAuthenticated(me, csrf)
  } catch (error) {
    if (generation !== sessionGeneration()) return
    if (error instanceof CSRFError && error.status === 401) {
      setSessionAnonymous('Сессия истекла. Войдите снова.')
      return
    }
    setSessionAuthenticated(me, null, describeCSRFError(error))
  }
}

function describeCSRFError(error: unknown): string {
  if (error instanceof CSRFError && error.status === 503) {
    return 'Не удалось восстановить защитный токен: сервис временно недоступен. Повторите проверку.'
  }
  if (error instanceof CSRFError && error.status === 403) {
    return 'Не удалось восстановить защитный токен. Повторите проверку.'
  }
  return 'Не удалось восстановить защитный токен: нет связи с сервисом. Повторите проверку.'
}

/** Повторная попытка восстановить CSRF без повторного входа. */
export async function retrySessionCSRF(): Promise<void> {
  if (getSessionSnapshot().status !== 'authenticated') return
  const generation = sessionGeneration()
  try {
    const token = await recoverSessionCSRF()
    if (generation !== sessionGeneration()) return
    setSessionCSRF(token)
  } catch (error) {
    if (generation !== sessionGeneration()) return
    if (error instanceof CSRFError && error.status === 401) {
      setSessionAnonymous('Сессия истекла. Войдите снова.')
      return
    }
    setSessionCSRFError(describeCSRFError(error))
  }
}

/**
 * Однократная загрузка сессии при старте приложения. Повторный вызов после
 * ошибки выполняется с force=true (кнопка «Повторить»).
 */
export function ensureSessionLoaded(force = false): Promise<void> {
  if (force) bootstrapPromise = null
  if (bootstrapPromise === null) bootstrapPromise = loadSession()
  return bootstrapPromise
}

export async function refreshMe(): Promise<Me | null> {
  const generation = sessionGeneration()
  try {
    const value = await apiRequest('/me', { expiryOn401: true })
    const me = parseMe(value)
    if (me === null || generation !== sessionGeneration()) return null
    updateSessionMe(me)
    return me
  } catch {
    return null
  }
}

export async function login(loginValue: string, password: string): Promise<SessionPayload> {
  const csrfToken = await fetchPreAuthCSRF('/auth/csrf')
  const value = await apiRequest('/auth/login', {
    method: 'POST',
    body: { csrf_token: csrfToken, login: loginValue, password },
  })
  const payload = parseSessionPayload(value)
  if (payload === null) throw new ProtocolError()
  setSessionAuthenticated(payload, payload.csrfToken)
  return payload
}

const LOGOUT_INCOMPLETE =
  'Выход из интерфейса выполнен, но серверную сессию завершить не удалось. ' +
  'Она останется действующей до истечения срока.'

export async function logout(): Promise<void> {
  let revoked = false
  try {
    await apiRequest('/auth/logout', {
      method: 'POST',
      body: {},
      csrf: true,
      expiryOn401: true,
    })
    revoked = true
  } catch (error) {
    // 401 означает, что сессия уже недействительна: серверный отзыв не нужен.
    if (error instanceof ApiError && error.status === 401) revoked = true
  } finally {
    // Локальное состояние очищается и при отказе: защищённые данные не должны
    // оставаться на экране. Но отказ не выдаётся за завершённый выход.
    setSessionAnonymous(revoked ? null : LOGOUT_INCOMPLETE)
  }
}

export async function changePassword(
  currentPassword: string,
  newPassword: string,
): Promise<void> {
  await apiRequest('/auth/password', {
    method: 'POST',
    body: { current_password: currentPassword, new_password: newPassword },
    csrf: true,
    expiryOn401: true,
  })
}

export async function reissueRecoveryCodes(currentPassword: string): Promise<string[]> {
  const value = await apiRequest('/auth/recovery-codes/reissue', {
    method: 'POST',
    body: { current_password: currentPassword },
    csrf: true,
    expiryOn401: true,
  })
  const record = value
  if (typeof record !== 'object' || record === null || Array.isArray(record)) {
    throw new ProtocolError()
  }
  const codesValue = (record as Record<string, unknown>).recovery_codes
  if (!Array.isArray(codesValue)) {
    throw new ProtocolError()
  }
  const codes: string[] = []
  for (const code of codesValue) {
    if (typeof code !== 'string' || code === '') throw new ProtocolError()
    codes.push(code)
  }
  return codes
}

/** CSRF-токен текущей сессии. null означает, что нужен повторный вход. */
export function hasSessionCSRF(): boolean {
  return getSessionCSRF() !== null
}
