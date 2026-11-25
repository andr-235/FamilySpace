// Транспорт приглашений, уведомлений, передачи владения, членства и удаления.
//
// Мутирующие запросы требуют CSRF текущей сессии. После перезагрузки токен
// восстанавливается отдельным маршрутом; до этого изменяющий запрос не
// отправляется и возвращает ApiError `csrf_unavailable`.

import { ProtocolError, apiRequest } from './http'
import {
  parseDeletionRecord,
  parseInvitationCreated,
  parseInvitationState,
  parseMembers,
  parseMembershipEnded,
  parseNotifications,
  parseTransferInitiated,
  parseTransferState,
} from './space.parse'
import type {
  DeletionRecord,
  InvitationCreated,
  InvitationState,
  Member,
  MembershipEnded,
  NotificationItem,
  TransferInitiated,
  TransferState,
} from './space.types'

export async function fetchNotifications(signal?: AbortSignal): Promise<NotificationItem[]> {
  const value = await apiRequest('/notifications', { signal, expiryOn401: true })
  const notifications = parseNotifications(value)
  if (notifications === null) throw new ProtocolError()
  return notifications
}

export async function fetchMembers(signal?: AbortSignal): Promise<Member[]> {
  const value = await apiRequest('/members', { signal, expiryOn401: true })
  const members = parseMembers(value)
  if (members === null) throw new ProtocolError()
  return members
}

export async function fetchCurrentInvitation(
  signal?: AbortSignal,
): Promise<InvitationState | null> {
  const value = await apiRequest('/invitations/current', { signal, expiryOn401: true })
  const parsed = parseInvitationState(value)
  if (parsed === null) throw new ProtocolError()
  return parsed.invitation
}

export async function fetchOwnershipTransfer(
  signal?: AbortSignal,
): Promise<TransferState | null> {
  const value = await apiRequest('/ownership-transfer', { signal, expiryOn401: true })
  const parsed = parseTransferState(value)
  if (parsed === null) throw new ProtocolError()
  return parsed.transfer
}

export async function createInvitation(): Promise<InvitationCreated> {
  const value = await apiRequest('/invitations', {
    method: 'POST',
    body: {},
    csrf: true,
    expiryOn401: true,
  })
  const created = parseInvitationCreated(value)
  if (created === null) throw new ProtocolError()
  return created
}

export async function revokeInvitation(): Promise<boolean> {
  const value = await apiRequest('/invitations/current', {
    method: 'DELETE',
    body: {},
    csrf: true,
    expiryOn401: true,
  })
  if (typeof value !== 'object' || value === null) throw new ProtocolError()
  const status = (value as Record<string, unknown>).status
  if (status !== 'invitation_revoked' && status !== 'no_active_invitation') {
    throw new ProtocolError()
  }
  return status === 'invitation_revoked'
}

export async function initiateOwnershipTransfer(password: string): Promise<TransferInitiated> {
  const value = await apiRequest('/ownership-transfer', {
    method: 'POST',
    body: { current_password: password },
    csrf: true,
    expiryOn401: true,
  })
  const transfer = parseTransferInitiated(value)
  if (transfer === null) throw new ProtocolError()
  return transfer
}

export async function confirmOwnershipTransfer(password: string): Promise<void> {
  const value = await apiRequest('/ownership-transfer/confirm', {
    method: 'POST',
    body: { current_password: password },
    csrf: true,
    expiryOn401: true,
  })
  if (
    typeof value !== 'object' ||
    value === null ||
    (value as Record<string, unknown>).status !== 'ownership_transfer_confirmed'
  ) {
    throw new ProtocolError()
  }
}

export async function cancelOwnershipTransfer(): Promise<string> {
  const value = await apiRequest('/ownership-transfer', {
    method: 'DELETE',
    body: {},
    csrf: true,
    expiryOn401: true,
  })
  if (typeof value !== 'object' || value === null) throw new ProtocolError()
  const status = (value as Record<string, unknown>).status
  if (typeof status !== 'string') throw new ProtocolError()
  return status
}

export async function leaveSpace(): Promise<MembershipEnded> {
  const value = await apiRequest('/membership/leave', {
    method: 'POST',
    body: {},
    csrf: true,
    expiryOn401: true,
  })
  const ended = parseMembershipEnded(value)
  if (ended === null) throw new ProtocolError()
  return ended
}

/** Исключение участника владельцем: завершает членство, повтор безопасен. */
export async function removeMember(membershipId: string): Promise<MembershipEnded> {
  const value = await apiRequest(`/members/${encodeURIComponent(membershipId)}`, {
    method: 'DELETE',
    body: {},
    csrf: true,
    expiryOn401: true,
  })
  const ended = parseMembershipEnded(value)
  if (ended === null) throw new ProtocolError()
  return ended
}

export async function fetchDeletionState(signal?: AbortSignal): Promise<DeletionRecord> {
  const value = await apiRequest('/space/deletion', { signal, expiryOn401: true })
  const record = parseDeletionRecord(value)
  if (record === null) throw new ProtocolError()
  return record
}

export async function startDeletion(password: string): Promise<DeletionRecord> {
  const value = await apiRequest('/space/deletion', {
    method: 'POST',
    body: { current_password: password },
    csrf: true,
    expiryOn401: true,
  })
  const record = parseDeletionRecord(value)
  if (record === null) throw new ProtocolError()
  return record
}

export async function cancelDeletion(password: string): Promise<DeletionRecord> {
  const value = await apiRequest('/space/deletion', {
    method: 'DELETE',
    body: { current_password: password },
    csrf: true,
    expiryOn401: true,
  })
  const record = parseDeletionRecord(value)
  if (record === null) throw new ProtocolError()
  return record
}
