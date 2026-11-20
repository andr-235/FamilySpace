import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  CHAT_API_PREFIX_DEFAULT,
  CORE_API_PREFIX_DEFAULT,
  resolveApiPrefix,
  resolvePublicApiPrefixes,
} from './publicPrefix'

afterEach(() => {
  vi.unstubAllEnvs()
  vi.resetModules()
})

async function loadConfig(
  core?: string,
  chat?: string,
): Promise<typeof import('./config')> {
  vi.resetModules()
  vi.stubEnv('VITE_CORE_API_PREFIX', core)
  vi.stubEnv('VITE_CHAT_API_PREFIX', chat)
  return import('./config')
}

async function captureConfigError(core?: string, chat?: string): Promise<Error> {
  try {
    await loadConfig(core, chat)
  } catch (error) {
    return error instanceof Error ? error : new Error(String(error))
  }
  throw new Error('ожидалась ошибка публичной конфигурации')
}

describe('публичная конфигурация API', () => {
  it('без переменных окружения использует стандартные префиксы и пути', async () => {
    const config = await loadConfig()

    expect(config.coreApiPrefix).toBe('/api/v1')
    expect(config.chatApiPrefix).toBe('/chat/v1')
    expect(config.CORE_STATUS_URL).toBe('/api/v1/status')
    expect(config.CHAT_STATUS_URL).toBe('/chat/v1/status')
  })

  it('настраивает только префикс Core API', async () => {
    const config = await loadConfig('/custom/core/v1')

    expect(config.CORE_STATUS_URL).toBe('/custom/core/v1/status')
    expect(config.CHAT_STATUS_URL).toBe('/chat/v1/status')
  })

  it('настраивает только префикс Chat', async () => {
    const config = await loadConfig(undefined, '/custom/chat/v1')

    expect(config.CORE_STATUS_URL).toBe('/api/v1/status')
    expect(config.CHAT_STATUS_URL).toBe('/custom/chat/v1/status')
  })

  it('меняет оба префикса одновременно без правки исходников', async () => {
    const config = await loadConfig('/test-core/v1', '/test-chat/v1')

    expect(config.coreApiPrefix).toBe('/test-core/v1')
    expect(config.chatApiPrefix).toBe('/test-chat/v1')
    expect(config.CORE_STATUS_URL).toBe('/test-core/v1/status')
    expect(config.CHAT_STATUS_URL).toBe('/test-chat/v1/status')
  })

  it('удаляет завершающий слеш без двойного слеша в URL', async () => {
    const config = await loadConfig('/api/v1/', '/chat/v1/')

    expect(config.coreApiPrefix).toBe('/api/v1')
    expect(config.chatApiPrefix).toBe('/chat/v1')
    expect(config.CORE_STATUS_URL).toBe('/api/v1/status')
    expect(config.CHAT_STATUS_URL).toBe('/chat/v1/status')
    expect(config.CORE_STATUS_URL).not.toContain('//')
  })

  it('строит только относительные пути собственного origin', async () => {
    const config = await loadConfig('/test-core/v1', '/test-chat/v1')

    for (const url of [config.CORE_STATUS_URL, config.CHAT_STATUS_URL]) {
      expect(url.startsWith('/')).toBe(true)
      expect(url.startsWith('//')).toBe(false)
      expect(url).not.toMatch(/^[a-z]+:\/\//i)
    }
  })
})

describe('resolveApiPrefix', () => {
  it('подставляет стандартные значения по умолчанию', () => {
    expect(resolveApiPrefix(undefined, CORE_API_PREFIX_DEFAULT, 'VITE_CORE_API_PREFIX')).toBe(
      '/api/v1',
    )
    expect(resolveApiPrefix(undefined, CHAT_API_PREFIX_DEFAULT, 'VITE_CHAT_API_PREFIX')).toBe(
      '/chat/v1',
    )
  })

  it.each([
    'https://example.com/api',
    '//external.example/api',
    'http://localhost:8080',
    'api/v1',
    '',
    '/api/v1?query=1',
    '/api/v1#fragment',
    '/api\\v1',
    '/api/../v1',
    ' /api/v1',
    '/api/v1 ',
    '/',
    '/api//v1',
  ])('отклоняет некорректный префикс %j', (value) => {
    expect(() => resolveApiPrefix(value, '/api/v1', 'VITE_CORE_API_PREFIX')).toThrow(
      'VITE_CORE_API_PREFIX',
    )
  })

  it('не выводит отклонённое значение в сообщение об ошибке', () => {
    const value = 'https://example.com/api'
    const error = captureSyncError(() =>
      resolveApiPrefix(value, '/api/v1', 'VITE_CORE_API_PREFIX'),
    )

    expect(error.message).not.toContain(value)
    expect(error.message).toContain('VITE_CORE_API_PREFIX')
  })

  it('отклоняет значение нестрокового типа', () => {
    expect(() => resolveApiPrefix(42, '/api/v1', 'VITE_CORE_API_PREFIX')).toThrow()
    expect(() => resolveApiPrefix(null, '/api/v1', 'VITE_CORE_API_PREFIX')).toThrow()
  })

  it('проверяет оба префикса и называет переменную без значения', () => {
    expect(() =>
      resolvePublicApiPrefixes({ core: '/api/v1', chat: 'https://example.com/chat' }),
    ).toThrow('VITE_CHAT_API_PREFIX')
  })

  it('не раскрывает значение при ошибке второго префикса', () => {
    const value = 'http://localhost:8080'
    const error = captureSyncError(() =>
      resolvePublicApiPrefixes({ core: '/api/v1', chat: value }),
    )

    expect(error.message).not.toContain(value)
  })
})

describe('конфигурация при некорректных переменных', () => {
  it('не даёт собрать внешний адрес для Core API', async () => {
    const value = 'https://example.com/api'
    const error = await captureConfigError(value)

    expect(error.message).toContain('VITE_CORE_API_PREFIX')
    expect(error.message).not.toContain(value)
  })

  it('не даёт собрать внешний адрес для Chat', async () => {
    const value = '//external.example/chat'
    const error = await captureConfigError(undefined, value)

    expect(error.message).toContain('VITE_CHAT_API_PREFIX')
    expect(error.message).not.toContain(value)
  })

  it('не принимает пустую строку как валидный префикс', async () => {
    const error = await captureConfigError('')

    expect(error.message).toContain('VITE_CORE_API_PREFIX')
  })
})

function captureSyncError(action: () => unknown): Error {
  try {
    action()
  } catch (error) {
    return error instanceof Error ? error : new Error(String(error))
  }
  throw new Error('ожидалась ошибка')
}
