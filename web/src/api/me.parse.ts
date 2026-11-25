import {
  isRecord,
  readNullableTimestamp,
  readNumber,
  readOptionalString,
  readString,
  readTimestamp,
  type JsonRecord,
} from './parse'
import type { Account, Access, Me, Membership, Role, Scope, SessionPayload } from './me.types'

function parseAccount(record: JsonRecord): Account | null {
  const id = readString(record, 'id')
  const login = readString(record, 'login')
  const displayName = readString(record, 'display_name')
  const state = readString(record, 'state')
  const createdAt = readTimestamp(record, 'created_at')
  const purgeDueAt = readNullableTimestamp(record, 'purge_due_at')
  if (
    id === null ||
    login === null ||
    displayName === null ||
    state === null ||
    createdAt === null ||
    purgeDueAt === undefined
  ) {
    return null
  }
  return { id, login, displayName, state, createdAt, purgeDueAt }
}

function parseAccess(record: JsonRecord): Access | null {
  const state = readString(record, 'state')
  if (state === null) return null
  return { state, spaceState: readOptionalString(record, 'space_state') }
}

function parseMembership(record: JsonRecord): Membership | null {
  const id = readString(record, 'id')
  const role = record.role
  const slot = readNumber(record, 'slot')
  const state = readString(record, 'state')
  const authorAlias = readString(record, 'author_alias')
  const joinedAt = readTimestamp(record, 'joined_at')
  if (
    id === null ||
    (role !== 'owner' && role !== 'member') ||
    slot === null ||
    state === null ||
    authorAlias === null ||
    joinedAt === null
  ) {
    return null
  }
  return {
    id,
    role: role as Role,
    slot,
    state,
    authorAlias,
    joinedAt,
  }
}

function parseSpace(record: JsonRecord): { id: string; state: string } | null {
  const id = readString(record, 'id')
  const state = readString(record, 'state')
  if (id === null || state === null) return null
  return { id, state }
}

function parseNullable<T>(
  value: unknown,
  parser: (record: JsonRecord) => T | null,
): T | null | undefined {
  if (value === null) return null
  if (!isRecord(value)) return undefined
  return parser(value)
}

export function parseMe(value: unknown): Me | null {
  if (!isRecord(value)) return null
  const account = isRecord(value.account) ? parseAccount(value.account) : null
  const access = isRecord(value.access) ? parseAccess(value.access) : null
  const scope = value.scope
  if (
    account === null ||
    access === null ||
    (scope !== 'full' && scope !== 'export_only')
  ) {
    return null
  }
  const membership = parseNullable(value.membership, parseMembership)
  const space = parseNullable(value.space, parseSpace)
  if (membership === undefined || space === undefined) return null
  // Полная сессия обязана содержать членство и пространство: без них экран
  // показал бы доступ, которого сервер не подтвердил.
  if (scope === 'full' && (membership === null || space === null)) return null
  return {
    account,
    scope: scope as Scope,
    access,
    membership,
    space,
  }
}

export function parseSessionPayload(value: unknown): SessionPayload | null {
  const me = parseMe(value)
  if (me === null || !isRecord(value)) return null
  const csrfToken = readString(value, 'csrf_token')
  if (csrfToken === null) return null
  return {
    ...me,
    csrfToken,
    status: readOptionalString(value, 'status'),
  }
}
