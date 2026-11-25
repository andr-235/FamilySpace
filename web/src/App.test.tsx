import { beforeEach, describe, expect, it } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import App from './App'
import { ensureSessionLoaded } from './api/auth'
import { setSessionAnonymous } from './api/session'
import { expireSession } from './api/session'
import { clearInviteResultPending } from './inviteFlow'
import { currentPathname, navigate } from './router'
import { clearSetupResultPending } from './setupFlow'
import { exportOnlyMe, mePayload, memberMe, ownerMe } from './test/accessFixtures'
import { apiError, stubFetch } from './test/fetchStub'
import { jsonResponse } from './test/statusFixtures'
import { deferred } from './test/statusFixtures'
import { formatDateTime } from './format'

function activeDeletion() {
  return {
    state: 'active',
    deletion_started_at: null,
    purge_not_before: null,
    purge_effective_at: null,
    purge_started_at: null,
    purged_at: null,
  }
}

beforeEach(() => {
  setSessionAnonymous(null)
  clearSetupResultPending()
  clearInviteResultPending()
  navigate('/', { replace: true })
})

describe('маршруты и границы доступа', () => {
  it('после настройки не уводит с одноразовых резервных кодов', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) return jsonResponse(mePayload(ownerMe()))
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/setup/status')) return jsonResponse({ status: 'setup_required' })
      if (url.endsWith('/setup/csrf')) return jsonResponse({ csrf_token: 'setup-csrf' })
      if (url.endsWith('/setup')) {
        return jsonResponse({
          status: 'configured',
          login: 'owner',
          display_name: 'Владелец',
          recovery_codes: ['AAAA-BBBB'],
          csrf_token: 'session-csrf',
        })
      }
      if (url.endsWith('/notifications')) return jsonResponse({ notifications: [] })
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    setSessionAnonymous(null)
    navigate('/setup', { replace: true })

    render(<App />)

    await screen.findByRole('heading', { level: 1, name: 'Первоначальная настройка' })
    fireEvent.change(await screen.findByLabelText('Логин'), { target: { value: 'owner' } })
    fireEvent.change(screen.getByLabelText('Имя'), { target: { value: 'Владелец' } })
    fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'very-long-password' } })
    fireEvent.change(screen.getByLabelText('Повтор пароля'), {
      target: { value: 'very-long-password' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Создать пространство' }))

    expect(await screen.findByText('AAAA-BBBB')).toBeTruthy()
    expect(currentPathname()).toBe('/setup')
    // На экранах доступа нет идентичности и меню, даже когда сессия уже выдана.
    expect(document.querySelector('.identity-bar')).toBeNull()
  })

  it('после активации приглашения показывает коды и не уводит с /invite', async () => {
    let activated = false
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) {
        return activated
          ? jsonResponse(mePayload(memberMe()))
          : apiError(401, 'unauthenticated', 'требуется действующая сессия')
      }
      if (url.endsWith('/setup/status')) return apiError(404, 'not_found', 'маршрут не найден')
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/invitations/activate')) {
        activated = true
        return jsonResponse({
          ...mePayload(memberMe()),
          csrf_token: 'session-csrf',
          status: 'activated',
          session_issued: true,
          recovery_codes: Array.from({ length: 10 }, (_, index) => `CODE-${index}`),
        })
      }
      if (url.endsWith('/notifications')) return jsonResponse({ notifications: [] })
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/invite', { replace: true })
    window.history.replaceState(null, '', `/invite#token=${'A'.repeat(43)}`)

    render(<App />)

    await screen.findByRole('heading', { level: 1, name: 'Приглашение в пространство' })
    fireEvent.change(screen.getByLabelText('Логин'), { target: { value: 'member' } })
    fireEvent.change(screen.getByLabelText('Имя'), { target: { value: 'Участник' } })
    fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'very-long-password' } })
    fireEvent.change(screen.getByLabelText('Повтор пароля'), {
      target: { value: 'very-long-password' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))

    expect(await screen.findByText('CODE-0')).toBeTruthy()
    expect(screen.getByRole('list', { name: 'Резервные коды' }).children).toHaveLength(10)
    expect(currentPathname()).toBe('/invite')
    expect(document.querySelector('.identity-bar')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Перейти в пространство' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Семейное пространство' })).toBeTruthy()
    await waitFor(() => expect(currentPathname()).toBe('/'))
  })

  it('владелец открывает управление пространством', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) return jsonResponse(mePayload(ownerMe()))
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/space/deletion')) return jsonResponse(activeDeletion())
      if (url.endsWith('/members')) return jsonResponse({ members: [] })
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space', { replace: true })

    render(<App />)

    expect(
      await screen.findByRole('heading', { level: 1, name: 'Управление пространством' }),
    ).toBeTruthy()
    expect(screen.getByText('Владелец · владелец')).toBeTruthy()
  })

  it('дата очистки в полосе режима и карточке совпадает', async () => {
    const mock = stubFetch(({ url }) => {
      if (url.endsWith('/me')) {
        return jsonResponse(
          mePayload(ownerMe({ space: { id: 'space', state: 'pending_deletion' } })),
        )
      }
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/space/deletion')) {
        return jsonResponse({
          ...activeDeletion(),
          state: 'pending_deletion',
          deletion_started_at: '2026-11-25T10:00:00Z',
          purge_not_before: '2026-12-25T10:00:00Z',
          purge_effective_at: '2026-12-25T18:40:00Z',
        })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space', { replace: true })

    render(<App />)

    await screen.findByRole('heading', { name: 'Удаление запланировано' })
    const expectedDate = formatDateTime('2026-12-25T18:40:00Z')
    const banner = document.querySelector('.mode-banner')
    expect(banner?.textContent).toContain(expectedDate)
    expect(screen.getByText(/Очистка запланирована на/).textContent).toContain(expectedDate)
    const deletionReads = mock.mock.calls.filter((call) =>
      String(call[0]).endsWith('/space/deletion'),
    )
    expect(deletionReads).toHaveLength(1)
  })

  it('пока дата загружается, полоса и карточка не противоречат друг другу', async () => {
    const pending = deferred<Response>()
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) {
        return jsonResponse(
          mePayload(ownerMe({ space: { id: 'space', state: 'pending_deletion' } })),
        )
      }
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/space/deletion')) return pending.promise
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space', { replace: true })

    render(<App />)

    await screen.findByRole('heading', { name: 'Удаление запланировано' })
    expect(screen.getAllByText(/Дата очистки загружается/)).toHaveLength(2)
    expect(screen.queryByText(/Очистка запланирована на/)).toBeNull()
    expect(document.body.textContent).not.toMatch(/2026/)
  })

  it('при недоступности даты полоса и карточка явно сообщают об этом', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) {
        return jsonResponse(
          mePayload(ownerMe({ space: { id: 'space', state: 'pending_deletion' } })),
        )
      }
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/space/deletion')) {
        return apiError(503, 'unavailable', 'сервис временно недоступен')
      }
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space', { replace: true })

    render(<App />)

    await screen.findByRole('heading', { name: 'Удаление запланировано' })
    expect(screen.getAllByText(/Дату очистки получить не удалось/)).toHaveLength(2)
    expect(screen.queryByText(/Очистка запланирована на/)).toBeNull()
  })

  it('режим export_only не получает экраны пространства', async () => {    stubFetch(({ url }) => {
      if (url.endsWith('/me')) return jsonResponse(mePayload(exportOnlyMe()))
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/account', { replace: true })

    render(<App />)

    expect(await screen.findByRole('heading', { level: 1, name: 'Режим экспорта' })).toBeTruthy()
    expect(currentPathname()).toBe('/export')
    expect(screen.queryByRole('heading', { name: 'Аккаунт' })).toBeNull()
  })

  it('участник не открывает маршруты владельца', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) return jsonResponse(mePayload(memberMe()))
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/notifications')) return jsonResponse({ notifications: [] })
      if (url.endsWith('/members')) return jsonResponse({ members: [] })
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space/delete', { replace: true })

    render(<App />)

    expect(await screen.findByRole('heading', { level: 1, name: 'Семейное пространство' })).toBeTruthy()
    expect(currentPathname()).toBe('/')
    expect(screen.queryByRole('heading', { name: 'Удаление пространства' })).toBeNull()
  })

  it('истечение сессии переводит к входу с сообщением', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/me')) return jsonResponse(mePayload(ownerMe()))
      if (url.endsWith('/auth/session/csrf')) return jsonResponse({ csrf_token: 'session-csrf' })
      if (url.endsWith('/space/deletion')) return jsonResponse(activeDeletion())
      if (url.endsWith('/members')) return jsonResponse({ members: [] })
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      if (url.endsWith('/setup/status')) return apiError(404, 'not_found', 'маршрут не найден')
      throw new Error(`неожиданный запрос ${url}`)
    })
    await ensureSessionLoaded(true)
    navigate('/space', { replace: true })

    render(<App />)
    await screen.findByRole('heading', { level: 1, name: 'Управление пространством' })

    act(() => {
      expireSession()
    })

    expect(await screen.findByRole('heading', { level: 1, name: 'Вход' })).toBeTruthy()
    await waitFor(() => expect(currentPathname()).toBe('/login'))
    expect(screen.getByText('Сессия истекла. Войдите снова.')).toBeTruthy()
  })
})
