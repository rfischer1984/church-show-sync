#!/bin/bash
# Starts the whole setup as the README describes, with HTTPS from Caddy, and removes it.
# Usage: tools/try-compose.sh <compose file>...   Set SYNC_VERSION for an image to download.
# Needs Docker.
set -euo pipefail
export SYNC_DOMAIN=localhost COMPOSE_PROJECT_NAME=church-show-sync-try-$$
files=()
for f in "$@" tools/compose.try.yaml; do files+=(-f "$f"); done
trap 'code=$?; [ $code -eq 0 ] || docker compose "${files[@]}" logs --tail 40; docker compose "${files[@]}" down -v > /dev/null 2>&1; exit $code' EXIT
docker compose "${files[@]}" up -d
port=$(docker compose "${files[@]}" port caddy 443)
port=${port##*:}
for _ in $(seq 60); do
  # Caddy signs localhost itself, so -k.
  if curl -fsSk "https://localhost:$port/health"; then echo; echo "The setup works."; exit 0; fi
  sleep 1
done
echo "It didn't answer over HTTPS within a minute." >&2
exit 1
