// Контракт GET /v1/me и данных аккаунта, которые возвращает вход.

export type Scope = 'full' | 'export_only'
export type Role = 'owner' | 'member'
export type SpaceState = 'active' | 'pending_deletion' | 'purging' | 'purged'

export interface Account {
  id: string
  login: string
  displayName: string
  state: string
  createdAt: string
  purgeDueAt: string | null
}

export interface Access {
  state: string
  spaceState: string | null
}

export interface Membership {
  id: string
  role: Role
  slot: number
  state: string
  authorAlias: string
  joinedAt: string
}

export interface Space {
  id: string
  state: SpaceState | string
}

export interface Me {
  account: Account
  scope: Scope
  access: Access
  membership: Membership | null
  space: Space | null
}

/** Ответ входа и восстановления дополнительно содержит CSRF сессии. */
export interface SessionPayload extends Me {
  csrfToken: string
  status: string | null
}
