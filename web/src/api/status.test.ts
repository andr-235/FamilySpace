import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  CHAT_STATUS_URL,
  CORE_STATUS_URL,
  fetchServiceStatus,
  type ServiceStatus,
} from './status'
import {
  chatDegradedBody,
  chatOkBody,
  coreDegradedBody,
  coreOkBody,
  jsonResponse,
} from '../test/statusFixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

function stubFetch(implementation: (url: string) => Promise<Response>) {
  const fetchMock = vi.fn((input: RequestInfo | URL) => implementation(String(input)))
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

describe('fetchServiceStatus', () => {
  it('использует относительные пути /api/v1/status и /chat/v1/status', async () => {
    const fetchMock = stubFetch(async () => jsonResponse(coreOkBody))

    await fetchServiceStatus(CORE_STATUS_URL)
    await fetchServiceStatus(CHAT_STATUS_URL)

    const urls = fetchMock.mock.calls.map(([input]) => String(input))
    expect(urls).toEqual(['/api/v1/status', '/chat/v1/status'])
  })

  it('не обращается к пробам /healthz и /readyz', async () => {
    const fetchMock = stubFetch(async () => jsonResponse(chatOkBody))

    await fetchServiceStatus(CORE_STATUS_URL)
    await fetchServiceStatus(CHAT_STATUS_URL)

    const urls = fetchMock.mock.calls.map(([input]) => String(input))
    expect(urls.some((url) => url.includes('healthz') || url.includes('readyz'))).toBe(false)
    expect(new Set(urls)).toEqual(new Set(['/api/v1/status', '/chat/v1/status']))
  })

  it('принимает HTTP 200 со статусом ok', async () => {
    stubFetch(async () => jsonResponse(coreOkBody))

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result).toEqual({
      state: 'ok',
      version: 'local',
      checks: [
        { name: 'database', state: 'ok', detail: null },
        { name: 'storage', state: 'ok', detail: null },
      ],
      reason: null,
    })
  })

  it('принимает HTTP 503 со статусом degraded и деталями проверки', async () => {
    stubFetch(async () => jsonResponse(chatDegradedBody, 503))

    const result = await fetchServiceStatus(CHAT_STATUS_URL)

    expect(result).toEqual({
      state: 'degraded',
      version: 'dev',
      checks: [{ name: 'database', state: 'failed', detail: 'PostgreSQL недоступен' }],
      reason: null,
    })
  })

  it('считает HTTP 502 недоступностью', async () => {
    stubFetch(async () => jsonResponse({ code: 'not_found' }, 502))

    const result = await fetchServiceStatus(CHAT_STATUS_URL)

    expect(result).toEqual(unreachableWith('Сервис недоступен: HTTP 502'))
  })

  it('считает сетевой отказ недоступностью', async () => {
    stubFetch(async () => {
      throw new TypeError('Failed to fetch')
    })

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result).toEqual(unreachableWith('Сервис недоступен: сетевая ошибка'))
  })

  it('не признаёт успехом HTML вместо JSON и не раскрывает тело ответа', async () => {
    stubFetch(async () => new Response('<html>secret-token</html>', { status: 200 }))

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result.state).toBe('unreachable')
    expect(result.reason).toBe('Сервис недоступен: некорректный ответ API')
    expect(result.reason).not.toContain('secret-token')
    expect(result.checks).toEqual([])
  })

  it('считает неожиданный HTTP-код недоступностью', async () => {
    stubFetch(async () => jsonResponse(coreOkBody, 500))

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result).toEqual(unreachableWith('Сервис недоступен: HTTP 500'))
  })

  it('не показывает успех при HTTP 200 с degraded', async () => {
    stubFetch(async () => jsonResponse(coreDegradedBody, 200))

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result).toEqual(unreachableWith('Сервис недоступен: ответ не соответствует контракту API'))
  })

  it('не показывает успех при HTTP 503 с ok', async () => {
    stubFetch(async () => jsonResponse(coreOkBody, 503))

    const result = await fetchServiceStatus(CORE_STATUS_URL)

    expect(result).toEqual(unreachableWith('Сервис недоступен: ответ не соответствует контракту API'))
  })

  it('пробрасывает отмену запроса, а не превращает её в состояние экрана', async () => {
    const abortError = Object.assign(new Error('Запрос отменён'), { name: 'AbortError' })
    const controller = new AbortController()
    stubFetch(async () => {
      controller.abort()
      throw abortError
    })

    await expect(fetchServiceStatus(CORE_STATUS_URL, controller.signal)).rejects.toBe(abortError)
  })
})

function unreachableWith(reason: string): ServiceStatus {
  return { state: 'unreachable', version: null, checks: [], reason }
}
