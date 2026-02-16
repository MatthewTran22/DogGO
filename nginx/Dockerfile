FROM nginx:alpine

RUN rm /etc/nginx/conf.d/default.conf
COPY nginx.conf /etc/nginx/conf.d/

# Limit to 1 worker for small VMs
RUN sed -i 's/worker_processes auto;/worker_processes 1;/' /etc/nginx/nginx.conf

EXPOSE 80 443
