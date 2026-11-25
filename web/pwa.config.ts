import type { VitePWAOptions } from 'vite-plugin-pwa'
import { resolvePublicApiPrefixes } from './src/api/publicPrefix'

/**
 * Публичный манифест установки. Цвета — canvas из DESIGN.md.
 * Иконки остаются прежними: новый логотип не проектируется.
 */
export const pwaManifest = {
  name: 'FamilySpace',
  short_name: 'FamilySpace',
  lang: 'ru',
  start_url: '/',
  scope: '/',
  display: 'standalone',
  theme_color: '#FAF7F2',
  background_color: '#FAF7F2',
  icons: [
    {
      src: '/icons/familyspace-192.png',
      sizes: '192x192',
      type: 'image/png',
      purpose: 'any',
    },
    {
      src: '/icons/familyspace-512.png',
      sizes: '512x512',
      type: 'image/png',
      purpose: 'any',
    },
    {
      src: '/icons/familyspace-maskable-512.png',
      sizes: '512x512',
      type: 'image/png',
      purpose: 'maskable',
    },
  ],
} satisfies NonNullable<VitePWAOptions['manifest']>

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/**
 * Запрещает SPA-fallback для фактических внешних префиксов API.
 *
 * Denylist строится по первому сегменту настроенного префикса: `/api/v1` даёт
 * `/api`, `/custom/core/v1` — `/custom`. Это шире самого API, поэтому
 * защищённый ответ не сможет получить HTML-оболочку ни при каком значении
 * публичной конфигурации.
 */
export function apiNavigationDenylist(prefixes: string[]): RegExp[] {
  const segments = new Set<string>()
  for (const prefix of prefixes) {
    const segment = prefix.split('/').filter(Boolean)[0]
    if (segment !== undefined) segments.add(segment)
  }
  return [...segments].map((segment) => new RegExp(`^/${escapeRegExp(segment)}(?:/|$)`))
}

export function createPwaOptions(values: {
  core?: unknown
  chat?: unknown
} = {}): Partial<VitePWAOptions> {
  const { coreApiPrefix, chatApiPrefix } = resolvePublicApiPrefixes(values)
  return {
    strategies: 'generateSW',
    registerType: 'autoUpdate',
    // Регистрация выполняется официальной функцией virtual:pwa-register
    // из web/src/main.tsx только в production-сборке; HTML-инъекции нет.
    injectRegister: null,
    devOptions: {
      enabled: false,
    },
    manifest: pwaManifest,
    workbox: {
      // Манифест и иконки попадают в precache автоматически из манифеста.
      // WOFF2 обязательны: без них офлайн-оболочка отрисуется системным шрифтом.
      globPatterns: ['**/*.{js,css,html,woff2,webmanifest}'],
      navigateFallback: 'index.html',
      // Фактические префиксы Core API и Chat никогда не получают HTML-оболочку:
      // ни с завершающим /, ни вложенные пути.
      navigateFallbackDenylist: apiNavigationDenylist([coreApiPrefix, chatApiPrefix]),
      // Ответы Core API и Chat не кэшируются ни одной runtime-стратегией.
      runtimeCaching: [],
    },
  }
}

export const pwaOptions: Partial<VitePWAOptions> = createPwaOptions()
