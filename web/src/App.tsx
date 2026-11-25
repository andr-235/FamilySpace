import { useEffect, useState } from 'react'
import { logout, retrySessionCSRF } from './api/auth'
import { describeError } from './api/http'
import { retrySession, useOnlineStatus, useSession } from './hooks/useSession'
import type { AsyncState } from './hooks/useSession'
import { useDeletionState } from './hooks/useDeletionState'
import type { DeletionStateHandle } from './hooks/useDeletionState'
import { useSetupAvailability } from './hooks/useSetupAvailability'
import Alert from './components/Alert'
import Button from './components/Button'
import IdentityBar from './components/IdentityBar'
import LoadingStatus from './components/LoadingStatus'
import ModeBanner from './components/ModeBanner'
import SystemStatus from './components/SystemStatus'
import { formatDateTime } from './format'
import { isInviteResultPending } from './inviteFlow'
import { currentPathname, navigate, parseMemberRemovalId, parseRoute, usePathname } from './router'
import type { DeletionRecord } from './api/space.types'
import { isSetupResultPending } from './setupFlow'
import AccountScreen from './screens/AccountScreen'
import DeleteSpaceScreen from './screens/DeleteSpaceScreen'
import ExportScreen from './screens/ExportScreen'
import InviteScreen from './screens/InviteScreen'
import LoginScreen from './screens/LoginScreen'
import NotFoundScreen from './screens/NotFoundScreen'
import OverviewScreen from './screens/OverviewScreen'
import RecoverScreen from './screens/RecoverScreen'
import RemoveMemberScreen from './screens/RemoveMemberScreen'
import SetupScreen from './screens/SetupScreen'
import SpaceScreen from './screens/SpaceScreen'
import TransferScreen from './screens/TransferScreen'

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
      {renderScreen(route, session, deletion)}
    </>
  )
}

function CSRFRecoveryBanner({ message }: { message: string }) {
  const [retrying, setRetrying] = useState(false)

  async function handleRetry() {
    if (retrying) return
    setRetrying(true)
    try {
      await retrySessionCSRF()
    } finally {
      setRetrying(false)
    }
  }

  return (
    <ModeBanner tone="readonly">
      {message}{' '}
      <button
        type="button"
        className="mode-banner__action"
        onClick={handleRetry}
        disabled={retrying}
      >
        {retrying ? 'Проверка…' : 'Повторить проверку'}
      </button>
    </ModeBanner>
  )
}

function PendingDeletionBanner({ state }: { state: AsyncState<DeletionRecord> }) {
  let text = 'Только чтение. Дата очистки загружается.'
  if (state.status === 'ready') {
    text =
      state.value.purgeEffectiveAt === null
        ? 'Только чтение. Дата очистки ещё не назначена.'
        : `Только чтение. Очистка ${formatDateTime(state.value.purgeEffectiveAt)}.`
  } else if (state.status === 'error') {
    text = 'Только чтение. Дату очистки получить не удалось.'
  }

  return <ModeBanner tone="readonly">{text}</ModeBanner>
}

function renderScreen(
  route: ReturnType<typeof parseRoute>,
  session: ReturnType<typeof useSession>,
  deletion: DeletionStateHandle,
) {
  if (route === 'setup' && session.status === 'authenticated' && isSetupResultPending()) {
    return <SetupScreen />
  }

  if (route === 'invite' && session.status === 'authenticated' && isInviteResultPending()) {
    return <InviteScreen />
  }

  if (session.status === 'anonymous') {
    switch (route) {
      case 'setup':
        return <SetupScreen />
      case 'login':
        return <LoginScreen />
      case 'recover':
        return <RecoverScreen />
      case 'invite':
        return <InviteScreen />
      case 'not-found':
        return <NotFoundScreen />
      default:
        return <LoadingStatus active />
    }
  }

  if (session.status !== 'authenticated') {
    return <LoadingStatus active />
  }

  const me = session.me

  if (me.scope === 'export_only') {
    return route === 'not-found' ? <NotFoundScreen /> : <ExportScreen me={me} />
  }

  switch (route) {
    case 'overview':
      return <OverviewScreen me={me} />
    case 'account':
      return <AccountScreen me={me} />
    case 'space':
      return <SpaceScreen me={me} deletion={deletion} />
    case 'member-remove':
      return (
        <RemoveMemberScreen
          me={me}
          membershipId={parseMemberRemovalId(currentPathname()) ?? ''}
          deletion={deletion}
        />
      )
    case 'transfer':
      return <TransferScreen me={me} />
    case 'space-delete':
      return <DeleteSpaceScreen deletion={deletion} />
    case 'not-found':
      return <NotFoundScreen />
    default:
      return <NotFoundScreen />
  }
}
