import type { Me, SessionPayload } from '../api/me.types'
import type { NotificationItem } from '../api/space.types'

export const OWNER_ID = '11111111-1111-4111-8111-111111111111'
export const MEMBER_ID = '22222222-2222-4222-8222-222222222222'
export const SPACE_ID = '33333333-3333-4333-8333-333333333333'
export const MEMBERSHIP_OWNER = '44444444-4444-4444-8444-444444444444'
export const MEMBERSHIP_MEMBER = '55555555-5555-4555-8555-555555555555'

export function ownerMe(overrides: Partial<Me> = {}): Me {
  return {
    account: {
      id: OWNER_ID,
      login: 'owner',
      displayName: 'Владелец',
      state: 'active',
      createdAt: '2026-11-01T10:00:00Z',
      purgeDueAt: null,
    },
    scope: 'full',
    access: { state: 'active', spaceState: 'active' },
    membership: {
      id: MEMBERSHIP_OWNER,
      role: 'owner',
      slot: 1,
      state: 'active',
      authorAlias: 'Участник 1',
      joinedAt: '2026-11-01T10:00:00Z',
    },
    space: { id: SPACE_ID, state: 'active' },
    ...overrides,
  }
}

export function memberMe(overrides: Partial<Me> = {}): Me {
  return ownerMe({
    account: {
      id: MEMBER_ID,
      login: 'member',
      displayName: 'Участник',
      state: 'active',
      createdAt: '2026-11-02T10:00:00Z',
      purgeDueAt: null,
    },
    membership: {
      id: MEMBERSHIP_MEMBER,
      role: 'member',
      slot: 2,
      state: 'active',
      authorAlias: 'Участник 2',
      joinedAt: '2026-11-02T10:00:00Z',
    },
    ...overrides,
  })
}

export function exportOnlyMe(overrides: Partial<Me> = {}): Me {
  return {
    account: {
      id: MEMBER_ID,
      login: 'member',
      displayName: 'Участник',
      state: 'pending_deletion',
      createdAt: '2026-11-02T10:00:00Z',
      purgeDueAt: '2026-12-22T10:00:00Z',
    },
    scope: 'export_only',
    access: { state: 'pending_deletion', spaceState: null },
    membership: null,
    space: null,
    ...overrides,
  }
}

export function sessionPayload(me: Me, csrf = 'session-csrf'): SessionPayload {
  return { ...me, csrfToken: csrf, status: null }
}

export function notification(
  kind: string,
  payload: Record<string, unknown> = {},
  overrides: Partial<NotificationItem> = {},
): NotificationItem {
  return {
    id: `n-${kind}`,
    spaceId: SPACE_ID,
    kind,
    payload,
    createdAt: '2026-11-20T10:00:00Z',
    ...overrides,
  }
}

// Сериализаторы в форму фактического JSON Core API (snake_case): парсеры
// принимают только серверный контракт, а фикстуры экранов — уже разобранные
// объекты.
export function mePayload(me: Me): Record<string, unknown> {
  return {
    account: {
      id: me.account.id,
      login: me.account.login,
      display_name: me.account.displayName,
      state: me.account.state,
      created_at: me.account.createdAt,
      purge_due_at: me.account.purgeDueAt,
    },
    scope: me.scope,
    access: {
      state: me.access.state,
      space_state: me.access.spaceState,
    },
    membership:
      me.membership === null
        ? null
        : {
            id: me.membership.id,
            role: me.membership.role,
            slot: me.membership.slot,
            state: me.membership.state,
            author_alias: me.membership.authorAlias,
            joined_at: me.membership.joinedAt,
          },
    space: me.space === null ? null : { id: me.space.id, state: me.space.state },
  }
}

export function notificationPayload(item: NotificationItem): Record<string, unknown> {
  return {
    id: item.id,
    space_id: item.spaceId,
    kind: item.kind,
    payload: item.payload,
    created_at: item.createdAt,
  }
}
