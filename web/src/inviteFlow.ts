// Признак того, что после активации приглашения на экране ещё показываются
// одноразовые резервные коды. Пока он установлен, App не уводит участника из
// /invite: иначе единственный показ кодов был бы потерян.

let inviteResultPending = false

export function markInviteResultPending(): void {
  inviteResultPending = true
}

export function clearInviteResultPending(): void {
  inviteResultPending = false
}

export function isInviteResultPending(): boolean {
  return inviteResultPending
}
