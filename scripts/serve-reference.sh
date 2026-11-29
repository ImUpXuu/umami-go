#!/usr/bin/env bash
# Run the reference umami v3.5.0 standalone build (differential-testing target).
#   REF_DB=umami_diff_ref PORT=3111 scripts/serve-reference.sh
set -euo pipefail
REF_DIR="${REF_DIR:-$HOME/workspace/builds/umami-ref}"
cd "$REF_DIR/.next/standalone"
export DATABASE_URL="${DATABASE_URL:-postgresql://umami@127.0.0.1:55432/${REF_DB:-umami_diff_ref}}"
export APP_SECRET="${APP_SECRET:-stage1-test-secret}"
export TWO_FACTOR_ENCRYPTION_KEY="${TWO_FACTOR_ENCRYPTION_KEY:-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef}"
# The bot gate is left *enabled* here (the reference's .env no longer sets
# DISABLE_BOT_CHECK) so the stage-2 differential can exercise isbot. Callers that
# need it bypassed can export DISABLE_BOT_CHECK=1, which wins over .env.
export DISABLE_TELEMETRY=1 DISABLE_UPDATES=1
# Next binds to $HOSTNAME; the ambient value can be the container hostname, which
# would only listen on that interface. Force loopback.
export PORT="${PORT:-3111}"
export HOSTNAME=127.0.0.1
exec node server.js
