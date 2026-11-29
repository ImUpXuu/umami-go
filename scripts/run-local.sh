#!/usr/bin/env bash
# Start umamid against the local PostgreSQL instance (developer convenience).
#
#   scripts/run-local.sh            # :3200 against umami_go
#   DB=umami_diff_go PORT=3201 scripts/run-local.sh
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/workspace/tools/golang/go/bin:$PATH"
export DATABASE_URL="${DATABASE_URL:-postgresql://umami@127.0.0.1:55432/${DB:-umami_go}}"
export APP_SECRET="${APP_SECRET:-stage1-test-secret}"
export TWO_FACTOR_ENCRYPTION_KEY="${TWO_FACTOR_ENCRYPTION_KEY:-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef}"
# The bot gate is ON by default (matching a production install). The upstream
# API suite expects it off, exactly as docker-compose.test.yml:38 does:
#   DISABLE_BOT_CHECK=1 DB=umami_spec PORT=3300 scripts/run-local.sh
# GC tuning measured on the /api/send load path: a higher GOGC roughly halves
# GC CPU while GOMEMLIMIT keeps the heap bounded (RSS stayed under 60 MB at
# 1k rps). Callers can override either.
export GOGC="${GOGC:-400}"
export GOMEMLIMIT="${GOMEMLIMIT:-64MiB}"
export PORT="${PORT:-3200}"
exec "$HOME/workspace/tools/bin/umamid"
