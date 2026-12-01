import type { SessionSnapshot } from '../api/session'
import LoadingStatus from '../components/LoadingStatus'
import type { DeletionStateHandle } from '../hooks/useDeletionState'
import { isInviteResultPending } from '../inviteFlow'
import { currentPathname, parseMemberRemovalId, type RouteName } from '../router'
import { isSetupResultPending } from '../setupFlow'
import AccountScreen from './AccountScreen'
import DeleteSpaceScreen from './DeleteSpaceScreen'
import ExportScreen from './ExportScreen'
import InviteScreen from './InviteScreen'
import LoginScreen from './LoginScreen'
import NotFoundScreen from './NotFoundScreen'
import OverviewScreen from './OverviewScreen'
import RecoverScreen from './RecoverScreen'
import RemoveMemberScreen from './RemoveMemberScreen'
import SetupScreen from './SetupScreen'
import SpaceScreen from './SpaceScreen'
import TransferScreen from './TransferScreen'

interface ScreenOutletProps {
  route: RouteName
  session: SessionSnapshot
  deletion: DeletionStateHandle
}

/** Диспетчер экранов: маршрут и подтверждённое сервером состояние сессии. */
export default function ScreenOutlet({ route, session, deletion }: ScreenOutletProps) {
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
