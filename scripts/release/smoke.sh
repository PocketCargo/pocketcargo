#!/usr/bin/env bash
set -euo pipefail
tools=${1:?tools image required}
control=${2:?control image required}
version=${3:?canonical release version required}
docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp:rw,nosuid,nodev,size=64m --entrypoint /bin/sh "$tools" -c '
 set -eu
 pocketcargo-agent -version
 litestream version
 sqlite3 :memory: "CREATE TABLE smoke(id INTEGER); PRAGMA quick_check;"
 for tool in tar gzip stat find chown; do command -v "$tool" >/dev/null; done
 test -s /usr/share/licenses/pocketcargo-tools/pocketcargo.LICENSE
 test -s /usr/share/licenses/pocketcargo-tools/litestream.LICENSE
 test -s /usr/share/licenses/pocketcargo-tools/THIRD_PARTY_NOTICES.md
 test -s /usr/share/licenses/pocketcargo-tools/alpine-packages.txt
' > "${TMPDIR:-/tmp}/pc-tools-smoke.txt"
grep -F "pocketcargo-agent $version " "${TMPDIR:-/tmp}/pc-tools-smoke.txt" >/dev/null
docker run --rm --network none --cap-drop ALL --read-only "$control" --version | grep -F "PocketCargo $version " >/dev/null
printf 'PASS tools/control images, versions, SQLite, Litestream, file tools and licenses\n'

# Exercise first boot with the same nonroot owner and named-volume layout used
# by the documented deployment. Version-only checks cannot catch data-dir bugs.
stage=$(mktemp -d)
volume="pc-release-smoke-$(date +%s)-$$"
container="$volume"
cleanup() {
 docker rm -f "$container" >/dev/null 2>&1 || true
 docker volume rm "$volume" >/dev/null 2>&1 || true
 rm -rf "$stage"
}
trap cleanup EXIT
args=(-e POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY=fixture-encryption-key-only -e POCKETCARGO_BACKUP_AGENT_HMAC_SECRET=fixture-hmac-only -e POCKETCARGO_BACKUP_AGENT_ADMIN_URL=http://127.0.0.1:8090)
docker volume create "$volume" >/dev/null
docker run --rm "${args[@]}" --mount "type=volume,src=$volume,dst=/pb/pb_data" "$control" setup-user --dir /pb/pb_data --email release-fixture@example.invalid --password fixture-only-Password123 --name fixture > "$stage/setup.log" 2>&1
docker run -d --name "$container" "${args[@]}" --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp:rw,nosuid,nodev,size=64m --mount "type=volume,src=$volume,dst=/pb/pb_data" -p 127.0.0.1::8090 "$control" >/dev/null
for attempt in first second; do
 address=$(docker port "$container" 8090/tcp)
 ready=false
 for n in $(seq 1 50); do
  if curl --fail --silent "http://$address/healthz" >/dev/null; then ready=true; break; fi
  sleep 0.2
 done
 if [ "$ready" != true ]; then echo 'Control image health check failed' >&2; exit 1; fi
 curl --fail --silent -H 'Content-Type: application/json' --data '{"identity":"release-fixture@example.invalid","password":"fixture-only-Password123"}' "http://$address/api/collections/users/auth-with-password" > "$stage/$attempt.json"
 if [ "$attempt" = first ]; then docker restart "$container" >/dev/null; fi
done
python3 - "$stage" <<'PYTHON'
import json, pathlib, sys
stage = pathlib.Path(sys.argv[1])
first = json.loads((stage / "first.json").read_text())
second = json.loads((stage / "second.json").read_text())
assert first["record"]["email"] == "release-fixture@example.invalid"
assert first["record"]["id"] == second["record"]["id"]
assert first["token"] and second["token"]
PYTHON
printf 'PASS nonroot control startup, login and restart persistence on fresh named volume\n'
