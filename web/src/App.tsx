import { useEffect, useState } from 'react'
import { logout } from './api/auth'
import { describeError } from './api/http'
import Alert from './components/Alert'
import Button from './components/Button'
import CSRFRecoveryBanner from './components/CSRFRecoveryBanner'
import IdentityBar from './components/IdentityBar'
import LoadingStatus from './components/LoadingStatus'
import ModeBanner from './components/ModeBanner'
import PendingDeletionBanner from './components/PendingDeletionBanner'
import { useDeletionState } from './hooks/useDeletionState'
import { useOnlineStatus } from './hooks/useOnlineStatus'
import { retrySession, useSession } from './hooks/useSession'
import { useSetupAvailability } from './hooks/useSetupAvailability'
import { isInviteResultPending } from './inviteFlow'
import { navigate, parseRoute, usePathname } from './router'
import ScreenOutlet from './screens/ScreenOutlet'
import SystemStatus from './screens/SystemStatus'
import { isSetupResultPending } from './setupFlow'

/**
 * Маршрутизация и границы доступа. Экран получает только подтверждённые
 * сервером данные; правила ролей и режимов повторяют серверные ответы, но не
 * заменяют их.
 */
export default function App() {
  const pathname = usePathname()
  const route = parseRoute(pathname)
  const session = useSession()
  const online = useOnlineStatus()
  const [loggingOut, setLoggingOut] = useState(false)
  // Единое состояние удаления для полосы режима и экранов: две независимые
  // загрузки могли показывать разные даты и противоречить друг другу.
  const deletion = useDeletionState(
    session.status === 'authenticated' && session.me.scope === 'full',
  )

  const anonymous = session.status === 'anonymous'
  const setup = useSetupAvailability(anonymous)

  const accessRoute =
    route === 'setup' || route === 'login' || route === 'recover' || route === 'invite'

  let redirect: string | null = null
  if (route !== 'status' && session.status !== 'loading' && session.status !== 'unavailable') {
    if (anonymous && setup.status === 'ready') {
      if (setup.value === 'available') {
        if (route !== 'setup') redirect = '/setup'
      } else if (route === 'setup') {
        redirect = '/login'
      } else if (
        route !== 'login' &&
        route !== 'recover' &&
        route !== 'invite' &&
        route !== 'not-found'
      ) {
        redirect = '/login'
      }
    }

    if (session.status === 'authenticated') {
      if (
        (route === 'setup' && isSetupResultPending()) ||
        (route === 'invite' && isInviteResultPending())
      ) {
        // Одноразовые коды ещё на экране: уходить из мастера или приглашения
        // нельзя, иначе единственный показ будет потерян.
      } else if (session.me.scope === 'export_only') {
        if (route !== 'export' && route !== 'not-found') redirect = '/export'
      } else {
        if (
          route === 'setup' ||
          route === 'login' ||
          route === 'recover' ||
          route === 'invite' ||
          route === 'export'
        ) {
          redirect = '/'
        }
        if (route === 'space' || route === 'space-delete' || route === 'member-remove') {
          if (session.me.membership?.role !== 'owner') redirect = '/'
        }
        if (route === 'transfer' && session.me.membership?.role !== 'member') {
          redirect = '/'
        }
      }
    }
  }

  useEffect(() => {
    if (redirect !== null && redirect !== pathname) {
      navigate(redirect, { replace: true })
    }
  }, [redirect, pathname])

  async function handleLogout() {
    if (loggingOut) return
    setLoggingOut(true)
    try {
      await logout()
    } catch {
      // Локальное состояние очищается внутри logout даже при отказе сервера.
    } finally {
      setLoggingOut(false)
      navigate('/login', { replace: true })
    }
  }

  if (route === 'status') {
    return <SystemStatus />
  }

  if (session.status === 'loading' || (anonymous && setup.status === 'loading')) {
    return (
      <main className="page">
        <header className="page__header">
          <h1>FamilySpace</h1>
        </header>
        <LoadingStatus active />
      </main>
    )
  }

  if (session.status === 'unavailable') {
    return (
      <main className="page page--access">
        <header className="page__header">
          <h1>Сервис недоступен</h1>
        </header>
        <Alert tone="warning">{session.message}</Alert>
        <div className="actions">
          <Button onClick={retrySession}>Повторить</Button>
        </div>
      </main>
    )
  }

  if (anonymous && setup.status === 'error') {
    return (
      <main className="page page--access">
        <header className="page__header">
          <h1>Сервис недоступен</h1>
        </header>
        <Alert tone="warning">{describeError(setup.error).message}</Alert>
        <div className="actions">
          <Button
            onClick={() => {
              window.location.reload()
            }}
          >
            Повторить
          </Button>
        </div>
      </main>
    )
  }

  if (redirect !== null && redirect !== pathname) {
    return (
      <main className="page">
        <header className="page__header">
          <h1>FamilySpace</h1>
        </header>
        <LoadingStatus active />
      </main>
    )
  }

  const authenticated = session.status === 'authenticated'
  const fullAccess = authenticated && session.me.scope === 'full'
  const pendingDeletion =
    fullAccess &&
    (session.me.space?.state === 'pending_deletion' ||
      (deletion.state.status === 'ready' &&
        deletion.state.value.state === 'pending_deletion'))

  return (
    <>
      {authenticated && !accessRoute && session.me.scope === 'full' && (
        <IdentityBar me={session.me} onLogout={handleLogout} loggingOut={loggingOut} />
      )}
      {fullAccess &&
        !accessRoute &&
        pendingDeletion && <PendingDeletionBanner state={deletion.state} />}
      {authenticated && session.me.scope === 'export_only' && (
        <ModeBanner tone="export">
          Режим экспорта. Доступны только данные аккаунта и собственные вклады.
        </ModeBanner>
      )}
      {authenticated && !online && (
        <ModeBanner tone="offline">Нет соединения. Проверьте сеть.</ModeBanner>
      )}
      {authenticated && session.csrfError !== null && (
        <CSRFRecoveryBanner message={session.csrfError} />
      )}
      <ScreenOutlet route={route} session={session} deletion={deletion} />
    </>
  )
}
