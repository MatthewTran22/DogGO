// Writes prerendered HTML for the public pages into dist/ after `vite build`.
// Uses the SSR bundle of src/entry-server.tsx (built to dist-server/). nginx
// serves dist/<page>.html for those exact paths; every other route keeps the
// empty dist/index.html shell as the SPA fallback.
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const { PAGES, renderPage, buildPage, buildSitemap } = await import(path.join(root, 'dist-server/entry-server.js'))
const template = fs.readFileSync(path.join(root, 'dist/index.html'), 'utf8')

for (const page of PAGES) {
  const body = await renderPage(page.path)
  const html = buildPage(template, body, page)
  fs.writeFileSync(path.join(root, 'dist', page.file), html)
  console.log(`prerendered ${page.path.padEnd(15)} -> dist/${page.file} (${(Buffer.byteLength(html) / 1024).toFixed(1)} kB)`)
}

fs.writeFileSync(path.join(root, 'dist/sitemap.xml'), buildSitemap(PAGES))
console.log(`wrote dist/sitemap.xml (${PAGES.length} URLs)`)
