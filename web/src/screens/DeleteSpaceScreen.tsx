import { useState, type FormEvent } from 'react'
import { refreshMe } from '../api/auth'
import { describeError } from '../api/http'
import { startDeletion } from '../api/space'
import type { DeletionRecord } from '../api/space.types'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import { formatDateTime } from '../format'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { navigate } from '../router'

/** Подтверждение удаления пространства: отдельная страница, без модального окна. */
export default function DeleteSpaceScreen({ deletion }: { deletion: DeletionStateHandle }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [started, setStarted] = useState<DeletionRecord | null>(null)

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setError(null)
    if (password === '') {
      setError('Введите текущий пароль.')
      return
    }
    setBusy(true)
    try {
      const record = await startDeletion(password)
      setPassword('')
      setStarted(record)
      await refreshMe()
      // Полоса режима и карточка берут дату из общего состояния: после запуска
      // удаления его нужно перезапросить, иначе останется прежнее «активно».
      deletion.refresh()
    } catch (failure) {
      setPassword('')
      setError(describeError(failure).message)
    } finally {
      setBusy(false)
    }
  }

  if (started !== null) {
    return (
      <main className="page">
        <header className="page__header">
          <h1>Удаление пространства запущено</h1>
          <p className="page__lead">Пространство переведено в режим только чтения.</p>
        </header>
        <Card title="Что дальше">
          <Alert tone="warning">
            {started.purgeEffectiveAt === null
              ? 'Дата очистки ещё не назначена.'
              : `Очистка запланирована на ${formatDateTime(started.purgeEffectiveAt)}.`}
          </Alert>
          <p>
            До начала очистки удаление можно отменить в управлении пространством. После
            очистки данные не восстанавливаются.
          </p>
          <div className="actions">
            <Button onClick={() => navigate('/space')}>Перейти к управлению</Button>
          </div>
        </Card>
      </main>
    )
  }

  return (
    <main className="page">
      <header className="page__header">
        <h1>Удаление пространства</h1>
        <p className="page__lead">
          Пространство станет доступно только для чтения, затем будет очищено.
        </p>
      </header>

      <div className="stack">
        <Card title="Последствия">
          <ul className="list">
            <li>
              Приглашения и изменение состава участников запрещаются немедленно.
            </li>
            <li>
              Создание, изменение и удаление общих материалов запрещаются, включая
              действия владельца.
            </li>
            <li>
              Очистка начинается не ранее чем через 720 часов после запуска удаления.
              Дата рассчитывается сервером и показывается в управлении пространством.
            </li>
            <li>
              До очистки удаление можно отменить. После начала очистки восстановление не
              предусмотрено.
            </li>
          </ul>
        </Card>

        <Card title="Экспорт и общая история">
          <Alert tone="warning">
            Общие публикации могут сохраняться после удаления личного аккаунта и содержать
            сведения об авторе. Экспорт доступен в пределах установленных сроков; удаление
            пространства не продлевает срок аккаунта и не обещает удаление общей истории
            раньше очистки пространства.
          </Alert>
          <p>
            Участникам следует заранее сообщить о запуске удаления: приложение не
            отправляет внешних уведомлений.
          </p>
        </Card>

        <Card title="Подтверждение" tone="danger">
          <form className="form" onSubmit={handleSubmit} noValidate>
            <Field
              label="Текущий пароль"
              name="password"
              type="password"
              autoComplete="current-password"
              hint="Пароль подтверждает запуск удаления."
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              required
            />

            {error !== null && <Alert tone="error">{error}</Alert>}

            <p className="form__status" role="status">
              {busy ? 'Запуск удаления…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" variant="danger" disabled={busy}>
                Запустить удаление
              </Button>
              <AppLink to="/space">Отмена</AppLink>
            </div>
          </form>
        </Card>
      </div>
    </main>
  )
}
