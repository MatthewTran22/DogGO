import { useEffect, useMemo, useState } from 'react'
import ProviderIcon from '../ProviderIcon'
import { useDiscordChannels } from '../../api/hooks/useDiscord'
import { useConfig } from '../../api/hooks/useSession'
import { ApiError } from '../../api/client'
import { setPendingMonitor } from '../../api/hooks/useOAuthReturn'
import styles from './ChannelPicker.module.css'

type Props = {
  channelId: string | null
  onChange: (channelId: string | null) => void
  pendingMonitorName: string
  pendingMonitorEditId?: string
}

// Renders the Discord guild + channel pickers below the Discord checkbox.
// Mirrors legacy app.js loadDiscordPicker / renderDiscordPicker / onGuildChange.
function DiscordPicker({
  channelId,
  onChange,
  pendingMonitorName,
  pendingMonitorEditId,
}: Props) {
  const query = useDiscordChannels(true)
  const config = useConfig()
  const guilds = useMemo(() => query.data ?? [], [query.data])

  const inviteUrl = config.data?.discord_client_id
    ? `https://discord.com/oauth2/authorize?client_id=${encodeURIComponent(
        config.data.discord_client_id,
      )}&permissions=2048&integration_type=0&scope=bot`
    : null

  const inviteButton = inviteUrl ? (
    <a
      className={styles.invite}
      href={inviteUrl}
      target="_blank"
      rel="noopener noreferrer"
    >
      <ProviderIcon provider="discord" className={styles.inviteIcon} />
      Add Bot to Server
    </a>
  ) : null

  // The selected guild is implied by the channelId once the user picks one,
  // but between "guild picked" and "channel picked" we need somewhere to
  // remember the guild. Initialize from the saved channelId so an already-
  // configured monitor opens with the correct guild pre-selected.
  const [guildId, setGuildId] = useState<string>('')

  useEffect(() => {
    if (!channelId || guilds.length === 0) return
    for (const gc of guilds) {
      if (gc.channels.some((c) => c.id === channelId)) {
        // eslint-disable-next-line react-hooks/set-state-in-effect
        setGuildId(gc.guild.id)
        return
      }
    }
  }, [channelId, guilds])

  function handleConnectClick() {
    setPendingMonitor({
      add: !pendingMonitorEditId,
      editId: pendingMonitorEditId ?? null,
      name: pendingMonitorName,
      channel: 'discord',
    })
  }

  const introHint = (
    <div className={styles.hint}>
      DMs you by default (requires Discord sign-in). To send to a channel
      instead, select a server and channel below.
    </div>
  )

  if (query.isLoading) {
    return (
      <div className={styles.picker}>
        {introHint}
        <div className={styles.hint}>Loading servers…</div>
      </div>
    )
  }

  // 403 → user hasn't linked Discord. Show the Connect Discord CTA.
  if (
    query.isError &&
    query.error instanceof ApiError &&
    query.error.status === 403
  ) {
    return (
      <div className={styles.picker}>
        {introHint}
        <div className={styles.hint}>
          Connect your Discord account to enable notifications.
        </div>
        <a
          className={styles.connect}
          href="/auth/discord?return_to=monitors"
          onClick={handleConnectClick}
        >
          <ProviderIcon provider="discord" className={styles.connectIcon} />
          Connect Discord
        </a>
      </div>
    )
  }

  if (query.isError) {
    return (
      <div className={styles.picker}>
        {introHint}
        <div className={styles.error}>Failed to load Discord servers.</div>
      </div>
    )
  }

  if (guilds.length === 0) {
    return (
      <div className={styles.picker}>
        {introHint}
        {inviteButton}
        <div className={styles.hint}>
          The bot is not in any servers yet. Add it to a server first, then
          re-open this dialog.
        </div>
      </div>
    )
  }

  const currentGuild = guilds.find((g) => g.guild.id === guildId)

  function handleGuildChange(nextGuildId: string) {
    setGuildId(nextGuildId)
    // Clear the channel selection — the previous channel belongs to the
    // previous guild. User must pick a channel from the new guild.
    onChange(null)
  }

  return (
    <div className={styles.picker}>
      {introHint}
      <select
        className={styles.select}
        value={guildId}
        onChange={(e) => handleGuildChange(e.target.value)}
      >
        <option value="">DM me (no channel)</option>
        {guilds.map((gc) => (
          <option key={gc.guild.id} value={gc.guild.id}>
            {gc.guild.name}
          </option>
        ))}
      </select>
      {currentGuild ? (
        <select
          className={styles.select}
          value={channelId ?? ''}
          onChange={(e) => onChange(e.target.value || null)}
        >
          <option value="">Select a channel</option>
          {currentGuild.channels.map((ch) => (
            <option key={ch.id} value={ch.id}>
              # {ch.name}
            </option>
          ))}
        </select>
      ) : null}
      {inviteButton}
    </div>
  )
}

export default DiscordPicker
