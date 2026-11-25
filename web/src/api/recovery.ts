// Восстановление доступа по резервному коду.
//
// Код и recovery grant не сохраняются: код уходит в теле запроса, grant живёт
// только в HttpOnly cookie `fs_recovery` и не читается JavaScript.

import { fetchPreAuthCSRF } from './auth'
import { ProtocolError, apiRequest } from './http'
import { parseSessionPayload } from './me.parse'
import type { SessionPayload } from './me.types'
import { setSessionAuthenticated } from './session'

export interface RecoveryStarted {
  expiresAt: string
}

export async function verifyRecoveryCode(code: string): Promise<RecoveryStarted> {
  const csrfToken = await fetchPreAuthCSRF('/auth/csrf')
  const value = await apiRequest('/auth/recovery/verify', {
    method: 'POST',
    body: { csrf_token: csrfToken, code },
  })
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new ProtocolError()
  }
  const record = value as Record<string, unknown>
  if (
    record.status !== 'recovery_started' ||
    typeof record.expires_at !== 'string' ||
    !Number.isFinite(Date.parse(record.expires_at))
  ) {
    throw new ProtocolError()
  }
  return { expiresAt: record.expires_at }
}

export interface RecoveryCompleted {
  session: SessionPayload | null
}

/**
 * Шаг установки нового пароля. Если сервер сменил пароль, но не выдал сессию,
 * возвращается session=null и пользователь входит обычным способом.
 */
export async function completeRecovery(newPassword: string): Promise<RecoveryCompleted> {
  // Новая доавторизационная пара: grant действует 15 минут независимо от неё.
  const csrfToken = await fetchPreAuthCSRF('/auth/csrf')
  const value = await apiRequest('/auth/recovery/password', {
    method: 'POST',
    body: { csrf_token: csrfToken, new_password: newPassword },
  })
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new ProtocolError()
  }
  const record = value as Record<string, unknown>
  if (record.status !== 'password_changed') {
    throw new ProtocolError()
  }
  if (record.reauthentication_required === true || record.csrf_token === undefined) {
    return { session: null }
  }
  const session = parseSessionPayload(value)
  if (session === null) {
    return { session: null }
  }
  setSessionAuthenticated(session, session.csrfToken)
  return { session }
}
