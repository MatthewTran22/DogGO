import { describe, expect, it } from 'vitest'
import { PAGES, SITE_URL, buildPage, buildSitemap, renderPage, type PrerenderedPage } from '@/entry-server'

const TEMPLATE = `<!doctype html>
<html lang="en">
  <head>
    <title>DogGO</title>
    <meta name="description" content="default" />
    <meta property="og:title" content="default" />
    <meta property="og:description" content="default" />
  </head>
  <body>
    <div id="root"></div>
  </body>
</html>`

const page: PrerenderedPage = { path: '/docs', file: 'docs.html', title: 'Docs · DogGO', description: 'How to use DogGO' }

describe('prerendering', () => {
  // Each public page renders real content (its h1), lazy routes included.
  it.each([
    ['/', 'Know when your services stop running.'],
    ['/docs', 'Documentation'],
    ['/terms', 'Terms of Service'],
    ['/privacy', 'Privacy Policy'],
    ['/refunds', 'Refund Policy'],
    ['/accessibility', 'Accessibility'],
  ])('renders %s with its content', async (path, h1) => {
    const html = await renderPage(path)
    expect(html).toMatch(new RegExp(`<h1[^>]*>${h1.replace('.', '\\.')}</h1>`))
  })

  it('prerenders exactly those pages, each to its own file', () => {
    expect(PAGES.map((p) => p.path)).toEqual(['/', '/docs', '/terms', '/privacy', '/refunds', '/accessibility'])
    expect(new Set(PAGES.map((p) => p.file)).size).toBe(PAGES.length)
    expect(PAGES.map((p) => p.file)).not.toContain('index.html') // the SPA fallback shell stays empty
  })

  it('injects the HTML and the page metadata into the shell', () => {
    const html = buildPage(TEMPLATE, '<h1>Docs</h1>', page)
    expect(html).toContain('<div id="root"><h1>Docs</h1></div>')
    expect(html).toContain('<title>Docs · DogGO</title>')
    expect(html).toContain('<meta name="description" content="How to use DogGO" />')
    expect(html).toContain('<meta property="og:title" content="Docs · DogGO" />')
    expect(html).toContain('<meta property="og:description" content="How to use DogGO" />')
    expect(html).toContain(`<link rel="canonical" href="${SITE_URL}/docs" />`)
    expect(html).toContain(`<meta property="og:url" content="${SITE_URL}/docs" />`)
  })

  it('escapes metadata', () => {
    const html = buildPage(TEMPLATE, '<p>x</p>', { ...page, title: 'A & <B>', description: 'say "hi"' })
    expect(html).toContain('<title>A &amp; &lt;B></title>')
    expect(html).toContain('content="say &quot;hi&quot;"')
  })

  it('inserts text literally, even when it contains $ replacement patterns', () => {
    const html = buildPage(TEMPLATE, '<p>costs $5 ($&amp; $1 $$)</p>', { ...page, title: 'Pay $& later' })
    expect(html).toContain('<div id="root"><p>costs $5 ($&amp; $1 $$)</p></div>')
    expect(html).toContain('<title>Pay $&amp; later</title>')
  })

  it('fails the build instead of shipping an empty or unmarked page', () => {
    expect(() => buildPage(TEMPLATE, '   ', page)).toThrow(/rendered no HTML/)
    expect(() => buildPage(TEMPLATE.replace('<div id="root"></div>', '<main></main>'), '<p>x</p>', page)).toThrow(/empty #root/)
    expect(() => buildPage(TEMPLATE.replace('<title>DogGO</title>', ''), '<p>x</p>', page)).toThrow(/<title>/)
  })

  it('lists every prerendered page in the sitemap', () => {
    const xml = buildSitemap()
    for (const p of PAGES) expect(xml).toContain(`<loc>${SITE_URL}${p.path}</loc>`)
    expect(xml.match(/<url>/g)).toHaveLength(PAGES.length)
  })
})
