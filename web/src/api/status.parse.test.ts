import { describe, expect, it } from 'vitest'
import { parseStatusPayload } from './status.parse'
import { chatDegradedBody, coreOkBody } from '../test/statusFixtures'

describe('parseStatusPayload', () => {
  it('разбирает ok, версию и проверки, игнорируя неизвестные поля', () => {
    expect(parseStatusPayload(JSON.stringify(coreOkBody))).toEqual({
      status: 'ok',
      version: 'local',
      checks: [
        { name: 'database', state: 'ok', detail: null },
        { name: 'storage', state: 'ok', detail: null },
      ],
    })
  })

  it('разбирает degraded с detail и not_integrated', () => {
    expect(parseStatusPayload(JSON.stringify(chatDegradedBody))).toEqual({
      status: 'degraded',
      version: 'dev',
      checks: [{ name: 'database', state: 'failed', detail: 'PostgreSQL недоступен' }],
    })

    expect(
      parseStatusPayload(
        JSON.stringify({
          status: 'degraded',
          version: 'dev',
          checks: [{ name: 'storage', state: 'not_integrated', detail: 'не интегрирована' }],
        }),
      ),
    ).toEqual({
      status: 'degraded',
      version: 'dev',
      checks: [{ name: 'storage', state: 'not_integrated', detail: 'не интегрирована' }],
    })
  })

  it('возвращает null для невалидного JSON и HTML', () => {
    expect(parseStatusPayload('<html>secret-token</html>')).toBeNull()
    expect(parseStatusPayload('{')).toBeNull()
  })

  it('возвращает null, если тело не является объектом', () => {
    expect(parseStatusPayload('null')).toBeNull()
    expect(parseStatusPayload('[]')).toBeNull()
    expect(parseStatusPayload('"ok"')).toBeNull()
  })

  it('возвращает null при недопустимом status', () => {
    expect(parseStatusPayload(JSON.stringify({ status: 'down', checks: [] }))).toBeNull()
    expect(parseStatusPayload(JSON.stringify({ status: 200, checks: [] }))).toBeNull()
  })

  it('возвращает null, если checks отсутствует или не массив', () => {
    expect(parseStatusPayload(JSON.stringify({ status: 'ok' }))).toBeNull()
    expect(parseStatusPayload(JSON.stringify({ status: 'ok', checks: {} }))).toBeNull()
  })

  it.each([
    ['name не строка', { status: 'ok', checks: [{ name: 1, state: 'ok' }] }],
    ['name пустой', { status: 'ok', checks: [{ name: '   ', state: 'ok' }] }],
    ['state неизвестен', { status: 'ok', checks: [{ name: 'database', state: 'pending' }] }],
    [
      'detail не строка',
      { status: 'ok', checks: [{ name: 'database', state: 'ok', detail: 503 }] },
    ],
  ])('возвращает null при некорректной проверке: %s', (_name, payload) => {
    expect(parseStatusPayload(JSON.stringify(payload))).toBeNull()
  })

  it('возвращает null при нестроковой version', () => {
    expect(parseStatusPayload(JSON.stringify({ status: 'ok', version: 7, checks: [] }))).toBeNull()
  })
})
