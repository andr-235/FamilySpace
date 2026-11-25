// Активация приглашения.
//
// Токен приходит во fragment ссылки, сразу переносится в тело POST и удаляется
// из адресной строки. Ни URL с токеном, ни сам токен не сохраняются.

import { fetchPreAuthCSRF } from './auth'
import { ProtocolError, apiRequest } from './http'
import { parseSessionPayload } from './me.parse'
import type { SessionPayload } from './me.types'
import { setSessionAuthenticated } from './session'

const TOKEN_PATTERN = /^[A-Za-z0-9_-]{43}$/

/** Читает токен из fragment: `#token=...` или `#...`. */
export function readInvitationToken(hash: string): string | null {
  const value = hash.startsWith('#') ? hash.slice(1) : hash
  if (value === '') return null
  const params = new URLSearchParams(value)
  const token = params.get('token') ?? value
  return TOKEN_PATTERN.test(token) ? token : null
}

export interface ActivationResult {
  session: SessionPayload | null
  sessionIssued: boolean
  recoveryCodes: string[]
}

function readRecoveryCodes(record: Record<string, unknown>): string[] | null {
  const value = record.recovery_codes
  if (!Array.isArray(value) || value.length !== 10) return null
  const codes: string[] = []
  for (const code of value) {
    if (typeof code !== 'string' || code === '') return null
    codes.push(code)
  }
  return codes
}

export async function activateInvitation(input: {
  token: string
  login: string
  displayName: string
  password: string
}): Promise<ActivationResult> {
  const csrfToken = await fetchPreAuthCSRF('/auth/csrf')
  const value = await apiRequest('/invitations/activate', {
    method: 'POST',
    body: {
      csrf_token: csrfToken,
      token: input.token,
      login: input.login,
      display_name: input.displayName,
      password: input.password,
    },
  })
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new ProtocolError()
  }
  const record = value as Record<string, unknown>
  if (record.status !== 'activated' || typeof record.session_issued !== 'boolean') {
    throw new ProtocolError()
  }
  const recoveryCodes = readRecoveryCodes(record)
  if (recoveryCodes === null) throw new ProtocolError()
  if (record.session_issued) {
    const session = parseSessionPayload(value)
    if (session === null) throw new ProtocolError()
    setSessionAuthenticated(session, session.csrfToken)
    return { session, sessionIssued: true, recoveryCodes }
  }
  return { session: null, sessionIssued: false, recoveryCodes }
}
