#!/usr/bin/env bash
# Assemble the Next standalone bundle the way Dockerfile's runner stage does:
#   standalone/            (server.js + traced node_modules)
#   standalone/public/     (tracker scripts, images, datamaps)
#   standalone/.next/static/
#
# Next's `next build` output does NOT include public/ or .next/static inside
# standalone, so copying the tree alone yields a server that 404s every asset.
#
#   scripts/assemble-web.sh            # from ~/workspace/builds/umami-ref
#   REF_DIR=... DEST=... scripts/assemble-web.sh
set -euo pipefail

REF_DIR="${REF_DIR:-$HOME/workspace/builds/umami-ref}"
DEST="${DEST:-$HOME/workspace/builds/umami-web}"

if [ ! -d "$REF_DIR/.next/standalone" ]; then
  echo "missing $REF_DIR/.next/standalone — run \`pnpm build\` in $REF_DIR first" >&2
  exit 1
fi

# `cp -R` rather than `cp -a`: the container has no CAP_CHOWN, so preserving
# ownership across directories fails with EPERM (the files are all root:nogroup
# anyway, and Next does not care about ownership).
rm -rf "$DEST"
mkdir -p "$DEST"
cp -R "$REF_DIR/.next/standalone/." "$DEST/"
mkdir -p "$DEST/public"
cp -R "$REF_DIR/public/." "$DEST/public/"
mkdir -p "$DEST/.next"
mkdir -p "$DEST/.next/static"
cp -R "$REF_DIR/.next/static/." "$DEST/.next/static/"

# The reference standalone ships a .env pointing at its own database; keep it but
# make sure the file exists so Next's dotenv loader does not warn.
[ -f "$DEST/.env" ] || : > "$DEST/.env"

echo "assembled $DEST ($(du -sh "$DEST" | cut -f1))"
