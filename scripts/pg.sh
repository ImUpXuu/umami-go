#!/usr/bin/env bash
# User-space PostgreSQL 16 for the umami-go workspace.
#
# Everything lives on the persistent home volume; nothing is installed into the
# system disk (no apt, no /var/lib/postgresql, no /opt). The container runs as
# root without CAP_CHOWN and /home/hatch is 2770 root:nogroup, so PostgreSQL's
# "refuse to run as root" check cannot be satisfied by dropping to a normal
# account. Instead the server runs inside a user namespace mapped onto `nobody`
# (uid 65534), the group /home/hatch already belongs to:
#
#   unshare --user --map-user=nobody --map-group=nogroup -- postgres ...
#
# For the kernel that is not root, and it inherits nogroup's access to the home
# volume, so no chown is needed. A runtime/VM replacement kills the process but
# not the data directory; `pg.sh start` brings it back with no reinstall.
#
# Layout (all under the home volume):
#   ~/workspace/tools/pg16/usr/lib/postgresql/16/bin   binaries (deb-extracted)
#   ~/workspace/tools/pg16/usr/lib/x86_64-linux-gnu    libpq
#   ~/workspace/tools/pgdata                           data directory
#   ~/workspace/tools/pgsock                           unix socket directory
#   ~/workspace/tools/pgdata/server.log                server log
#
# Usage: scripts/pg.sh {init|start|stop|status|psql|createdb|dropdb|pg_dump|pg_restore} [...]
set -euo pipefail

PGRUN="$HOME/workspace/tools"
PGBIN="$PGRUN/pg16/usr/lib/postgresql/16/bin"
export LD_LIBRARY_PATH="$PGRUN/pg16/usr/lib/x86_64-linux-gnu${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
PGDATA_DIR="$PGRUN/pgdata"
PGSOCK="$PGRUN/pgsock"
PGPORT="${PGPORT:-55432}"
PGUSER="${PGUSER:-umami}"

# Connection arguments shared by the client wrappers.
client_args=(-h 127.0.0.1 -p "$PGPORT" -U "$PGUSER")

as_pg() {
  unshare --user --map-user=nobody --map-group=nogroup -- "$@"
}

alive() {
  [ -x "$PGBIN/pg_isready" ] && "$PGBIN/pg_isready" -q -h 127.0.0.1 -p "$PGPORT"
}

cmd=${1:-start}
shift || true

case "$cmd" in
  init)
    if [ -f "$PGDATA_DIR/PG_VERSION" ]; then
      echo "cluster already initialised at $PGDATA_DIR"
      exit 0
    fi
    mkdir -p "$PGDATA_DIR" "$PGSOCK"
    as_pg "$PGBIN/initdb" -D "$PGDATA_DIR" -U "$PGUSER" --auth=trust -E UTF8 --locale=C
    ;;

  start)
    if alive; then
      echo "postgres already listening on 127.0.0.1:$PGPORT"
      exit 0
    fi
    [ -f "$PGDATA_DIR/PG_VERSION" ] || { echo "no cluster at $PGDATA_DIR; run: $0 init" >&2; exit 1; }
    mkdir -p "$PGSOCK"
    as_pg "$PGBIN/pg_ctl" -D "$PGDATA_DIR" -l "$PGDATA_DIR/server.log" \
      -o "-p $PGPORT -k $PGSOCK -c listen_addresses=127.0.0.1" -w start
    ;;

  stop)
    as_pg "$PGBIN/pg_ctl" -D "$PGDATA_DIR" -m fast -w stop
    ;;

  status)
    if alive; then
      as_pg "$PGBIN/pg_ctl" -D "$PGDATA_DIR" status || true
      "$PGBIN/psql" "${client_args[@]}" -d postgres -tAc \
        "select 'databases: ' || string_agg(datname, ', ' order by datname) from pg_database where datname like 'umami%'"
    else
      echo "postgres is not listening on 127.0.0.1:$PGPORT"
      exit 1
    fi
    ;;

  psql)
    exec "$PGBIN/psql" "${client_args[@]}" "$@"
    ;;
  createdb)
    exec "$PGBIN/createdb" "${client_args[@]}" "$@"
    ;;
  dropdb)
    exec "$PGBIN/dropdb" "${client_args[@]}" "$@"
    ;;
  pg_dump)
    exec "$PGBIN/pg_dump" "${client_args[@]}" "$@"
    ;;
  pg_restore)
    exec "$PGBIN/pg_restore" "${client_args[@]}" "$@"
    ;;

  *)
    echo "unknown command: $cmd" >&2
    sed -n '22p' "$0" >&2
    exit 2
    ;;
esac
