# WatchEmGo Frontend

React SPA for WatchEmGo. Built by `frontend/Dockerfile` and served by nginx
(see `nginx/Dockerfile` — it copies the built `dist/` from the frontend image).
The Go server is API-only.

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
