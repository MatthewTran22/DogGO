import { useEffect } from 'react'
import { preload } from 'react-dom'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import Logo from '../components/Logo'
import { AlertMockup, DashboardMockup, EventLogMockup } from '../components/landing/Mockups'
import WorkflowDiagram from '../components/landing/WorkflowDiagram'
import { useMe } from '../api/hooks/useSession'
import { useOAuthReturn } from '../api/hooks/useOAuthReturn'
import styles from './Landing.module.css'

import { GITHUB_URL, LEGAL_PAGES } from '../siteLinks'

export { GITHUB_URL }

const STEPS = [
  { title: 'Add a monitor', text: 'Name the job and say how often it runs, plus how long to wait before calling it late.' },
  { title: 'Ping it when the job finishes', text: 'Add one HTTP request to the end of the script. Any language, any scheduler.' },
  { title: 'Hear when a ping is late', text: 'DogGO alerts you by email, Discord or Slack, and again when the job recovers.' },
  { title: 'Share its status', text: 'Turn on a public page for any monitor and send the link to your team.' },
]

const FAQ = [
  {
    q: 'When does a job count as late?',
    a: 'When no ping arrives within its interval plus its grace period. The grace part is capped at one hour, so even a daily job is flagged within an hour of its missed deadline.',
  },
  {
    q: 'What if DogGO itself goes down?',
    a: 'The time we were unavailable is recorded as a monitoring gap, not as downtime for your jobs. Each affected monitor sends a single gap notice instead of a false down alert.',
  },
  {
    q: 'Do I need an SDK?',
    a: 'No. A heartbeat is a single POST request with your monitor’s key, so curl, wget or any HTTP client works.',
  },
  {
    q: 'Is it free?',
    a: 'The hosted service is free with up to 5 monitors per account. Self-hosted DogGO has no monitor limit.',
  },
  {
    q: 'Can a job report a problem without failing?',
    a: 'Yes. Send a short status and message with the heartbeat, like “degraded: 2 files skipped”. Only you see it, and it can alert you too.',
  },
]

const CURL = `curl -X POST https://doggo.ink/api/heartbeat \\
  -H "Authorization: Bearer $DOGGO_KEY"`

const HERO_POSTER = '/doggo-bell-poster.webp'

function Landing() {
  // The hero's first frame is the page's largest image; start fetching it now,
  // before the session check settles. Only this page asks for it.
  preload(HERO_POSTER, { as: 'image', fetchPriority: 'high' })
  const navigate = useNavigate()
  const me = useMe()
  const [params] = useSearchParams()

  // The backend's OAuth callbacks return to / with ?linked= or ?link_error=;
  // this hook handles them and forwards to the dashboard, as the sign-in page did.
  useOAuthReturn()

  useEffect(() => {
    if (params.has('linked') || params.has('link_error')) return
    if (me.data) navigate('/dashboard', { replace: true })
  }, [me.data, navigate, params])

  // Render the page straight away (it is also prerendered at build time, so the
  // first paint and hydration need the same output). Signed-in visitors are sent
  // to the dashboard by the effect above once the session check resolves.
  if (me.data) return null

  return (
    <div className={styles.page}>
      <header className={styles.nav}>
        <Link to="/" className={styles.navLogo}><Logo /></Link>
        <nav aria-label="Main" className={styles.navLinks}>
          <a href="#how-it-works">How it works</a>
          <a href="#features">Features</a>
          <a href="#faq">FAQ</a>
          <Link to="/docs">Docs</Link>
          <a href={GITHUB_URL}>GitHub</a>
        </nav>
        <div className={styles.navActions}>
          <Link to="/login" className={`${styles.button} ${styles.secondary} ${styles.small}`}>Sign in</Link>
          <Link to="/login" className={`${styles.button} ${styles.primary} ${styles.small}`}>Get started</Link>
        </div>
      </header>

      <main>
        <section className={styles.hero}>
          <div className={styles.heroText}>
            <h1>Know when your services stop running.</h1>
            <p className={styles.lede}>
              Backups, syncs and scheduled tasks rarely fail loudly. They just stop.
              DogGO waits for each job to check in, and tells you when one goes quiet.
            </p>
            <div className={styles.actions}>
              <Link to="/login" className={`${styles.button} ${styles.primary}`}>Get started</Link>
              <a href={GITHUB_URL} className={`${styles.button} ${styles.secondary}`}>Host it yourself</a>
            </div>
            <pre className={styles.code} aria-label="Example heartbeat request"><code>{CURL}</code></pre>
          </div>
          <div className={styles.heroArt}>
            {/* A short looping video (about 55 KB, against 2 MB as a GIF), drawn on the
                page background colour. Reduced-motion visitors see the still poster. */}
            <video
              className={styles.heroVideo}
              autoPlay
              muted
              loop
              playsInline
              poster={HERO_POSTER}
              width={940}
              height={512}
              aria-label="The DogGO gopher ringing an alarm bell with a mallet"
            >
              <source src="/doggo-bell.webm" type="video/webm" />
              <source src="/doggo-bell.mp4" type="video/mp4" />
            </video>
            <img
              className={styles.heroStill}
              src={HERO_POSTER}
              alt="The DogGO gopher ringing an alarm bell with a mallet"
              width={940}
              height={512}
            />
          </div>
        </section>

        <section id="how-it-works" className={styles.section} aria-labelledby="how-heading">
          <h2 id="how-heading">Set up in a minute</h2>
          <ol className={styles.steps}>
            {STEPS.map((step, i) => (
              <li key={step.title} className={styles.step}>
                <span className={styles.stepNumber}>{i + 1}</span>
                <h3>{step.title}</h3>
                <p>{step.text}</p>
              </li>
            ))}
          </ol>
        </section>

        <section id="features" className={styles.section} aria-labelledby="features-heading">
          <h2 id="features-heading" className={styles.visuallyHidden}>Features</h2>
          <div className={styles.feature}>
            <div className={styles.featureText}>
              <h3>Every job, one glance</h3>
              <p>
                Each monitor shows whether its job is checking in on time, when it last did,
                and how often it should. Down means a job missed its window; pending means it
                hasn’t pinged yet.
              </p>
            </div>
            <DashboardMockup />
          </div>
          <div className={`${styles.feature} ${styles.flip}`}>
            <div className={styles.featureText}>
              <h3>Alerts where you already are</h3>
              <p>
                Pick email, a Discord channel or a Slack channel per monitor. You hear once when a
                job goes down and once when it comes back, not a message every minute.
              </p>
            </div>
            <AlertMockup />
          </div>
          <div className={styles.feature}>
            <div className={styles.featureText}>
              <h3>A history you can share</h3>
              <p>
                Every monitor has a page with its event log. Make it public to give your team or
                users a status link; warnings your jobs report stay visible only to you.
              </p>
            </div>
            <EventLogMockup />
          </div>
        </section>

        <section className={styles.section} aria-labelledby="flow-heading">
          <h2 id="flow-heading">What happens to each ping</h2>
          <WorkflowDiagram />
        </section>

        <section className={styles.section} aria-labelledby="plans-heading">
          <h2 id="plans-heading">Hosted or on your own hardware</h2>
          <div className={styles.plans}>
            <div className={styles.plan}>
              <h3>Hosted</h3>
              <p className={styles.planLead}>Free, up to 5 monitors.</p>
              <p>Sign in with Google, GitHub or Discord and add your first monitor.</p>
              <Link to="/login" className={`${styles.button} ${styles.primary}`}>Get started</Link>
            </div>
            <div className={styles.plan}>
              <h3>Self-hosted</h3>
              <p className={styles.planLead}>Open source, no monitor limit.</p>
              <p>Run it on your own server or homelab with Docker Compose.</p>
              <a href={GITHUB_URL} className={`${styles.button} ${styles.secondary}`}>View on GitHub</a>
            </div>
          </div>
        </section>

        <section id="faq" className={styles.section} aria-labelledby="faq-heading">
          <h2 id="faq-heading">Questions</h2>
          <dl className={styles.faq}>
            {FAQ.map(item => (
              <div key={item.q} className={styles.faqItem}>
                <dt>{item.q}</dt>
                <dd>{item.a}</dd>
              </div>
            ))}
          </dl>
        </section>

        <section className={`${styles.section} ${styles.closing}`} aria-labelledby="closing-heading">
          <img className={styles.closingMascot} src="/doggo-mascot-400.webp" alt="" width={200} height={200} loading="lazy" />
          <div>
            <h2 id="closing-heading">Add your first monitor tonight.</h2>
            <p>Find out about the next silent failure before your users do.</p>
            <div className={styles.actions}>
              <Link to="/login" className={`${styles.button} ${styles.primary}`}>Get started</Link>
              <Link to="/docs" className={`${styles.button} ${styles.secondary}`}>Read the docs</Link>
            </div>
          </div>
        </section>
      </main>

      <footer className={styles.footer}>
        <Logo />
        <nav aria-label="Footer" className={styles.footerLinks}>
          <Link to="/docs">Docs</Link>
          <a href={GITHUB_URL}>GitHub</a>
          <Link to="/login">Sign in</Link>
          {LEGAL_PAGES.map((p) => (
            <Link key={p.path} to={p.path}>{p.title}</Link>
          ))}
        </nav>
        <p>© {new Date().getFullYear()} DogGO</p>
        {/* Required by the Go gopher's CC BY 4.0 license (the mascot is adapted from it). */}
        <p className={styles.credit}>
          Code under the <a href={`${GITHUB_URL}/blob/main/LICENSE`}>MIT License</a>. Mascot adapted from
          the <a href="https://go.dev/blog/gopher">Go gopher</a> by Renée French,{' '}
          <a href="https://creativecommons.org/licenses/by/4.0/">CC BY 4.0</a>.
        </p>
      </footer>
    </div>
  )
}

export default Landing
