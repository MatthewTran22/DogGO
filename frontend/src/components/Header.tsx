import { useId, useState } from 'react'
import { Link } from 'react-router-dom'
import Logo from './Logo'
import { DropdownMenu, MenuItem } from './DropdownMenu'
import type { SessionUser } from '../types'
import styles from './Header.module.css'
import { useConfig } from '../api/hooks/useSession'

type Props = {
  user?: SessionUser
  onOpenSettings?: () => void
  onSignOut?: () => void
}

function Header({ user, onOpenSettings, onSignOut }: Props) {
  const [menuOpen, setMenuOpen] = useState(false)
  const menuId = useId()
  const config = useConfig()

  return (
    <header className={styles.header}>
      <Link to="/dashboard" className={styles.brandLink}>
        <Logo />
      </Link>
      <Link to="/docs" className={styles.docsLink}>Docs</Link>
      {config.data?.mock_mode === 'true' ? (
        <span className={styles.demo}>Local demo: alerts go to the logs</span>
      ) : null}
      {user ? <div className={styles.pillWrapper}>
        <button
          type="button"
          className={styles.pill}
          aria-controls={menuId}
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen((v) => !v)}
        >
          <span className={styles.name}>{user.name}</span>
          {user.avatar_url ? (
            <img className={styles.avatar} src={user.avatar_url} alt="" />
          ) : null}
        </button>
        <DropdownMenu id={menuId} open={menuOpen} onClose={() => setMenuOpen(false)}>
          <MenuItem
            onClick={() => {
              setMenuOpen(false)
              onOpenSettings?.()
            }}
          >
            Settings
          </MenuItem>
          <MenuItem
            danger
            onClick={() => {
              setMenuOpen(false)
              onSignOut?.()
            }}
          >
            Sign out
          </MenuItem>
        </DropdownMenu>
      </div> : null}
    </header>
  )
}

export default Header
