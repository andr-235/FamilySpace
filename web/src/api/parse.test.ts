import { describe, expect, it } from 'vitest'
import { parseMe, parseSessionPayload } from './me.parse'
import {
  parseDeletionRecord,
  parseExportCreated,
  parseInvitationCreated,
  parseNotifications,
} from './space.parse'
import {
  memberMe,
  mePayload,
  notification,
  notificationPayload,
  ownerMe,
} from '../test/accessFixtures'
import { readInvitationToken } from './invite'
import { parseStatusPayload } from './status.parse'

describe('разбор ответов Core API', () => {
  it('принимает полный ответ /v1/me', () => {
    expect(parseMe(mePayload(ownerMe()))).toEqual(ownerMe())
  })

  it('принимает export_only без членства и пространства', () => {
    const me = memberMe({
      scope: 'export_only',
      membership: null,
      space: null,
      access: { state: 'pending_deletion', spaceState: null },
    })
    expect(parseMe(mePayload(me))).toEqual(me)
  })

  it('отклоняет полный scope без членства', () => {
    expect(parseMe({ ...mePayload(ownerMe()), membership: null })).toBeNull()
  })

  it('отклоняет неизвестную роль и неверный CSRF', () => {
    const payload = mePayload(ownerMe())
    const membership = payload.membership as Record<string, unknown>
    expect(parseMe({ ...payload, membership: { ...membership, role: 'admin' } })).toBeNull()
    expect(parseSessionPayload({ ...payload, csrf_token: '' })).toBeNull()
  })

  it('разбирает вход с CSRF и статусом', () => {
    const payload = { ...mePayload(ownerMe()), csrf_token: 'session-csrf', status: 'password_changed' }
    expect(parseSessionPayload(payload)?.csrfToken).toBe('session-csrf')
    expect(parseSessionPayload(payload)?.status).toBe('password_changed')
  })

  it('разбирает уведомления и сохраняет payload как объект', () => {
    const item = notification('space_deletion_started', {
      purge_effective_at: '2026-12-20T18:40:00Z',
    })
    const items = parseNotifications({ notifications: [notificationPayload(item)] })
    expect(items?.[0]?.kind).toBe('space_deletion_started')
    expect(items?.[0]?.payload.purge_effective_at).toBe('2026-12-20T18:40:00Z')
    expect(parseNotifications({ notifications: [{ kind: 'x' }] })).toBeNull()
  })

  it('разбирает приглашение, удаление и экспорт', () => {
    expect(
      parseInvitationCreated({
        status: 'invitation_created',
        token: 'a'.repeat(43),
        created_at: '2026-11-20T10:00:00Z',
        expires_at: '2026-11-22T10:00:00Z',
      })?.expiresAt,
    ).toBe('2026-11-22T10:00:00Z')

    expect(
      parseDeletionRecord({
        state: 'pending_deletion',
        deletion_started_at: '2026-11-20T10:00:00Z',
        purge_not_before: '2026-12-20T10:00:00Z',
        purge_effective_at: '2026-12-20T18:40:00Z',
        purge_started_at: null,
        purged_at: null,
      })?.state,
    ).toBe('pending_deletion')

    expect(
      parseExportCreated({
        status: 'export_created',
        token: 'token',
        created_at: '2026-11-20T10:00:00Z',
        expires_at: '2026-11-21T10:00:00Z',
      })?.token,
    ).toBe('token')
  })

  it('не принимает произвольный JSON за контракт', () => {
    expect(
      parseDeletionRecord({ state: 'pending_deletion', purge_effective_at: 'не дата' }),
    ).toBeNull()
    expect(parseExportCreated({ status: 'export_created' })).toBeNull()
    expect(parseStatusPayload('<html>')).toBeNull()
  })
})

describe('токен приглашения', () => {
  it('принимает fragment token= и голый base64url', () => {
    const token = 'A'.repeat(43)
    expect(readInvitationToken(`#token=${token}`)).toBe(token)
    expect(readInvitationToken(`#${token}`)).toBe(token)
  })

  it('отклоняет пустой и посторонний fragment', () => {
    expect(readInvitationToken('')).toBeNull()
    expect(readInvitationToken('#short')).toBeNull()
    expect(readInvitationToken(`#token=${'!'.repeat(43)}`)).toBeNull()
  })
})
