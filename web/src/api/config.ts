// Публичная конфигурация клиента времени сборки.
//
// Vite подставляет только переменные с префиксом VITE_ — это публичные значения,
// которые попадают в бандл. Серверные переменные (DSN, пароли, S3-ключи) здесь
// не читаются и не имеют доступа в браузер.

import { resolvePublicApiPrefixes } from './publicPrefix'

export const { coreApiPrefix, chatApiPrefix } = resolvePublicApiPrefixes({
  core: import.meta.env.VITE_CORE_API_PREFIX,
  chat: import.meta.env.VITE_CHAT_API_PREFIX,
})

export const CORE_STATUS_URL = `${coreApiPrefix}/status`
export const CHAT_STATUS_URL = `${chatApiPrefix}/status`

/**
 * Путь запроса к Core API от внешнего префикса. Gateway удаляет `/api`,
 * поэтому клиент всегда работает с внешним адресом, а не с внутренним `/v1`.
 */
export function coreApiPath(path: string): string {
  if (!path.startsWith('/')) {
    throw new Error('путь Core API должен начинаться со слеша')
  }
  return `${coreApiPrefix}${path}`
}
