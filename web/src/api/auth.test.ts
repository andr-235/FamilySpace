import { describe, expect, it, vi } from 'vitest'
import {
  ensureSessionLoaded,
  logout,
  retrySessionCSRF,
} from './auth'
import {
  getSessionCSRF,
  getSessionSnapshot,
  setSessionAuthenticated,
} from './session'
import { memberMe, mePayload, ownerMe } from '../test/accessFixtures'
import { apiError, stubFetch } from '../test/fetchStub'
import { deferred, jsonResponse } from '../test/statusFixtures'

function noticeOf(): string | null {
  const snapshot = getSessionSnapshot()
  return snapshot.status === 'anonymous' ? snapshot.notice : null
}

describe('выход', () => {
  it('без CSRF не выдаёт локальный выход за серверный отзыв', async () => {
    setSessionAuthenticated(ownerMe(), null)
    const fetchMock = stubFetch(() => {
      throw new Error('fetch без CSRF вызываться не должен')
    })

    await logout()

    expect(fetchMock).not.toHaveBeenCalled()
    expect(getSessionSnapshot().status).toBe('anonymous')
    expect(noticeOf()).toMatch(/серверную сессию завершить не удалось/)
  })

  it('после успешного отзыва не показывает предупреждение', async () => {
    setSessionAuthenticated(ownerMe(), 'session-csrf')
    stubFetch(() => jsonResponse({ status: 'logged_out' }))

    await logout()

    expect(getSessionSnapshot().status).toBe('anonymous')
    expect(noticeOf()).toBeNull()
  })

  it('при недоступности API сообщает, что сессия не завершена', async () => {
    setSessionAuthenticated(ownerMe(), 'session-csrf')
    stubFetch(() => apiError(503, 'unavailable', 'сервис временно недоступен'))

    await logout()

    expect(getSessionSnapshot().status).toBe('anonymous')
    expect(noticeOf()).toMatch(/серверную сессию завершить не удалось/)
  })
})

describe('устаревшие ответы восстановления CSRF', () => {
  it('ответ для прежней сессии не привязывается к новой', async () => {
    const pending = deferred<Response>()
    const fetchMock = stubFetch(({ url }) => {
      if (url.endsWith('/v1/me')) return jsonResponse(mePayload(ownerMe()))
      if (url.endsWith('/v1/auth/session/csrf')) return pending.promise
      throw new Error(`неожиданный запрос ${url}`)
    })

    const loading = ensureSessionLoaded(true)
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))

    // Пока восстановление прежней сессии не завершилось, выполнен вход
    // другого аккаунта.
    setSessionAuthenticated(memberMe(), 'member-csrf')
    pending.resolve(jsonResponse({ csrf_token: 'owner-csrf' }))
    await loading

    expect(getSessionCSRF()).toBe('member-csrf')
    const snapshot = getSessionSnapshot()
    expect(snapshot.status).toBe('authenticated')
    if (snapshot.status === 'authenticated') {
      expect(snapshot.me.account.login).toBe(memberMe().account.login)
    }
  })

  it('повторное восстановление не меняет токен новой сессии', async () => {
    setSessionAuthenticated(ownerMe(), 'owner-csrf', 'Не удалось восстановить токен.')
    const pending = deferred<Response>()
    const fetchMock = stubFetch(({ url }) => {
      if (url.endsWith('/v1/auth/session/csrf')) return pending.promise
      throw new Error(`неожиданный запрос ${url}`)
    })

    const retry = retrySessionCSRF()
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))

    setSessionAuthenticated(memberMe(), 'member-csrf')
    pending.resolve(jsonResponse({ csrf_token: 'owner-csrf' }))
    await retry

    expect(getSessionCSRF()).toBe('member-csrf')
    const snapshot = getSessionSnapshot()
    expect(snapshot.status).toBe('authenticated')
    if (snapshot.status === 'authenticated') {
      expect(snapshot.me.account.login).toBe(memberMe().account.login)
    }
  })
})
