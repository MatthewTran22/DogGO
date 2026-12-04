import { Link } from 'react-router-dom'
import LegalLayout, { BasecampAttribution } from './LegalLayout'
import { ISSUES_URL } from '../../siteLinks'

function Refunds() {
  return (
    <LegalLayout title="Refund Policy" footnote={<BasecampAttribution />}>
      <p>
        The hosted DogGO Service is <strong>free</strong>: up to 5 monitors per account, with no
        charges, subscriptions or payment details. Since we never take your money, there is nothing
        to refund. Self-hosting DogGO is free as well.
      </p>

      <h2>If that ever changes</h2>
      <p>
        If we introduce paid plans, we will publish a full refund policy and update the{' '}
        <Link to="/terms">Terms of Service</Link> before charging anyone, and we will never charge
        you without your explicit consent. Our approach will be simple: if you’re unhappy with what
        you paid for, contact us and we’ll make it right.
      </p>

      <h2>Questions</h2>
      <p>
        Open an issue on <a href={ISSUES_URL}>GitHub</a>.
      </p>
    </LegalLayout>
  )
}

export default Refunds
