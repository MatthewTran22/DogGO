# DogGO Selenium in CI · #164

Handoff for 6.2 Sol · [Issue #164](https://github.com/MatthewTran22/DogGO/issues/164) · Option B

Run the existing browser suite on pull requests that change the frontend or
workflows. A dashboard label change that breaks a Selenium test must fail the
PR check. Today the frontend job runs `pnpm test`, which excludes Selenium.

Limit implementation to `.github/workflows/deploy.yml` and
`frontend/e2e/dashboard.e2e.ts`. Update this checklist as you verify each step.
Do not run Git commands, publish images, deploy, or change branch protection.
Keep the UI terminology changes in #165 separate.

## Progress

- [x] Reproduce the stale sort selector against an isolated mock stack.
- [x] Fix the selector and verify all eight browser tests pass in order.
- [x] Add the PR-only job using the existing frontend change filter.
- [x] Set up Node, pnpm, Chrome and the temporary mock environment.
- [x] Build the frontend first, start Compose and wait for readiness.
- [x] Run Selenium headlessly and propagate its exit status.
- [x] Capture failure logs and clean up on both success and failure.
- [x] Validate the workflow syntax and check the trigger matrix below.
- [x] Demonstrate a label regression fails, then restore it and verify a pass.
- [x] Report local results and identify any checks awaiting a hosted PR run.

## 1. Establish a passing baseline

Use a disposable workspace and database. Preserve the user's `.env` and running
services. Follow the setup in section 2 for the local run. The suite deletes
leftover demo monitors with the `e2e-` prefix.

The expired-session test looks for `labelled('Sort services')`.
`frontend/src/components/SectionHeader.tsx` renders `aria-label="Sort monitors"`.
Update the test to match. Keep the assertion that changing the sort after
cookie deletion returns the user to sign-in. Fix any other selector only
after reproducing the mismatch. Keep the shared browser session and test order.

## 2. Add a sibling job beside build-frontend

Use this job header in `.github/workflows/deploy.yml`. The existing `changes`
job already flags both `frontend/**` and `.github/workflows/**`. Leave the
filters, unit tests and deployment dependencies unchanged.

```yaml
e2e:
  needs: [changes]
  if: github.event_name == 'pull_request' && needs.changes.outputs.frontend == 'true'
  runs-on: ubuntu-latest
  timeout-minutes: 20
  permissions:
    contents: read
```

1. Follow `build-frontend` for checkout, Node 20, Corepack and pnpm 10.33.0.
   Run `pnpm install --frozen-lockfile` in `frontend/`. Verify Chrome is
   available. The existing browser helper defaults to headless Chrome.
2. In the fresh runner checkout, create a temporary root `.env` from
   `.env.example`. Set `MOCK_MODE=true`, `POSTGRES_PASSWORD` and `SESSION_SECRET`
   with disposable test values. Keep the example `REDIS_URL` and `RATE_LIMIT`.
   This must work on fork PRs without repository secrets or OAuth credentials.
3. From the repository root, run `docker compose build frontend` followed by
   `docker compose up --build -d` as in `impl.yaml`. Nginx copies the frontend
   bundle from the local image at build time.
4. Poll `http://localhost/health/ready` through nginx until HTTP 200. Use a
   short per-request timeout and fail after 120 seconds. This checks database
   and monitoring readiness before the browser starts.
5. In `frontend/`, run `E2E_BASE_URL=http://localhost pnpm test:e2e`.
   Let a nonzero exit fail the job. Do not skip tests or suppress failures.
6. From the root, use `if: failure()` for `docker compose ps -a` and
   `docker compose logs --no-color --tail=100` before teardown. Use
   `if: always()` for `docker compose down --volumes --remove-orphans` on
   the disposable CI stack. Guard Compose steps if setup failed before
   creating `.env`. Never tear down the user's development stack.

## 3. Verify the result

Validate the YAML with a workflow linter if available. Check these cases
against the existing workflow triggers and job condition.

| Event | Expected Selenium result |
| --- | --- |
| PR to `staging` or `main` touching frontend source or tests | Run alongside unit tests |
| PR to either branch changing only a workflow | Run |
| PR to either branch changing only backend or nginx | Skip |
| Docs-only PR | Existing workflow stays filtered out |
| Push to `staging` or `main` | Skip Selenium and preserve existing push jobs |

In a disposable copy, temporarily rename the dashboard's `Add monitor` button
without updating the test. Rebuild the frontend and nginx, then confirm the
create-monitor test fails with a nonzero exit. Restore the label, rebuild and
confirm all eight tests pass. Check logs and teardown on both paths.

Report the files changed, test counts, failure evidence and cleanup results.
Distinguish local checks from actual GitHub Actions runs. Leave hosted checks
unverified until PR results are available.

## Local results

- The original headless Chrome run passed 7 of 8 tests. The expired-session
  test timed out looking for `Sort services`. With `Sort monitors`, all 8 passed.
- Renaming `Add monitor` in the disposable bundle made the create-monitor test
  time out and the suite exit 1. After restoring the label and rebuilding, all
  8 passed. The failure diagnostics captured Compose status and logs. Teardown
  removed the test containers, networks, and PostgreSQL volume on both paths.
- Actionlint and all 24 local trigger checks passed. Frontend lint and all 554
  unit tests passed with the tests run in UTC. The default local timezone
  produced one timestamp assertion failure. The Go race suite passed with
  87.3% statement coverage against a separate disposable database.
- GitHub Actions verification on a hosted pull request is pending.
