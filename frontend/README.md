# WatchEmGo Frontend

Independent frontend for WatchEmGo. Not yet wired up to the backend — the Go
server at `backend_go/` keeps serving its own static UI for now.

## Stack

Vite, React, TypeScript, React Router, TanStack Query, Vitest, ESLint, CSS
Modules. Managed with pnpm.

## Commands

```bash
pnpm install   # install dependencies
pnpm dev       # start dev server (http://localhost:5173)
pnpm build     # typecheck and produce production bundle in dist/
pnpm test      # run Vitest
pnpm lint      # run ESLint
```
