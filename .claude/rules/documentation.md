# Documentation Rules

## When to Update Docs

After any code change, check whether these files need updating:

| What changed | Update |
|---|---|
| Schema, API behavior, architecture decisions | `.claude/rules/architecture.md`, `docs/api-design.md` |
| New gotcha or lesson learned | `.claude/rules/gotchas.md` |
| Docker containers, ports, env vars | `.claude/rules/architecture.md` (CI/CD & Deployment section) |
| CI/CD workflow changes | `.claude/rules/architecture.md` (CI/CD & Deployment section) |
| New notification channel | `.claude/rules/architecture.md` (Multi-Channel Notifications section) |
| Build/test commands, verification steps, CI checks | `docs/development.md` (imported by `CLAUDE.md`) |
| Engineering preferences or review process | `.claude/rules/review-process.md` |

## Key Principles

- **Update rules files, not root CLAUDE.md** -- root CLAUDE.md should stay slim (~100 lines). Detailed information belongs in `.claude/rules/`.
- **Update workflows too** -- when changing Docker containers, env vars, or deployment, update BOTH `docker-compose.yml` (local) AND `.github/workflows/utilities.yml` (production). They must stay in sync.
- **Don't duplicate** -- if information exists in one rules file, don't repeat it in another. Cross-reference instead.
