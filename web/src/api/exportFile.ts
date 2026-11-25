// Экспорт данных: создание одноразовой ссылки и скачивание архива.
//
// Токен живёт только в памяти вкладки. Архив запрашивается fetch с cookie
// сессии, поэтому токен не попадает в адресную строку, историю браузера и
// журналы gateway.

import { ProtocolError, apiRequest } from './http'
import { parseExportCreated } from './space.parse'
import type { ExportCreated } from './space.types'

export async function createExport(signal?: AbortSignal): Promise<ExportCreated> {
  const value = await apiRequest('/export', {
    method: 'POST',
    body: {},
    csrf: true,
    expiryOn401: true,
    signal,
  })
  const created = parseExportCreated(value)
  if (created === null) throw new ProtocolError()
  return created
}

export async function downloadExport(token: string, signal?: AbortSignal): Promise<Blob> {
  const value = await apiRequest(`/export/${encodeURIComponent(token)}`, {
    responseType: 'blob',
    expiryOn401: true,
    signal,
  })
  if (!(value instanceof Blob) || value.size === 0) {
    throw new ProtocolError('Экспорт не получен: пустой архив')
  }
  return value
}

/** Сохраняет полученный архив средствами браузера, без URL с токеном. */
export function saveArchive(blob: Blob, filename = 'familyspace-export.zip'): void {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.append(link)
  link.click()
  link.remove()
  // Немедленный revoke мог бы отменить загрузку в некоторых браузерах.
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
}
