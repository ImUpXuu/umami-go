# umami-go

A Go reimplementation of the [umami](https://github.com/umami-software/umami) v3.5.0
REST API. The original Next.js frontend and the browser tracker are reused unchanged;
this repository only replaces the server side.

## Status

Stages 1–6 are implemented: authentication, website CRUD, teams/users/admin,
2FA, every analytics read and extended report, ingestion, session replay,
heatmaps, boards/links/pixels/shares, MCP-less compat reports, and frontend
hosting. The upstream API suite (279 tests) passes against this server, and the
browser e2e subset passes against the Go+Next combination.

### Frontend hosting

The Go server can host the unchanged Next.js standalone build on one port:

```bash
export FRONTEND_URL=http://127.0.0.1:3900      # the Next process
export FRONTEND_ROOT=~/workspace/builds/umami-web   # its standalone dir (public/ lives here)
scripts/assemble-web.sh                        # build the standalone bundle from the Next checkout
scripts/serve-frontend.sh                      # run Next with a DATABASE_URL (reads five SSR pages)
scripts/run-local.sh                           # run Go; pages are proxied, /api/* stays in Go
```

Go answers `/api/*`, `/script.js` and `/recorder.js` itself, applies next.config's
six redirects and its `/teams/:id/:path*` and `/telemetry.js` rewrites, honours
`BASE_PATH`, and proxies everything else (pages, SSR, `/mcp`) to Next.

## Layout

```
cmd/umamid/            server entrypoint (-migrate applies migrations and exits)
internal/config/       environment parsing (APP_SECRET, DATABASE_URL, toggles)
internal/db/           pgx pool + migration runner (vendored prisma migrations)
internal/httpx/        error envelope, JSON encoding, validation collector
internal/auth/         bcrypt, HS256 JWT, AES-GCM secure tokens, API keys, share tokens
internal/permissions/  the reference permission matrix (admins/users/team roles)
internal/models/       row types with the wire-format JSON shapes
internal/queries/      SQL ported from src/queries/** of the reference
internal/ingest/       /api/send write path (identity, payload normalisation)
internal/httpapi/      chi router, middleware, handlers, page redirects/rehosting
internal/frontend/     reverse proxy to the Next standalone build + tracker files
openapi/openapi.json   copy of the v3.5.0 spec (served at /openapi.json)
docs/api-inventory.md  the 211-operation compatibility table
```

## Running

```bash
scripts/dev-bootstrap.sh                # installs Go, PostgreSQL, pnpm, prisma engine
export PATH=/opt/golang/go/bin:$PATH
export DATABASE_URL=postgresql://umami:umami@127.0.0.1:5432/umami_go
export APP_SECRET=change-me
go run ./cmd/umamid                     # migrates on start, listens on :3000
```

`CLICKHOUSE_URL` is rejected at startup: only the Postgres backend is implemented.

## Differences from the reference (intentional)

- Without a frontend configured, unknown `/api/*` paths return the JSON `not-found`
  envelope; the reference renders its Next.js HTML 404 page. With `FRONTEND_URL`
  set, unknown paths fall through to Next and match the reference.
- `/api/mcp` is not implemented in Go; when a frontend is configured the
  original Next route serves it (requires `MCP_ENABLED=1`), otherwise 404.
- Heatmap reads are implemented (stage 4) although stage 0 planned a 404 stub;
  the owner has not ruled on this yet.
