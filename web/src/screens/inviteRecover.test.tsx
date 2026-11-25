import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import InviteScreen from './InviteScreen'
import RecoverScreen from './RecoverScreen'
import { currentPathname, navigate } from '../router'
import { getSessionSnapshot, setSessionAnonymous } from '../api/session'
import { clearInviteResultPending } from '../inviteFlow'
import { mePayload, memberMe, ownerMe, sessionPayload } from '../test/accessFixtures'
import { apiError, stubFetch } from '../test/fetchStub'
import { jsonResponse } from '../test/statusFixtures'

const TOKEN = 'A'.repeat(43)

beforeEach(() => {
  setSessionAnonymous(null)
  clearInviteResultPending()
  navigate('/', { replace: true })
  window.history.replaceState(null, '', '/')
})

describe('приглашение', () => {
  it('читает токен из fragment, стирает его и предупреждает об общей истории', async () => {
    let submitted: Record<string, unknown> | null = null
    stubFetch(({ url, init }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/invitations/activate')) {
        submitted = JSON.parse(String(init.body))
        return jsonResponse({
          status: 'activated',
          session_issued: false,
          recovery_codes: Array.from({ length: 10 }, (_, index) => `CODE-${index}`),
        })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    window.history.replaceState(null, '', `/invite#token=${TOKEN}`)
    render(<InviteScreen />)

    expect(screen.getByText(/Общая история пространства сохраняется/)).toBeTruthy()
    expect(window.location.hash).toBe('')
    expect(window.location.href).not.toContain(TOKEN)

    fireEvent.change(screen.getByLabelText('Логин'), { target: { value: 'member' } })
    fireEvent.change(screen.getByLabelText('Имя'), { target: { value: 'Участник' } })
    fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'very-long-password' } })
    fireEvent.change(screen.getByLabelText('Повтор пароля'), { target: { value: 'very-long-password' } })
    fireEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))

    await waitFor(() => expect(screen.getByText('CODE-0')).toBeTruthy())
    expect(screen.getByText(/сессия не выдана|Сессия не выдана/i)).toBeTruthy()
    expect(window.location.pathname).toBe('/invite')
    expect(submitted).toMatchObject({ token: TOKEN, login: 'member', display_name: 'Участник' })
    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: 'Перейти ко входу' }))
    expect(currentPathname()).toBe('/login')
  })

  it('после активации выпускает резервные коды и показывает их один раз', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/invitations/activate')) {
        return jsonResponse({
          ...mePayload(memberMe()),
          csrf_token: 'session-csrf',
          status: 'activated',
          session_issued: true,
          recovery_codes: Array.from({ length: 10 }, (_, index) => `CODE-${index}`),
        })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    window.history.replaceState(null, '', `/invite#token=${TOKEN}`)
    render(<InviteScreen />)

    fireEvent.change(screen.getByLabelText('Логин'), { target: { value: 'member' } })
    fireEvent.change(screen.getByLabelText('Имя'), { target: { value: 'Участник' } })
    fireEvent.change(screen.getByLabelText('Пароль'), { target: { value: 'very-long-password' } })
    fireEvent.change(screen.getByLabelText('Повтор пароля'), {
      target: { value: 'very-long-password' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Создать аккаунт' }))

    expect(await screen.findByText('CODE-0')).toBeTruthy()
    expect(screen.getByRole('list', { name: 'Резервные коды' }).children).toHaveLength(10)
    expect(screen.getByText(/Сохраните коды сейчас/)).toBeTruthy()
    expect(window.location.pathname).toBe('/invite')
    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)
  })

  it('без токена объясняет недоступность приглашения', () => {
    render(<InviteScreen />)
    expect(screen.getByRole('heading', { level: 1, name: 'Приглашение в пространство' })).toBeTruthy()
    expect(screen.getByText(/недействительно, истекло или уже использовано/i)).toBeTruthy()
    expect(screen.queryByLabelText('Пароль')).toBeNull()
  })
})

describe('восстановление доступа', () => {
  it('проходит два шага и показывает серверный срок, а не расчёт клиента', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/auth/recovery/verify')) {
        return jsonResponse({ status: 'recovery_started', expires_at: '2026-11-24T12:00:00Z' })
      }
      if (url.endsWith('/auth/recovery/password')) {
        return jsonResponse({
          ...sessionPayload(ownerMe()),
          status: 'password_changed',
          reauthentication_required: true,
        })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<RecoverScreen />)
    fireEvent.change(screen.getByLabelText('Резервный код', { selector: 'input' }), {
      target: { value: 'AAAA-BBBB' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Проверить код' }))

    await screen.findByRole('heading', { name: 'Новый пароль' })
    expect(screen.getByText(/Восстановление действует до/)).toBeTruthy()

    fireEvent.change(screen.getByLabelText('Новый пароль', { selector: 'input' }), {
      target: { value: 'another-long-password' },
    })
    fireEvent.change(screen.getByLabelText('Повтор пароля'), {
      target: { value: 'another-long-password' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Установить пароль' }))

    await waitFor(() => expect(currentPathname()).toBe('/login'))
    const snapshot = getSessionSnapshot()
    expect(snapshot.status).toBe('anonymous')
    if (snapshot.status === 'anonymous') {
      expect(snapshot.notice).toBe('Пароль изменён. Войдите с новым паролем.')
    }
    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)
  })

  it('неверный код показывается ошибкой на первом шаге', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/auth/recovery/verify')) {
        return apiError(401, 'invalid_recovery_code', 'код недействителен')
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<RecoverScreen />)
    fireEvent.change(screen.getByLabelText('Резервный код', { selector: 'input' }), {
      target: { value: 'BAD-CODE' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Проверить код' }))

    expect((await screen.findByRole('alert')).textContent).toBe('Резервный код недействителен.')
    expect(screen.getByRole('heading', { name: 'Резервный код' })).toBeTruthy()
  })
})
