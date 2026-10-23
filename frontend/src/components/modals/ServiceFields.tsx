import { useEffect } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Field, TextInput } from '../Field'
import ProviderIcon from '../ProviderIcon'
import ChannelCheckboxes from './ChannelCheckboxes'
import DiscordPicker from './DiscordPicker'
import SlackPicker from './SlackPicker'
import { useProviders } from '../../api/hooks/useProviders'
import { setPendingMonitor } from '../../api/hooks/useOAuthReturn'
import { queryKeys } from '../../api/queryKeys'
import { useIntervalMask } from './intervalUtils'
import type { ServiceForm } from './serviceForm'
import pickerStyles from './ChannelPicker.module.css'

type Props = {
  value: ServiceForm
  onChange: (value: ServiceForm) => void
  idPrefix: string
  namePlaceholder?: string
  editId?: string | null
}

export default function ServiceFields({
  value, onChange, idPrefix, namePlaceholder, editId,
}: Props) {
  const providers = useProviders()
  const googleLinked = providers.data?.some((p) => p.provider === 'google') ?? false
  const qc = useQueryClient()
  const intervalMask = useIntervalMask(value.interval, (interval) =>
    onChange({ ...value, interval }),
  )

  // Refresh picker state when a form opens, including after OAuth linking.
  useEffect(() => {
    qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
    qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
  }, [qc])

  function handleConnectGoogle() {
    if (editId === null) return
    setPendingMonitor({
      add: !editId,
      editId: editId ?? null,
      name: value.name,
      channel: 'google',
    })
  }

  return (
    <>
      <Field label="Service Name" htmlFor={`${idPrefix}-name`}>
        <TextInput
          id={`${idPrefix}-name`}
          placeholder={namePlaceholder}
          value={value.name}
          onChange={(e) => onChange({ ...value, name: e.target.value })}
          required
        />
      </Field>
      <Field
        label="Heartbeat Interval"
        htmlFor={`${idPrefix}-interval`}
        hint="Format: HH:MM:SS (minimum 10s)"
      >
        <TextInput
          id={`${idPrefix}-interval`}
          value={value.interval}
          onChange={() => {}}
          {...intervalMask}
          required
        />
      </Field>
      <Field
        label="Grace Period (missed intervals)"
        htmlFor={`${idPrefix}-grace`}
        hint="Number of missed heartbeats before alerting"
      >
        <TextInput
          id={`${idPrefix}-grace`}
          type="number"
          min={1}
          value={value.grace}
          onChange={(e) => onChange({ ...value, grace: e.target.value })}
          required
        />
      </Field>
      <Field label=" ">
        <ChannelCheckboxes
          value={value.channels}
          onChange={(channels) => onChange({ ...value, channels })}
          idPrefix={idPrefix}
        />
        {value.channels.email && !googleLinked ? (
          <div className={pickerStyles.picker}>
            <div className={pickerStyles.hint}>
              Connect your Google account to send email alerts.
            </div>
            <a
              className={pickerStyles.connect}
              href="/auth/google?return_to=monitors"
              onClick={handleConnectGoogle}
            >
              <ProviderIcon
                provider="google"
                className={pickerStyles.connectIcon}
              />
              Connect Google
            </a>
          </div>
        ) : null}
        {value.channels.discord ? (
          <DiscordPicker
            channelId={value.discordChannelId}
            onChange={(discordChannelId) =>
              onChange({ ...value, discordChannelId })
            }
            pendingMonitorName={value.name}
            pendingMonitorEditId={editId ?? undefined}
          />
        ) : null}
        {value.channels.slack ? (
          <SlackPicker
            workspaceId={value.slackWorkspaceId}
            channelId={value.slackChannelId}
            onChange={({ workspaceId, channelId }) => {
              onChange({
                ...value,
                slackWorkspaceId: workspaceId,
                slackChannelId: channelId,
              })
            }}
            pendingMonitorName={value.name}
            pendingMonitorEditId={editId ?? undefined}
          />
        ) : null}
      </Field>
    </>
  )
}
