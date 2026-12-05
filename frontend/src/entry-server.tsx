// Build-time prerendering of the public pages (scripts/prerender.mjs runs this
// after `vite build`). Each page is rendered with the same AppRoutes tree the
// browser hydrates, so crawlers and link previews get real HTML, and visitors
// see content before any JavaScript runs.
import { StrictMode } from 'react'
import { prerender } from 'react-dom/static'
import { StaticRouter } from 'react-router-dom'
import { QueryClientProvider } from '@tanstack/react-query'
import { AppRoutes } from './App'
import { createQueryClient } from './queryClient'

// Canonical origin for prerendered pages. Staging serves the same files, so its
// pages point search engines at production instead of competing with it.
export const SITE_URL = 'https://doggo.ink'

export type PrerenderedPage = {
  path: string
  // Output file in dist/, served by nginx for exactly this path.
  file: string
  title: string
  description: string
}

export const PAGES: PrerenderedPage[] = [
  {
    path: '/',
    file: 'home.html',
    title: 'DogGO: know when your services stop running',
    description:
      'DogGO tells you when your cron jobs and background tasks stop running. Add one HTTP ping to each job and get alerted by email, Discord or Slack when one goes quiet.',
  },
  {
    path: '/docs',
    file: 'docs.html',
    title: 'Documentation · DogGO',
    description:
      'Set up your first DogGO monitor, send heartbeats from cURL, cron, Python, Node.js, Go or Java, and handle errors and retries.',
  },
  {
    path: '/terms',
    file: 'terms.html',
    title: 'Terms of Service · DogGO',
    description: 'The terms for using DogGO, the free heartbeat monitoring service at doggo.ink.',
  },
  {
    path: '/privacy',
    file: 'privacy.html',
    title: 'Privacy Policy · DogGO',
    description: 'What DogGO collects, why, who processes it, and how to delete your data. No ads, no tracking.',
  },
  {
    path: '/refunds',
    file: 'refunds.html',
    title: 'Refund Policy · DogGO',
    description: 'DogGO is free, so there is nothing to refund. What happens if paid plans are ever introduced.',
  },
  {
    path: '/accessibility',
    file: 'accessibility.html',
    title: 'Accessibility · DogGO',
    description: 'DogGO’s accessibility statement: our WCAG 2.1 AA target, what we do, known limitations and how to give feedback.',
  },
]

// Renders one route to HTML, waiting for lazily loaded pages to finish.
export async function renderPage(path: string): Promise<string> {
  const queryClient = createQueryClient()
  try {
    return await renderWith(queryClient, path)
  } finally {
    // Clearing cancels the cache's garbage-collection timers, which would
    // otherwise keep the build process alive for gcTime (5 minutes).
    queryClient.clear()
  }
}

async function renderWith(queryClient: ReturnType<typeof createQueryClient>, path: string): Promise<string> {
  const { prelude } = await prerender(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <StaticRouter location={path}>
          <AppRoutes />
        </StaticRouter>
      </QueryClientProvider>
    </StrictMode>,
  )
  return new Response(prelude).text()
}

function escapeAttr(value: string) {
  return value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;')
}

function escapeText(value: string) {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;')
}

// Replaces exactly one occurrence, failing the build if the template changed
// shape, instead of silently shipping a page without its content or metadata.
function replaceOnce(html: string, pattern: RegExp, replacement: string, what: string) {
  const matches = html.match(new RegExp(pattern.source, pattern.flags.includes('g') ? pattern.flags : pattern.flags + 'g'))
  if (!matches || matches.length !== 1) {
    throw new Error(`prerender: expected exactly one ${what} in index.html, found ${matches?.length ?? 0}`)
  }
  return html.replace(pattern, replacement)
}

// Injects a rendered page into the built index.html shell: content inside
// #root, plus the page's own title, description, canonical URL and og:url.
export function buildPage(template: string, body: string, page: PrerenderedPage): string {
  if (!body.trim()) throw new Error(`prerender: ${page.path} rendered no HTML`)
  const url = pageUrl(page)
  let html = template
  html = replaceOnce(html, /<div id="root"><\/div>/, `<div id="root">${body}</div>`, 'empty #root')
  html = replaceOnce(html, /<title>[^<]*<\/title>/, `<title>${escapeText(page.title)}</title>`, '<title>')
  html = replaceOnce(
    html,
    /<meta name="description" content="[^"]*" \/>/,
    `<meta name="description" content="${escapeAttr(page.description)}" />`,
    'meta description',
  )
  html = replaceOnce(
    html,
    /<meta property="og:title" content="[^"]*" \/>/,
    `<meta property="og:title" content="${escapeAttr(page.title)}" />`,
    'og:title',
  )
  html = replaceOnce(
    html,
    /<meta property="og:description" content="[^"]*" \/>/,
    `<meta property="og:description" content="${escapeAttr(page.description)}" />`,
    'og:description',
  )
  html = replaceOnce(
    html,
    /<\/head>/,
    `  <link rel="canonical" href="${url}" />\n    <meta property="og:url" content="${url}" />\n  </head>`,
    '</head>',
  )
  return html
}

export function pageUrl(page: PrerenderedPage): string {
  return SITE_URL + page.path
}

// sitemap.xml generated from the same list, so the two can't drift apart.
export function buildSitemap(pages: PrerenderedPage[] = PAGES): string {
  const urls = pages.map((p) => `  <url><loc>${pageUrl(p)}</loc></url>`).join('\n')
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${urls}\n</urlset>\n`
}
