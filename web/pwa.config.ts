import type { VitePWAOptions } from 'vite-plugin-pwa'

// Публичный манифест установки. Цвета совпадают с оформлением web/src/index.css.
export const pwaManifest = {
  name: 'FamilySpace',
  short_name: 'FamilySpace',
  lang: 'ru',
  start_url: '/',
  scope: '/',
  display: 'standalone',
  theme_color: '#1f2933',
  background_color: '#f5f7fa',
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

export const pwaOptions: Partial<VitePWAOptions> = {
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
    globPatterns: ['**/*.{js,css,html}'],
    navigateFallback: 'index.html',
    // /api и /chat никогда не получают HTML-оболочку: ни с завершающим /, ни вложенные пути.
    navigateFallbackDenylist: [/^\/(?:api|chat)(?:\/|$)/],
    // Ответы Core API и Chat не кэшируются ни одной runtime-стратегией.
    runtimeCaching: [],
  },
}
