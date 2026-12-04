/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// https://vite.dev/config/ 
// Note Add: page redirect to the modal
export default defineConfig({
  plugins: [react()],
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
    setupFiles: ['./src/test/setup.ts'],
    css: true,
    // `pnpm test:coverage` fails if any of these drops below 80%.
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{ts,tsx}'],
      exclude: ['src/**/*.test.{ts,tsx}', 'src/test/**', 'src/main.tsx', 'src/**/*.d.ts'],
      reporter: ['text', 'json-summary'],
      thresholds: { lines: 80, statements: 80, functions: 80, branches: 80 },
    },
  },
})
