import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import RemoveMemberScreen from './RemoveMemberScreen'
import SpaceScreen from './SpaceScreen'
import type { DeletionRecord } from '../api/space.types'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import {
  MEMBERSHIP_MEMBER,
  MEMBERSHIP_OWNER,
  memberMe,
  ownerMe,
} from '../test/accessFixtures'
import {
  clearMemberRemovalNotice,
} from '../removalFlow'
import { currentPathname, navigate } from '../router'
import {
  getSessionSnapshot,
  setSessionAnonymous,
  setSessionAuthenticated,
} from '../api/session'
import { apiError, callAt, stubFetch } from '../test/fetchStub'
import { deferred, jsonResponse } from '../test/statusFixtures'

function deletionHandle(overrides: Partial<DeletionRecord> = {}): DeletionStateHandle {
  return {
    state: {
      status: 'ready',
      value: {
        state: 'active',
        deletionStartedAt: null,
        purgeNotBefore: null,
        purgeEffectiveAt: null,
        purgeStartedAt: null,
        purgedAt: null,
        ...overrides,
      },
    },
    refresh: vi.fn(),
  }
}

function membersPayload(withMember = true) {
  return {
    members: withMember
      ? [
          { id: MEMBERSHIP_OWNER, display_name: 'Владелец', role: 'owner' },
          { id: MEMBERSHIP_MEMBER, display_name: 'Участник', role: 'member' },
        ]
      : [{ id: MEMBERSHIP_OWNER, display_name: 'Владелец', role: 'owner' }],
  }
}

function endedPayload() {
  return {
    status: 'membership_ended',
    membership_id: MEMBERSHIP_MEMBER,
    ended_at: '2026-11-25T10:00:00Z',
    purge_due_at: '2026-12-25T10:00:00Z',
  }
}

function spaceStub(
  overrides: (url: string, init: RequestInit) => Response | undefined = () => undefined,
) {
  return stubFetch(({ url, init }) => {
    const custom = overrides(url, init)
    if (custom !== undefined) return custom
    if (url.endsWith('/members')) return jsonResponse(membersPayload())
    if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
    if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
    throw new Error(`неожиданный запрос ${url}`)
  })
}

function confirmationStub(
  overrides: (url: string, init: RequestInit) => Response | Promise<Response> | undefined,
) {
  return stubFetch(({ url, init }) => {
    const custom = overrides(url, init)
    if (custom !== undefined) return custom
    if (url.endsWith('/members')) return jsonResponse(membersPayload())
    if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
    throw new Error(`неожиданный запрос ${url}`)
  })
}

beforeEach(() => {
  setSessionAnonymous(null)
  clearMemberRemovalNotice()
  navigate('/space', { replace: true })
})

describe('управление составом пространства', () => {
  it('владелец переходит к подтверждению с идентификатором членства участника', async () => {
    spaceStub()

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    fireEvent.click(
      await screen.findByRole('button', { name: 'Исключить участника Участник' }),
    )
    expect(currentPathname()).toBe(`/space/remove-member/${MEMBERSHIP_MEMBER}`)
  })

  it('не предлагает исключение для самого владельца', async () => {
    spaceStub()

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(
      await screen.findByRole('button', { name: 'Исключить участника Участник' }),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника Владелец/ })).toBeNull()
  })

  it('обычный участник не видит действие исключения', async () => {
    spaceStub()

    render(<SpaceScreen me={memberMe()} deletion={deletionHandle()} />)

    expect(await screen.findByRole('heading', { name: 'Состав пространства' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
  })

  it('при действующей передаче владения действие скрыто и объяснено', async () => {
    spaceStub((url) => {
      if (url.endsWith('/ownership-transfer')) {
        return jsonResponse({
          transfer: {
            status: 'pending',
            requested_at: '2026-11-25T10:00:00Z',
            expires_at: '2026-11-26T10:00:00Z',
          },
        })
      }
      return undefined
    })

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(
      await screen.findByText(/Пока действует передача владения, состав пространства не изменяется/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
  })

  it('созданная на этом же экране передача сразу скрывает исключение', async () => {
    let initiated = false
    stubFetch(({ url, init }) => {
      if (url.endsWith('/ownership-transfer')) {
        if (init.method === 'POST') {
          initiated = true
          return jsonResponse({
            status: 'ownership_transfer_pending',
            initiated_at: '2026-11-25T10:00:00Z',
            expires_at: '2026-11-26T10:00:00Z',
          })
        }
        return jsonResponse({
          transfer: initiated
            ? {
                status: 'pending',
                requested_at: '2026-11-25T10:00:00Z',
                expires_at: '2026-11-26T10:00:00Z',
              }
            : null,
        })
      }
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      throw new Error(`неожиданный запрос ${url}`)
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)
    await screen.findByRole('button', { name: 'Исключить участника Участник' })

    fireEvent.change(screen.getByLabelText('Текущий пароль'), {
      target: { value: 'owner-password-2026' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Передать владение' }))

    expect(
      await screen.findByText(
        /Пока действует передача владения, состав пространства не изменяется/,
      ),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
  })

  it('не показывает действие, пока состав не подтверждён сервером', async () => {
    const pendingMembers = deferred<Response>()
    spaceStub((url) => {
      if (url.endsWith('/members')) return pendingMembers.promise as unknown as Response
      return undefined
    })

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(await screen.findByRole('heading', { name: 'Состав пространства' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Создать приглашение' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Передать владение' })).toBeNull()
  })

  it('не предлагает создать приглашение, когда второе место занято', async () => {
    spaceStub()

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(
      await screen.findByText(/Второе место занято действующим участником/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Создать приглашение' })).toBeNull()
  })

  it('не предлагает передачу владения без второго участника', async () => {
    spaceStub((url) => {
      if (url.endsWith('/members')) return jsonResponse(membersPayload(false))
      return undefined
    })

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(
      await screen.findByText(/Передача владения доступна после подключения второго участника/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Передать владение' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Создать приглашение' })).toBeTruthy()
  })

  it('после успешного исключения показывает сообщение и освободившееся место', async () => {
    let removed = false
    stubFetch(({ url, init }) => {
      if (init.method === 'DELETE') {
        removed = true
        return jsonResponse(endedPayload())
      }
      if (url.endsWith('/members')) return jsonResponse(membersPayload(!removed))
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Исключить участника' }))
    await waitFor(() => expect(currentPathname()).toBe('/space'))

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)
    expect(await screen.findByText(/Участник «Участник» исключён/)).toBeTruthy()
    expect(await screen.findByText(/Свободное место доступно для нового приглашения/)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Создать приглашение' })).toBeTruthy()
  })
})

describe('подтверждение исключения', () => {
  beforeEach(() => {
    navigate(`/space/remove-member/${MEMBERSHIP_MEMBER}`, { replace: true })
  })

  it('показывает участника и все последствия', async () => {
    confirmationStub(() => undefined)

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )

    expect(await screen.findByRole('heading', { level: 1, name: 'Исключение участника' })).toBeTruthy()
    expect(screen.getByText('Участник', { selector: 'dd' })).toBeTruthy()
    for (const text of [
      /немедленно теряет обычный доступ/,
      /сессии участника отзываются/,
      /pending_deletion/,
      /export_only/,
      /очистке через 720 часов/,
      /разрешённый экспорт/,
      /Общая история пространства может сохраняться/,
    ]) {
      expect(screen.getByText(text)).toBeTruthy()
    }
    expect(screen.getByRole('button', { name: 'Исключить участника' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Отмена' })).toBeTruthy()
  })

  it('отмена возвращает к управлению без DELETE-запроса', async () => {
    const mock = confirmationStub(() => undefined)

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    await screen.findByRole('button', { name: 'Исключить участника' })
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))

    expect(currentPathname()).toBe('/space')
    expect(
      mock.mock.calls.filter((call) => call[1]?.method === 'DELETE'),
    ).toHaveLength(0)
  })

  it('передаёт membership.id и текущий CSRF, запрос не повторяется', async () => {
    const mock = confirmationStub((url, init) => {
      if (init.method === 'DELETE') {
        expect(url).toMatch(new RegExp(`/members/${MEMBERSHIP_MEMBER}$`))
        return jsonResponse(endedPayload())
      }
      return undefined
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Исключить участника' }))
    await waitFor(() => expect(currentPathname()).toBe('/space'))

    const deletes = mock.mock.calls.filter((call) => call[1]?.method === 'DELETE')
    expect(deletes).toHaveLength(1)
    const call = callAt(mock, mock.mock.calls.indexOf(deletes[0]))
    expect((call.init.headers as Record<string, string>)['X-CSRF-Token']).toBe('session-csrf')
  })

  it.each([
    [403, 'Недостаточно прав.'],
    [404, 'отказ 404'],
    [409, 'отказ 409'],
    [503, 'Сервис недоступен. Результат запроса не подтверждён; проверьте состояние.'],
  ])('показывает серверный отказ %i и остаётся на странице', async (status, expected) => {
    const mock = confirmationStub((_url, init) => {
      if (init.method === 'DELETE') {
        return apiError(status, 'operation_failed', `отказ ${status}`)
      }
      return undefined
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Исключить участника' }))

    expect(await screen.findByText(expected)).toBeTruthy()
    expect(currentPathname()).toBe(`/space/remove-member/${MEMBERSHIP_MEMBER}`)
    expect(
      mock.mock.calls.filter((call) => call[1]?.method === 'DELETE'),
    ).toHaveLength(1)
  })

  it('401 завершает локальную сессию и не показывает успех', async () => {
    confirmationStub((_url, init) => {
      if (init.method === 'DELETE') return apiError(401, 'session_invalid', 'сессия недействительна')
      return undefined
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Исключить участника' }))

    await waitFor(() => expect(getSessionSnapshot().status).toBe('anonymous'))
    expect(screen.queryByText(/Участник «Участник» исключён/)).toBeNull()
  })

  it('сетевой отказ не выдаётся за успех и не утверждает откат', async () => {
    stubFetch(({ url, init }) => {
      if (init.method === 'DELETE') throw new TypeError('fetch failed')
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Исключить участника' }))

    expect(
      await screen.findByText(/Результат запроса неизвестен; проверьте состояние/),
    ).toBeTruthy()
    expect(screen.queryByText(/исключён/)).toBeNull()
    expect(currentPathname()).toBe(`/space/remove-member/${MEMBERSHIP_MEMBER}`)
  })

  it('повторное нажатие во время запроса не отправляет второй DELETE', async () => {
    const pendingDelete = deferred<Response>()
    const mock = confirmationStub((_url, init) => {
      if (init.method === 'DELETE') return pendingDelete.promise
      return undefined
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    const button = await screen.findByRole('button', { name: 'Исключить участника' })
    fireEvent.click(button)
    fireEvent.click(button)
    fireEvent.click(button)

    expect(screen.getByText('Исключение участника…')).toBeTruthy()
    expect(
      mock.mock.calls.filter((call) => call[1]?.method === 'DELETE'),
    ).toHaveLength(1)

    pendingDelete.resolve(jsonResponse(endedPayload()))
    await waitFor(() => expect(currentPathname()).toBe('/space'))
  })

  it('два нажатия в одном тике отправляют один DELETE', async () => {
    const pendingDelete = deferred<Response>()
    const mock = confirmationStub((_url, init) => {
      if (init.method === 'DELETE') return pendingDelete.promise
      return undefined
    })
    setSessionAuthenticated(ownerMe(), 'session-csrf')

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )
    const button = await screen.findByRole('button', { name: 'Исключить участника' })
    await act(async () => {
      button.click()
      button.click()
    })

    expect(
      mock.mock.calls.filter((call) => call[1]?.method === 'DELETE'),
    ).toHaveLength(1)

    pendingDelete.resolve(jsonResponse(endedPayload()))
    await waitFor(() => expect(currentPathname()).toBe('/space'))
  })

  it('при pending_deletion подтверждение недоступно', async () => {
    confirmationStub(() => undefined)

    render(
      <RemoveMemberScreen
        me={ownerMe({ space: { id: 'space', state: 'pending_deletion' } })}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle({ state: 'pending_deletion' })}
      />,
    )

    expect(
      await screen.findByText(/Изменение состава недоступно/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Исключить участника' })).toBeNull()
  })

  it('при действующей передаче подтверждение недоступно', async () => {
    confirmationStub((url) => {
      if (url.endsWith('/ownership-transfer')) {
        return jsonResponse({
          transfer: {
            status: 'pending',
            requested_at: '2026-11-25T10:00:00Z',
            expires_at: '2026-11-26T10:00:00Z',
          },
        })
      }
      return undefined
    })

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )

    expect(
      await screen.findByText(/Пока действует передача владения, исключение участника недоступно/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Исключить участника' })).toBeNull()
  })

  it('неизвестный или уже исключённый участник не подтверждается', async () => {
    confirmationStub(() => undefined)

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={'99999999-9999-4999-8999-999999999999'}
        deletion={deletionHandle()}
      />,
    )

    expect(await screen.findByText(/Участник уже исключён или состав пространства изменился/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Исключить участника' })).toBeNull()
  })

  it('неподтверждённое состояние передачи скрывает действие', async () => {
    confirmationStub((url) => {
      if (url.endsWith('/ownership-transfer')) {
        return apiError(503, 'unavailable', 'сервис временно недоступен')
      }
      return undefined
    })

    render(
      <RemoveMemberScreen
        me={ownerMe()}
        membershipId={MEMBERSHIP_MEMBER}
        deletion={deletionHandle()}
      />,
    )

    expect(
      await screen.findByText(/Состояние передачи владения не подтверждено/),
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Исключить участника' })).toBeNull()
  })
})
