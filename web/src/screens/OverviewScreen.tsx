import type { Me } from '../api/me.types'
import { describeError } from '../api/http'
import {
  describeNotification,
  formatDateTime,
  formatRole,
  spaceStateLabel,
} from '../format'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import LoadingStatus from '../components/LoadingStatus'
import { useMembers } from '../hooks/useMembers'
import { useNotifications } from '../hooks/useNotifications'

interface OverviewScreenProps {
  me: Me
}

/** Обзор пространства: идентичность, роль, уведомления и действия по правам. */
export default function OverviewScreen({ me }: OverviewScreenProps) {
  const notifications = useNotifications(true)
  const members = useMembers(true)
  const membership = me.membership

  if (membership === null || me.space === null) {
    return (
      <main className="page">
        <header className="page__header">
          <h1>Семейное пространство</h1>
        </header>
        <Alert tone="warning">Доступ к пространству не подтверждён сервером.</Alert>
      </main>
    )
  }

  const isOwner = membership.role === 'owner'

  return (
    <main className="page">
      <header className="page__header">
        <h1>Семейное пространство</h1>
        <p className="page__lead">
          {isOwner
            ? 'Владелец управляет составом и жизненным циклом пространства.'
            : 'Участник управляет собственным аккаунтом.'}
        </p>
      </header>

      <div className="stack">
        <Card title="Текущий аккаунт">
          <dl className="details">
            <div className="details__row">
              <dt>Имя</dt>
              <dd>{me.account.displayName}</dd>
            </div>
            <div className="details__row">
              <dt>Логин</dt>
              <dd>{me.account.login}</dd>
            </div>
            <div className="details__row">
              <dt>Роль</dt>
              <dd>{formatRole(membership.role)}</dd>
            </div>
            <div className="details__row">
              <dt>Подпись в общей истории</dt>
              <dd>{membership.authorAlias}</dd>
            </div>
            <div className="details__row">
              <dt>Состояние пространства</dt>
              <dd>{spaceStateLabel(me.space.state)}</dd>
            </div>
            <div className="details__row">
              <dt>В пространстве с</dt>
              <dd>{formatDateTime(membership.joinedAt)}</dd>
            </div>
          </dl>
        </Card>

        <Card title="Состав пространства">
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

          {members.state.status === 'ready' &&
            (members.state.value.length === 0 ? (
              <p className="empty">Действующих участников нет.</p>
            ) : (
              <ul className="member-list">
                {members.state.value.map((member) => (
                  <li className="member-list__item" key={member.id}>
                    <span className="member-list__name">{member.displayName}</span>
                    <span className="member-list__role">{formatRole(member.role)}</span>
                  </li>
                ))}
              </ul>
            ))}
        </Card>

        <Card title="Уведомления">
          {notifications.state.status === 'loading' && (
            <LoadingStatus active />
          )}

          {notifications.state.status === 'error' && (
            <>
              <Alert tone="warning">{describeError(notifications.state.error).message}</Alert>
              <div className="actions">
                <AppLink to="/">Повторить загрузку страницы</AppLink>
              </div>
            </>
          )}

          {notifications.state.status === 'ready' &&
            (notifications.state.value.length === 0 ? (
              <p className="empty">Уведомлений нет.</p>
            ) : (
              <ul className="notification-list">
                {notifications.state.value.map((item) => (
                  <li className="notification-list__item" key={item.id}>
                    <p className="notification-list__text">{describeNotification(item)}</p>
                    <p className="notification-list__date">{formatDateTime(item.createdAt)}</p>
                  </li>
                ))}
              </ul>
            ))}
        </Card>

        <Card title="Действия">
          {isOwner ? (
            <p>
              Управление приглашением, передачей владения и удалением пространства
              находится в разделе <AppLink to="/space">управления пространством</AppLink>.
            </p>
          ) : (
            <p>
              Учётная запись и выход доступны в разделе{' '}
              <AppLink to="/account">аккаунта</AppLink>. Изменение состава и удаление
              пространства выполняет владелец.
            </p>
          )}
        </Card>
      </div>
    </main>
  )
}
