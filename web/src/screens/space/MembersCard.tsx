import { describeError } from '../../api/http'
import type { Me } from '../../api/me.types'
import Alert from '../../components/Alert'
import Button from '../../components/Button'
import Card from '../../components/Card'
import LoadingStatus from '../../components/LoadingStatus'
import { formatRole } from '../../format'
import type { DeletionStateHandle } from '../../hooks/useDeletionState'
import type { MembersHandle } from '../../hooks/useMembers'
import type { TransferStateHandle } from '../../hooks/useOwnershipTransfer'
import { navigate } from '../../router'

interface MembersCardProps {
  me: Me
  deletion: DeletionStateHandle
  transfer: TransferStateHandle
  members: MembersHandle
}

/** Состав пространства и доступное владельцу исключение участника. */
export default function MembersCard({ me, deletion, transfer, members }: MembersCardProps) {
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
