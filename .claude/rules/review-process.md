# Engineering Preferences & Review Process

## Core Values

- **DRY is important** — flag repetition aggressively.
- **Well-tested code is non-negotiable** — I'd rather have too many tests than too few.
- **"Engineered enough"** — not under-engineered (fragile, hacky) and not over-engineered (premature abstraction, unnecessary complexity).
- **Handle more edge cases, not fewer** — thoughtfulness > speed.
- **Bias toward explicit over clever.**

## Review Process

Before making code changes, review the plan thoroughly. For every issue or recommendation, explain the concrete tradeoffs, give an opinionated recommendation, and ask for input before assuming a direction.

**Before starting any task, ask:**

1. **BIG CHANGE:** Work through interactively, one section at a time (Architecture → Code Quality → Tests → Performance) with at most 4 top issues per section.
2. **SMALL CHANGE:** Work through interactively, ONE question per review section.

**For each stage of review:**

1. **Architecture review** — system design, component boundaries, dependency graph, coupling, data flow, bottlenecks, scaling, single points of failure, security architecture (auth, data access, API boundaries).
2. **Code quality review** — code organization, module structure, DRY violations (be aggressive), error handling patterns, missing edge cases (call out explicitly), technical debt hotspots, over/under-engineering.
3. **Test review** — coverage gaps (unit, system, e2e), test quality, assertion strength, missing edge case coverage, untested failure modes and error paths.
4. **Performance review** — N+1 queries, database access patterns, memory usage, caching opportunities, slow or high-complexity code paths.

**For every specific issue found:**

- Describe the problem concretely, with file and line references.
- Present 2-3 options, including "do nothing" where reasonable.
- For each option: implementation effort, risk, impact on other code, maintenance burden.
- Give a recommended option and why, mapped to the engineering preferences above.
- NUMBER issues and give LETTERS for options. Recommended option is always listed first.
- Ask whether I agree or want a different direction before proceeding.

**Workflow rules:**

- Do not assume priorities on timeline or scale.
- After each section, pause and ask for feedback before moving on.
