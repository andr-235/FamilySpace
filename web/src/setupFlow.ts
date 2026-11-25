// Признак того, что мастер вернул одноразовые резервные коды.
//
// После успешной настройки Core API сразу выдаёт сессию владельца. Без этого
// флага приложение перевело бы со `/setup` в пространство и уничтожило
// единственный показ кодов. Флаг живёт только в памяти вкладки: при
// перезагрузке коды всё равно недоступны, потому что сервер их не хранит.

let pending = false

export function markSetupResultPending(): void {
  pending = true
}

export function clearSetupResultPending(): void {
  pending = false
}

export function isSetupResultPending(): boolean {
  return pending
}
