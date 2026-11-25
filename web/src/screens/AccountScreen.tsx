import { useState, type FormEvent } from 'react'
import { changePassword, logout, reissueRecoveryCodes } from '../api/auth'
import { describeError } from '../api/http'
import { setSessionAnonymous } from '../api/session'
import { leaveSpace } from '../api/space'
import { createExport, downloadExport, saveArchive } from '../api/exportFile'
import type { Me } from '../api/me.types'
import Alert from '../components/Alert'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import { formatDateTime, formatRole } from '../format'
import { navigate } from '../router'
import { confirmationError, passwordError } from '../validation'

interface AccountScreenProps {
  me: Me
}

type Outcome = { tone: 'success' | 'error' | 'warning'; text: string } | null

/** Собственный аккаунт: пароль, коды, экспорт, выход и выход из пространства. */
export default function AccountScreen({ me }: AccountScreenProps) {
  const membership = me.membership
  const isOwner = membership?.role === 'owner'

  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [passwordOutcome, setPasswordOutcome] = useState<Outcome>(null)
  const [passwordErrors, setPasswordErrors] = useState<Record<string, string | null>>({})
  const [changing, setChanging] = useState(false)

  const [reissuePassword, setReissuePassword] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const [reissueOutcome, setReissueOutcome] = useState<Outcome>(null)
  const [reissuing, setReissuing] = useState(false)

  const [exportOutcome, setExportOutcome] = useState<Outcome>(null)
  const [exporting, setExporting] = useState(false)

  const [leaveOutcome, setLeaveOutcome] = useState<Outcome>(null)
  const [leaving, setLeaving] = useState(false)

  const [loggingOut, setLoggingOut] = useState(false)

  async function handlePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (changing) return
    setPasswordOutcome(null)
    const errors = {
      current: currentPassword === '' ? 'Введите текущий пароль.' : null,
      next: passwordError(newPassword),
      confirmation: confirmationError(newPassword, confirmation),
    }
    setPasswordErrors(errors)
    if (errors.current !== null || errors.next !== null || errors.confirmation !== null) {
      return
    }
    setChanging(true)
    try {
      await changePassword(currentPassword, newPassword)
      setCurrentPassword('')
      setNewPassword('')
      setConfirmation('')
      setSessionAnonymous('Пароль изменён. Все сессии завершены. Войдите снова.')
      navigate('/login', { replace: true })
    } catch (error) {
      setPasswordOutcome({ tone: 'error', text: describeError(error).message })
    } finally {
      setChanging(false)
    }
  }

  async function handleReissue(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (reissuing) return
    setReissueOutcome(null)
    setCodes(null)
    if (reissuePassword === '') {
      setReissueOutcome({ tone: 'error', text: 'Введите текущий пароль.' })
      return
    }
    setReissuing(true)
    try {
      const issued = await reissueRecoveryCodes(reissuePassword)
      setReissuePassword('')
      setCodes(issued)
      setReissueOutcome({
        tone: 'success',
        text: 'Резервные коды перевыпущены. Прежние коды больше не действуют.',
      })
    } catch (error) {
      setReissuePassword('')
      setReissueOutcome({ tone: 'error', text: describeError(error).message })
    } finally {
      setReissuing(false)
    }
  }

  async function handleExport() {
    if (exporting) return
    setExportOutcome(null)
    setExporting(true)
    try {
      const created = await createExport()
      const archive = await downloadExport(created.token)
      saveArchive(archive)
      setExportOutcome({
        tone: 'success',
        text: 'Архив сформирован и передан браузеру. Ссылка одноразовая и больше не действует.',
      })
    } catch (error) {
      setExportOutcome({ tone: 'error', text: describeError(error).message })
    } finally {
      setExporting(false)
    }
  }

  async function handleLeave() {
    if (leaving) return
    setLeaveOutcome(null)
    setLeaving(true)
    try {
      const ended = await leaveSpace()
      setSessionAnonymous(
        'Выход выполнен. Доступен только режим экспорта. Данные аккаунта очищаются после ' +
          `${formatDateTime(ended.purgeDueAt)}.`,
      )
      navigate('/login', { replace: true })
    } catch (error) {
      setLeaveOutcome({ tone: 'error', text: describeError(error).message })
    } finally {
      setLeaving(false)
    }
  }

  async function handleLogout() {
    if (loggingOut) return
    setLoggingOut(true)
    try {
      await logout()
    } catch {
      // Локальное состояние уже очищено транспортом.
    } finally {
      setLoggingOut(false)
      navigate('/login', { replace: true })
    }
  }

  return (
    <main className="page">
      <header className="page__header">
        <h1>Аккаунт</h1>
        <p className="page__lead">{me.account.displayName}</p>
      </header>

      <div className="stack">
        <Card title="Учётные данные">
          <dl className="details">
            <div className="details__row">
              <dt>Логин</dt>
              <dd>{me.account.login}</dd>
            </div>
            <div className="details__row">
              <dt>Роль</dt>
              <dd>{membership !== null ? formatRole(membership.role) : 'режим экспорта'}</dd>
            </div>
          </dl>
        </Card>

        <Card title="Смена пароля">
          <p>
            После смены пароля все сессии, включая текущую, завершаются. Пароль — не
            короче 12 символов.
          </p>
          <form className="form" onSubmit={handlePassword} noValidate>
            <Field
              label="Текущий пароль"
              name="currentPassword"
              type="password"
              autoComplete="current-password"
              value={currentPassword}
              onChange={(event) => setCurrentPassword(event.target.value)}
              error={passwordErrors.current}
              required
            />
            <Field
              label="Новый пароль"
              name="newPassword"
              type="password"
              autoComplete="new-password"
              value={newPassword}
              onChange={(event) => setNewPassword(event.target.value)}
              error={passwordErrors.next}
              required
            />
            <Field
              label="Повтор нового пароля"
              name="confirmation"
              type="password"
              autoComplete="new-password"
              value={confirmation}
              onChange={(event) => setConfirmation(event.target.value)}
              error={passwordErrors.confirmation}
              required
            />

            {passwordOutcome !== null && (
              <Alert tone={passwordOutcome.tone}>{passwordOutcome.text}</Alert>
            )}

            <p className="form__status" role="status">
              {changing ? 'Сохранение пароля…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" disabled={changing}>
                Изменить пароль
              </Button>
            </div>
          </form>
        </Card>

        <Card title="Резервные коды">
          <p>
            Перевыпуск аннулирует все прежние коды. Новый набор показывается один раз.
          </p>
          <form className="form" onSubmit={handleReissue} noValidate>
            <Field
              label="Текущий пароль"
              name="reissuePassword"
              type="password"
              autoComplete="current-password"
              value={reissuePassword}
              onChange={(event) => setReissuePassword(event.target.value)}
              required
            />

            {reissueOutcome !== null && (
              <Alert tone={reissueOutcome.tone}>{reissueOutcome.text}</Alert>
            )}

            {codes !== null && (
              <>
                <ul className="code-list" aria-label="Новые резервные коды">
                  {codes.map((code) => (
                    <li key={code}>{code}</li>
                  ))}
                </ul>
                <Alert tone="warning">
                  Сохраните коды сейчас. После ухода со страницы или перезагрузки они не
                  будут показаны повторно, и восстановить прежний набор нельзя.
                </Alert>
              </>
            )}

            <p className="form__status" role="status">
              {reissuing ? 'Перевыпуск кодов…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" variant="secondary" disabled={reissuing}>
                Перевыпустить коды
              </Button>
            </div>
          </form>
        </Card>

        <Card title="Экспорт данных">
          <p>
            Архив содержит данные аккаунта и разрешённую общую историю. Ссылка
            одноразовая, архив хранится не более 24 часов.
          </p>
          {exportOutcome !== null && <Alert tone={exportOutcome.tone}>{exportOutcome.text}</Alert>}
          <p className="form__status" role="status">
            {exporting ? 'Формирование архива…' : ''}
          </p>
          <div className="actions">
            <Button variant="secondary" onClick={handleExport} disabled={exporting}>
              Получить экспорт
            </Button>
          </div>
        </Card>

        <Card title="Выход">
          {membership !== null && isOwner && (
            <p>
              Владелец не может выйти из пространства. Сначала передайте владение на
              странице управления пространством или запустите удаление пространства.
            </p>
          )}

          {membership !== null && !isOwner && (
            <div className="danger-zone">
              <h3 className="danger-zone__title">Выход из пространства</h3>
              <Alert tone="warning">
                Выход завершает членство и запускает очистку данных аккаунта через 720
                часов. Общие публикации сохраняются и могут содержать сведения об авторе.
                Экспорт доступен до очистки; срок аккаунта не продлевается удалением
                пространства.
              </Alert>
              {leaveOutcome !== null && (
                <Alert tone={leaveOutcome.tone}>{leaveOutcome.text}</Alert>
              )}
              <div className="actions">
                <Button variant="danger-text" onClick={handleLeave} disabled={leaving}>
                  Выйти из пространства
                </Button>
              </div>
            </div>
          )}

          <div className="actions">
            <Button variant="secondary" onClick={handleLogout} disabled={loggingOut}>
              Выйти из аккаунта
            </Button>
          </div>
        </Card>
      </div>
    </main>
  )
}
