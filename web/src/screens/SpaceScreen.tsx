import { useEffect, useId, useState, type FormEvent } from 'react'
import { refreshMe } from '../api/auth'
import { describeError } from '../api/http'
import type { Me } from '../api/me.types'
import type { DeletionRecord } from '../api/space.types'
import type { AsyncState } from '../hooks/useSession'
import {
  cancelDeletion,
  cancelOwnershipTransfer,
  createInvitation,
  initiateOwnershipTransfer,
  revokeInvitation,
} from '../api/space'
import type { InvitationCreated, TransferInitiated } from '../api/space.types'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import LoadingStatus from '../components/LoadingStatus'
import { formatDateTime, formatRole } from '../format'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { useInvitationState } from '../hooks/useInvitationState'
import { useMembers } from '../hooks/useMembers'
import { useOwnershipTransfer } from '../hooks/useOwnershipTransfer'
import type { TransferStateHandle } from '../hooks/useOwnershipTransfer'
import { clearMemberRemovalNotice, peekMemberRemovalNotice } from '../removalFlow'
import { navigate } from '../router'

interface SpaceScreenProps {
  me: Me
  deletion: DeletionStateHandle
}

type Note = { tone: 'success' | 'error' | 'warning'; text: string } | null

/** Состояние состава пространства, общее для карточек экрана. */
type MembersHandle = ReturnType<typeof useMembers>

/** Управление пространством владельцем. Личных действий здесь нет. */
export default function SpaceScreen({ me, deletion }: SpaceScreenProps) {
  const [notice, setNotice] = useState<string | null>(() => peekMemberRemovalNotice())
  // Сообщение одноразовое: снимается после первого показа, а не при рендере.
  useEffect(() => {
    if (notice !== null) clearMemberRemovalNotice()
  }, [notice])
  const pending =
    me.space?.state === 'pending_deletion' ||
    (deletion.state.status === 'ready' && deletion.state.value.state === 'pending_deletion')
  // Одна загрузка состава пространства на экран: от неё зависит доступность
  // исключения, приглашения и передачи владения.
  const members = useMembers(!pending)
  // Одна загрузка передачи владения на экран: карточка состава не должна
  // показывать действие исключения, пока передача уже действует.
  const transfer = useOwnershipTransfer(!pending)

  return (
    <main className="page">
      <header className="page__header">
        <h1>Управление пространством</h1>
        <p className="page__lead">
          {pending
            ? 'Пространство находится в режиме только чтения до отмены удаления.'
            : 'Приглашение, состав, передача владения и удаление пространства.'}
        </p>
      </header>

      {deletion.state.status === 'error' && (
        <Alert tone="warning">{describeError(deletion.state.error).message}</Alert>
      )}

      {pending ? (
        <PendingDeletion
          deletion={deletion.state}
          onChanged={() => {
            deletion.refresh()
            void refreshMe()
          }}
          onCancelled={() => setNotice('Удаление пространства отменено. Пространство вернулось в рабочий режим.')}
        />
      ) : (
        <>
          {notice !== null && <Alert tone="success">{notice}</Alert>}
          <div className="stack">
            <MembersCard me={me} deletion={deletion} transfer={transfer} members={members} />
            <InvitationCard members={members} />
            <TransferCard transfer={transfer} members={members} />
            <DeletionLinkCard />
          </div>
        </>
      )}
    </main>
  )
}

function MembersCard({
  me,
  deletion,
  transfer,
  members,
}: {
  me: Me
  deletion: DeletionStateHandle
  transfer: TransferStateHandle
  members: MembersHandle
}) {
  const membership = me.membership

  const pendingDeletion =
    me.space?.state === 'pending_deletion' ||
    (deletion.state.status === 'ready' && deletion.state.value.state === 'pending_deletion')
  const transferConfirmed =
    transfer.state.status === 'ready' && transfer.state.value === null
  const canRemove =
    membership?.role === 'owner' &&
    !pendingDeletion &&
    deletion.state.status === 'ready' &&
    transferConfirmed &&
    members.state.status === 'ready'

  return (
    <Card title="Состав пространства">
      <p>
        Действующие участники пространства. Логины других участников не раскрываются.
      </p>

      {members.state.status === 'loading' && <LoadingStatus active />}

      {members.state.status === 'error' && (
        <>
          <Alert tone="warning">{describeError(members.state.error).message}</Alert>
          <div className="actions">
            <Button variant="secondary" onClick={members.refresh}>
              Повторить проверку
            </Button>
          </div>
        </>
      )}

      {members.state.status === 'ready' && (
        <>
          <ul className="member-list">
            {members.state.value.map((member) => {
              const canRemoveRow =
                canRemove && member.role === 'member' && member.id !== membership?.id
              return (
                <li
                  className={
                    canRemoveRow
                      ? 'member-list__item member-list__item--with-action'
                      : 'member-list__item'
                  }
                  key={member.id}
                >
                  <span className="member-list__name">{member.displayName}</span>
                  <span className="member-list__role">{formatRole(member.role)}</span>
                  {canRemoveRow && (
                    <Button
                      variant="danger-text"
                      aria-label={`Исключить участника ${member.displayName}`}
                      onClick={() => navigate(`/space/remove-member/${member.id}`)}
                    >
                      Исключить участника
                    </Button>
                  )}
                </li>
              )
            })}
          </ul>

          {members.state.value.length < 2 && (
            <p className="empty">
              Второй участник не подключён. Свободное место доступно для нового
              приглашения.
            </p>
          )}

          {!canRemove && membership?.role === 'owner' && transfer.state.status === 'ready' && transfer.state.value !== null && (
            <p className="card__aside">
              Пока действует передача владения, состав пространства не изменяется.
            </p>
          )}
        </>
      )}
    </Card>
  )
}

function PendingDeletion({
  deletion,
  onChanged,
  onCancelled,
}: {
  deletion: AsyncState<DeletionRecord>
  onChanged: () => void
  onCancelled: () => void
}) {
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

function InvitationCard({ members }: { members: MembersHandle }) {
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

function TransferCard({
  transfer,
  members,
}: {
  transfer: TransferStateHandle
  members: MembersHandle
}) {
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

function DeletionLinkCard() {
  return (
    <Card title="Удаление пространства" tone="danger">
      <p>
        Удаление начинает отсчёт 720 часов. До начала очистки его можно отменить; после
        очистки пространство и общая история не восстанавливаются.
      </p>
      <p>
        <AppLink to="/space/delete">Перейти к подтверждению удаления</AppLink>
      </p>
    </Card>
  )
}
