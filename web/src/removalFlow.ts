// Одноразовое сообщение об успешном исключении участника.
//
// Страница подтверждения и управление пространством — разные экраны, поэтому
// факт успеха передаётся через модуль, как результат настройки и активации
// приглашения. Значение живёт только до первого показа и не сохраняется.

let removalNotice: string | null = null

export function setMemberRemovalNotice(text: string): void {
  removalNotice = text
}

/** Показывает сообщение, не сбрасывая его: рендер в StrictMode вызывается дважды. */
export function peekMemberRemovalNotice(): string | null {
  return removalNotice
}

export function clearMemberRemovalNotice(): void {
  removalNotice = null
}
