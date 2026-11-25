import { useRef, useState } from 'react'
import { describeError } from '../api/http'
import type { Me } from '../api/me.types'
import { removeMember } from '../api/space'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import LoadingStatus from '../components/LoadingStatus'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { useMembers } from '../hooks/useMembers'
import { useOwnershipTransfer } from '../hooks/useOwnershipTransfer'
import { setMemberRemovalNotice } from '../removalFlow'
import { navigate } from '../router'

interface RemoveMemberScreenProps {
  me: Me
  membershipId: string
  deletion: DeletionStateHandle
}

/**
 * Подтверждение исключения участника: отдельная страница без модального окна.
 * Действие доступно только при подтверждённых сервером условиях; при изменении
 * состояния серверный отказ показывается как есть, запрос не повторяется.
 */
export default function RemoveMemberScreen({
  me,
  membershipId,
  deletion,
}: RemoveMemberScreenProps) {
  const members = useMembers(true)
  const transfer = useOwnershipTransfer(true)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  // Синхронный заслон: два нажатия в одном тике не должны дать два DELETE.
  const busyRef = useRef(false)

  const target =
    members.state.status === 'ready'
      ? members.state.value.find((member) => member.id === membershipId) ?? null
      : null

  const pendingDeletion =
    me.space?.state === 'pending_deletion' ||
    (deletion.state.status === 'ready' && deletion.state.value.state === 'pending_deletion')

  const blocked = getBlockedReason({
    membersStatus: members.state.status,
    targetExists: target !== null,
    targetRole: target?.role ?? null,
    deletionStatus: deletion.state.status,
    pendingDeletion,
    transferStatus: transfer.state.status,
    transferActive:
      transfer.state.status === 'ready' ? transfer.state.value !== null : false,
  })

  const checking =
    members.state.status === 'ready' &&
    (deletion.state.status === 'loading' || transfer.state.status === 'loading')

  async function handleRemove() {
    if (busyRef.current || blocked !== null || target === null) return
    busyRef.current = true
    setError(null)
    setBusy(true)
    try {
      await removeMember(membershipId)
      setMemberRemovalNotice(
        `Участник «${target.displayName}» исключён. Место в пространстве освободилось.`,
      )
      navigate('/space')
    } catch (failure) {
      setError(describeError(failure).message)
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  return (
    <main className="page">
      <header className="page__header">
        <h1>Исключение участника</h1>
        <p className="page__lead">
          Участник потеряет доступ к пространству. Действие не отменяется.
        </p>
      </header>

      <div className="stack">
        <Card title="Последствия">
          <ul className="list">
            <li>Участник немедленно теряет обычный доступ к пространству.</li>
            <li>Все действующие сессии участника отзываются.</li>
            <li>Аккаунт переходит в состояние удаления (pending_deletion).</li>
            <li>Повторный вход даёт только режим экспорта (export_only).</li>
            <li>Личные данные подлежат очистке через 720 часов.</li>
            <li>Участнику остаётся доступен разрешённый экспорт.</li>
            <li>
              Общая история пространства может сохраняться и содержать сведения об
              авторе.
            </li>
          </ul>
        </Card>

        <Card title="Подтверждение" tone="danger">
          {members.state.status === 'loading' && <LoadingStatus active />}

          {members.state.status === 'error' && (
            <>
              <Alert tone="warning">{describeError(members.state.error).message}</Alert>
              <div className="actions">
                <Button variant="secondary" onClick={members.refresh}>
                  Повторить проверку
                </Button>
                <AppLink to="/space">Вернуться к управлению</AppLink>
              </div>
            </>
          )}

          {members.state.status === 'ready' && checking && <LoadingStatus active />}

          {members.state.status === 'ready' && !checking && blocked !== null && (
            <>
              <Alert tone="warning">{blocked}</Alert>
              <div className="actions">
                <AppLink to="/space">Вернуться к управлению</AppLink>
              </div>
            </>
          )}

          {members.state.status === 'ready' && !checking && blocked === null && target !== null && (
            <>
              <dl className="details">
                <div className="details__row">
                  <dt>Участник</dt>
                  <dd>{target.displayName}</dd>
                </div>
                <div className="details__row">
                  <dt>Роль</dt>
                  <dd>участник</dd>
                </div>
              </dl>

              {error !== null && <Alert tone="error">{error}</Alert>}

              <p className="form__status" role="status">
                {busy ? 'Исключение участника…' : ''}
              </p>

              <div className="actions">
                <Button variant="danger" onClick={handleRemove} disabled={busy}>
                  Исключить участника
                </Button>
                <Button
                  variant="secondary"
                  onClick={() => navigate('/space')}
                  disabled={busy}
                >
                  Отмена
                </Button>
              </div>
            </>
          )}
        </Card>
      </div>
    </main>
  )
}

interface BlockedInput {
  membersStatus: 'loading' | 'ready' | 'error'
  targetExists: boolean
  targetRole: 'owner' | 'member' | null
  deletionStatus: 'loading' | 'ready' | 'error'
  pendingDeletion: boolean
  transferStatus: 'loading' | 'ready' | 'error'
  transferActive: boolean
}

/** Объясняет, почему подтверждение недоступно; null — действие разрешено. */
function getBlockedReason(input: BlockedInput): string | null {
  if (input.membersStatus !== 'ready') return null
  if (!input.targetExists) {
    return 'Участник уже исключён или состав пространства изменился. Обновите состав.'
  }
  if (input.targetRole !== 'member') {
    return 'Владельца пространства нельзя исключить.'
  }
  if (input.pendingDeletion) {
    return 'Пространство в режиме только чтения до отмены удаления. Изменение состава недоступно.'
  }
  if (input.deletionStatus !== 'ready') {
    return 'Состояние пространства не подтверждено. Повторите проверку позже.'
  }
  if (input.transferStatus !== 'ready') {
    return 'Состояние передачи владения не подтверждено. Исключение недоступно.'
  }
  if (input.transferActive) {
    return 'Пока действует передача владения, исключение участника недоступно.'
  }
  return null
}
