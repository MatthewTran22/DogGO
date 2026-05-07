#Multi-stage: build the React SPA with Node, then bake the static output into
# the OpenResty image so nginx serves it directly. Build context is the project
# root (see docker-compose.yml), so paths are repo-relative.

FROM node:20-alpine AS frontend
WORKDIR /app
RUN corepack enable && corepack prepare pnpm@10.33.0 --activate
COPY frontend/package.json frontend/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY frontend/ ./
RUN pnpm run build

# Builder stage: alpine-fat ships luarocks + a C toolchain so we can install
# nginx-lua-prometheus. Neither is needed at runtime, so this layer is discarded.
FROM openresty/openresty:alpine-fat AS builder
RUN luarocks install nginx-lua-prometheus

# Runtime stage: plain alpine OpenResty (no luarocks, no toolchain), with the
# pure-Lua module copied in from the builder.
FROM openresty/openresty:alpine

COPY --from=builder /usr/local/openresty/luajit/share/lua/ \
                    /usr/local/openresty/luajit/share/lua/

# Remove default config
RUN rm /etc/nginx/conf.d/default.conf 2>/dev/null || true

# Copy our nginx config and Lua scripts
COPY nginx/nginx.conf /etc/nginx/conf.d/
COPY nginx/lua/ /etc/openresty/lua/

# Bake the React build into the image so nginx can serve it.
COPY --from=frontend /app/dist/ /usr/share/nginx/html/

# Limit to 1 worker for small VMs
RUN sed -i 's/worker_processes auto;/worker_processes 1;/' /usr/local/openresty/nginx/conf/nginx.conf

EXPOSE 80 443 9300
