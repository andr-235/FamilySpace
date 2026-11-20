import react from '@vitejs/plugin-react'
import { loadEnv } from 'vite'
import { defineConfig } from 'vitest/config'
import { VitePWA } from 'vite-plugin-pwa'
import { pwaOptions } from './pwa.config'
import { resolvePublicApiPrefixes } from './src/api/publicPrefix'

export default defineConfig(({ mode }) => {
  // Официальный приём Vite: .env* загружаются только после резолва конфигурации,
  // поэтому для влияния на сборку их читают loadEnv. envDir по умолчанию равен
  // root, а root — process.cwd(), поэтому используется та же директория.
  const env = loadEnv(mode, process.cwd(), 'VITE_')

  // Некорректный публичный префикс останавливает сборку: внешний адрес или
  // служебные символы не должны попасть в артефакты. Значение не выводится.
  resolvePublicApiPrefixes({
    core: env.VITE_CORE_API_PREFIX,
    chat: env.VITE_CHAT_API_PREFIX,
  })

  return {
    plugins: [react(), VitePWA(pwaOptions)],
    test: {
      environment: 'jsdom',
      include: ['src/**/*.{test,spec}.{ts,tsx}'],
      setupFiles: ['./src/test/setup.ts'],
    },
  }
})
