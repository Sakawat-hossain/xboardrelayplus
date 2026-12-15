#!/bin/sh
set -eu

mkdir -p /app/relay-data
if [ "$(id -u)" = "0" ]; then
  chown -R relaypanel:relaypanel /app/relay-data
  chmod 700 /app/relay-data
  exec su-exec relaypanel:relaypanel /app/bin/relaypanel "$@"
fi

chmod 700 /app/relay-data 2>/dev/null || true
exec /app/bin/relaypanel "$@"
