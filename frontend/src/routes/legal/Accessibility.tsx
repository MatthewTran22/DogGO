import LegalLayout from './LegalLayout'
import { ISSUES_URL, PRIVACY_EMAIL } from '../../siteLinks'
import styles from './Legal.module.css'

// Structure follows the W3C WAI accessibility statement template:
// https://www.w3.org/WAI/planning/statements/
function Accessibility() {
  return (
    <LegalLayout
      title="Accessibility"
      footnote={
        <p className={styles.attribution}>
          Structure based on the{' '}
          <a href="https://www.w3.org/WAI/planning/statements/">W3C WAI accessibility statement template</a>.
        </p>
      }
    >
      <p>
        We want DogGO to be usable by everyone, including people who use screen readers, keyboard
        navigation, zoom or other assistive technology.
      </p>

      <h2>Conformance status</h2>
      <p>
        Our target is the{' '}
        <a href="https://www.w3.org/TR/WCAG21/">Web Content Accessibility Guidelines (WCAG) 2.1</a>{' '}
        at level AA. DogGO is <strong>partially conformant</strong>: most of it meets the standard,
        with the known limitations below. This is our own assessment; there has been no external
        audit.
      </p>

      <h2>What we do</h2>
      <ul>
        <li>Semantic HTML, with headings, landmarks and labelled form controls, buttons and links.</li>
        <li>Dialogs are announced as dialogs and named by their title.</li>
        <li>Everything can be used with a keyboard, with a visible focus outline.</li>
        <li>Animations stop when your system asks for reduced motion.</li>
        <li>Status is never shown by color alone; badges and messages say it in words too.</li>
        <li>
          Accessibility checks in our tests (elements are found by their accessible role and name),
          and automated Lighthouse audits.
        </li>
      </ul>

      <h2>Known limitations</h2>
      <ul>
        <li>
          Menus (account and monitor actions) open and close with Enter or Space and are reached
          with Tab, but don’t support arrow-key navigation between items.
        </li>
        <li>
          Sign-in pages from Google, GitHub and Discord, and alerts delivered in Discord, Slack or
          email, are run by those services and outside our control.
        </li>
      </ul>

      <h2>Compatibility</h2>
      <p>
        DogGO is designed for current versions of Chrome, Firefox, Safari and Edge, with screen
        readers such as VoiceOver and NVDA. It needs JavaScript to run.
      </p>

      <h2>Feedback</h2>
      <p>
        If something is hard to use, please tell us: open an issue on{' '}
        <a href={ISSUES_URL}>GitHub</a>, or email{' '}
        <a href={`mailto:${PRIVACY_EMAIL}`}>{PRIVACY_EMAIL}</a> if you’d rather not post publicly.
        We aim to reply within a week.
      </p>
    </LegalLayout>
  )
}

export default Accessibility
