#!/bin/sh
# Container entrypoint: migrate, then run the Go server, which itself starts the
# Next standalone on a loopback port (START_FRONTEND=1). One process tree, one
# TZ, one exit status.
set -eu

: "${DATABASE_URL:?DATABASE_URL is required}"
: "${APP_SECRET:?APP_SECRET is required}"
export TZ="${TZ:-UTC}"
export PORT="${PORT:-3000}"
export FRONTEND_PORT="${FRONTEND_PORT:-3001}"
export FRONTEND_ROOT="${FRONTEND_ROOT:-/app}"
export FRONTEND_URL="${FRONTEND_URL:-http://127.0.0.1:${FRONTEND_PORT}}"
export START_FRONTEND=1

echo "entrypoint: TZ=$TZ (Go and Next share it; session salts are TZ-dependent)"

# Migrations are idempotent (the runner records applied names), so a restart
# after a crash is safe. A failure here must stop the container rather than
# serve a half-migrated database.
echo "entrypoint: applying migrations"
/app/umamid -migrate

echo "entrypoint: starting api + frontend"
exec /app/umamid
