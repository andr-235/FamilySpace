import { useState, type FormEvent } from 'react'
import { describeError } from '../../api/http'
import { cancelDeletion } from '../../api/space'
import type { DeletionRecord } from '../../api/space.types'
import Alert from '../../components/Alert'
import Button from '../../components/Button'
import Card from '../../components/Card'
import Field from '../../components/Field'
import { formatDateTime } from '../../format'
import type { AsyncState } from '../../hooks/asyncState'
import type { Note } from './note'

interface PendingDeletionCardProps {
  deletion: AsyncState<DeletionRecord>
  onChanged: () => void
  onCancelled: () => void
}

/** Отмена запланированного удаления пространства по паролю владельца. */
export default function PendingDeletionCard({
  deletion,
  onChanged,
  onCancelled,
}: PendingDeletionCardProps) {
  const [password, setPassword] = useState('')
  const [note, setNote] = useState<Note>(null)
  const [busy, setBusy] = useState(false)

  let deletionStatus =
    'Пространство доступно только для чтения. Дата очистки загружается.'
  if (deletion.status === 'ready') {
    deletionStatus =
      deletion.value.purgeEffectiveAt === null
        ? 'Пространство доступно только для чтения. Дата очистки ещё не назначена.'
        : `Пространство доступно только для чтения. Очистка запланирована на ${formatDateTime(deletion.value.purgeEffectiveAt)}.`
  } else if (deletion.status === 'error') {
    deletionStatus =
      'Пространство доступно только для чтения. Дату очистки получить не удалось; повторите проверку позже.'
  }

  async function handleCancel(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setNote(null)
    if (password === '') {
      setNote({ tone: 'error', text: 'Введите текущий пароль.' })
      return
    }
    setBusy(true)
    try {
      await cancelDeletion(password)
      setPassword('')
      setNote({ tone: 'success', text: 'Удаление пространства отменено.' })
      onCancelled()
      onChanged()
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card title="Удаление запланировано">
      <Alert tone="warning">
        {deletionStatus}
      </Alert>

      <p>
        Отмена возвращает пространство в рабочий режим. Ранее очищенные аккаунты,
        истёкшие приглашения и прежние сессии не восстанавливаются.
      </p>

      <form className="form" onSubmit={handleCancel} noValidate>
        <Field
          label="Текущий пароль"
          name="cancelPassword"
          type="password"
          autoComplete="current-password"
          value={password}
          onChange={(event) => setPassword(event.target.value)}
          required
        />
        {note !== null && <Alert tone={note.tone}>{note.text}</Alert>}
        <p className="form__status" role="status">
          {busy ? 'Отмена удаления…' : ''}
        </p>
        <div className="actions">
          <Button type="submit" variant="secondary" disabled={busy}>
            Отменить удаление
          </Button>
        </div>
      </form>
    </Card>
  )
}
