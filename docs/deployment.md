# Deployment (single image + PostgreSQL)

The Go server and the unchanged Next.js frontend run in **one container**, one
exposed port. PostgreSQL runs as a second container. The image is built on a
development machine and only *loaded* on the target host — never built there
(the production host has 1.6 GB of RAM).

## 1. Build the image (development machine)

```bash
# once per Next build: assemble the standalone bundle into build/web
scripts/build-web-bundle.sh

# tag it for GHCR
scripts/build-image.sh ghcr.io/imupxuu/umami-go:2026-11-29
# → build/image-out/oci                      (OCI layout)
# → build/image-out/umami-go-docker.tar      (docker-save tarball, same tag)

# optional: publish (needs a GitHub token with write:packages)
docker login ghcr.io -u <user> --password-stdin   # token on stdin
PUSH_REF=ghcr.io/imupxuu/umami-go:2026-11-29 scripts/build-image.sh ghcr.io/imupxuu/umami-go:2026-11-29 --push
```

No container daemon is needed for the build: `crane` writes the layers and
`tools/imagetool` rewrites the runtime config (env, user, workdir, entrypoint,
healthcheck). The base is pinned by digest in `build/base-image.txt`.

## 2. Ship it

Either pull from GHCR (`docker pull ghcr.io/imupxuu/umami-go:<tag>`) or copy the
tarball and `docker load -i umami-go-docker.tar` — the loaded reference is the
same `ghcr.io/imupxuu/umami-go:<tag>`, so compose works either way.

## 3. First start

```bash
cp deploy/.env.example deploy/.env      # APP_SECRET, POSTGRES_PASSWORD, TZ, BASE_URL
cd deploy && docker compose up -d
```

On start the entrypoint runs `umamid -migrate` (27 migrations, idempotent), then
starts the Go server, which spawns Next on `127.0.0.1:3001` and proxies pages to
it. `/api/ready` answers only once the database is reachable.

The image carries its own healthcheck (`/app/container-healthcheck.sh`, a busybox
`wget` against `/api/ready`); the compose file does not override it, so there is
exactly one definition. Note the image has no `curl` — do not add a curl-based
probe.

### First-start checklist (do not skip)

1. `curl -f http://127.0.0.1:3000/api/ready` → `{"database":"up","ok":true}`
2. `curl -f http://127.0.0.1:3000/api/heartbeat` → `{"ok":true}`
3. `curl -o /dev/null -w '%{http_code}\n' http://127.0.0.1:3000/login` → `200`
4. **GeoLite2** (only if geo is wanted):
   - the `.mmdb` is **actually present** next to the compose file:
     `ls -l geo/GeoLite2-City.mmdb` (≈ 50,812,208 bytes)
   - `.env` sets `GEOLITE_DB_PATH=/geo/GeoLite2-City.mmdb` (not empty!)
   - recreate the container so it picks the env up, then
   - **send a real public IP through `/api/send` and require HTTP 200**:
     ```bash
     TOKEN=$(curl -s -X POST http://127.0.0.1:3000/api/auth/login \
       -H 'Content-Type: application/json' \
       -d '{"username":"admin","password":"umami"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
     curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:3000/api/send \
       -H 'Content-Type: application/json' -H 'User-Agent: Mozilla/5.0 (X11; Linux x86_64) Chrome/124.0' \
       -H 'X-Forwarded-For: 81.2.69.142' \
       -d '{"type":"event","payload":{"website":"<website-uuid>","name":"geo-check"}}'
     # 200 = geo database loaded. 500 = the file is missing or GEOLITE_DB_PATH is empty
     #       (that is exactly how production silently lost every /api/send in stage 7).
     ```
     Then check the row's country in the session list and delete the test data.

## 4. Environment variables

| Variable | Required | Meaning |
|---|---|---|
| `DATABASE_URL` | yes | PostgreSQL DSN |
| `APP_SECRET` | yes | `openssl rand -hex 32`; signs JWTs and salts the deterministic session ids |
| `TWO_FACTOR_ENCRYPTION_KEY` | for 2FA | 64 hex chars; encrypts TOTP secrets |
| `TZ` | recommended | **Must be identical for Go and Next** (see below). Image default `UTC` |
| `PORT` | no | public port (default 3000) |
| `FRONTEND_PORT` | no | private Next port (default 3001) |
| `BASE_URL` | no | public URL, used for share links |
| `BASE_PATH` | no | serve the whole app under a sub-path |
| `FORCE_SSL` | no | adds HSTS |
| `GEOLITE_DB_PATH` | no | path to `GeoLite2-City.mmdb`; empty keeps the no-geo behaviour |
| `DB_MAX_CONNS` / `DB_MIN_CONNS` | no | pgx pool bounds (defaults 10 / 0) |
| `LOG_FORMAT` | no | `json` (container default) or `text` |
| `LOG_LEVEL` | no | `debug` / `info` / `warn` / `error` |
| `DISABLE_BOT_CHECK` | no | set (any non-empty value) to accept bot user agents |
| `SKIP_LOCATION_HEADERS` | no | ignore `cf-ipcountry` & friends |
| `IGNORE_IP` | no | comma-separated IPs/CIDRs to drop |
| `CLOUD_MODE`, `DISABLE_LOGIN`, `DISABLE_TELEMETRY`, `DISABLE_UPDATES`, `PRIVATE_MODE` | no | feature switches mirrored from the reference |

## 5. Time zone (important)

The collection session and visit ids are UUIDv5 hashes over a salt whose period
start is computed **in the process time zone**. If Go and Next disagree about
`TZ`, the same visitor is minted two different session ids. The image sets one
`TZ` for both (the Go process exports it to the child it spawns), and
`docker-compose.yml` passes the same value through. Leave it at `UTC` unless the
whole deployment shares another zone.

## 6. GeoLite2

**The database file is not in the image.** It has to be copied to the host and
mounted — the deploy step that stage 7 missed, which made every public-IP
`/api/send` answer 500 in production until the file was put in place. The
first-start checklist above makes this a required step.


Drop `GeoLite2-City.mmdb` next to the compose file (`./geo/`) or set
`GEOLITE_DIR`; the compose file mounts it read-only at `/geo` and the image
points `GEOLITE_DB_PATH` there. With the database present, public IPs resolve
country/region/city exactly like the reference; private and invalid IPs are
never looked up; with no database a public request keeps the reference's 500.

## 7. Rollback

```bash
# previous tag still loaded or in GHCR
UMAMI_GO_IMAGE=ghcr.io/imupxuu/umami-go:<previous> docker compose up -d
```

Migrations are forward-only. Before upgrading, take `pg_dump`:

```bash
docker exec <db-container> pg_dump -U umami umami > umami-$(date +%F).sql
# restore: docker exec -i <db-container> psql -U umami umami < umami-2026-11-29.sql
```

Rolling back the image without restoring the dump is only safe when the older
image already knows every migration the newer one applied (the runner records
names and refuses to go backwards implicitly).

## 8. Resource limits

`deploy/docker-compose.yml` caps Postgres at 320 MB / 0.5 CPU and the app at
640 MB / 0.9 CPU, sized for a 1.6 GB host. Also set `--memory`/`--cpus` when
running outside compose.
