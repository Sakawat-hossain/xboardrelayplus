#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT_DIR"

if [ -x /usr/local/go/bin/go ]; then
  export PATH="/usr/local/go/bin:$PATH"
fi

if ! command -v go >/dev/null 2>&1; then
  echo "Error: Go is not installed. Go 1.24 or later is required." >&2
  exit 1
fi

go_version="$(go env GOVERSION 2>/dev/null || go version | awk '{print $3}')"
go_minor="$(echo "$go_version" | sed -E 's/^go([0-9]+)\.([0-9]+).*/\1.\2/')"
major="${go_minor%%.*}"
minor="${go_minor#*.}"
if [ -z "$major" ] || [ -z "$minor" ] || [ "$major" -lt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -lt 24 ]; }; then
  echo "Error: Go 1.24 or later is required (found: ${go_version})." >&2
  exit 1
fi

echo "Pulling latest changes from origin main..."
git pull --ff-only origin main

mkdir -p "$ROOT_DIR/bin"

echo "Rebuilding relaypanel and Linux relay agents..."
go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relaypanel.new" ./cmd/relaypanel
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relay-linux-amd64.new" ./cmd/xboardrelayplus
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relay-linux-arm64.new" ./cmd/xboardrelayplus

chmod 755 "$ROOT_DIR/bin/relaypanel.new" "$ROOT_DIR/bin/relay-linux-amd64.new" "$ROOT_DIR/bin/relay-linux-arm64.new"
mv -f "$ROOT_DIR/bin/relaypanel.new" "$ROOT_DIR/bin/relaypanel"
mv -f "$ROOT_DIR/bin/relay-linux-amd64.new" "$ROOT_DIR/bin/relay-linux-amd64"
mv -f "$ROOT_DIR/bin/relay-linux-arm64.new" "$ROOT_DIR/bin/relay-linux-arm64"

echo "Update build complete. Restart your Supervisor (xboardrelayplus) or systemd (xboardrelayplus-panel) service to apply."
