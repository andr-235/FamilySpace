import { useState, type FormEvent } from 'react'
import { describeError } from '../api/http'
import type { Me } from '../api/me.types'
import { setSessionAnonymous } from '../api/session'
import { cancelOwnershipTransfer, confirmOwnershipTransfer } from '../api/space'
import { formatDateTime } from '../format'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import LoadingStatus from '../components/LoadingStatus'
import { useOwnershipTransfer } from '../hooks/useOwnershipTransfer'
import { navigate } from '../router'

interface TransferScreenProps {
  me: Me
}

type Note = { tone: 'success' | 'error' | 'warning'; text: string } | null

/** Подтверждение передачи владения участником. */
export default function TransferScreen({ me }: TransferScreenProps) {
  const transfer = useOwnershipTransfer(true)
  const [password, setPassword] = useState('')
  const [note, setNote] = useState<Note>(null)
  const [busy, setBusy] = useState(false)

  const active = transfer.state.status === 'ready' ? transfer.state.value : null

  async function handleConfirm(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setNote(null)
    if (password === '') {
      setNote({ tone: 'error', text: 'Введите текущий пароль.' })
      return
    }
    setBusy(true)
    try {
      await confirmOwnershipTransfer(password)
      setSessionAnonymous('Передача владения подтверждена. Войдите снова.')
      navigate('/login', { replace: true })
    } catch (error) {
      setPassword('')
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  async function handleDecline() {
    if (busy) return
    setNote(null)
    setBusy(true)
    try {
      await cancelOwnershipTransfer()
      setNote({ tone: 'success', text: 'Передача владения отклонена. Роли не изменены.' })
      transfer.refresh()
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="page">
      <header className="page__header">
        <h1>Передача владения</h1>
        <p className="page__lead">
          Подтверждение выполняется участником {me.account.displayName}.
        </p>
      </header>

      <Card title="Запрос владельца">
        {transfer.state.status === 'loading' && <LoadingStatus active />}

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

        {transfer.state.status === 'ready' && active === null && (
          <>
            <p className="empty">Активного запроса на передачу владения нет.</p>
            <p>
              <AppLink to="/">Вернуться к обзору пространства</AppLink>
            </p>
          </>
        )}

        {active !== null && (
          <>
            <p>
              Владелец предложил передачу владения. Запрос действует до{' '}
              {formatDateTime(active.expiresAt)}.
            </p>

            <Alert tone="warning">
              Передаются права внутри FamilySpace. Права администрирования Docker и
              операционной системы не передаются. Администратор хоста сохраняет
              возможность локального восстановления владельца; это ограничение не
              отменяется передачей роли.
            </Alert>

            <form className="form" onSubmit={handleConfirm} noValidate>
              <Field
                label="Текущий пароль"
                name="password"
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                required
              />
              <p className="form__status" role="status">
                {busy ? 'Подтверждение передачи…' : ''}
              </p>
              <div className="actions">
                <Button type="submit" disabled={busy}>
                  Подтвердить передачу
                </Button>
                <Button variant="secondary" onClick={handleDecline} disabled={busy}>
                  Отклонить
                </Button>
              </div>
            </form>
          </>
        )}

        {note !== null && <Alert tone={note.tone}>{note.text}</Alert>}
      </Card>
    </main>
  )
}
