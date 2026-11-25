// Общие примитивы runtime-валидации ответов Core API.
//
// Модуль не знает ни одного конкретного контракта: он только проверяет форму
// JSON, чтобы не выдать произвольный ответ за данные приложения.

export type JsonRecord = Record<string, unknown>

export function isRecord(value: unknown): value is JsonRecord {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function readString(record: JsonRecord, key: string): string | null {
  const value = record[key]
  return typeof value === 'string' && value !== '' ? value : null
}

export function readOptionalString(record: JsonRecord, key: string): string | null {
  const value = record[key]
  return typeof value === 'string' && value !== '' ? value : null
}

/** RFC 3339 timestamp. Пустая строка и произвольный текст отклоняются. */
export function readTimestamp(record: JsonRecord, key: string): string | null {
  const value = record[key]
  if (typeof value !== 'string' || value === '') return null
  const parsed = Date.parse(value)
  return Number.isFinite(parsed) ? value : null
}

export function readNullableTimestamp(record: JsonRecord, key: string): string | null | undefined {
  const value = record[key]
  if (value === null || value === undefined) return null
  if (typeof value !== 'string' || value === '') return undefined
  return Number.isFinite(Date.parse(value)) ? value : undefined
}

export function readNumber(record: JsonRecord, key: string): number | null {
  const value = record[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

export function readStringArray(record: JsonRecord, key: string): string[] | null {
  const value = record[key]
  if (!Array.isArray(value)) return null
  const result: string[] = []
  for (const item of value) {
    if (typeof item !== 'string' || item === '') return null
    result.push(item)
  }
  return result
}

/** Тело ответа как JSON-объект или null, если это не объект. */
export function parseJsonObject(body: string): JsonRecord | null {
  let value: unknown
  try {
    value = JSON.parse(body)
  } catch {
    return null
  }
  return isRecord(value) ? value : null
}
