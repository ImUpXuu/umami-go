# umami-go documentation

| Document | Contents |
|---|---|
| [`api-inventory.md`](api-inventory.md) | every upstream endpoint, its auth and whether this server implements it |
| [`deployment.md`](deployment.md) | image build, GHCR, compose, first start, env vars, TZ, rollback |
| [`operations.md`](operations.md) | health/readiness, structured logs, pool sizing, slow queries, load smoke |
| [`geo.md`](geo.md) | GeoLite2 location of the database, refresh, behaviour matrix |

## Repo map

```
cmd/umamid/            server entrypoint (-migrate, container supervision)
internal/config/       environment parsing and validation
internal/db/           pgx pool + migration runner (27 vendored prisma migrations)
internal/httpx/        JSON/error envelope, validation, access logging
internal/auth/         bcrypt, JWT, AES-GCM, API keys, share tokens
internal/permissions/  the reference permission and team-rank matrices
internal/models/       wire-format row types
internal/queries/      SQL ported from src/queries/**
internal/ingest/       /api/send, /api/batch, /api/record (identity, geo, bot gate)
internal/httpapi/      chi router, middleware, handlers, page hosting
internal/frontend/     reverse proxy to the Next standalone build
tools/loadgen/         /api/send load smoke
tools/imagetool/       daemonless image config writer
Dockerfile             multi-stage image (Go builder + node:22-alpine runtime)
docker-compose.yml     single-image deployment with PostgreSQL
deploy/                target-host compose, env template
scripts/               dev bootstrap, run/serve helpers, harnesses, image build
```

## Gates

The suites that must stay green (see the stage reports in `~/workspace/notes/`):

```bash
# upstream API suite (279) and the stage 1–5 regression subset (270)
cd ~/workspace/builds/umami-ref
PLAYWRIGHT_BASE_URL=http://127.0.0.1:3300 API_ALLOW_DESTRUCTIVE=1 API_COVERAGE=report \
  node node_modules/@playwright/test/cli.js test -c playwright.api.config.ts

# browser e2e subset against the Go+Next combination
UMAMI_PASSWORD=umami-e2e-password PLAYWRIGHT_BASE_URL=http://127.0.0.1:3901 \
  PLAYWRIGHT_SKIP_WEB_SERVER=1 node node_modules/@playwright/test/cli.js test -c playwright.config.ts \
  tests/e2e/login.spec.ts tests/e2e/website.spec.ts tests/e2e/api-board.spec.ts \
  tests/e2e/api-team.spec.ts tests/e2e/api-user.spec.ts tests/e2e/api-website.spec.ts

# differential harnesses (each rebuilds both diff databases first)
python3 scripts/diff-stage2.py
python3 scripts/diff-stage3.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200
python3 scripts/diff-stage4.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200
python3 scripts/diff-stage5.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200

# Go gates
go test ./... && go vet ./... && golangci-lint run ./...
```
