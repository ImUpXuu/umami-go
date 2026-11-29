#!/usr/bin/env bash
# Run the Next standalone frontend (the assembled umami-web bundle).
#   DB=umami_web PORT=3900 scripts/serve-frontend.sh
#
# Next needs a DATABASE_URL because five SSR pages read Postgres directly
# (plan §12.2 decision 2: the frontend is unchanged and keeps a read-only DSN).
set -euo pipefail

WEB_DIR="${WEB_DIR:-$HOME/workspace/builds/umami-web}"
cd "$WEB_DIR"

export DATABASE_URL="${DATABASE_URL:-postgresql://umami@127.0.0.1:55432/${DB:-umami_web}}"
export APP_SECRET="${APP_SECRET:-stage1-test-secret}"
export TWO_FACTOR_ENCRYPTION_KEY="${TWO_FACTOR_ENCRYPTION_KEY:-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef}"
export DISABLE_TELEMETRY=1 DISABLE_UPDATES=1
export NODE_ENV=production
# Next binds to $HOSTNAME; force loopback like serve-reference.sh does.
export PORT="${PORT:-3900}"
export HOSTNAME=127.0.0.1
if [ -n "${BASE_PATH:-}" ]; then
  export BASE_PATH
fi
exec node server.js
