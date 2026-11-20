// Общие фикстуры тестов клиента и экрана состояния.
//
// Значения повторяют фактический JSON /v1/status из backend: серверные
// проверки зависимостей отдают name, state и необязательный detail.

export const coreOkBody = {
  service: 'core-api',
  version: 'local',
  status: 'ok',
  checks: [
    { name: 'database', state: 'ok' },
    { name: 'storage', state: 'ok' },
  ],
}

export const coreDegradedBody = {
  service: 'core-api',
  version: 'local',
  status: 'degraded',
  checks: [
    { name: 'database', state: 'failed', detail: 'PostgreSQL недоступен' },
    { name: 'storage', state: 'ok' },
  ],
}

export const chatOkBody = {
  service: 'chat',
  version: 'dev',
  status: 'ok',
  checks: [{ name: 'database', state: 'ok' }],
}

export const chatDegradedBody = {
  service: 'chat',
  version: 'dev',
  status: 'degraded',
  checks: [{ name: 'database', state: 'failed', detail: 'PostgreSQL недоступен' }],
}

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  })
}

export interface Deferred<T> {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (reason?: unknown) => void
}

/** Управляемое обещание для проверки независимого завершения запросов. */
export function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}
