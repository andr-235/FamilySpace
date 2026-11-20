import { describe, expect, it } from 'vitest'
import { pwaManifest, pwaOptions } from '../../pwa.config'

const API_REQUESTS = [
  '/api',
  '/api/',
  '/api/v1/status',
  '/api/v1/info',
  '/api/unknown',
  '/chat',
  '/chat/',
  '/chat/v1/status',
  '/chat/v1/info',
  '/chat/unknown',
]

const SHELL_REQUESTS = ['/', '/index.html', '/icons/familyspace-192.png', '/some/client/route']

describe('манифест PWA', () => {
  it('содержит обязательные поля установки', () => {
    expect(pwaManifest).toMatchObject({
      name: 'FamilySpace',
      short_name: 'FamilySpace',
      lang: 'ru',
      start_url: '/',
      scope: '/',
      display: 'standalone',
    })
  })

  it('использует цвета текущего оформления', () => {
    expect(pwaManifest.theme_color).toBe('#1f2933')
    expect(pwaManifest.background_color).toBe('#f5f7fa')
  })

  it('объявляет 192, 512 и maskable-иконки из локального каталога', () => {
    const icons = pwaManifest.icons ?? []
    expect(icons.map((icon) => `${icon.src} ${icon.sizes} ${icon.purpose}`)).toEqual([
      '/icons/familyspace-192.png 192x192 any',
      '/icons/familyspace-512.png 512x512 any',
      '/icons/familyspace-maskable-512.png 512x512 maskable',
    ])
    for (const icon of icons) {
      expect(icon.type).toBe('image/png')
    }
  })
})

describe('конфигурация vite-plugin-pwa', () => {
  it('генерирует production service worker с автообновлением и без dev-регистрации', () => {
    expect(pwaOptions.strategies).toBe('generateSW')
    expect(pwaOptions.registerType).toBe('autoUpdate')
    expect(pwaOptions.devOptions?.enabled).toBe(false)
    // Регистрация живёт только в src/main.tsx; плагин не дублирует её в HTML.
    expect(pwaOptions.injectRegister).toBeNull()
  })

  it('кэширует только оболочку и отдаёт index.html вместо ошибки браузера', () => {
    expect(pwaOptions.workbox?.navigateFallback).toBe('index.html')
    const patterns = pwaOptions.workbox?.globPatterns ?? []
    expect(patterns.join(' ')).toMatch(/html/)
    expect(patterns.join(' ')).toMatch(/js/)
    expect(patterns.join(' ')).toMatch(/css/)
  })

  it('исключает /api и /chat из navigation fallback', () => {
    const denylist = pwaOptions.workbox?.navigateFallbackDenylist ?? []
    expect(denylist.length).toBeGreaterThan(0)
    const matches = (url: string) => denylist.some((pattern) => pattern.test(url))

    for (const url of API_REQUESTS) expect(matches(url), url).toBe(true)
    for (const url of SHELL_REQUESTS) expect(matches(url), url).toBe(false)
    expect(matches('/api-docs')).toBe(false)
  })

  it('не содержит runtime-кэширования ответов API', () => {
    const runtimeCaching = pwaOptions.workbox?.runtimeCaching ?? []
    expect(runtimeCaching).toHaveLength(0)
  })
})
