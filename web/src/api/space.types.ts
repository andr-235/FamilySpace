import type { JsonRecord } from './parse'

export type NotificationKind =
  | 'ownership_transfer_requested'
  | 'ownership_transfer_confirmed'
  | 'ownership_transfer_cancelled'
  | 'ownership_transfer_expired'
  | 'membership_excluded'
  | 'space_deletion_started'
  | 'space_deletion_cancelled'
  | string

export interface NotificationItem {
  id: string
  spaceId: string | null
  kind: NotificationKind
  payload: JsonRecord
  createdAt: string
}

export interface InvitationCreated {
  token: string
  createdAt: string
  expiresAt: string
}

export interface InvitationState {
  status: string
  createdAt: string
  expiresAt: string
}

export interface TransferState {
  status: string
  requestedAt: string
  expiresAt: string
}

export interface Member {
  id: string
  displayName: string
  role: 'owner' | 'member'
}

export interface TransferInitiated {
  initiatedAt: string
  expiresAt: string
}

export interface MembershipEnded {
  membershipId: string
  endedAt: string
  purgeDueAt: string
}

export type SpaceLifecycleState = 'active' | 'pending_deletion' | 'purging' | 'purged'

export interface DeletionRecord {
  state: SpaceLifecycleState | string
  deletionStartedAt: string | null
  purgeNotBefore: string | null
  purgeEffectiveAt: string | null
  purgeStartedAt: string | null
  purgedAt: string | null
}

export interface ExportCreated {
  token: string
  createdAt: string
  expiresAt: string
}
