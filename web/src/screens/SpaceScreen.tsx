import { useEffect, useState } from 'react'
import { refreshMe } from '../api/auth'
import { describeError } from '../api/http'
import type { Me } from '../api/me.types'
import Alert from '../components/Alert'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { useMembers } from '../hooks/useMembers'
import { useOwnershipTransfer } from '../hooks/useOwnershipTransfer'
import { clearMemberRemovalNotice, peekMemberRemovalNotice } from '../removalFlow'
import DeletionLinkCard from './space/DeletionLinkCard'
import InvitationCard from './space/InvitationCard'
import MembersCard from './space/MembersCard'
import PendingDeletionCard from './space/PendingDeletionCard'
import TransferCard from './space/TransferCard'

interface SpaceScreenProps {
  me: Me
  deletion: DeletionStateHandle
}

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
        <PendingDeletionCard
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
