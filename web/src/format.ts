// Форматирование дат, ролей и безопасных payload уведомлений.
//
// Все даты приходят с сервера в RFC 3339 (UTC) и показываются в местном
// времени. Клиент не рассчитывает серверные сроки от момента открытия
// страницы: он только форматирует то, что вернул Core API.

import type { NotificationItem, NotificationKind } from './api/space.types'

const DATE_TIME = new Intl.DateTimeFormat('ru-RU', {
  day: 'numeric',
  month: 'long',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
})

const DATE_ONLY = new Intl.DateTimeFormat('ru-RU', {
  day: 'numeric',
  month: 'long',
  year: 'numeric',
})

function parts(parsed: Date, formatter: Intl.DateTimeFormat): Record<string, string> {
  const values: Record<string, string> = {}
  for (const part of formatter.formatToParts(parsed)) {
    if (part.type !== 'literal') values[part.type] = part.value
  }
  return values
}

/** «20 декабря 2026, 18:40» — местное время без секунд и «г.». */
export function formatDateTime(value: string): string {
  const parsed = new Date(value)
  if (!Number.isFinite(parsed.getTime())) return 'дата не указана'
  const values = parts(parsed, DATE_TIME)
  return `${values.day} ${values.month} ${values.year}, ${values.hour}:${values.minute}`
}

export function formatDate(value: string): string {
  const parsed = new Date(value)
  if (!Number.isFinite(parsed.getTime())) return 'дата не указана'
  const values = parts(parsed, DATE_ONLY)
  return `${values.day} ${values.month} ${values.year}`
}

export function formatRole(role: 'owner' | 'member'): string {
  return role === 'owner' ? 'владелец' : 'участник'
}

export function accountStateLabel(state: string): string {
  if (state === 'pending_deletion') return 'аккаунт ожидает очистки'
  return 'аккаунт активен'
}

export function spaceStateLabel(state: string | null): string {
  switch (state) {
    case 'pending_deletion':
      return 'только чтение'
    case 'purging':
      return 'идёт очистка'
    case 'purged':
      return 'пространство очищено'
    default:
      return 'активно'
  }
}

function payloadString(item: NotificationItem, key: string): string | null {
  const value = item.payload[key]
  return typeof value === 'string' && value !== '' ? value : null
}

function expiryText(item: NotificationItem): string {
  const expiresAt = payloadString(item, 'expires_at')
  return expiresAt === null ? '' : ` Срок — ${formatDateTime(expiresAt)}.`
}

/**
 * Текст уведомления. Используются только известные поля payload из allowlist
 * Core API; неизвестное значение не выводится.
 */
export function describeNotification(item: NotificationItem): string {
  const kind: NotificationKind = item.kind
  switch (kind) {
    case 'ownership_transfer_requested':
      return `Владелец предложил передачу владения.${expiryText(item)}`
    case 'ownership_transfer_confirmed': {
      const role = payloadString(item, 'role')
      return role === 'owner'
        ? 'Передача владения завершена. Роль изменена на владельца.'
        : 'Передача владения завершена. Роль изменена на участника.'
    }
    case 'ownership_transfer_cancelled': {
      const reason = payloadString(item, 'reason')
      if (reason === 'password_change') return 'Передача владения отменена сменой пароля.'
      if (reason === 'recovery_code' || reason === 'recovery_password') {
        return 'Передача владения отменена восстановлением доступа.'
      }
      return 'Передача владения отменена.'
    }
    case 'ownership_transfer_expired':
      return 'Срок передачи владения истёк. Роли не изменены.'
    case 'membership_excluded': {
      const due = payloadString(item, 'purge_due_at')
      const tail = due === null ? '' : ` Данные аккаунта очищаются после ${formatDateTime(due)}.`
      return `Доступ к пространству завершён. Доступен только режим экспорта.${tail}`
    }
    case 'space_deletion_started': {
      const effective = payloadString(item, 'purge_effective_at')
      return effective === null
        ? 'Удаление пространства запущено.'
        : `Удаление пространства запущено. Очистка запланирована на ${formatDateTime(effective)}.`
    }
    case 'space_deletion_cancelled':
      return 'Удаление пространства отменено.'
    default:
      return 'Событие пространства.'
  }
}

/** Дата окончательного срока аккаунта из уведомления об исключении. */
export function notificationPurgeDue(item: NotificationItem): string | null {
  if (item.kind !== 'membership_excluded') return null
  return payloadString(item, 'purge_due_at')
}

/** Актуальный срок запроса передачи владения. */
export function notificationTransferExpiry(item: NotificationItem): string | null {
  if (item.kind !== 'ownership_transfer_requested') return null
  return payloadString(item, 'expires_at')
}
