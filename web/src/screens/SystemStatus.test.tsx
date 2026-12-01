import { StrictMode } from 'react'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import SystemStatus from './SystemStatus'
import { CHAT_STATUS_URL, CORE_STATUS_URL } from '../api/status'
import {
  chatDegradedBody,
  chatOkBody,
  coreDegradedBody,
  coreOkBody,
  deferred,
  jsonResponse,
} from '../test/statusFixtures'

type Route = () => Promise<Response>

interface FetchCall {
  url: string
  signal: AbortSignal | undefined
}

function installFetch(routes: Record<string, Route>) {
  const calls: FetchCall[] = []
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    calls.push({ url, signal: init?.signal ?? undefined })
    const route = routes[url]
    if (!route) {
      return Promise.reject(new Error(`неожиданный запрос: ${url}`))
    }
    return route()
  })
  vi.stubGlobal('fetch', fetchMock)
  return { calls, fetchMock }
}

function serviceRegion(name: string) {
  return within(screen.getByRole('region', { name }))
}

function pending(): Promise<Response> {
  return new Promise<Response>(() => {})
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('SystemStatus', () => {
  it('показывает загрузку для обоих сервисов до получения ответов', () => {
    installFetch({
      [CORE_STATUS_URL]: pending,
      [CHAT_STATUS_URL]: pending,
    })

    render(<SystemStatus />)

    expect(screen.getByRole('heading', { name: 'FamilySpace' })).toBeTruthy()
    expect(screen.getByText('Состояние системы')).toBeTruthy()
    expect(screen.getAllByText('Проверка состояния…')).toHaveLength(2)
    expect(screen.getAllByRole('status')).toHaveLength(2)
    expect(screen.getByRole('status', { name: 'Core API' })).toBeTruthy()
    expect(screen.getByRole('status', { name: 'Chat' })).toBeTruthy()
  })

  it('показывает успех, версии и проверки обоих сервисов', async () => {
    installFetch({
      [CORE_STATUS_URL]: async () => jsonResponse(coreOkBody),
      [CHAT_STATUS_URL]: async () => jsonResponse(chatOkBody),
    })

    render(<SystemStatus />)

    await waitFor(() => {
      expect(screen.getAllByText('Сервис работает')).toHaveLength(2)
    })

    const core = serviceRegion('Core API')
    expect(core.getByRole('status').textContent).toBe('Сервис работает')
    expect(core.getByText('Версия: local')).toBeTruthy()
    expect(core.getByText('database: пройдена')).toBeTruthy()
    expect(core.getByText('storage: пройдена')).toBeTruthy()

    const chat = serviceRegion('Chat')
    expect(chat.getByText('Версия: dev')).toBeTruthy()
    expect(chat.getByText('database: пройдена')).toBeTruthy()
  })

  it('показывает деградацию Core API при работающем Chat', async () => {
    installFetch({
      [CORE_STATUS_URL]: async () => jsonResponse(coreDegradedBody, 503),
      [CHAT_STATUS_URL]: async () => jsonResponse(chatOkBody),
    })

    render(<SystemStatus />)

    await waitFor(() => {
      expect(serviceRegion('Core API').getByText('Сервис деградировал')).toBeTruthy()
      expect(serviceRegion('Chat').getByText('Сервис работает')).toBeTruthy()
    })

    const core = serviceRegion('Core API')
    expect(core.getByText(/database: не пройдена/)).toBeTruthy()
    expect(core.getByText(/PostgreSQL недоступен/)).toBeTruthy()
    expect(core.getByText('storage: пройдена')).toBeTruthy()
    expect(core.getByText('Версия: local')).toBeTruthy()
    expect(serviceRegion('Chat').queryByText('Сервис деградировал')).toBeNull()
  })

  it('показывает деградацию Chat при работающем Core API', async () => {
    installFetch({
      [CORE_STATUS_URL]: async () => jsonResponse(coreOkBody),
      [CHAT_STATUS_URL]: async () => jsonResponse(chatDegradedBody, 503),
    })

    render(<SystemStatus />)

    await waitFor(() => {
      expect(serviceRegion('Chat').getByText('Сервис деградировал')).toBeTruthy()
      expect(serviceRegion('Core API').getByText('Сервис работает')).toBeTruthy()
    })

    const chat = serviceRegion('Chat')
    expect(chat.getByText(/database: не пройдена/)).toBeTruthy()
    expect(chat.getByText(/PostgreSQL недоступен/)).toBeTruthy()
    expect(serviceRegion('Core API').queryByText('Сервис деградировал')).toBeNull()
  })

  it('показывает недоступность только для Chat', async () => {
    installFetch({
      [CORE_STATUS_URL]: async () => jsonResponse(coreOkBody),
      [CHAT_STATUS_URL]: async () => jsonResponse({ code: 'bad_gateway' }, 502),
    })

    render(<SystemStatus />)

    await waitFor(() => {
      expect(serviceRegion('Chat').getByText('Сервис недоступен')).toBeTruthy()
      expect(serviceRegion('Core API').getByText('Сервис работает')).toBeTruthy()
    })

    const chat = serviceRegion('Chat')
    expect(chat.getByText('Сервис недоступен: HTTP 502')).toBeTruthy()
    expect(chat.queryByText(/Версия:/)).toBeNull()
    expect(serviceRegion('Core API').getByText('Версия: local')).toBeTruthy()
  })

  it('показывает полную недоступность, не нарушая страницу', async () => {
    installFetch({
      [CORE_STATUS_URL]: () => Promise.reject(new TypeError('Failed to fetch')),
      [CHAT_STATUS_URL]: () => Promise.reject(new TypeError('Failed to fetch')),
    })

    render(<SystemStatus />)

    await waitFor(() => {
      expect(screen.getAllByText('Сервис недоступен')).toHaveLength(2)
    })

    expect(screen.getAllByText('Сервис недоступен: сетевая ошибка')).toHaveLength(2)
    expect(screen.getByRole('heading', { name: 'FamilySpace' })).toBeTruthy()
    expect(screen.queryByText('Проверка состояния…')).toBeNull()
  })

  it('обновляет сервисы независимо по мере завершения запросов', async () => {
    const core = deferred<Response>()
    const chat = deferred<Response>()
    installFetch({
      [CORE_STATUS_URL]: () => core.promise,
      [CHAT_STATUS_URL]: () => chat.promise,
    })

    render(<SystemStatus />)

    expect(screen.getAllByText('Проверка состояния…')).toHaveLength(2)

    await act(async () => {
      core.resolve(jsonResponse(coreOkBody))
    })

    expect(serviceRegion('Core API').getByText('Сервис работает')).toBeTruthy()
    expect(serviceRegion('Chat').getByText('Проверка состояния…')).toBeTruthy()

    await act(async () => {
      chat.resolve(jsonResponse(chatOkBody))
    })

    expect(serviceRegion('Chat').getByText('Сервис работает')).toBeTruthy()
    expect(serviceRegion('Core API').getByText('Сервис работает')).toBeTruthy()
  })

  it('отменяет незавершённые запросы при размонтировании', async () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    const core = deferred<Response>()
    const chat = deferred<Response>()
    const { calls } = installFetch({
      [CORE_STATUS_URL]: () => core.promise,
      [CHAT_STATUS_URL]: () => chat.promise,
    })

    const { container, unmount } = render(<SystemStatus />)

    expect(calls).toHaveLength(2)
    expect(calls.every((call) => call.signal?.aborted === false)).toBe(true)

    unmount()

    expect(calls.every((call) => call.signal?.aborted === true)).toBe(true)

    core.resolve(jsonResponse(coreOkBody))
    chat.resolve(jsonResponse(chatOkBody))
    await act(async () => {
      await Promise.resolve()
    })

    expect(container.textContent).toBe('')
    expect(errorSpy).not.toHaveBeenCalled()
  })

  it('корректно переживает повторный запуск эффектов в StrictMode', async () => {
    const { calls } = installFetch({
      [CORE_STATUS_URL]: async () => jsonResponse(coreOkBody),
      [CHAT_STATUS_URL]: async () => jsonResponse(chatOkBody),
    })

    render(
      <StrictMode>
        <SystemStatus />
      </StrictMode>,
    )

    expect(calls).toHaveLength(4)
    expect(calls.filter((call) => call.signal?.aborted === true)).toHaveLength(2)

    await waitFor(() => {
      expect(screen.getAllByText('Сервис работает')).toHaveLength(2)
    })
    expect(screen.queryByText('Проверка состояния…')).toBeNull()
  })
})
