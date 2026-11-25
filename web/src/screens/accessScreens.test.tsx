import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import LoginScreen from './LoginScreen'
import SetupScreen from './SetupScreen'
import { currentPathname, navigate } from '../router'
import { setSessionAnonymous } from '../api/session'
import { mePayload, ownerMe } from '../test/accessFixtures'
import { apiError, stubFetch } from '../test/fetchStub'
import { jsonResponse } from '../test/statusFixtures'

beforeEach(() => {
  setSessionAnonymous(null)
  navigate('/', { replace: true })
  window.history.replaceState(null, '', '/')
})

function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

describe('экран первоначальной настройки', () => {
  it('показывает форму, создаёт владельца и показывает коды один раз', async () => {
    const mock = stubFetch(({ url }) => {
      if (url.endsWith('/setup/status')) return jsonResponse({ status: 'setup_required' })
      if (url.endsWith('/setup/csrf')) return jsonResponse({ csrf_token: 'setup-csrf' })
      if (url.endsWith('/setup')) {
        return jsonResponse({
          status: 'configured',
          login: 'owner',
          display_name: 'Владелец',
          recovery_codes: ['AAAA-BBBB', 'CCCC-DDDD'],
          csrf_token: 'session-csrf',
        })
      }
      if (url.endsWith('/me')) return jsonResponse(mePayload(ownerMe()))
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<SetupScreen />)

    await screen.findByRole('heading', { level: 1, name: 'Первоначальная настройка' })
    fill('Логин', 'owner')
    fill('Имя', 'Владелец')
    fill('Пароль', 'very-long-password')
    fill('Повтор пароля', 'very-long-password')
    fireEvent.click(screen.getByRole('button', { name: 'Создать пространство' }))

    await screen.findByText('AAAA-BBBB')
    expect(screen.getByText('CCCC-DDDD')).toBeTruthy()
    expect(screen.getByRole('list', { name: 'Резервные коды' })).toBeTruthy()
    expect(screen.getByText(/не будут показаны повторно/i)).toBeTruthy()

    const setupCall = mock.mock.calls.find(([input]) => String(input).endsWith('/setup'))
    expect(setupCall).toBeDefined()
    const body = JSON.parse(String((setupCall?.[1] as RequestInit).body))
    expect(body).toEqual({
      csrf_token: 'setup-csrf',
      login: 'owner',
      display_name: 'Владелец',
      password: 'very-long-password',
    })
    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)
  })

  it('показывает недоступность и не подменяет её пустой формой', async () => {
    stubFetch(() => {
      throw new TypeError('Failed to fetch')
    })

    render(<SetupScreen />)

    await screen.findByRole('heading', { name: 'Мастер недоступен' })
    expect(screen.getByRole('button', { name: 'Повторить' })).toBeTruthy()
  })

  it('завершённая настройка переводит ко входу', async () => {
    stubFetch(() => apiError(404, 'not_found', 'маршрут не найден'))

    render(<SetupScreen />)

    await waitFor(() => expect(currentPathname()).toBe('/login'))
  })
})

describe('экран входа', () => {
  it('сообщает об ошибке, не различая логин и пароль, и очищает пароль', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/auth/login')) {
        return apiError(401, 'invalid_credentials', 'неверные данные')
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<LoginScreen />)
    fill('Логин', 'owner')
    fill('Пароль', 'wrong-password')
    fireEvent.click(screen.getByRole('button', { name: 'Войти' }))

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toBe('Неверный логин или пароль.')
    expect((screen.getByLabelText('Пароль') as HTMLInputElement).value).toBe('')
  })

  it('ограничение попыток показывается как ошибка, без автоматического повтора', async () => {
    const mock = stubFetch(({ url }) => {
      if (url.endsWith('/auth/csrf')) return jsonResponse({ csrf_token: 'pre-auth' })
      if (url.endsWith('/auth/login')) return apiError(429, 'rate_limited', 'слишком часто')
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<LoginScreen />)
    fill('Логин', 'owner')
    fill('Пароль', 'wrong-password')
    fireEvent.click(screen.getByRole('button', { name: 'Войти' }))

    expect((await screen.findByRole('alert')).textContent).toBe(
      'Слишком много попыток. Повторите позже.',
    )
    expect(mock.mock.calls.filter(([input]) => String(input).endsWith('/auth/login'))).toHaveLength(1)
  })

  it('показывает истечение сессии отдельно от первой загрузки', () => {
    setSessionAnonymous('Сессия истекла. Войдите снова.')
    render(<LoginScreen />)
    expect(screen.getByText('Сессия истекла. Войдите снова.')).toBeTruthy()
  })
})
