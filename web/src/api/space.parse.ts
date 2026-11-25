import {
  isRecord,
  readNullableTimestamp,
  readOptionalString,
  readString,
  readTimestamp,
  type JsonRecord,
} from './parse'
import type {
  DeletionRecord,
  ExportCreated,
  InvitationCreated,
  InvitationState,
  Member,
  MembershipEnded,
  NotificationItem,
  TransferInitiated,
  TransferState,
} from './space.types'

function parseNotification(record: JsonRecord): NotificationItem | null {
  const id = readString(record, 'id')
  const kind = readString(record, 'kind')
  const createdAt = readTimestamp(record, 'created_at')
  const payload = record.payload
  if (id === null || kind === null || createdAt === null || !isRecord(payload)) {
    return null
  }
  return {
    id,
    spaceId: readOptionalString(record, 'space_id'),
    kind,
    payload,
    createdAt,
  }
}

export function parseNotifications(value: unknown): NotificationItem[] | null {
  if (!isRecord(value) || !Array.isArray(value.notifications)) return null
  const items: NotificationItem[] = []
  for (const raw of value.notifications) {
    if (!isRecord(raw)) return null
    const item = parseNotification(raw)
    if (item === null) return null
    items.push(item)
  }
  return items
}

export function parseInvitationCreated(value: unknown): InvitationCreated | null {
  if (!isRecord(value)) return null
  const token = readString(value, 'token')
  const createdAt = readTimestamp(value, 'created_at')
  const expiresAt = readTimestamp(value, 'expires_at')
  if (value.status !== 'invitation_created' || token === null || createdAt === null || expiresAt === null) {
    return null
  }
  return { token, createdAt, expiresAt }
}

export function parseTransferInitiated(value: unknown): TransferInitiated | null {
  if (!isRecord(value)) return null
  const initiatedAt = readTimestamp(value, 'initiated_at')
  const expiresAt = readTimestamp(value, 'expires_at')
  if (value.status !== 'ownership_transfer_pending' || initiatedAt === null || expiresAt === null) {
    return null
  }
  return { initiatedAt, expiresAt }
}

export function parseMembers(value: unknown): Member[] | null {
  if (!isRecord(value) || !Array.isArray(value.members)) return null
  const members: Member[] = []
  for (const raw of value.members) {
    if (!isRecord(raw)) return null
    const id = readString(raw, 'id')
    const displayName = readString(raw, 'display_name')
    const role = readString(raw, 'role')
    if (id === null || displayName === null || (role !== 'owner' && role !== 'member')) {
      return null
    }
    members.push({ id, displayName, role })
  }
  return members
}

export function parseInvitationState(
  value: unknown,
): { invitation: InvitationState | null } | null {
  if (!isRecord(value) || !('invitation' in value)) return null
  if (value.invitation === null) return { invitation: null }
  if (!isRecord(value.invitation)) return null
  const status = readString(value.invitation, 'status')
  const createdAt = readTimestamp(value.invitation, 'created_at')
  const expiresAt = readTimestamp(value.invitation, 'expires_at')
  if (status === null || createdAt === null || expiresAt === null) return null
  return { invitation: { status, createdAt, expiresAt } }
}

export function parseTransferState(
  value: unknown,
): { transfer: TransferState | null } | null {
  if (!isRecord(value) || !('transfer' in value)) return null
  if (value.transfer === null) return { transfer: null }
  if (!isRecord(value.transfer)) return null
  const status = readString(value.transfer, 'status')
  const requestedAt = readTimestamp(value.transfer, 'requested_at')
  const expiresAt = readTimestamp(value.transfer, 'expires_at')
  if (status === null || requestedAt === null || expiresAt === null) return null
  return { transfer: { status, requestedAt, expiresAt } }
}

export function parseMembershipEnded(value: unknown): MembershipEnded | null {
  if (!isRecord(value)) return null
  const membershipId = readString(value, 'membership_id')
  const endedAt = readTimestamp(value, 'ended_at')
  const purgeDueAt = readTimestamp(value, 'purge_due_at')
  if (membershipId === null || endedAt === null || purgeDueAt === null) return null
  return { membershipId, endedAt, purgeDueAt }
}

export function parseDeletionRecord(value: unknown): DeletionRecord | null {
  if (!isRecord(value)) return null
  const state = readString(value, 'state')
  const deletionStartedAt = readNullableTimestamp(value, 'deletion_started_at')
  const purgeNotBefore = readNullableTimestamp(value, 'purge_not_before')
  const purgeEffectiveAt = readNullableTimestamp(value, 'purge_effective_at')
  const purgeStartedAt = readNullableTimestamp(value, 'purge_started_at')
  const purgedAt = readNullableTimestamp(value, 'purged_at')
  if (
    state === null ||
    deletionStartedAt === undefined ||
    purgeNotBefore === undefined ||
    purgeEffectiveAt === undefined ||
    purgeStartedAt === undefined ||
    purgedAt === undefined
  ) {
    return null
  }
  return {
    state,
    deletionStartedAt,
    purgeNotBefore,
    purgeEffectiveAt,
    purgeStartedAt,
    purgedAt,
  }
}

export function parseExportCreated(value: unknown): ExportCreated | null {
  if (!isRecord(value)) return null
  const token = readString(value, 'token')
  const createdAt = readTimestamp(value, 'created_at')
  const expiresAt = readTimestamp(value, 'expires_at')
  if (
    value.status !== 'export_created' ||
    token === null ||
    createdAt === null ||
    expiresAt === null
  ) {
    return null
  }
  return { token, createdAt, expiresAt }
}
