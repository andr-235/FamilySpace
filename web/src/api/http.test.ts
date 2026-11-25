import { beforeEach, describe, expect, it } from 'vitest'
import { ApiError, NetworkError, ProtocolError, apiRequest, describeError } from './http'
import {
  getSessionCSRF,
  getSessionSnapshot,
  setSessionAnonymous,
  setSessionAuthenticated,
} from './session'
import { ownerMe } from '../test/accessFixtures'
import { apiError, callAt, stubFetch } from '../test/fetchStub'
import { deferred, jsonResponse } from '../test/statusFixtures'

beforeEach(() => {
  setSessionAnonymous(null)
})

describe('транспорт Core API', () => {
  it('строит путь от внешнего префикса и отправляет cookie', async () => {
    const mock = stubFetch(() => jsonResponse({ notifications: [] }))

    await apiRequest('/notifications')

    const call = callAt(mock, 0)
    expect(call.url).toBe('/api/v1/notifications')
    expect(call.init.credentials).toBe('same-origin')
    expect(call.init.cache).toBe('no-store')
    expect(call.init.headers).toMatchObject({ Accept: 'application/json' })
  })

  it('отправляет CSRF текущей сессии и JSON-тело', async () => {
    setSessionAuthenticated(ownerMe(), 'session-csrf')
    const mock = stubFetch(() => jsonResponse({ status: 'logged_out' }))

    await apiRequest('/auth/logout', { method: 'POST', body: {}, csrf: true })

    const call = callAt(mock, 0)
    expect(call.init.method).toBe('POST')
    expect(call.init.body).toBe('{}')
    const headers = call.init.headers as Record<string, string>
    expect(headers['X-CSRF-Token']).toBe('session-csrf')
    expect(headers['Content-Type']).toBe('application/json')
  })

  it('не отправляет изменяющий запрос без CSRF после перезагрузки', async () => {
    setSessionAuthenticated(ownerMe(), null)
    const mock = stubFetch(() => jsonResponse({}))

    await expect(apiRequest('/auth/logout', { method: 'POST', body: {}, csrf: true }))
      .rejects.toBeInstanceOf(ApiError)
    expect(mock).not.toHaveBeenCalled()
    expect(getSessionCSRF()).toBeNull()
  })

  it('401 защищённого запроса очищает сессию и прерывает её запросы', async () => {
    setSessionAuthenticated(ownerMe(), 'session-csrf')
    stubFetch(() => apiError(401, 'unauthenticated', 'требуется сессия'))

    await expect(
      apiRequest('/notifications', { expiryOn401: true }),
    ).rejects.toMatchObject({ status: 401 })

    const snapshot = getSessionSnapshot()
    expect(snapshot.status).toBe('anonymous')
    if (snapshot.status === 'anonymous') {
      expect(snapshot.notice).toBe('Сессия истекла. Войдите снова.')
    }
  })

  it('401 при первой загрузке не выдаёт сообщение об истёкшей сессии', async () => {
    stubFetch(() => apiError(401, 'unauthenticated', 'требуется сессия'))

    await expect(apiRequest('/me')).rejects.toMatchObject({ status: 401 })

    const snapshot = getSessionSnapshot()
    expect(snapshot.status).toBe('anonymous')
    if (snapshot.status === 'anonymous') expect(snapshot.notice).toBeNull()
  })

  it('сетевой отказ отличается от ошибки сервера', async () => {
    stubFetch(() => {
      throw new TypeError('Failed to fetch')
    })

    await expect(apiRequest('/me')).rejects.toBeInstanceOf(NetworkError)
  })

  it('некорректный JSON не выдаётся за данные', async () => {
    stubFetch(() => new Response('<html>token</html>', { status: 200 }))

    await expect(apiRequest('/me')).rejects.toBeInstanceOf(ProtocolError)
  })

  it('сохраняет машинный код и безопасный текст ошибки сервера', async () => {
    stubFetch(() => apiError(409, 'invitation_invalid', 'приглашение недействительно'))

    try {
      await apiRequest('/invitations/activate', { method: 'POST', body: {} })
      throw new Error('ожидалась ошибка')
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError)
      const described = describeError(error)
      expect(described.kind).toBe('conflict')
      expect(described.message).toBe('приглашение недействительно')
    }
  })

  it('считает 503 недоступностью, а не успехом', () => {
    expect(describeError(new ApiError(503, 'unavailable', 'сервис')).kind).toBe('unavailable')
    expect(describeError(new ApiError(401, 'invalid_credentials', 'x')).message).toBe(
      'Неверный логин или пароль.',
    )
    expect(describeError(new ApiError(403, 'forbidden', 'x')).message).toBe('Недостаточно прав.')
  })

  it('не утверждает откат, когда результат запроса неизвестен', () => {
    for (const error of [
      new NetworkError(),
      new ProtocolError(),
      new ApiError(503, 'unavailable', 'сервис'),
      new ApiError(502, 'bad_gateway', 'шлюз'),
    ]) {
      const described = describeError(error)
      expect(described.message).not.toMatch(/не сохранены|не изменены/)
      expect(described.message).toMatch(/неизвестен|не подтверждён/)
    }
  })

  it('403 csrf_invalid обновляет токен и не повторяет изменение', async () => {
    setSessionAuthenticated(ownerMe(), 'stale-csrf')
    const calls: string[] = []
    stubFetch(({ url, init }) => {
      calls.push(`${init.method ?? 'GET'} ${url}`)
      if (url.endsWith('/membership/leave')) {
        return apiError(403, 'csrf_invalid', 'защитный токен недействителен')
      }
      if (url.endsWith('/auth/session/csrf')) {
        return jsonResponse({ csrf_token: 'fresh-csrf' })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    await expect(
      apiRequest('/membership/leave', {
        method: 'POST',
        body: {},
        csrf: true,
        expiryOn401: true,
      }),
    ).rejects.toMatchObject({ status: 403, code: 'csrf_invalid' })

    expect(calls.filter((call) => call.includes('/membership/leave'))).toHaveLength(1)
    expect(calls.filter((call) => call.includes('/auth/session/csrf'))).toHaveLength(1)
    expect(getSessionCSRF()).toBe('fresh-csrf')
  })

  it('не обновляет состояние после отмены запроса', async () => {
    const pending = deferred<Response>()
    stubFetch(() => pending.promise)
    const controller = new AbortController()

    const request = apiRequest('/notifications', { signal: controller.signal, expiryOn401: true })
    controller.abort()
    const abortError = Object.assign(new Error('aborted'), { name: 'AbortError' })
    pending.reject(abortError)

    await expect(request).rejects.toBe(abortError)
  })
})
