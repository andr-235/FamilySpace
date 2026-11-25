import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ApiError, describeError } from '../api/http'
import { createOwner, fetchSetupAvailability, type SetupResult } from '../api/setup'
import Alert from '../components/Alert'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import LoadingStatus from '../components/LoadingStatus'
import { navigate } from '../router'
import { clearSetupResultPending, markSetupResultPending } from '../setupFlow'
import {
  confirmationError,
  displayNameError,
  loginError,
  passwordError,
} from '../validation'

type View =
  | { state: 'loading' }
  | { state: 'unavailable'; message: string }
  | { state: 'form' }
  | { state: 'created'; result: SetupResult }

/**
 * Первоначальная настройка. Доступность определяется только ответом Core API:
 * 200 — мастер открыт, 404 — настройка уже завершена.
 */
export default function SetupScreen() {
  const [view, setView] = useState<View>({ state: 'loading' })
  const [login, setLogin] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [errors, setErrors] = useState<Record<string, string | null>>({})
  const [submitError, setSubmitError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [reloadToken, setReloadToken] = useState(0)

  const loginRef = useRef<HTMLInputElement | null>(null)
  const nameRef = useRef<HTMLInputElement | null>(null)
  const passwordRef = useRef<HTMLInputElement | null>(null)
  const confirmRef = useRef<HTMLInputElement | null>(null)

  // Уход со страницы до нажатия кнопки завершает показ кодов: возврат на
  // /setup не должен обходить перенаправление App.
  useEffect(() => () => clearSetupResultPending(), [])

  // Проверка мастер-доступа при монтировании и по кнопке «Повторить».
  useEffect(() => {
    let active = true
    fetchSetupAvailability()
      .then((availability) => {
        if (!active) return
        if (availability === 'configured') {
          navigate('/login', { replace: true })
          return
        }
        setView({ state: 'form' })
      })
      .catch((error: unknown) => {
        if (!active) return
        setView({ state: 'unavailable', message: describeError(error).message })
      })
    return () => {
      active = false
    }
  }, [reloadToken])

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setSubmitError(null)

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
    markSetupResultPending()
    try {
      const result = await createOwner({ login, displayName, password })
      setPassword('')
      setConfirmation('')
      setView({ state: 'created', result })
    } catch (error) {
      clearSetupResultPending()
      if (error instanceof ApiError && error.status === 404) {
        // Мастер уже закрыт: проверка доступности должна быть получена заново.
        window.location.assign('/login')
        return
      }
      setSubmitError(describeError(error).message)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <main className="page page--access">
      <header className="page__header">
        <h1>Первоначальная настройка</h1>
        <p className="page__lead">
          Создаются владелец и семейное пространство на этом компьютере.
        </p>
      </header>

      {view.state === 'loading' && <LoadingStatus active />}

      {view.state === 'unavailable' && (
        <Card title="Мастер недоступен">
          <Alert tone="warning">{view.message}</Alert>
          <div className="actions">
            <Button
              onClick={() => {
                setView({ state: 'loading' })
                setReloadToken((value) => value + 1)
              }}
            >
              Повторить
            </Button>
          </div>
        </Card>
      )}

      {view.state === 'form' && (
        <>
          <Card title="Владелец пространства">
            <Alert tone="info">
              Мастер доступен только локально и только до создания пространства. После
              настройки он закроется, а вход будет выполняться по логину и паролю.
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
                hint="Так имя будет видно в пространстве."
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

              {submitError !== null && <Alert tone="error">{submitError}</Alert>}

              <p className="form__status" role="status">
                {submitting ? 'Создание пространства…' : ''}
              </p>

              <div className="actions">
                <Button type="submit" disabled={submitting}>
                  Создать пространство
                </Button>
              </div>
            </form>
          </Card>
        </>
      )}

      {view.state === 'created' && (
        <Card title="Пространство создано">
          <Alert tone="success">
            {view.result.sessionIssued
              ? 'Владелец создан, вход выполнен.'
              : 'Владелец создан. Войдите с новым паролем.'}
          </Alert>

          <p>
            Резервные коды показываются один раз. Сохраните их в надёжном месте: каждый
            код одноразовый и заменяет пароль при восстановлении доступа.
          </p>

          <ul className="code-list" aria-label="Резервные коды">
            {view.result.recoveryCodes.map((code) => (
              <li key={code}>{code}</li>
            ))}
          </ul>

          <Alert tone="warning">
            Коды не хранятся на сервере в открытом виде и не будут показаны повторно.
            Перевыпустить набор можно в аккаунте после входа.
          </Alert>

          <div className="actions">
            <Button
              onClick={() => {
                clearSetupResultPending()
                if (view.result.sessionIssued) {
                  navigate('/')
                  return
                }
                // Без сессии проверка доступности мастера должна быть получена
                // заново: иначе устаревшее «мастер открыт» вернёт на /setup.
                window.location.assign('/login')
              }}
            >
              {view.result.sessionIssued ? 'Перейти в пространство' : 'Перейти ко входу'}
            </Button>
          </div>
        </Card>
      )}
    </main>
  )
}
