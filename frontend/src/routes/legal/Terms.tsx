import { Link } from 'react-router-dom'
import LegalLayout, { BasecampAttribution } from './LegalLayout'
import { ISSUES_URL, PRIVACY_EMAIL } from '../../siteLinks'

function Terms() {
  return (
    <LegalLayout title="Terms of Service" footnote={<BasecampAttribution />}>
      <p>
        These terms govern your use of DogGO at doggo.ink (the “Service”), run by the DogGO team and
        contributors (“we”, “us”). By signing in, you agree to them. If you don’t agree, don’t use
        the Service.
      </p>

      <h2>Your account</h2>
      <ul>
        <li>You must be at least 13 years old to use the Service.</li>
        <li>
          You sign in with Google, GitHub or Discord. You are responsible for keeping that account
          secure, and for everything done through your DogGO account.
        </li>
        <li>
          You are responsible for what you put into the Service, such as monitor names and the
          status messages your jobs send.
        </li>
        <li>Keep your monitors’ API keys secret. Rotate a key from the dashboard if it leaks.</li>
      </ul>

      <h2>The hosted plan</h2>
      <p>
        The hosted Service is free, with up to 5 monitors per account. We don’t charge you and
        don’t collect payment details. See the <Link to="/refunds">Refund Policy</Link>. We may
        change these limits; if we ever introduce paid plans, we’ll give notice first and will
        never charge you without your consent. You can also run DogGO yourself under its open
        source license; these terms cover only the hosted Service.
      </p>

      <h2>Acceptable use</h2>
      <p>You agree not to:</p>
      <ul>
        <li>send heartbeats faster than the published rate limits, or otherwise overload the Service;</li>
        <li>try to access other users’ accounts, monitors or data, or bypass security controls;</li>
        <li>use alerts to send spam or to harass anyone;</li>
        <li>put unlawful content in monitor names or reported messages;</li>
        <li>use the Service for anything illegal.</li>
      </ul>

      <h2>Cancellation and termination</h2>
      <p>
        You can delete your account at any time from Settings. Deletion removes your data as
        described in the <Link to="/privacy">Privacy Policy</Link>. We may suspend or close
        accounts that break these terms, and may stop offering the hosted Service, with notice
        where practical.
      </p>

      <h2>Changes to the Service</h2>
      <p>
        We may change, add or remove features at any time. Where a change significantly affects
        how you use the Service, we’ll try to give notice in advance.
      </p>

      <h2>No guarantee of uptime or alerts</h2>
      <p>
        DogGO watches for missed check-ins and sends alerts, but the Service is provided “as is”,
        without warranties of any kind, and with no uptime or delivery guarantee. Alerts can be
        delayed or missed, for example during our own outages, problems with email, Discord or
        Slack, or network issues. Don’t rely on DogGO as your only safeguard for anything critical.
      </p>

      <h2>Your content</h2>
      <p>
        You own the data you put into DogGO. You give us permission to store and process it only
        as needed to run the Service, for example to show your dashboard and deliver your alerts.
        If you make a monitor page public, anyone with its link can see what that page shows.
      </p>

      <h2>Third-party services</h2>
      <p>
        Sign-in uses Google, GitHub or Discord, and alerts can go through email, Discord or Slack.
        Those services have their own terms, which also apply when you use them.
      </p>

      <h2>Limitation of liability</h2>
      <p>
        <strong>
          To the fullest extent permitted by law, we are not liable for any indirect, incidental,
          special, consequential or punitive damages, or for any loss of profits, data or goodwill,
          arising from your use of or inability to use the Service, including missed or delayed
          alerts. Our total liability for any claim relating to the Service is limited to the
          amount you paid us for it in the 12 months before the claim, which for the free Service
          is zero.
        </strong>
      </p>

      <h2>Governing law</h2>
      <p>
        These terms are governed by the laws of the State of California, without regard to its
        conflict-of-law rules. Any dispute will be handled in the state or federal courts located in
        California.
      </p>

      <h2>Changes to these terms</h2>
      <p>
        We may update these terms. The date at the top shows the latest version. If a change is
        significant, we’ll note it on the site. Continuing to use the Service after a change means
        you accept the updated terms.
      </p>

      <h2>Contact</h2>
      <p>
        Questions about these terms: open an issue on <a href={ISSUES_URL}>GitHub</a>. For anything
        involving your personal data, email <a href={`mailto:${PRIVACY_EMAIL}`}>{PRIVACY_EMAIL}</a>{' '}
        instead, since GitHub issues are public.
      </p>
    </LegalLayout>
  )
}

export default Terms
