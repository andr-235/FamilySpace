import { useId, useState } from 'react'
import { describeError } from '../../api/http'
import { createInvitation, revokeInvitation } from '../../api/space'
import type { InvitationCreated } from '../../api/space.types'
import Alert from '../../components/Alert'
import Button from '../../components/Button'
import Card from '../../components/Card'
import LoadingStatus from '../../components/LoadingStatus'
import { formatDateTime } from '../../format'
import { useInvitationState } from '../../hooks/useInvitationState'
import type { MembersHandle } from '../../hooks/useMembers'
import type { Note } from './note'

interface InvitationCardProps {
  members: MembersHandle
}

/** Одноразовое приглашение второго участника и его отзыв. */
export default function InvitationCard({ members }: InvitationCardProps) {
  const invitationState = useInvitationState(true)
  const [created, setCreated] = useState<InvitationCreated | null>(null)
  const [note, setNote] = useState<Note>(null)
  const [busy, setBusy] = useState(false)
  const linkId = useId()

  const link =
    created === null ? null : `${window.location.origin}/invite#token=${created.token}`

  const active =
    invitationState.state.status === 'ready' ? invitationState.state.value : null

  // Приглашение предлагается только когда сервер подтвердил свободное второе
  // место. Пока состав неизвестен или загрузка не завершена, действие скрыто:
  // интерфейс не должен предлагать заведомо недоступную операцию.
  const membersState = members.state
  const membersReady = membersState.status === 'ready'
  const spaceFull = membersState.status === 'ready' && membersState.value.length >= 2
  const canCreate = membersReady && !spaceFull

  async function handleCreate() {
    if (busy) return
    setNote(null)
    setBusy(true)
    try {
      const invitation = await createInvitation()
      setCreated(invitation)
      invitationState.refresh()
      setNote({
        tone: 'success',
        text: 'Приглашение создано. Ссылка действует 48 часов и показывается один раз.',
      })
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  async function handleRevoke() {
    if (busy) return
    setNote(null)
    setBusy(true)
    try {
      const revoked = await revokeInvitation()
      setCreated(null)
      invitationState.refresh()
      setNote({
        tone: 'success',
        text: revoked ? 'Приглашение отозвано.' : 'Активного приглашения нет.',
      })
    } catch (error) {
      setNote({ tone: 'error', text: describeError(error).message })
    } finally {
      setBusy(false)
    }
  }

  async function handleCopy() {
    if (link === null) return
    try {
      await navigator.clipboard.writeText(link)
      setNote({ tone: 'success', text: 'Ссылка скопирована.' })
    } catch {
      setNote({
        tone: 'warning',
        text: 'Браузер не разрешил копирование. Выделите ссылку и скопируйте вручную.',
      })
    }
  }

  return (
    <Card title="Приглашение участника">
      <p>
        Приглашение одноразовое и действует 48 часов. Создание нового приглашения
        отменяет предыдущее. Ссылка содержит секрет и не сохраняется приложением.
      </p>

      {invitationState.state.status === 'loading' && <LoadingStatus active />}

      {invitationState.state.status === 'error' && (
        <>
          <Alert tone="warning">{describeError(invitationState.state.error).message}</Alert>
          <div className="actions">
            <Button variant="secondary" onClick={invitationState.refresh}>
              Повторить проверку
            </Button>
          </div>
        </>
      )}

      {invitationState.state.status === 'ready' && active === null && (
        <p className="empty">Активного приглашения нет.</p>
      )}

      {active !== null && (
        <div className="invitation">
          <p className="invitation__expiry">
            Приглашение действует до {formatDateTime(active.expiresAt)}.
          </p>
          {link === null ? (
            <p className="card__aside">
              Ссылка была показана при создании и не может быть восстановлена. Отзовите
              приглашение и создайте новое, если ссылка утрачена.
            </p>
          ) : (
            <>
              <label className="field__label" htmlFor={linkId}>
                Ссылка приглашения
              </label>
              <p className="invitation__link" id={linkId}>
                {link}
              </p>
            </>
          )}
          <div className="actions">
            {link !== null && (
              <Button variant="secondary" onClick={handleCopy}>
                Скопировать ссылку
              </Button>
            )}
            <Button variant="secondary" onClick={handleRevoke} disabled={busy}>
              Отозвать приглашение
            </Button>
          </div>
        </div>
      )}

      {note !== null && <Alert tone={note.tone}>{note.text}</Alert>}

      <p className="form__status" role="status">
        {busy ? 'Работа с приглашением…' : ''}
      </p>

      {active === null && invitationState.state.status === 'ready' && spaceFull && (
        <p className="empty">
          Второе место занято действующим участником. Приглашение станет доступно
          после освобождения места.
        </p>
      )}

      {active === null && invitationState.state.status === 'ready' && canCreate && (
        <div className="actions">
          <Button onClick={handleCreate} disabled={busy}>
            Создать приглашение
          </Button>
        </div>
      )}

      {active === null && invitationState.state.status === 'ready' && !membersReady && (
        <p className="card__aside">Состав пространства проверяется…</p>
      )}
    </Card>
  )
}
