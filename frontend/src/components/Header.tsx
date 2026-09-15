import { useState } from 'react'
import Logo from './Logo'
import { DropdownMenu, MenuItem } from './DropdownMenu'
import type { SessionUser } from '../types'
import styles from './Header.module.css'

type Props = {
  user: SessionUser
  onOpenSettings: () => void
  onSignOut: () => void
}

function Header({ user, onOpenSettings, onSignOut }: Props) {
  const [menuOpen, setMenuOpen] = useState(false)

  return (
    <header className={styles.header}>
      <Logo />
      <div className={styles.pillWrapper}>
        <button
          type="button"
          className={styles.pill}
          onClick={() => setMenuOpen((v) => !v)}
        >
          <span className={styles.name}>{user.name}</span>
          {user.avatar_url ? (
            <img className={styles.avatar} src={user.avatar_url} alt="" />
          ) : null}
        </button>
        <DropdownMenu open={menuOpen} onClose={() => setMenuOpen(false)}>
          <MenuItem
            onClick={() => {
              setMenuOpen(false)
              onOpenSettings()
            }}
          >
            Settings
          </MenuItem>
          <MenuItem
            danger
            onClick={() => {
              setMenuOpen(false)
              onSignOut()
            }}
          >
            Sign out
          </MenuItem>
        </DropdownMenu>
      </div>
    </header>
  )
}

export default Header
