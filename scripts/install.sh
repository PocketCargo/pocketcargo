#!/usr/bin/env bash
set -euo pipefail

VERSION="__POCKETCARGO_INSTALL_VERSION__"
if [[ -z "$VERSION" || "$VERSION" == __* ]]; then
  VERSION="${POCKETCARGO_VERSION:-}"
fi
if [[ -z "$VERSION" ]]; then
  if ! command -v curl >/dev/null 2>&1; then
    echo "curl is required to resolve the latest PocketCargo release" >&2
    exit 1
  fi
  latest_url="$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/PocketCargo/pocketcargo/releases/latest || true)"
  VERSION="${latest_url##*/}"
fi
if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]]; then
  echo "Unable to determine a valid PocketCargo release version" >&2
  exit 1
fi

if [[ "$(id -u)" -ne 0 ]]; then
  echo "Please run this installer with sudo: curl -fsSL <install.sh> | sudo bash" >&2
  exit 1
fi
for tool in curl sha256sum awk mktemp; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Required command not found: $tool" >&2
    exit 1
  fi
done

# The script may be running with stdin connected to the curl pipe. Do not
# replace fd 0 here (bash reads the remaining script from it); delegate the
# interactive prompts to the Go installer with an explicit /dev/tty redirection.
if [[ ! -t 0 ]] && ! { : </dev/tty; } 2>/dev/null; then
  echo "This installer is interactive and needs a terminal; run it from an interactive SSH session or console." >&2
  exit 1
fi

base="${POCKETCARGO_DOWNLOAD_BASE:-https://github.com/PocketCargo/pocketcargo/releases/download/$VERSION}"
base="${base%/}"
tmp="$(mktemp -d)"
cleanup() {
  rm -rf -- "$tmp"
}
trap cleanup EXIT

echo "Downloading PocketCargo $VERSION..."
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
curl -fsSL "$base/pocketcargo-linux-amd64" -o "$tmp/pocketcargo-linux-amd64"
ui_name="pocketcargo-ui-${VERSION}.zip"
curl -fsSL "$base/$ui_name" -o "$tmp/$ui_name"

verify_asset() {
  local file="$1" name="$2" expected actual
  expected="$(awk -v name="$name" '$2 == name { print $1; exit }' "$tmp/checksums.txt")"
  if [[ -z "$expected" ]]; then
    echo "Missing checksum for $name" >&2
    exit 1
  fi
  actual="$(sha256sum "$file" | awk '{print $1}')"
  if [[ "$actual" != "$expected" ]]; then
    echo "Checksum mismatch for $name" >&2
    exit 1
  fi
}
verify_asset "$tmp/pocketcargo-linux-amd64" "pocketcargo-linux-amd64"
verify_asset "$tmp/$ui_name" "$ui_name"
chmod 755 "$tmp/pocketcargo-linux-amd64"

"$tmp/pocketcargo-linux-amd64" install --version "$VERSION" --source-dir "$tmp" </dev/tty
