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

mkdir -p "$ROOT_DIR/bin" "$ROOT_DIR/relay-data"
chmod 700 "$ROOT_DIR/relay-data"

echo "Building relaypanel for host architecture ($(go env GOOS)/$(go env GOARCH))..."
go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relaypanel" ./cmd/relaypanel

echo "Building Linux relay agent binaries (amd64 & arm64)..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relay-linux-amd64" ./cmd/xboardrelayplus
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o "$ROOT_DIR/bin/relay-linux-arm64" ./cmd/xboardrelayplus

chmod 755 "$ROOT_DIR/bin/relaypanel" "$ROOT_DIR/bin/relay-linux-amd64" "$ROOT_DIR/bin/relay-linux-arm64"

cat <<EOF

Build complete:
  - $ROOT_DIR/bin/relaypanel
  - $ROOT_DIR/bin/relay-linux-amd64
  - $ROOT_DIR/bin/relay-linux-arm64
  - $ROOT_DIR/relay-data (mode 700)

Next steps:
  1. Store RELAY_ADMIN_PASSWORD (>= 12 chars) in an env file (mode 600), e.g. /etc/xboardrelayplus/panel.env.
  2. Start the panel via Supervisor or systemd listening on 127.0.0.1:8787:
     $ROOT_DIR/bin/relaypanel -listen 127.0.0.1:8787 -data $ROOT_DIR/relay-data -bin $ROOT_DIR/bin
  3. Put an HTTPS reverse proxy (Nginx / Caddy) in front of 127.0.0.1:8787 with proxy_read_timeout 120s.
EOF
