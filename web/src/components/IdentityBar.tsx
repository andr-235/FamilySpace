import type { Me } from '../api/me.types'
import { formatRole } from '../format'
import { navigate } from '../router'
import Button from './Button'

interface IdentityBarProps {
  me: Me
  onLogout: () => void
  loggingOut: boolean
}

/**
 * Постоянная идентичность: слово FamilySpace, имя и роль, текстовое меню.
 * На узком экране переносится на две строки, в меню не прячется.
 */
export default function IdentityBar({ me, onLogout, loggingOut }: IdentityBarProps) {
  const role = me.membership === null ? 'режим экспорта' : formatRole(me.membership.role)

  return (
    <header className="identity-bar">
      <div className="identity-bar__inner">
        <span className="identity-bar__brand">FamilySpace</span>
        <div className="identity-bar__account">
          <span className="identity-bar__who">
            {me.account.displayName} · {role}
          </span>
          <nav className="identity-bar__menu" aria-label="Меню аккаунта">
            <a
              className="identity-bar__link"
              href="/account"
              onClick={(event) => {
                event.preventDefault()
                navigate('/account')
              }}
            >
              Аккаунт
            </a>
            <Button variant="text" onClick={onLogout} disabled={loggingOut}>
              Выйти
            </Button>
          </nav>
        </div>
      </div>
    </header>
  )
}
