FROM openresty/openresty:alpine-fat

# Install lua-resty-prometheus for metrics exposition
RUN luarocks install nginx-lua-prometheus

# Remove default config
RUN rm /etc/nginx/conf.d/default.conf 2>/dev/null || true

# Copy our nginx config and Lua scripts
COPY nginx.conf /etc/nginx/conf.d/
COPY lua/ /etc/openresty/lua/

# Limit to 1 worker for small VMs
RUN sed -i 's/worker_processes auto;/worker_processes 1;/' /usr/local/openresty/nginx/conf/nginx.conf

EXPOSE 80 443 9300
