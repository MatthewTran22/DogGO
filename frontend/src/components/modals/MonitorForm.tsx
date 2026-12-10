import { ModalActions } from '../Modal'
import Button from '../Button'
import ProviderIcon from '../ProviderIcon'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import DiscordPicker from './DiscordPicker'
import SlackPicker from './SlackPicker'
import { MAX_GRACE_PERIOD } from './intervalUtils'
import type { MonitorFormState } from './useMonitorForm'
import type { ServerRequest } from '../../types'
import pickerStyles from './ChannelPicker.module.css'

type Props = {
  form: MonitorFormState
  // Prefix for the field and checkbox ids (`srv` in Add, `edit` in Edit).
  idPrefix: string
  namePlaceholder?: string
  // The shell's mutation: its state drives the buttons and error text.
  isPending: boolean
  error: unknown
  // Shown for a mutation error that isn't an ApiError.
  errorFallback: string
  submitLabel: string
  pendingLabel: string
  // False when there is nothing to submit (Edit without a Monitor).
  canSubmit?: boolean
  // Called with a validated body; the shell sends it.
  onSubmit: (body: ServerRequest) => void
  onCancel: () => void
}

// MonitorForm renders the Add/Edit Monitor form fields, channel pickers,
// error and Cancel/submit buttons for state from useMonitorForm.
function MonitorForm({
  form,
  idPrefix,
  namePlaceholder,
  isPending,
  error,
  errorFallback,
  submitLabel,
  pendingLabel,
  canSubmit = true,
  onSubmit,
  onCancel,
}: Props) {
  function handleSubmit() {
    if (!canSubmit) return
    const body = form.requestBody()
    if (body) onSubmit(body)
  }

  return (
    <>
      <Field label="Service Name" htmlFor={`${idPrefix}-name`}>
        <TextInput
          id={`${idPrefix}-name`}
          placeholder={namePlaceholder}
          value={form.name}
          onChange={(e) => form.setName(e.target.value)}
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
          value={form.interval}
          onChange={() => {}}
          {...form.intervalMask}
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
          max={MAX_GRACE_PERIOD}
          value={form.grace}
          onChange={(e) => form.setGrace(e.target.value)}
          required
        />
      </Field>
      <Field label=" ">
        <ChannelCheckboxes
          value={form.channels}
          onChange={form.setChannels}
          idPrefix={idPrefix}
          available={form.available}
        />
        {form.showConnectGoogle ? (
          <div className={pickerStyles.picker}>
            <div className={pickerStyles.hint}>
              Connect your Google account to send email alerts.
            </div>
            <a
              className={pickerStyles.connect}
              href="/auth/google?return_to=monitors"
              onClick={form.stashForGoogle}
            >
              <ProviderIcon
                provider="google"
                className={pickerStyles.connectIcon}
              />
              Connect Google
            </a>
          </div>
        ) : null}
        {form.channels.discord ? (
          <DiscordPicker
            channelId={form.discordChannelId}
            onChange={form.setDiscordChannelId}
            pendingMonitorName={form.name}
            pendingMonitorEditId={form.editId}
          />
        ) : null}
        {form.channels.slack ? (
          <SlackPicker
            workspaceId={form.slackWorkspaceId}
            channelId={form.slackChannelId}
            onChange={form.setSlackTarget}
            pendingMonitorName={form.name}
            pendingMonitorEditId={form.editId}
          />
        ) : null}
      </Field>
      <FormError message={form.errorText(error, errorFallback)} />
      <ModalActions>
        <Button variant="ghost" onClick={onCancel} disabled={isPending}>
          Cancel
        </Button>
        <Button
          variant="primary"
          onClick={handleSubmit}
          disabled={isPending || !canSubmit || !form.loaded}
        >
          {isPending ? pendingLabel : submitLabel}
        </Button>
      </ModalActions>
    </>
  )
}

export default MonitorForm
