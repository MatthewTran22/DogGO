# Builds the React SPA. Output lives at /app/dist/ so the nginx image can
# pull it via COPY --from=<this-image> at build time.
FROM node:20-alpine
WORKDIR /app
RUN corepack enable && corepack prepare pnpm@10.33.0 --activate
COPY package.json pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY . ./
RUN pnpm run build
