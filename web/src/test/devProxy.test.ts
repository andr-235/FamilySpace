import { describe, expect, it } from 'vitest'
import { resolveDevProxy } from '../../devProxy'

describe('прокси dev-сервера', () => {
  it('без серверного флага не включает прокси', () => {
    expect(resolveDevProxy(undefined)).toBeUndefined()
    expect(resolveDevProxy('')).toBeUndefined()
    expect(resolveDevProxy('   ')).toBeUndefined()
  })

  it('направляет /api и /chat в gateway без переписывания пути', () => {
    const proxy = resolveDevProxy('http://gateway:80')

    expect(proxy).toBeDefined()
    const entries = Object.entries(proxy ?? {})
    expect(entries).toHaveLength(2)
    for (const [, options] of entries) {
      expect(options.target).toBe('http://gateway:80')
      // rewrite удалял бы /api или /chat до gateway и нарушил внешний контракт.
      expect(options).not.toHaveProperty('rewrite')
    }
  })

  it('применяется только к точной границе префикса', () => {
    const proxy = resolveDevProxy('http://gateway:80') ?? {}
    const patterns = Object.keys(proxy).map((key) => new RegExp(key))
    const matches = (path: string) => patterns.some((pattern) => pattern.test(path))

    for (const path of [
      '/api',
      '/api/',
      '/api/v1/status',
      '/api/does-not-exist',
      '/chat',
      '/chat/',
      '/chat/v1/status',
      '/chat/does-not-exist',
    ]) {
      expect(matches(path), path).toBe(true)
    }

    for (const path of ['/apix', '/api-docs', '/chat-other', '/chatx', '/']) {
      expect(matches(path), path).toBe(false)
    }
  })
})
