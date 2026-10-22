#!/bin/sh
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

# An explicit env file avoids reading the user's normal development secrets.
compose() {
  docker compose --env-file /dev/null -p doggo-mock -f docker-compose.mock.yml "$@"
}

case "${1:-up}" in
  up)
    compose build frontend
    compose build watchemgo nginx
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
