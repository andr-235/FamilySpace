import type { StatusCheck, StatusPayload } from './status.types'

/**
 * Проверяет тело ответа на соответствие фактическому контракту /v1/status.
 *
 * Неизвестные поля игнорируются, но обязательные проверяются по типам и
 * допустимым значениям: произвольный JSON не выдаётся за состояние сервиса.
 * Возвращает null, если тело не является корректным ответом /v1/status.
 */
export function parseStatusPayload(body: string): StatusPayload | null {
  let value: unknown
  try {
    value = JSON.parse(body)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    return null
  }

  const record = value as Record<string, unknown>
  const status = record.status
  if (status !== 'ok' && status !== 'degraded') {
    return null
  }

  const rawChecks = record.checks
  if (!Array.isArray(rawChecks)) {
    return null
  }

  const checks: StatusCheck[] = []
  for (const rawCheck of rawChecks) {
    if (typeof rawCheck !== 'object' || rawCheck === null || Array.isArray(rawCheck)) {
      return null
    }
    const check = rawCheck as Record<string, unknown>
    if (typeof check.name !== 'string' || check.name.trim() === '') {
      return null
    }
    const state = check.state
    if (state !== 'ok' && state !== 'failed' && state !== 'not_integrated') {
      return null
    }
    const detail = check.detail
    if (detail !== undefined && typeof detail !== 'string') {
      return null
    }
    checks.push({
      name: check.name,
      state,
      detail: typeof detail === 'string' && detail !== '' ? detail : null,
    })
  }

  const version = record.version
  if (version !== undefined && typeof version !== 'string') {
    return null
  }

  return {
    status,
    version: typeof version === 'string' ? version : null,
    checks,
  }
}
