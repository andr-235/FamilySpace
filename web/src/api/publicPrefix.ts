// Публичные префиксы API: только относительные пути от корня собственного origin.
//
// Модуль не читает окружение: те же правила проверки использует клиент через
// import.meta.env и web/vite.config.ts при сборке. Серверные переменные и
// адреса внутренних сервисов сюда не попадают.

export const CORE_API_PREFIX_DEFAULT = '/api/v1'
export const CHAT_API_PREFIX_DEFAULT = '/chat/v1'

// Запрещены параметры, фрагменты, обратные слеши и пробелы: такие значения
// нельзя безопасно превращать в путь запроса. Управляющие символы проверяются
// отдельно по кодам, чтобы не строить регулярное выражение с control-символами.
const FORBIDDEN_CHARACTERS = /[?#\\\s]/

function hasControlCharacters(value: string): boolean {
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index)
    if (code <= 0x1f || code === 0x7f) {
      return true
    }
  }
  return false
}

const INVALID_PREFIX_MESSAGE =
  'должен быть относительным путём от корня origin, например /api/v1'

function invalidPrefix(variableName: string): Error {
  // Значение не выводится: переменная окружения может содержать чувствительные данные.
  return new Error(`${variableName}: публичный префикс API ${INVALID_PREFIX_MESSAGE}`)
}

/**
 * Проверяет и нормализует публичный префикс API.
 *
 * Отсутствующее значение заменяется стандартным. Пустая строка, абсолютный или
 * протокол-относительный адрес, внешний origin и служебные символы отклоняются.
 * Завершающие слеши удаляются, поэтому `/api/v1/` и `/api/v1` дают один путь.
 */
export function resolveApiPrefix(
  value: unknown,
  fallback: string,
  variableName: string,
): string {
  if (value === undefined) {
    return fallback
  }

  if (typeof value !== 'string') {
    throw invalidPrefix(variableName)
  }

  const prefix = value.replace(/\/+$/, '')

  if (
    !prefix.startsWith('/') ||
    prefix.startsWith('//') ||
    prefix === '' ||
    prefix.includes('..') ||
    prefix.includes('//') ||
    FORBIDDEN_CHARACTERS.test(prefix) ||
    hasControlCharacters(prefix)
  ) {
    throw invalidPrefix(variableName)
  }

  return prefix
}

/** Проверяет оба публичных префикса одной операцией. */
export function resolvePublicApiPrefixes(values: {
  core?: unknown
  chat?: unknown
}): { coreApiPrefix: string; chatApiPrefix: string } {
  return {
    coreApiPrefix: resolveApiPrefix(
      values.core,
      CORE_API_PREFIX_DEFAULT,
      'VITE_CORE_API_PREFIX',
    ),
    chatApiPrefix: resolveApiPrefix(
      values.chat,
      CHAT_API_PREFIX_DEFAULT,
      'VITE_CHAT_API_PREFIX',
    ),
  }
}
