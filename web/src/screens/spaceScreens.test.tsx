import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import AccountScreen from './AccountScreen'
import DeleteSpaceScreen from './DeleteSpaceScreen'
import SpaceScreen from './SpaceScreen'
import TransferScreen from './TransferScreen'
import { navigate } from '../router'
import { setSessionAnonymous, setSessionAuthenticated } from '../api/session'
import type { Me } from '../api/me.types'
import type { DeletionRecord } from '../api/space.types'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { useDeletionState } from '../hooks/useDeletionState'
import {
  MEMBERSHIP_MEMBER,
  MEMBERSHIP_OWNER,
  memberMe,
  mePayload,
  ownerMe,
} from '../test/accessFixtures'
import { stubFetch } from '../test/fetchStub'
import { jsonResponse } from '../test/statusFixtures'
import { formatDateTime } from '../format'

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

function deletionRecord(overrides: Partial<DeletionRecord> = {}): DeletionRecord {
  return {
    state: 'active',
    deletionStartedAt: null,
    purgeNotBefore: null,
    purgeEffectiveAt: null,
    purgeStartedAt: null,
    purgedAt: null,
    ...overrides,
  }
}

function deletionHandle(overrides: Partial<DeletionRecord> = {}): DeletionStateHandle {
  return {
    state: { status: 'ready', value: deletionRecord(overrides) },
    refresh: vi.fn(),
  }
}

function membersPayload() {
  return {
    members: [
      { id: MEMBERSHIP_OWNER, display_name: 'Владелец', role: 'owner' },
      { id: MEMBERSHIP_MEMBER, display_name: 'Участник', role: 'member' },
    ],
  }
}

/** Экран с настоящим хуком удаления: refresh после отмены перезапрашивает данные. */
function SpaceHarness({ me }: { me: Me }) {
  const deletion = useDeletionState(true)
  return <SpaceScreen me={me} deletion={deletion} />
}

beforeEach(() => {
  setSessionAnonymous(null)
  navigate('/', { replace: true })
})

describe('аккаунт', () => {
  it('участник видит срок 720 часов и сохранение общей истории перед выходом', () => {
    render(<AccountScreen me={memberMe()} />)

    expect(screen.getByRole('heading', { level: 1, name: 'Аккаунт' })).toBeTruthy()
    expect(screen.getByText(/720\s*часов/)).toBeTruthy()
    expect(screen.getByText(/Общие публикации сохраняются/)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Выйти из пространства' })).toBeTruthy()
  })

  it('владелец не получает действие выхода из пространства', () => {
    render(<AccountScreen me={ownerMe()} />)

    expect(screen.getByText(/Владелец не может выйти из пространства/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Выйти из пространства' })).toBeNull()
  })
})

describe('управление пространством', () => {
  it('владелец видит срок приглашения 48 часов, предупреждение о передаче и удалении', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(await screen.findByRole('heading', { name: 'Приглашение участника' })).toBeTruthy()
    expect(screen.getByText(/действует 48 часов/)).toBeTruthy()
    expect(screen.getByText(/Права администрирования Docker и операционной системы не передаются/)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Перейти к подтверждению удаления' })).toBeTruthy()
  })

  it('состав пространства показывает второго участника и действие исключения', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<SpaceScreen me={ownerMe()} deletion={deletionHandle()} />)

    expect(await screen.findByRole('heading', { name: 'Состав пространства' })).toBeTruthy()
    expect(screen.getByText('Участник')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Исключить участника Участник' })).toBeTruthy()
    expect(screen.queryByText(/Второй участник не подключён/)).toBeNull()
  })

  it('участник не получает действие исключения', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<SpaceScreen me={memberMe()} deletion={deletionHandle()} />)

    expect(await screen.findByRole('heading', { name: 'Состав пространства' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
  })

  it('запланированное удаление показывает серверную дату и отмену', () => {
    render(
      <SpaceScreen
        me={ownerMe({ space: { id: 'space', state: 'pending_deletion' } })}
        deletion={deletionHandle({
          state: 'pending_deletion',
          deletionStartedAt: '2026-11-20T10:00:00Z',
          purgeNotBefore: '2026-12-20T10:00:00Z',
          purgeEffectiveAt: '2026-12-20T18:40:00Z',
        })}
      />,
    )

    expect(screen.getByRole('heading', { name: 'Удаление запланировано' })).toBeTruthy()
    expect(screen.getByText(/Очистка запланирована на/)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Отменить удаление' })).toBeTruthy()
    expect(screen.queryByRole('heading', { name: 'Приглашение участника' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Исключить участника/ })).toBeNull()
  })

  it('отмена удаления сообщает о возврате в рабочий режим и убирает прежнюю дату', async () => {
    let deletionReads = 0
    stubFetch(({ url, init }) => {
      if (url.endsWith('/space/deletion')) {
        if (init.method === 'DELETE') return jsonResponse(activeDeletion())
        deletionReads += 1
        return jsonResponse(
          deletionReads === 1
            ? {
                ...activeDeletion(),
                state: 'pending_deletion',
                deletion_started_at: '2026-11-20T10:00:00Z',
                purge_not_before: '2026-12-20T10:00:00Z',
                purge_effective_at: '2026-12-20T18:40:00Z',
              }
            : activeDeletion(),
        )
      }
      if (url.endsWith('/members')) return jsonResponse(membersPayload())
      if (url.endsWith('/me')) return jsonResponse(mePayload(ownerMe()))
      if (url.endsWith('/invitations/current')) return jsonResponse({ invitation: null })
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })

    setSessionAuthenticated(ownerMe(), 'session-csrf')
    render(<SpaceHarness me={ownerMe()} />)
    await screen.findByRole('button', { name: 'Отменить удаление' })
    const expectedDate = formatDateTime('2026-12-20T18:40:00Z')
    expect(screen.getByText(/Очистка запланирована на/).textContent).toContain(expectedDate)
    fireEvent.change(screen.getByLabelText('Текущий пароль'), {
      target: { value: 'owner-password-2026' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Отменить удаление' }))

    expect(await screen.findByText(/Пространство вернулось в рабочий режим/)).toBeTruthy()
    expect(screen.getByRole('heading', { name: 'Приглашение участника' })).toBeTruthy()
    expect(screen.queryByText(/Очистка запланирована на/)).toBeNull()
  })
})

describe('передача владения', () => {
  it('участник видит серверный срок запроса и границу прав Docker/ОС', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/ownership-transfer')) {
        return jsonResponse({
          transfer: {
            status: 'pending',
            requested_at: '2026-11-24T10:00:00Z',
            expires_at: '2026-11-25T10:00:00Z',
          },
        })
      }
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<TransferScreen me={memberMe()} />)

    expect(await screen.findByText(/Запрос действует до/)).toBeTruthy()
    expect(screen.getByText(/Права администрирования Docker и операционной системы не передаются/)).toBeTruthy()
    expect(screen.getByText(/администратор хоста сохраняет возможность локального восстановления/i)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Подтвердить передачу' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Отклонить' })).toBeTruthy()
  })

  it('без запроса объясняет отсутствие активной передачи', async () => {
    stubFetch(({ url }) => {
      if (url.endsWith('/ownership-transfer')) return jsonResponse({ transfer: null })
      throw new Error(`неожиданный запрос ${url}`)
    })

    render(<TransferScreen me={memberMe()} />)

    expect(await screen.findByText('Активного запроса на передачу владения нет.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Подтвердить передачу' })).toBeNull()
  })
})

describe('подтверждение удаления пространства', () => {
  it('это отдельная страница с последствиями и сроком 720 часов', () => {
    render(<DeleteSpaceScreen deletion={deletionHandle()} />)

    expect(screen.getByRole('heading', { level: 1, name: 'Удаление пространства' })).toBeTruthy()
    expect(screen.getByText(/не ранее чем через 720 часов/)).toBeTruthy()
    expect(screen.getByText(/Общие публикации могут сохраняться/)).toBeTruthy()
    expect(screen.getByLabelText('Текущий пароль')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Запустить удаление' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Отмена' })).toBeTruthy()
  })
})
