#!/bin/bash
# Tries a built image the way a church uses it: a new server, a restart, an update from the
# version before, and going back. Usage: tools/try-image.sh <image> <image of the version before>
# Needs Docker, curl and jq. It uses its own containers and volumes and removes them at the end.
set -euo pipefail
image=$1 before=$2
run=church-show-sync-try-$$
port=${TRY_PORT:-18099}
site=http://127.0.0.1:$port
local_port=${TRY_LOCAL_PORT:-18098}
password="only for this try $RANDOM$RANDOM"
work=$(mktemp -d)

cleanup() {
  code=$?
  if [ $code -ne 0 ]; then docker logs "$run" 2>&1 | tail -40 || true; fi
  docker rm -f "$run" > /dev/null 2>&1 || true
  docker volume rm "$run-new" "$run-old" > /dev/null 2>&1 || true
  rm -rf "$work"
  exit $code
}
trap cleanup EXIT

say() { echo "== $*"; }
fail() { echo "FAILED: $*" >&2; exit 1; }

# start <image> <volume>: replaces the running server and waits for Docker to call it healthy.
start() {
  docker rm -f "$run" > /dev/null 2>&1 || true
  docker run -d --name "$run" --health-interval 1s -e SYNC_UPDATE_CHECK=0 -e SYNC_LOCAL_ADDRESS=192.168.1.20 \
    -p "127.0.0.1:$port:8099" -p "127.0.0.1:$local_port:47811" -v "$2:/data" "$1" > /dev/null
  for _ in $(seq 60); do
    case $(docker inspect -f '{{.State.Health.Status}}' "$run") in
      healthy) return ;;
    esac
    [ "$(docker inspect -f '{{.State.Running}}' "$run")" = true ] || fail "$1 stopped"
    sleep 1
  done
  fail "$1 isn't healthy after a minute"
}

# post <path> <token> <json>
post() { curl -fsS "$site$1" -H "Authorization: Bearer $2" -H 'Content-Type: application/json' -d "$3"; }
fetch() { curl -fsS "$site$1" -H "Authorization: Bearer $2"; }
sign_in() {
  post /v1/login none "$(jq -n --arg p "$password" '{email: "pat@example.org", password: $p, app: "suite-admin", device: "Try"}')" | jq -er .token
}
add_admin() { echo "$password" | docker exec -i "$run" suite-sync user add pat@example.org "Pat Lee" --admin --password-stdin; }

head -c 3000000 /dev/urandom > "$work/picture"
hash=$(sha256sum "$work/picture" | cut -d' ' -f1)
upload() { curl -fsS -T "$work/picture" "$site/v1/blobs/$hash" -H "Authorization: Bearer $1" > /dev/null; }
same_file() {
  fetch "/v1/blobs/$hash" "$1" > "$work/back"
  cmp "$work/picture" "$work/back" || fail "the uploaded file came back different"
}

# newest_copy: the newest Safety Copy's name. The time comes first in it.
newest_copy() {
  rm -rf "$work/copies"
  docker cp "$run:/data/safety-copies" "$work/copies" > /dev/null
  find "$work/copies" -name '*.sqlite' -exec basename {} \; | sort | tail -1
}

say "The image has no shell and doesn't run as root"
if docker run --rm --entrypoint sh "$image" -c true 2> /dev/null; then fail "there's a shell"; fi
[ "$(docker inspect -f '{{.Config.User}}' "$image")" = 10001:10001 ] || fail "wrong user"

say "A new server"
start "$image" "$run-new"
new_version=$(curl -fsS "$site/health" | jq -er .version)
[ -z "${EXPECT_VERSION:-}" ] || [ "$new_version" = "$EXPECT_VERSION" ] || fail "it says version $new_version"

say "Making the first admin with the Setup Code from the log"
setup_code=$(docker logs "$run" 2>&1 | grep -oE 'Setup Code: ([0-9A-Z]{4}-){2}[0-9A-Z]{4}' | tail -1 | cut -d' ' -f3)
post /v1/setup none "$(jq -n --arg p "$password" --arg c "$setup_code" '{name: "Pat Lee", email: "pat@example.org", password: $p, code: $c}')" > /dev/null
curl -fsS "$site/v1/setup" | jq -e '.needed == false' > /dev/null || fail "setup is still open"
token=$(sign_in)
upload "$token"
fetch /v1/admin/backups "$token" > /dev/null

say "A Local Connection, with the server's own certificate"
curl -fsSk "https://127.0.0.1:$local_port/v1/hello" | jq -e --arg v "$new_version" '.version == $v' > /dev/null || fail "no Local Connection"
fetch /v1/server "$token" | jq -e '.local_addresses == ["192.168.1.20:47811"] and (.server_code | length) == 14' > /dev/null || fail "the server doesn't give its local address"

say "Stopping and starting it again with the same data"
start "$image" "$run-new"
same_file "$(sign_in)"

say "Updating from the version before"
start "$before" "$run-old"
old_version=$(curl -fsS "$site/health" | jq -er .version)
[ "$old_version" != "$new_version" ] || fail "both images are version $new_version"
add_admin
upload "$(sign_in)"
start "$image" "$run-old"
same_file "$(sign_in)"
[ -n "$(newest_copy)" ] || fail "the update made no Safety Copy"

say "Going back to it, and forward again"
start "$before" "$run-old"
same_file "$(sign_in)"
start "$image" "$run-old"
same_file "$(sign_in)"

say "Restoring the Safety Copy"
copy=$(newest_copy)
docker rm -f "$run" > /dev/null
docker run --rm -v "$run-old:/data" "$image" restore "/data/safety-copies/$copy"
start "$image" "$run-old"
same_file "$(sign_in)"

say "All passed: $old_version to $new_version and back, on $(uname -m)"
