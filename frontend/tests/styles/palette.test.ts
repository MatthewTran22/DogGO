import { describe, expect, it } from 'vitest'

const sources = import.meta.glob<string>('/src/**/*.{css,ts,tsx}', { query: '?raw', import: 'default', eager: true })

describe('palette', () => {
  // An undefined custom property silently falls back to nothing, so a typo or
  // a deleted variable (the pre-#148 palette) would just render wrong.
  it('only uses CSS variables that are defined somewhere', () => {
    const text = Object.entries(sources)
    const defined = new Set(text.flatMap(([, s]) => [...s.matchAll(/(--[a-z0-9-]+)['"]?\s*:/g)].map((m) => m[1])))
    const undefinedUses = text.flatMap(([file, s]) =>
      [...s.matchAll(/var\((--[a-z0-9-]+)/g)].map((m) => m[1]).filter((v) => !defined.has(v)).map((v) => `${file}: ${v}`),
    )
    expect(Object.keys(sources).length).toBeGreaterThan(50)
    expect(undefinedUses).toEqual([])
  })
})
