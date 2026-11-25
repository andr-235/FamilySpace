import { useRef, useState, type FormEvent } from 'react'
import { login } from '../api/auth'
import { describeError } from '../api/http'
import { getSessionSnapshot } from '../api/session'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import { navigate } from '../router'

/** Вход по логину и паролю. Ошибка не различает неверный логин и пароль. */
export default function LoginScreen() {
  const [loginValue, setLoginValue] = useState('')
  const [password, setPassword] = useState('')
  const [formError, setFormError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [notice, setNotice] = useState<string | null>(() => {
    const snapshot = getSessionSnapshot()
    return snapshot.status === 'anonymous' ? snapshot.notice : null
  })
  const loginRef = useRef<HTMLInputElement | null>(null)
  const passwordRef = useRef<HTMLInputElement | null>(null)

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setFormError(null)
    setNotice(null)

    if (loginValue.trim() === '') {
      setFormError('Введите логин.')
      loginRef.current?.focus()
      return
    }
    if (password === '') {
      setFormError('Введите пароль.')
      passwordRef.current?.focus()
      return
    }

    setSubmitting(true)
    try {
      const session = await login(loginValue.trim(), password)
      setPassword('')
      navigate(session.scope === 'full' ? '/' : '/export', { replace: true })
    } catch (error) {
      setPassword('')
      setFormError(describeError(error).message)
      passwordRef.current?.focus()
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <main className="page page--access">
      <header className="page__header">
        <h1>Вход</h1>
        <p className="page__lead">Семейное пространство на этом компьютере.</p>
      </header>

      <Card title="Логин и пароль">
        {notice !== null && <Alert tone="warning">{notice}</Alert>}

        <form className="form" onSubmit={handleSubmit} noValidate>
          <Field
            label="Логин"
            name="login"
            type="text"
            autoComplete="username"
            value={loginValue}
            onChange={(event) => setLoginValue(event.target.value)}
            inputRef={loginRef}
            required
          />
          <Field
            label="Пароль"
            name="password"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(event) => setPassword(event.target.value)}
            inputRef={passwordRef}
            required
          />

          {formError !== null && <Alert tone="error">{formError}</Alert>}

          <p className="form__status" role="status">
            {submitting ? 'Проверка данных…' : ''}
          </p>

          <div className="actions">
            <Button type="submit" disabled={submitting}>
              Войти
            </Button>
          </div>
        </form>

        <p className="card__aside">
          <AppLink to="/recover">Восстановить доступ</AppLink>
        </p>
      </Card>
    </main>
  )
}
