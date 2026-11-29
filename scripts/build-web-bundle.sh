#!/usr/bin/env bash
# Produce build/web: the Next standalone bundle laid out the way the container
# expects. Run on a development machine (the owner's host has 1.6 GB of RAM and
# must never run `next build`).
#
#   scripts/build-web-bundle.sh            # uses ~/workspace/builds/umami-ref
#
# Steps: assemble (standalone + public + .next/static), then copy static assets
# exactly as scripts/assemble-web.sh does, into build/web, and finally rebrand
# the user-visible copy with scripts/brand-web-bundle.sh (declared table there;
# the reference source is never modified).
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
# The standalone tree already carries a public/ (an empty or partial copy); copy
# the reference's public *contents* over it. `cp -R src dst/public` would nest a
# second public/public directory instead.
mkdir -p "$DEST/public"
cp -R "$REF_DIR/public/." "$DEST/public/"
mkdir -p "$DEST/.next"
# Same nesting hazard as public/: the standalone tree already has .next/static.
cp -R "$REF_DIR/.next/static/." "$DEST/.next/static/"
# The reference standalone ships a .env pointing at its own database; the
# container supplies everything through the environment instead.
: > "$DEST/.env"

echo "assembled $DEST ($(du -sh "$DEST" | cut -f1))"

"$(dirname "$0")/brand-web-bundle.sh" "$DEST"
"$(dirname "$0")/brand-web-bundle.sh" --check "$DEST" >/dev/null \
  || { echo "brand check failed — see scripts/brand-web-bundle.sh --check" >&2; exit 1; }
