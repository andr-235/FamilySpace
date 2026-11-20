import type { ProxyOptions } from 'vite'

// Прокси dev-сервера в gateway.
//
// Включается только явным серверным флагом FS_DEV_PROXY_TARGET, поэтому
// локальный `pnpm dev` на хосте без gateway работает как раньше. Переменная не
// имеет префикса VITE_: Vite не подставляет её в браузерный код. Путь запроса
// не переписывается — внешние префиксы /api и /chat удаляет Caddy.
export const DEV_PROXY_TARGET_ENV = 'FS_DEV_PROXY_TARGET'

const ROUTE_PATTERN = {
  // Точная граница сегмента: /apix и /chat-other не считаются API.
  core: '^/api(?:/|$)',
  chat: '^/chat(?:/|$)',
}

export type DevProxyConfig = Record<string, ProxyOptions>

/** Возвращает конфигурацию прокси или `undefined`, если флаг не задан. */
export function resolveDevProxy(target: string | undefined): DevProxyConfig | undefined {
  const normalized = target?.trim()
  if (!normalized) {
    return undefined
  }

  return {
    [ROUTE_PATTERN.core]: { target: normalized },
    [ROUTE_PATTERN.chat]: { target: normalized },
  }
}
