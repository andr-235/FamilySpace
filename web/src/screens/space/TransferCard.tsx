import { useState, type FormEvent } from 'react'
import { describeError } from '../../api/http'
import { cancelOwnershipTransfer, initiateOwnershipTransfer } from '../../api/space'
import type { TransferInitiated } from '../../api/space.types'
import Alert from '../../components/Alert'
import Button from '../../components/Button'
import Card from '../../components/Card'
import Field from '../../components/Field'
import LoadingStatus from '../../components/LoadingStatus'
import { formatDateTime } from '../../format'
import type { MembersHandle } from '../../hooks/useMembers'
import type { TransferStateHandle } from '../../hooks/useOwnershipTransfer'
import type { Note } from './note'

interface TransferCardProps {
  transfer: TransferStateHandle
  members: MembersHandle
}

/** Передача владения второму участнику и её отмена. */
export default function TransferCard({ transfer, members }: TransferCardProps) {
  const [password, setPassword] = useState('')
  const [created, setCreated] = useState<TransferInitiated | null>(null)
  const [note, setNote] = useState<Note>(null)
  const [busy, setBusy] = useState(false)

  const active =
    transfer.state.status === 'ready' ? transfer.state.value : created
  // Передача доступна только при подтверждённом втором участнике. Пока состав
  // неизвестен, форма не показывается: сервер всё равно откажет.
  const membersState = members.state
  const membersReady = membersState.status === 'ready'
  const hasSecondMember = membersState.status === 'ready' && membersState.value.length >= 2

  async function handleInitiate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setNote(null)
    if (password === '') {
      setNote({ tone: 'error', text: 'Введите текущий пароль.' })
      return
    }
    setBusy(true)
    try {
      const initiated = await initiateOwnershipTransfer(password)
      setPassword('')
      setCreated(initiated)
      transfer.refresh()
      setNote({
        tone: 'success',
        text: 'Передача владения предложена участнику. Роли изменятся после подтверждения.',
      })
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  async function handleCancel() {
    if (busy) return
    setNote(null)
    setBusy(true)
    try {
      const status = await cancelOwnershipTransfer()
      setCreated(null)
      transfer.refresh()
      setNote({
        tone: 'success',
        text:
          status === 'ownership_transfer_expired'
            ? 'Срок передачи истёк. Роли не изменены.'
            : 'Передача владения отменена.',
      })
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card title="Передача владения">
      <Alert tone="warning">
        Передаются права внутри FamilySpace. Права администрирования Docker и
        операционной системы не передаются: администратор хоста сохраняет возможность
        локального восстановления владельца.
      </Alert>
      <p>
        Передача требует пароля владельца и подтверждения участником в течение 24 часов.
        После подтверждения сессии обоих завершаются.
      </p>

      {transfer.state.status === 'loading' && created === null && (
        <LoadingStatus active />
      )}

      {transfer.state.status === 'error' && (
        <>
          <Alert tone="warning">{describeError(transfer.state.error).message}</Alert>
          <div className="actions">
            <Button variant="secondary" onClick={transfer.refresh}>
              Повторить проверку
            </Button>
          </div>
        </>
      )}

      {active !== null ? (
        <div className="stack stack--compact">
          <p>
            Запрос действует до {formatDateTime(active.expiresAt)} и ожидает
            подтверждения участника.
          </p>
          <div className="actions">
            <Button variant="secondary" onClick={handleCancel} disabled={busy}>
              Отменить передачу
            </Button>
          </div>
        </div>
      ) : (
        transfer.state.status === 'ready' &&
        (hasSecondMember ? (
          <form className="form" onSubmit={handleInitiate} noValidate>
            <Field
              label="Текущий пароль"
              name="transferPassword"
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              required
            />
            <p className="form__status" role="status">
              {busy ? 'Создание запроса…' : ''}
            </p>
            <div className="actions">
              <Button type="submit" variant="secondary" disabled={busy}>
                Передать владение
              </Button>
            </div>
          </form>
        ) : (
          <p className="card__aside">
            {membersReady
              ? 'Передача владения доступна после подключения второго участника.'
              : 'Состав пространства проверяется…'}
          </p>
        ))
      )}

      {note !== null && <Alert tone={note.tone}>{note.text}</Alert>}
    </Card>
  )
}
