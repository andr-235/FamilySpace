// Транспорт первоначальной настройки.
//
// Мастер доступен только до создания пространства: после настройки Core API
// отвечает 404 на все три маршрута. Клиент не воспроизводит серверную границу
// доверия и не хранит CSRF-токен.

import { fetchPreAuthCSRF } from './auth'
import { ApiError, ProtocolError, apiRequest } from './http'
import { parseMe } from './me.parse'
import type { Me } from './me.types'
import { setSessionAnonymous, setSessionAuthenticated } from './session'

export type SetupAvailability = 'available' | 'configured'

/** 200 `setup_required` — мастер открыт; 404 — настройка завершена. */
export async function fetchSetupAvailability(
  signal?: AbortSignal,
): Promise<SetupAvailability> {
  try {
    const value = await apiRequest('/setup/status', { signal })
    if (
      typeof value === 'object' &&
      value !== null &&
      (value as Record<string, unknown>).status === 'setup_required'
    ) {
      return 'available'
    }
    throw new ProtocolError()
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return 'configured'
    throw error
  }
}

export interface SetupResult {
  login: string
  displayName: string
  recoveryCodes: string[]
  sessionIssued: boolean
}

export async function createOwner(input: {
  login: string
  displayName: string
  password: string
}): Promise<SetupResult> {
  const csrfToken = await fetchPreAuthCSRF('/setup/csrf')
  const value = await apiRequest('/setup', {
    method: 'POST',
    body: {
      csrf_token: csrfToken,
      login: input.login,
      display_name: input.displayName,
      password: input.password,
    },
  })
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new ProtocolError()
  }
  const record = value as Record<string, unknown>
  const codes = record.recovery_codes
  if (
    record.status !== 'configured' ||
    typeof record.login !== 'string' ||
    typeof record.display_name !== 'string' ||
    !Array.isArray(codes) ||
    codes.some((code) => typeof code !== 'string' || code === '')
  ) {
    throw new ProtocolError()
  }

  const csrf = typeof record.csrf_token === 'string' ? record.csrf_token : null
  let me: Me | null = null
  if (csrf !== null) {
    try {
      me = parseMe(await apiRequest('/me'))
    } catch {
      me = null
    }
  }
  if (me !== null && csrf !== null) {
    setSessionAuthenticated(me, csrf)
  } else {
    // Настройка уже завершена; повторный вызов мастера невозможен.
    setSessionAnonymous(null)
  }

  return {
    login: record.login,
    displayName: record.display_name,
    recoveryCodes: codes as string[],
    sessionIssued: me !== null,
  }
}
