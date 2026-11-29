#!/usr/bin/env bash
# Idempotent developer bootstrap for the umami-go workspace — home volume only.
#
# Everything this project needs lives under $HOME/workspace/tools, which survives
# runtime/VM replacements. The system disk (/, /opt, /var, /usr, /tmp) is treated
# as disposable: after a restart this script only has to *start* things, never
# reinstall them from apt.
#
#   PostgreSQL 16  -> ~/workspace/tools/pg16 (binaries unpacked from cached .deb
#                     files, never installed system-wide) + scripts/pg.sh, which
#                     runs the server inside a user namespace mapped onto
#                     `nobody` and keeps the data directory in
#                     ~/workspace/tools/pgdata on port 55432.
#   Go 1.24        -> ~/workspace/tools/golang/go
#   pnpm 12.3.4    -> ~/workspace/tools/bin (npm -g with a home prefix)
#   Prisma engine  -> ~/workspace/tools/prisma-engines/schema-engine
#                     (only needed to run the *reference* repo's migrations)
#
# Usage: scripts/dev-bootstrap.sh [--skip-postgres] [--skip-go] [--skip-pnpm]
set -euo pipefail

cd "$(dirname "$0")/.."
ROOT="$HOME/workspace/tools"

SKIP_PG=0; SKIP_GO=0; SKIP_PNPM=0
for arg in "$@"; do
  case "$arg" in
    --skip-postgres) SKIP_PG=1 ;;
    --skip-go) SKIP_GO=1 ;;
    --skip-pnpm) SKIP_PNPM=1 ;;
    *) echo "unknown arg: $arg" >&2; exit 2 ;;
  esac
done

GO_VERSION=1.24.5
PNPM_VERSION=12.3.4
PRISMA_ENGINE_COMMIT=0edf323efd1d98336f3f0a68684b56f689b900d3   # @prisma/engines 7.10.0
PG_DEB_DIR="$ROOT/downloads/debs"
PG_PREFIX="$ROOT/pg16"
PG_BIN="$PG_PREFIX/usr/lib/postgresql/16/bin"
# libpq is unpacked next to the binaries, not in the system loader path.
export LD_LIBRARY_PATH="$PG_PREFIX/usr/lib/x86_64-linux-gnu${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

log() { printf '\n==> %s\n' "$*"; }

if [ "$SKIP_PG" -eq 0 ]; then
  if [ ! -x "$PG_BIN/postgres" ]; then
    log "unpacking PostgreSQL 16 into $PG_PREFIX (from cached .deb files)"
    if [ -z "$(ls -A "$PG_DEB_DIR" 2>/dev/null)" ]; then
      echo "no cached .deb files in $PG_DEB_DIR" >&2
      echo "fetch them with (does not install anything):" >&2
      echo "  cd $PG_DEB_DIR && apt-get download postgresql-16 postgresql-client-16 \\" >&2
      echo "      postgresql-common postgresql-client-common libpq5" >&2
      exit 1
    fi
    mkdir -p "$PG_PREFIX"
    for deb in "$PG_DEB_DIR"/*.deb; do
      dpkg-deb -x "$deb" "$PG_PREFIX"
    done
  else
    log "PostgreSQL 16 already unpacked: $("$PG_BIN/postgres" --version)"
  fi

  "$PG_BIN/initdb" --version >/dev/null   # sanity: libpq resolves
  scripts/pg.sh init
  scripts/pg.sh start
  for db in umami umami_ref umami_go; do
    scripts/pg.sh psql -d postgres -tAc "select 1 from pg_database where datname='$db'" \
      | grep -q 1 || scripts/pg.sh createdb "$db"
  done
  log "postgres ready on 127.0.0.1:55432 (role umami, databases umami / umami_ref / umami_go)"
fi

# Go lives under the persistent home volume: /opt is on the ephemeral root
# overlay and gets wiped on runtime replacements, /home/hatch survives them.
GO_ROOT="$ROOT/golang"
if [ "$SKIP_GO" -eq 0 ]; then
  if [ ! -x "$GO_ROOT/go/bin/go" ]; then
    log "installing go ${GO_VERSION} into $GO_ROOT"
    mkdir -p "$GO_ROOT" "$ROOT/downloads"
    dl="$ROOT/downloads/go-${GO_VERSION}.tar.gz"
    [ -s "$dl" ] || curl -sSL -o "$dl" "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"
    tar -xzf "$dl" -C "$GO_ROOT"
  else
    log "go already installed: $("$GO_ROOT/go/bin/go" version)"
  fi
  # /opt/golang is only a convenience symlink for older notes; the real install
  # lives under the home volume so a runtime replacement does not wipe it.
  mkdir -p /opt 2>/dev/null || true
  ln -sfn "$GO_ROOT" /opt/golang 2>/dev/null || true
fi

if [ "$SKIP_PNPM" -eq 0 ]; then
  if ! command -v pnpm >/dev/null 2>&1 && [ ! -x "$ROOT/bin/pnpm" ]; then
    log "installing pnpm ${PNPM_VERSION} into $ROOT/bin"
    npm install -g --prefix "$ROOT" "pnpm@${PNPM_VERSION}" >/dev/null
  else
    log "pnpm already installed: $(command -v pnpm >/dev/null 2>&1 && pnpm -v || "$ROOT/bin/pnpm" -v)"
  fi
fi

PRISMA_BIN="$ROOT/prisma-engines"
if [ ! -x "$PRISMA_BIN/schema-engine" ]; then
  log "downloading the prisma schema engine (needed to run the reference migrations)"
  mkdir -p "$PRISMA_BIN" "$ROOT/downloads"
  gz="$ROOT/downloads/schema-engine-${PRISMA_ENGINE_COMMIT}.gz"
  [ -s "$gz" ] || curl -sSL -o "$gz" \
    "https://binaries.prisma.sh/all_commits/${PRISMA_ENGINE_COMMIT}/debian-openssl-3.0.x/schema-engine.gz"
  gunzip -c "$gz" > "$PRISMA_BIN/schema-engine"
  chmod +x "$PRISMA_BIN/schema-engine"
else
  log "prisma schema engine already present"
fi
mkdir -p /opt 2>/dev/null || true
ln -sfn "$PRISMA_BIN" /opt/prisma-engines 2>/dev/null || true

cat <<'DONE'

Bootstrap complete. Environment:

  export PATH=$HOME/workspace/tools/golang/go/bin:$HOME/workspace/tools/bin:$PATH
  export DATABASE_URL=postgresql://umami@127.0.0.1:55432/umami_go
  export PRISMA_SCHEMA_ENGINE_BINARY=$HOME/workspace/tools/prisma-engines/schema-engine
  export PRISMA_ENGINES_CHECKSUM_IGNORE_MISSING=1
  export GOPROXY=https://goproxy.io,direct

Notes:
  - PostgreSQL: scripts/pg.sh {init|start|stop|status|psql|createdb|pg_dump}
    (data in ~/workspace/tools/pgdata, port 55432, runs as `nobody` in a user
    namespace — the container has no CAP_CHOWN, so a real unix user is impossible)
  - /tmp is a tmpfs; keep Playwright browsers and archives in ~/.cache or
    ~/workspace/tools/downloads.
  - The reference repo lives in ~/workspace/projects/umami (read-only) and its
    built standalone server in ~/workspace/builds/umami-ref.
DONE
