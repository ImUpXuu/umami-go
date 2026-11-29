#!/usr/bin/env bash
# Build the deployment image WITHOUT a Docker daemon.
#
# The owner's host has 1.6 GB of RAM and no container runtime; the image is
# built here (development machine) with crane (daemonless, go-containerregistry)
# and pushed to the registry the target pulls from.
#
#   scripts/build-web-bundle.sh              # once, produces build/web
#   scripts/build-image.sh ghcr.io/imupxuu/umami-go:2026-11-29 [--push]
#
# Pushing to GHCR needs a GitHub token with write:packages (docker login ghcr.io
# -u <user> --password-stdin). Without credentials the script still produces the
# docker-save tarball, which `docker load`s on the target host under the same
# reference — that is the deployment path used for stage-7 verification.
#
# Layers (all appended to a pinned node:22-alpine base):
#   layer 1  /app            web bundle + openapi + binary + entrypoint
#   layer 2  /usr/local/sbin entrypoint shim (chmod cannot be expressed by
#                            crane append, so the executable bit is baked in
#                            the tar header instead)
# Then a mutated config blob carries env/workdir/user/entrypoint/healthcheck.
set -euo pipefail
cd "$(dirname "$0")/.."

TAG="${1:?usage: scripts/build-image.sh <tag> [--push]}"
PUSH="${2:-}"
CRANE="${CRANE:-$HOME/go/bin/crane}"
BASE_REF="${BASE_REF:-node:22-alpine}"
PUSH_REF="${PUSH_REF:-}"
BASE_FILE="build/base-image.txt"
OUT_DIR="build/image-out"

if [ ! -d build/web ]; then
  echo "missing build/web — run scripts/build-web-bundle.sh first" >&2
  exit 1
fi
if [ ! -x "$CRANE" ]; then
  echo "missing crane at $CRANE" >&2
  exit 1
fi

# Pin the base by digest on first use.
if [ ! -s "$BASE_FILE" ]; then
  "$CRANE" digest --platform linux/amd64 "$BASE_REF" > "$BASE_FILE"
  echo "pinned $BASE_REF -> $(cat "$BASE_FILE")"
fi
DIGEST="$(cat "$BASE_FILE")"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/app" "$OUT_DIR/sbin"

# layer 1: /app
cp -R build/web/. "$OUT_DIR/app/"
cp openapi/openapi.json "$OUT_DIR/app/openapi.json"
cp build/umamid "$OUT_DIR/app/umamid"
cp scripts/container-entrypoint.sh "$OUT_DIR/app/container-entrypoint.sh"
cp scripts/container-healthcheck.sh "$OUT_DIR/app/container-healthcheck.sh"
chmod 0755 "$OUT_DIR/app/umamid" "$OUT_DIR/app/container-entrypoint.sh" "$OUT_DIR/app/container-healthcheck.sh"
# layer 2: the entrypoint on PATH (symlink is not preserved either; copy it).
cp scripts/container-entrypoint.sh "$OUT_DIR/sbin/umami-entrypoint"
chmod 0755 "$OUT_DIR/sbin/umami-entrypoint"
# The image entrypoint is a shell script; it needs /bin/sh from the base image,
# which node:22-alpine has.

# The build tree lives on a 2770 home volume, so files arrive group-only
# (0660). The image runs as uid 1000, so make everything world-readable and
# directories traversable.
chmod -R a+rX "$OUT_DIR"
chmod 0755 "$OUT_DIR/app/umamid" "$OUT_DIR/app/container-entrypoint.sh" "$OUT_DIR/app/container-healthcheck.sh" "$OUT_DIR/sbin/umami-entrypoint"

# Deterministic timestamps keep layer digests stable across builds.
find "$OUT_DIR" -exec touch -h -d @1700000000 {} +

# Build the tar layers by hand so file modes and paths are exact.
# Image layers extract at the filesystem root, so the tar entries must carry the
# leading "app/" segment (a tar of "." would land the bundle in "/").
tar -C "$OUT_DIR" --owner=0 --group=0 --mtime=@1700000000 --numeric-owner -cf "$OUT_DIR/layer-app.tar" app
tar -C "$OUT_DIR" --owner=0 --group=0 --mtime=@1700000000 --numeric-owner -cf "$OUT_DIR/layer-bin.tar" sbin/umami-entrypoint

# `crane append --output` writes a docker-save tarball of the assembled image
# without touching a registry; imagetool then rewrites the runtime config and
# stores the result as an OCI layout + docker-save tar.
IMGTOOL="${IMGTOOL:-$HOME/workspace/tools/bin/imagetool}"
"$CRANE" append \
  --platform linux/amd64 \
  --base "$BASE_REF@$DIGEST" \
  --new_layer "$OUT_DIR/layer-app.tar" \
  --new_layer "$OUT_DIR/layer-bin.tar" \
  --new_tag "$TAG" \
  --output "$OUT_DIR/appended.tar"

"$IMGTOOL" \
  --src "$OUT_DIR/appended.tar" \
  --tag "$TAG" \
  --o "$OUT_DIR/oci" \
  --workdir /app \
  --user 1000:1000 \
  --entrypoint /app/container-entrypoint.sh \
  --clear-cmd \
  --port 3000 \
  --healthcheck "/app/container-healthcheck.sh" \
  --env NODE_ENV=production \
  --env TZ=UTC \
  --env PORT=3000 \
  --env FRONTEND_PORT=3001 \
  --env FRONTEND_URL=http://127.0.0.1:3001 \
  --env FRONTEND_ROOT=/app \
  --env LOG_FORMAT=json \
  --env DISABLE_TELEMETRY=1 \
  --env DISABLE_UPDATES=1 \
  --env SKIP_BUILD_GEO=1 \
  --env GEOLITE_DB_PATH=/geo/GeoLite2-City.mmdb \
  --docker-tar "$OUT_DIR/umami-go-docker.tar"

# The OCI layout in $OUT_DIR/oci is the artifact to hand to the host: either
# `crane push` it to a registry or `crane pull --format=docker` it into a
# docker-save tar for `docker load`.

echo "built $TAG"
if [ "$PUSH" = "--push" ]; then
  : "${PUSH_REF:?set PUSH_REF=registry/repo:tag to push}"
  "$CRANE" push --platform linux/amd64 "$OUT_DIR/oci:$TAG" "$PUSH_REF"
  echo "pushed $PUSH_REF"
fi
