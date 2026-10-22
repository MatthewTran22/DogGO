#!/bin/sh
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

# Supply demo settings without reading or modifying the user's normal .env.
mock_env=$(mktemp)
trap 'rm -f "$mock_env"' EXIT
cat > "$mock_env" <<'ENV'
MOCK_MODE=true
SESSION_SECRET=doggo-local-demo-session-secret-not-for-production
PORT=8080
POSTGRES_USER=doggo_mock
POSTGRES_PASSWORD=local-demo-only
POSTGRES_DB=doggo_mock
POSTGRES_VOLUME_NAME=doggo-mock_mock-pgdata
DB_MAX_CONNS=10
REDIS_URL=redis://redis:6379/0
RATE_LIMIT=60
FRONTEND_IMAGE=doggo-mock-frontend:local
WEB_PORT_BINDING=127.0.0.1:8080:80
API_PORT_BINDING=127.0.0.1::8080
API_METRICS_PORT_BINDING=127.0.0.1::9090
PROXY_METRICS_PORT_BINDING=127.0.0.1::9300
DB_PORT_BINDING=127.0.0.1::5432
STALE_CHECK_INTERVAL=1s
ALERT_POLL_INTERVAL=1s
ENV
# Export our settings so inherited shell variables cannot override the demo.
set -a
. "$mock_env"
set +a

compose() {
  APP_ENV_FILE="$mock_env" docker compose --env-file "$mock_env" -p doggo-mock -f docker-compose.yml "$@"
}

case "${1:-up}" in
  up)
    compose build frontend
    compose build watchemgo stalechecker alertworker nginx
    compose up -d postgres redis
    compose exec -T postgres sh -c 'until pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"; do sleep 1; done'
    compose up -d postgres redis watchemgo stalechecker alertworker nginx
    printf '%s\n' 'DogGO is starting at http://localhost:8080. Choose Open local demo.'
    ;;
  down) compose down ;;
  logs) compose logs -f alertworker ;;
  reset)
    compose down --volumes
    printf '%s\n' 'Deleted only the doggo-mock demo data. Run sh scripts/mock.sh to start fresh.'
    ;;
  *) printf '%s\n' 'Usage: sh scripts/mock.sh [up|down|logs|reset]' >&2; exit 2 ;;
esac
