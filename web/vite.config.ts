import react from '@vitejs/plugin-react'
import { loadEnv } from 'vite'
import { defineConfig } from 'vitest/config'
import { VitePWA } from 'vite-plugin-pwa'
import { resolveDevProxy } from './devProxy'
import { createPwaOptions } from './pwa.config'
import { resolvePublicApiPrefixes } from './src/api/publicPrefix'

export default defineConfig(({ mode }) => {
  // Официальный приём Vite: .env* загружаются только после резолва конфигурации,
  // поэтому для влияния на сборку их читают loadEnv. envDir по умолчанию равен
  // root, а root — process.cwd(), поэтому используется та же директория.
  const env = loadEnv(mode, process.cwd(), 'VITE_')

  // Некорректный публичный префикс останавливает сборку: внешний адрес или
  // служебные символы не должны попасть в артефакты. Значение не выводится.
  const apiPrefixes = resolvePublicApiPrefixes({
    core: env.VITE_CORE_API_PREFIX,
    chat: env.VITE_CHAT_API_PREFIX,
  })

  // Прокси включается только dev-контейнером через серверный флаг. В обычном
  // `pnpm dev` на хосте без gateway Vite отвечает на /api и /chat как прежде.
  const proxy = resolveDevProxy(process.env.FS_DEV_PROXY_TARGET)

  // На Windows bind-mount в Docker Desktop не доставляет события inotify, поэтому
  // HMR без опроса не работает. Флаг задаёт только dev-контейнер; локальный
  // `pnpm dev` на хосте остаётся на нативных событиях.
  const watch =
    process.env.FS_DEV_WATCH_POLLING === '1'
      ? { usePolling: true, interval: 300 }
      : undefined

  return {
    plugins: [
      react(),
      VitePWA(
        createPwaOptions({
          core: apiPrefixes.coreApiPrefix,
          chat: apiPrefixes.chatApiPrefix,
        }),
      ),
    ],
    server: {
      proxy,
      watch,
    },
    test: {
      environment: 'jsdom',
      include: ['src/**/*.{test,spec}.{ts,tsx}'],
      setupFiles: ['./src/test/setup.ts'],
    },
  }
})
