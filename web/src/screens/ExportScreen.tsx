import { useState } from 'react'
import { logout } from '../api/auth'
import { createExport, downloadExport, saveArchive } from '../api/exportFile'
import { describeError } from '../api/http'
import type { Me } from '../api/me.types'
import Alert from '../components/Alert'
import Button from '../components/Button'
import Card from '../components/Card'
import { formatDateTime } from '../format'
import { navigate } from '../router'

interface ExportScreenProps {
  me: Me
}

type Note = { tone: 'success' | 'error' | 'warning'; text: string } | null

/** export_only: только режим, экспорт и выход. Интерфейса пространства нет. */
export default function ExportScreen({ me }: ExportScreenProps) {
  const [note, setNote] = useState<Note>(null)
  const [busy, setBusy] = useState(false)
  const [loggingOut, setLoggingOut] = useState(false)

  async function handleExport() {
    if (busy) return
    setNote(null)
    setBusy(true)
    try {
      const created = await createExport()
      const archive = await downloadExport(created.token)
      saveArchive(archive)
      setNote({
        tone: 'success',
        text: 'Архив сформирован и передан браузеру. Ссылка одноразовая и больше не действует.',
      })
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  async function handleLogout() {
    if (loggingOut) return
    setLoggingOut(true)
    try {
      await logout()
    } catch {
      // Локальное состояние очищено транспортом.
    } finally {
      setLoggingOut(false)
      navigate('/login', { replace: true })
    }
  }

  return (
    <main className="page page--access-wide">
      <header className="page__header">
        <h1>Режим экспорта</h1>
        <p className="page__lead">
          Доступны только данные аккаунта и собственные вклады в общую историю.
        </p>
      </header>

      <div className="stack">
        <Card title="Ограниченный доступ">
          <p>
            Доступ к пространству, приглашениям и общим действиям закрыт. Разрешены
            только уведомление о режиме, получение экспорта и выход.
          </p>
          <p>
            {me.account.purgeDueAt === null
              ? 'Срок хранения данных аккаунта не указан сервером.'
              : `Данные аккаунта подлежат очистке после ${formatDateTime(me.account.purgeDueAt)}.`}
          </p>
          <Alert tone="warning">
            Общие публикации могут сохраняться после очистки личного аккаунта и содержать
            сведения об авторе. Экспорт включает только собственные данные и собственные
            вклады.
          </Alert>
        </Card>

        <Card title="Получение архива">
          <p>
            Архив создаётся по запросу и содержит данные аккаунта. Ссылка одноразовая,
            срок хранения архива — не более 24 часов.
          </p>
          {note !== null && <Alert tone={note.tone}>{note.text}</Alert>}
          <p className="form__status" role="status">
            {busy ? 'Формирование архива…' : ''}
          </p>
          <div className="actions">
            <Button onClick={handleExport} disabled={busy}>
              Получить экспорт
            </Button>
          </div>
        </Card>

        <Card title="Выход">
          <div className="actions">
            <Button variant="secondary" onClick={handleLogout} disabled={loggingOut}>
              Выйти
            </Button>
          </div>
        </Card>
      </div>
    </main>
  )
}
