import { useEffect, useRef, useState, type FormEvent } from 'react'
import { describeError } from '../api/http'
import { activateInvitation, readInvitationToken } from '../api/invite'
import { setSessionAnonymous } from '../api/session'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import { clearInviteResultPending, markInviteResultPending } from '../inviteFlow'
import { navigate } from '../router'
import {
  confirmationError,
  displayNameError,
  loginError,
  passwordError,
} from '../validation'

/** Активация приглашения: предупреждение об общей истории до создания аккаунта. */
export default function InviteScreen() {
  const [token] = useState<string | null>(() => readInvitationToken(window.location.hash))
  const [login, setLogin] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [errors, setErrors] = useState<Record<string, string | null>>({})
  const [formError, setFormError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [result, setResult] = useState<{
    codes: string[]
    sessionIssued: boolean
  } | null>(null)

  const loginRef = useRef<HTMLInputElement | null>(null)
  const nameRef = useRef<HTMLInputElement | null>(null)
  const passwordRef = useRef<HTMLInputElement | null>(null)
  const confirmRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    if (window.location.hash !== '') {
      // Токен не должен остаться в адресной строке и журнале посещений.
      window.history.replaceState(null, '', window.location.pathname)
    }
  }, [])

  // Если участник ушёл со страницы, не показывая коды, признак снимается:
  // возврат на /invite уже не должен обходить перенаправление App.
  useEffect(() => () => clearInviteResultPending(), [])

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting || token === null) return
    setFormError(null)

    const nextErrors = {
      login: loginError(login),
      displayName: displayNameError(displayName),
      password: passwordError(password),
      confirmation: confirmationError(password, confirmation),
    }
    setErrors(nextErrors)

    const firstInvalid = (
      [
        ['login', loginRef],
        ['displayName', nameRef],
        ['password', passwordRef],
        ['confirmation', confirmRef],
      ] as const
    ).find(([key]) => nextErrors[key] !== null)
    if (firstInvalid !== undefined) {
      firstInvalid[1].current?.focus()
      return
    }

    setSubmitting(true)
    markInviteResultPending()
    try {
      const activation = await activateInvitation({ token, login, displayName, password })
      setPassword('')
      setConfirmation('')
      if (!activation.sessionIssued) {
        clearInviteResultPending()
        setSessionAnonymous('Аккаунт создан. Сохраните резервные коды и войдите с паролем.')
      }
      setResult({
        codes: activation.recoveryCodes,
        sessionIssued: activation.sessionIssued,
      })
    } catch (error) {
      clearInviteResultPending()
      setPassword('')
      setConfirmation('')
      setFormError(describeError(error).message)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <main className="page page--access">
      <header className="page__header">
        <h1>{result === null ? 'Приглашение в пространство' : 'Аккаунт создан'}</h1>
        <p className="page__lead">
          {result === null
            ? 'Создание второго аккаунта в семейном пространстве.'
            : 'Сохраните резервные коды: они показываются один раз.'}
        </p>
      </header>

      {token === null && (
        <Card title="Приглашение недоступно">
          <Alert tone="error">
            Приглашение недействительно, истекло или уже использовано. Запросите новое
            приглашение у владельца пространства.
          </Alert>
          <p className="card__aside">
            <AppLink to="/login">Перейти ко входу</AppLink>
          </p>
        </Card>
      )}

      {token !== null && result !== null && (
        <Card title="Резервные коды">
          <Alert tone="success">
            {result.sessionIssued
              ? 'Участник создан, вход выполнен.'
              : 'Участник создан. Сессия не выдана: войдите с паролем.'}
          </Alert>

          <p>
            Каждый код одноразовый и заменяет пароль при восстановлении доступа.
          </p>
          <ul className="code-list" aria-label="Резервные коды">
            {result.codes.map((code) => (
              <li key={code}>{code}</li>
            ))}
          </ul>
          <Alert tone="warning">
            Сохраните коды сейчас. После ухода со страницы или перезагрузки они не
            будут показаны повторно. Новый набор можно перевыпустить в разделе
            «Аккаунт» после входа.
          </Alert>

          <div className="actions">
            <Button
              onClick={() => {
                clearInviteResultPending()
                navigate(result.sessionIssued ? '/' : '/login', { replace: true })
              }}
            >
              {result.sessionIssued ? 'Перейти в пространство' : 'Перейти ко входу'}
            </Button>
          </div>
        </Card>
      )}

      {token !== null && result === null && (
        <Card title="Новый аккаунт">
          <Alert tone="warning">
            Общая история пространства сохраняется после выхода или удаления аккаунта.
            Публикации могут содержать сведения об авторе. Создание аккаунта не удаляет
            общие материалы и не обещает их удаление.
          </Alert>

          <form className="form" onSubmit={handleSubmit} noValidate>
            <Field
              label="Логин"
              name="login"
              type="text"
              autoComplete="username"
              hint="Латинские буквы, цифры, точка, дефис или подчёркивание."
              value={login}
              onChange={(event) => setLogin(event.target.value)}
              error={errors.login}
              inputRef={loginRef}
              required
            />
            <Field
              label="Имя"
              name="displayName"
              type="text"
              autoComplete="name"
              value={displayName}
              onChange={(event) => setDisplayName(event.target.value)}
              error={errors.displayName}
              inputRef={nameRef}
              required
            />
            <Field
              label="Пароль"
              name="password"
              type="password"
              autoComplete="new-password"
              hint="Не короче 12 символов."
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              error={errors.password}
              inputRef={passwordRef}
              required
            />
            <Field
              label="Повтор пароля"
              name="confirmation"
              type="password"
              autoComplete="new-password"
              value={confirmation}
              onChange={(event) => setConfirmation(event.target.value)}
              error={errors.confirmation}
              inputRef={confirmRef}
              required
            />

            {formError !== null && <Alert tone="error">{formError}</Alert>}

            <p className="form__status" role="status">
              {submitting ? 'Активация приглашения…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" disabled={submitting}>
                Создать аккаунт
              </Button>
            </div>
          </form>
        </Card>
      )}
    </main>
  )
}
