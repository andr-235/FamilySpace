import { beforeEach, describe, expect, it } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { useDeletionState } from './useDeletionState'
import { setSessionAnonymous } from '../api/session'
import { stubFetch } from '../test/fetchStub'
import { deferred, jsonResponse } from '../test/statusFixtures'

function deletionPayload(state: string, purgeEffectiveAt: string | null) {
  return {
    state,
    deletion_started_at: state === 'pending_deletion' ? '2026-11-25T10:00:00Z' : null,
    purge_not_before: state === 'pending_deletion' ? '2026-12-25T10:00:00Z' : null,
    purge_effective_at: purgeEffectiveAt,
    purge_started_at: null,
    purged_at: null,
  }
}

beforeEach(() => {
  setSessionAnonymous(null)
})

describe('состояние удаления пространства', () => {
  it('проходит загрузку и получает серверную дату', async () => {
    const pending = deferred<Response>()
    stubFetch(({ url }) => {
      if (url.endsWith('/space/deletion')) return pending.promise
      throw new Error(`неожиданный запрос ${url}`)
    })

    const { result } = renderHook(() => useDeletionState(true))
    expect(result.current.state.status).toBe('loading')

    pending.resolve(jsonResponse(deletionPayload('pending_deletion', '2026-12-25T18:40:00Z')))
    await waitFor(() => expect(result.current.state.status).toBe('ready'))
    if (result.current.state.status === 'ready') {
      expect(result.current.state.value.purgeEffectiveAt).toBe('2026-12-25T18:40:00Z')
    }
  })

  it('сообщает об ошибке, не подставляя дату', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/space/deletion')) {
        return jsonResponse({ code: 'unavailable', message: 'сервис временно недоступен' }, 503)
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    const { result } = renderHook(() => useDeletionState(true))
    await waitFor(() => expect(result.current.state.status).toBe('error'))
  })

  it('обновление сразу снимает прежнюю дату до нового ответа', async () => {
    const first = deferred<Response>()
    const second = deferred<Response>()
    let reads = 0
    stubFetch(({ url }) => {
      if (url.endsWith('/space/deletion')) {
        reads += 1
        return reads === 1 ? first.promise : second.promise
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    const { result } = renderHook(() => useDeletionState(true))
    first.resolve(jsonResponse(deletionPayload('pending_deletion', '2026-12-25T18:40:00Z')))
    await waitFor(() => expect(result.current.state.status).toBe('ready'))

    act(() => {
      result.current.refresh()
    })
    expect(result.current.state.status).toBe('loading')

    second.resolve(jsonResponse(deletionPayload('active', null)))
    await waitFor(() => expect(result.current.state.status).toBe('ready'))
    if (result.current.state.status === 'ready') {
      expect(result.current.state.value.state).toBe('active')
    }
  })

  it('поздний ответ устаревшего запроса не перезаписывает новое состояние', async () => {
    const stale = deferred<Response>()
    const fresh = deferred<Response>()
    let reads = 0
    stubFetch(({ url }) => {
      if (url.endsWith('/space/deletion')) {
        reads += 1
        return reads === 1 ? stale.promise : fresh.promise
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    const { result } = renderHook(() => useDeletionState(true))
    act(() => {
      result.current.refresh()
    })
    fresh.resolve(jsonResponse(deletionPayload('active', null)))
    await waitFor(() => expect(result.current.state.status).toBe('ready'))
    if (result.current.state.status === 'ready') {
      expect(result.current.state.value.state).toBe('active')
    }

    // Устаревший ответ приходит позже, но относится к отменённому запросу.
    stale.resolve(jsonResponse(deletionPayload('pending_deletion', '2026-12-25T18:40:00Z')))
    await new Promise((resolve) => setTimeout(resolve, 20))
    if (result.current.state.status === 'ready') {
      expect(result.current.state.value.state).toBe('active')
      expect(result.current.state.value.purgeEffectiveAt).toBeNull()
    }
  })
})
