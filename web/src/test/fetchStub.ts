import { vi } from 'vitest'
import { jsonResponse } from './statusFixtures'

export interface FetchCall {
  url: string
  init: RequestInit
}

/** Подменяет fetch и возвращает журнал вызовов с разобранными аргументами. */
export function stubFetch(
  handler: (call: FetchCall) => Promise<Response> | Response,
): ReturnType<typeof vi.fn> {
  const mock = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    return handler({ url: String(input), init })
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

export function apiError(status: number, code: string, message: string): Response {
  return jsonResponse({ code, message }, status)
}

export function callAt(mock: ReturnType<typeof vi.fn>, index: number): FetchCall {
  const call = mock.mock.calls[index]
  if (call === undefined) throw new Error(`нет вызова fetch #${index}`)
  return { url: String(call[0]), init: (call[1] ?? {}) as RequestInit }
}
