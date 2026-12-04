/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { fileURLToPath } from 'node:url'

// https://vite.dev/config/ 
// Note Add: page redirect to the modal
export default defineConfig({
  plugins: [react()],
  // `@/x` = `src/x`. Tests live in tests/ (mirroring src/) and import app code
  // through this alias instead of long relative paths.
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  server: {
    proxy: {
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/auth': { target: 'http://localhost:8080', changeOrigin: true },
    },
  },
  test: {
    environment: 'jsdom',
    // HTTPS origin so __Host-prefixed cookies (which require Secure) are
    // accepted by jsdom and visible via document.cookie in tests.
    environmentOptions: { jsdom: { url: 'https://localhost/' } },
    include: ['tests/**/*.test.{ts,tsx}'],
    setupFiles: ['./tests/setup.ts'],
    css: true,
    // `pnpm test:coverage` fails if any of these drops below 80%.
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{ts,tsx}'],
      exclude: ['src/main.tsx', 'src/**/*.d.ts'],
      reporter: ['text', 'json-summary'],
      thresholds: { lines: 80, statements: 80, functions: 80, branches: 80 },
    },
  },
})
