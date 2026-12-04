import { Link } from 'react-router-dom'
import LegalLayout, { BasecampAttribution } from './LegalLayout'
import { PRIVACY_EMAIL } from '../../siteLinks'

const email = <a href={`mailto:${PRIVACY_EMAIL}`}>{PRIVACY_EMAIL}</a>

function Privacy() {
  return (
    <LegalLayout title="Privacy Policy" footnote={<BasecampAttribution />}>
      <p>
        This policy explains what the DogGO team and contributors (“we”) collect when you use DogGO
        at doggo.ink, why, and what you can do about it. It covers the hosted Service only; if you
        run DogGO yourself, you are responsible for your own instance.
      </p>
      <p>
        The short version: we collect only what we need to run your monitors and send your alerts.
        We don’t show ads, don’t use analytics or tracking tools, and don’t sell or share your
        personal information.
      </p>

      <h2>What we collect and why</h2>

      <h3>Your identity</h3>
      <p>
        When you sign in with Google, GitHub or Discord, we receive your name, email address,
        profile picture link and your account ID with that provider. We ask only for the minimum:
        Google’s <code>email</code> and <code>profile</code>, GitHub’s <code>user:email</code>, and
        Discord’s <code>identify</code>, <code>email</code> and <code>guilds</code>. The last lets
        you pick a server and channel for Discord alerts. We use this to create your account and
        show who is signed in.
      </p>

      <h3>Sign-in and integration tokens</h3>
      <p>
        We store the access tokens from your sign-in providers, and the bot token of any Slack
        workspace you connect, <strong>encrypted</strong>. We use them only to list your Discord
        servers and channels, deliver your Slack alerts, and revoke access when you disconnect a
        provider.
      </p>

      <h3>Your monitors</h3>
      <p>
        Monitor names, intervals, alert settings and the Discord or Slack channels you choose; each
        monitor’s API key (used to accept its heartbeats); the time of each heartbeat; the history
        of status changes; and any status or message your jobs send with a heartbeat. We use this to
        detect missed check-ins, show your dashboard and send your alerts.
      </p>

      <h3>Requests to our servers</h3>
      <p>
        Like most websites, our servers log basic request information such as IP address, time,
        requested page and browser type, to keep the Service running and secure. To enforce rate
        limits, we keep a one-way hash of a monitor’s API key (never the key itself) for 60 seconds.
      </p>

      <h3>Cookies</h3>
      <p>
        We use only cookies that are needed for the Service to work: a sign-in session cookie (lasts
        7 days), a security cookie that protects against cross-site request forgery, and a
        short-lived cookie used during sign-in. No advertising, analytics or tracking cookies.
      </p>

      <h2>Who processes your data</h2>
      <p>We rely on these providers, only to run the features you use:</p>
      <ul>
        <li><strong>Oracle Cloud Infrastructure</strong>: hosts our servers and database.</li>
        <li><strong>Google (Gmail)</strong>: sends alert emails.</li>
        <li><strong>Google, GitHub and Discord</strong>: sign-in, when you choose that provider.</li>
        <li><strong>Discord and Slack</strong>: deliver alerts to the channels you set up.</li>
      </ul>
      <p>
        We disclose information to others only when required by law, for example a valid court
        order, or when needed to protect the Service or its users from abuse.
      </p>
      <p>
        If you make a monitor page public, anyone with its link can see the monitor’s name, status
        and outage history. Messages your jobs report, your settings and your API keys are never
        shown to other people.
      </p>

      <h2>Your rights</h2>
      <ul>
        <li><strong>See and correct:</strong> your profile and monitors are in your dashboard; edit them in Settings.</li>
        <li><strong>Delete:</strong> delete your account in Settings, or ask us to.</li>
        <li><strong>Get a copy or ask a question:</strong> email {email}.</li>
      </ul>
      <p>
        <strong>California residents</strong> have the right to know what personal information we
        collect and how we use it, to correct it, to delete it, and to opt out of its sale or
        sharing. We don’t sell or share personal information, so there is nothing to opt out of. We
        won’t treat you differently for using these rights. Send requests to {email}.
      </p>

      <h2>What happens when you delete your account</h2>
      <p>
        Deleting your account removes your profile, linked sign-in providers and their tokens, your
        monitors with their heartbeat and status history, pending alerts, and connected Slack
        workspaces. Records of alerts already delivered (which monitor, the alert type, when, whether
        delivery succeeded and any message your job reported) are kept separately for operational
        troubleshooting and are not linked to your account. Email {email} if you want them deleted
        too.
      </p>

      <h2>How we protect your data</h2>
      <p>
        All traffic uses HTTPS. Tokens are encrypted at rest. Sign-in cookies can’t be read by page
        scripts and are only sent over HTTPS, and requests that change data are protected against
        cross-site request forgery. No system is perfectly secure, but we work to keep yours safe.
      </p>

      <h2>Data retention</h2>
      <p>
        We keep your account data while your account exists. Server logs are kept only as long as
        needed to operate and secure the Service.
      </p>

      <h2>Children</h2>
      <p>
        DogGO is not for children under 13, and we don’t knowingly collect their information. If you
        believe a child under 13 has signed up, email {email} and we’ll delete the account.
      </p>

      <h2>Changes and questions</h2>
      <p>
        We may update this policy; the date at the top shows the latest version, and we’ll note
        significant changes on the site. Questions or requests: {email}. See also our{' '}
        <Link to="/terms">Terms of Service</Link>.
      </p>
    </LegalLayout>
  )
}

export default Privacy
