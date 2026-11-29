#!/usr/bin/env bash
# Rebuild both differential databases from the migrations before a harness run.
#
# Why: the harnesses truncate the analytics tables but *not* every table, and a
# full API suite or an e2e run against these databases leaves rows behind
# (links, teams, users). Stale rows show up as diff noise, not as a behaviour
# mismatch — stage 6 lost time to exactly that. Every diff-stage*.py entry point
# calls this first (unless --skip-rebuild is passed).
#
#   scripts/rebuild-diff-dbs.sh            # umami_diff_ref + umami_diff_go
#
# Everything lives on the home volume; no system paths are touched.
set -euo pipefail
cd "$(dirname "$0")/.."

REF_DIR="${REF_DIR:-$HOME/workspace/builds/umami-ref}"
REF_DB="${REF_DB:-umami_diff_ref}"
GO_DB="${GO_DB:-umami_diff_go}"
APP_SECRET="${APP_SECRET:-stage1-test-secret}"

drop_create() {
  scripts/pg.sh psql -d postgres -c "drop database if exists \"$1\" with (force)" >/dev/null
  scripts/pg.sh createdb "$1"
}

echo "==> rebuilding $GO_DB (Go migrations)"
drop_create "$GO_DB"
DATABASE_URL="postgresql://umami@127.0.0.1:55432/$GO_DB" APP_SECRET="$APP_SECRET" \
  "$HOME/workspace/tools/bin/umamid" -migrate >/dev/null

echo "==> rebuilding $REF_DB (prisma migrate deploy)"
drop_create "$REF_DB"
(
  cd "$REF_DIR"
  DATABASE_URL="postgresql://umami@127.0.0.1:55432/$REF_DB" \
  PRISMA_SCHEMA_ENGINE_BINARY="${PRISMA_SCHEMA_ENGINE_BINARY:-$HOME/workspace/tools/prisma-engines/schema-engine}" \
    npx --no-install prisma migrate deploy >/dev/null
)

echo "==> done: $REF_DB / $GO_DB rebuilt"
