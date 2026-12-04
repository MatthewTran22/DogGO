# End-to-end tests (Selenium)

These drive a real Chrome through the app against a running DogGO stack in
mock mode: demo sign-in, adding a monitor, search, a real heartbeat, the
monitor page, Settings, deleting, and an expired session.

They are separate from the unit tests (`pnpm test` does not run them).

## Run them

1. Start the stack in mock mode from the repository root. Your `.env` needs
   `MOCK_MODE=true` (see the mock-mode notes in `impl.yaml`):

   ```bash
   docker compose up --build -d
   ```

2. From `frontend/`, point the tests at it and run:

   ```bash
   E2E_BASE_URL=http://localhost pnpm test:e2e
   ```

`E2E_BASE_URL` is required. Set `E2E_HEADED=1` to watch the browser.
Chrome must be installed; Selenium downloads a matching driver on first run.

The demo account is shared and has a 5-monitor limit. The suite names its
monitors `e2e-<timestamp>`, deletes them at the end, and removes any left over
from an interrupted run before it starts.
