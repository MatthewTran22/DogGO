# The React SPA is built by frontend/Dockerfile and aliased as the `frontend`
# stage below. Caller (docker-compose / CI) supplies FRONTEND_IMAGE as a build
# arg so the same Dockerfile works locally (watchemgo-frontend:local) and in
# CI (ghcr.io/...-frontend:sha-...). Aliasing as a named stage avoids ARG
# scoping issues with COPY --from later in the file.
ARG FRONTEND_IMAGE
FROM ${FRONTEND_IMAGE} AS frontend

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

# Pull the pre-built React bundle from the frontend image (aliased above).
COPY --from=frontend /app/dist/ /usr/share/nginx/html/

# Limit to 1 worker for small VMs
RUN sed -i 's/worker_processes auto;/worker_processes 1;/' /usr/local/openresty/nginx/conf/nginx.conf

EXPOSE 80 443 9300
