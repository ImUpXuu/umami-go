#!/usr/bin/env bash
# Produce build/web: the Next standalone bundle laid out the way the container
# expects. Run on a development machine (the owner's host has 1.6 GB of RAM and
# must never run `next build`).
#
#   scripts/build-web-bundle.sh            # uses ~/workspace/builds/umami-ref
#
# Steps: assemble (standalone + public + .next/static), then copy static assets
# exactly as scripts/assemble-web.sh does, into build/web.
set -euo pipefail
cd "$(dirname "$0")/.."
REF_DIR="${REF_DIR:-$HOME/workspace/builds/umami-ref}"
DEST="build/web"

if [ ! -d "$REF_DIR/.next/standalone" ]; then
  echo "missing $REF_DIR/.next/standalone — run \`pnpm build\` in $REF_DIR first" >&2
  exit 1
fi

rm -rf "$DEST"
mkdir -p "$DEST"
cp -R "$REF_DIR/.next/standalone/." "$DEST/"
cp -R "$REF_DIR/public" "$DEST/public"
mkdir -p "$DEST/.next"
cp -R "$REF_DIR/.next/static" "$DEST/.next/static"
# The reference standalone ships a .env pointing at its own database; the
# container supplies everything through the environment instead.
: > "$DEST/.env"

echo "assembled $DEST ($(du -sh "$DEST" | cut -f1))"
