import { useRef, useState, type FormEvent } from 'react'
import { describeError } from '../api/http'
import { completeRecovery, verifyRecoveryCode } from '../api/recovery'
import { setSessionAnonymous } from '../api/session'
import Alert from '../components/Alert'
import AppLink from '../components/AppLink'
import Button from '../components/Button'
import Card from '../components/Card'
import Field from '../components/Field'
import { formatDateTime } from '../format'
import { navigate } from '../router'
import { confirmationError, passwordError } from '../validation'

type Step =
  | { name: 'code' }
  | { name: 'password'; expiresAt: string }

/** Восстановление доступа по резервному коду: два шага, без сохранения кода. */
export default function RecoverScreen() {
  const [step, setStep] = useState<Step>({ name: 'code' })
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [fieldError, setFieldError] = useState<string | null>(null)
  const [confirmationFieldError, setConfirmationFieldError] = useState<string | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)

  const codeRef = useRef<HTMLInputElement | null>(null)
  const passwordRef = useRef<HTMLInputElement | null>(null)
  const confirmRef = useRef<HTMLInputElement | null>(null)

  async function handleCode(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setFormError(null)
    if (code.trim() === '') {
      setFieldError('Введите резервный код.')
      codeRef.current?.focus()
      return
    }
    setFieldError(null)
    setSubmitting(true)
    try {
      const started = await verifyRecoveryCode(code.trim())
      // Код погашен сервером и больше не нужен клиенту.
      setCode('')
      setStep({ name: 'password', expiresAt: started.expiresAt })
    } catch (error) {
      setFormError(describeError(error).message)
    } finally {
      setSubmitting(false)
    }
  }

  async function handlePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setFormError(null)

    const passwordProblem = passwordError(password)
    const confirmationProblem = confirmationError(password, confirmation)
    setFieldError(passwordProblem)
    setConfirmationFieldError(confirmationProblem)
    if (passwordProblem !== null) {
      passwordRef.current?.focus()
      return
    }
    if (confirmationProblem !== null) {
      confirmRef.current?.focus()
      return
    }

    setSubmitting(true)
    try {
      const completed = await completeRecovery(password)
      setPassword('')
      setConfirmation('')
      if (completed.session !== null) {
        navigate(completed.session.scope === 'full' ? '/' : '/export', { replace: true })
        return
      }
      setSessionAnonymous('Пароль изменён. Войдите с новым паролем.')
      navigate('/login', { replace: true })
    } catch (error) {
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
        <h1>Восстановление доступа</h1>
        <p className="page__lead">
          {step.name === 'code'
            ? 'Резервный код заменяет пароль один раз.'
            : 'Новый пароль завершит восстановление доступа.'}
        </p>
      </header>

      {step.name === 'code' && (
        <Card title="Резервный код">
          <form className="form" onSubmit={handleCode} noValidate>
            <Field
              label="Резервный код"
              name="code"
              type="text"
              autoComplete="one-time-code"
              hint="Один код из сохранённого набора. Дефисы и пробелы можно не учитывать."
              value={code}
              onChange={(event) => setCode(event.target.value)}
              error={fieldError}
              inputRef={codeRef}
              required
            />

            {formError !== null && <Alert tone="error">{formError}</Alert>}

            <p className="form__status" role="status">
              {submitting ? 'Проверка кода…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" disabled={submitting}>
                Проверить код
              </Button>
            </div>
          </form>

          <p className="card__aside">
            <AppLink to="/login">Вернуться ко входу</AppLink>
          </p>
        </Card>
      )}

      {step.name === 'password' && (
        <Card title="Новый пароль">
          <Alert tone="warning">
            Код уже использован. Все прежние сессии будут завершены. Восстановление
            действует до {formatDateTime(step.expiresAt)}; после этого начните заново с
            другим кодом.
          </Alert>

          <form className="form" onSubmit={handlePassword} noValidate>
            <Field
              label="Новый пароль"
              name="password"
              type="password"
              autoComplete="new-password"
              hint="Не короче 12 символов."
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              error={fieldError}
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
              error={confirmationFieldError}
              inputRef={confirmRef}
              required
            />

            {formError !== null && <Alert tone="error">{formError}</Alert>}

            <p className="form__status" role="status">
              {submitting ? 'Сохранение пароля…' : ''}
            </p>

            <div className="actions">
              <Button type="submit" disabled={submitting}>
                Установить пароль
              </Button>
              <Button
                variant="secondary"
                disabled={submitting}
                onClick={() => {
                  setStep({ name: 'code' })
                  setFormError(null)
                  setFieldError(null)
                  setConfirmationFieldError(null)
                }}
              >
                Начать заново
              </Button>
            </div>
          </form>
        </Card>
      )}
    </main>
  )
}
