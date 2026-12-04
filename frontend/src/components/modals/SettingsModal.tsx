import { useEffect, useState, useId } from 'react'
import Modal from '../Modal'
import Button from '../Button'
import { Field, FormError, TextInput } from '../Field'
import ProviderIcon from '../ProviderIcon'
import UnlinkConfirmModal from './UnlinkConfirmModal'
import { useUserProfile, useUpdateProfile, useDeleteAccount } from '../../api/hooks/useUser'
import { useProviders, useUnlinkProvider } from '../../api/hooks/useProviders'
import { ApiError } from '../../api/client'
import type { Provider } from '../../types'
import styles from './SettingsModal.module.css'

export type Tab = 'profile' | 'accounts' | 'delete'

type Props = {
  open: boolean
  onClose: () => void
  onSignedOut: () => void
  initialTab?: Tab
  linkError?: string | null
}

const PROVIDER_LABEL: Record<Provider, string> = {
  google: 'Google',
  github: 'GitHub',
  discord: 'Discord',
}

function SettingsModal({
  open,
  onClose,
  onSignedOut,
  initialTab,
  linkError,
}: Props) {
  const profileQuery = useUserProfile()
  const updateProfile = useUpdateProfile()
  const deleteAccount = useDeleteAccount()
  const providersQuery = useProviders()
  const unlinkProvider = useUnlinkProvider()

  const [tab, setTab] = useState<Tab>(initialTab ?? 'profile')
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const headingId = useId()
  const [deleteTyped, setDeleteTyped] = useState('')
  const [unlinkTarget, setUnlinkTarget] = useState<Provider | null>(null)

  // Hydrate local draft state from the query the first time data lands or
  // when the modal opens with a fresh fetch — but never on background polls
  // mid-edit (so the user's input isn't overwritten).
  useEffect(() => {
    if (open && profileQuery.data) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setName(profileQuery.data.name)
      setEmail(profileQuery.data.email)
    }
    // intentionally only depends on `open` and `profileQuery.data` — see
    // comment above
  }, [open, profileQuery.data])

  function handleSaveProfile() {
    updateProfile.mutate({ name, email })
  }

  function handleDeleteAccount() {
    deleteAccount.mutate(undefined, { onSuccess: onSignedOut })
  }

  function handleConfirmUnlink() {
    if (!unlinkTarget) return
    const target = unlinkTarget
    unlinkProvider.mutate(target, {
      onSuccess: () => setUnlinkTarget(null),
    })
  }

  function linkProvider(provider: Provider) {
    // eslint-disable-next-line react-hooks/immutability
    window.location.href = `/auth/${provider}`
  }

  const profileError =
    updateProfile.error instanceof ApiError
      ? updateProfile.error.message
      : updateProfile.error
        ? 'Failed to save profile.'
        : undefined

  const deleteError =
    deleteAccount.error instanceof ApiError
      ? deleteAccount.error.message
      : deleteAccount.error
        ? 'Failed to delete account.'
        : undefined

  const unlinkError =
    unlinkProvider.error instanceof ApiError
      ? unlinkProvider.error.message
      : unlinkProvider.error
        ? 'Failed to disconnect provider.'
        : undefined

  const accountsLinkError =
    linkError === 'provider_taken'
      ? 'That account is already linked to a different user.'
      : undefined

  // Confirm against the saved address, not the profile form's (possibly
  // unsaved) email field.
  const savedEmail = profileQuery.data?.email ?? ''
  const canDelete = deleteTyped === savedEmail && savedEmail !== ''
  const linkedProviders = providersQuery.data ?? []
  const linkedSet = new Set(linkedProviders.map((p) => p.provider))

  return (
    <Modal open={open} onClose={onClose} size="settings" flush labelledBy={headingId}>
      <div className={styles.header}>
        <h2 id={headingId} className={styles.title}>Settings</h2>
        <button
          type="button"
          className={styles.close}
          aria-label="Close"
          onClick={onClose}
        >
          ×
        </button>
      </div>
      <div className={styles.tabs}>
        <button
          type="button"
          className={`${styles.tabBtn} ${tab === 'profile' ? styles.tabActive : ''}`}
          onClick={() => setTab('profile')}
        >
          Profile
        </button>
        <button
          type="button"
          className={`${styles.tabBtn} ${tab === 'accounts' ? styles.tabActive : ''}`}
          onClick={() => setTab('accounts')}
        >
          Accounts
        </button>
      </div>
      <div className={styles.body}>
        {tab === 'profile' ? (
          <>
            <Field
              label="Display name"
              htmlFor="settings-name"
              className={styles.field}
            >
              <TextInput
                id="settings-name"
                placeholder="Your name"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field
              label="Email address"
              htmlFor="settings-email"
              hint="Alert notifications are sent to this address."
              className={styles.field}
            >
              <TextInput
                id="settings-email"
                type="email"
                placeholder="you@example.com"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
              />
            </Field>
            {updateProfile.isSuccess ? (
              <div className={styles.success}>Saved.</div>
            ) : null}
            <FormError message={profileError} />
            <div className={styles.actions}>
              <Button
                variant="primary"
                size="sm"
                onClick={handleSaveProfile}
                disabled={updateProfile.isPending || profileQuery.isLoading}
              >
                {updateProfile.isPending ? 'Saving…' : 'Save changes'}
              </Button>
            </div>
            <div className={styles.dangerZone}>
              <div className={styles.dangerBar}>
                <div>
                  <div className={styles.dangerLabel}>Delete account</div>
                  <div className={styles.dangerDesc}>
                    Permanently remove your account and all data.
                  </div>
                </div>
                <Button
                  variant="danger"
                  size="sm"
                  onClick={() => setTab('delete')}
                >
                  Delete…
                </Button>
              </div>
            </div>
          </>
        ) : null}
        {tab === 'accounts' ? (
          <>
            <FormError message={accountsLinkError} />
            {providersQuery.isLoading ? (
              <p>Loading…</p>
            ) : (
              <div className={styles.providerList}>
                {linkedProviders.map((p) => (
                  <div key={p.provider} className={styles.providerRow}>
                    <div className={styles.providerInfo}>
                      <ProviderIcon
                        provider={p.provider}
                        className={styles.providerIcon}
                      />
                      <span className={styles.providerName}>
                        {PROVIDER_LABEL[p.provider]}
                      </span>
                    </div>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={linkedProviders.length <= 1}
                      onClick={() => setUnlinkTarget(p.provider)}
                    >
                      Disconnect
                    </Button>
                  </div>
                ))}
              </div>
            )}
            <div className={styles.linkSection}>
              <div className={styles.linkLabel}>Link another account</div>
              <div className={styles.linkButtons}>
                {(['google', 'github', 'discord'] as const)
                  .filter((p) => !linkedSet.has(p))
                  .map((p) => (
                    <Button
                      key={p}
                      variant="secondary"
                      size="sm"
                      onClick={() => linkProvider(p)}
                    >
                      <span className={styles.linkButtonContent}>
                        <ProviderIcon
                          provider={p}
                          className={styles.providerIconSm}
                        />
                        {PROVIDER_LABEL[p]}
                      </span>
                    </Button>
                  ))}
              </div>
            </div>
          </>
        ) : null}
        {tab === 'delete' ? (
          <div className={styles.deleteCard}>
            <svg
              className={styles.deleteIcon}
              viewBox="0 0 24 24"
              fill="none"
              stroke="var(--accent-red)"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden
            >
              <circle cx="12" cy="12" r="10" />
              <line x1="12" y1="8" x2="12" y2="12" />
              <line x1="12" y1="16" x2="12.01" y2="16" />
            </svg>
            <h3 className={styles.deleteHeading}>Delete your account?</h3>
            <p className={styles.deleteDesc}>
              This will permanently delete your account, all monitors, and
              notification settings. This cannot be undone.
            </p>
            <Field
              label="Type your email to confirm"
              htmlFor="delete-account-input"
              className={styles.field}
            >
              <TextInput
                id="delete-account-input"
                autoComplete="off"
                placeholder={savedEmail}
                value={deleteTyped}
                onChange={(e) => setDeleteTyped(e.target.value)}
              />
            </Field>
            <FormError message={deleteError} />
            <div className={styles.deleteActions}>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setTab('profile')}
                disabled={deleteAccount.isPending}
              >
                Cancel
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={!canDelete || deleteAccount.isPending}
                onClick={handleDeleteAccount}
              >
                {deleteAccount.isPending ? 'Deleting…' : 'Delete'}
              </Button>
            </div>
          </div>
        ) : null}
      </div>
      <UnlinkConfirmModal
        open={unlinkTarget !== null}
        onClose={() => setUnlinkTarget(null)}
        provider={unlinkTarget}
        onConfirm={handleConfirmUnlink}
        isPending={unlinkProvider.isPending}
        errorMessage={unlinkError}
      />
    </Modal>
  )
}

export default SettingsModal
