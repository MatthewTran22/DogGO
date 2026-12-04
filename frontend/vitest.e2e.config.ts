import { defineConfig } from 'vitest/config'

// Selenium end-to-end suite. Kept apart from the unit tests (which run in
// jsdom): these drive a real Chrome against a running DogGO stack.
// See e2e/README.md for how to start the stack and run them.
export default defineConfig({
  test: {
    include: ['e2e/**/*.e2e.ts'],
    environment: 'node',
    // One browser session walks through the flows in order.
    fileParallelism: false,
    testTimeout: 60_000,
    hookTimeout: 120_000,
  },
})
