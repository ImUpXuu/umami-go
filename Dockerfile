# syntax=docker/dockerfile:1.7
#
# Single-image deployment: the Go server and the unchanged Next.js standalone
# build in one container, one exposed port.
#
#   stage 1  gobuilder  compiles cmd/umamid (static, no cgo)
#   stage 2  runtime    node:22-alpine + the binary + the assembled web bundle
#
# The Next build itself is NOT run here: it needs the full pnpm workspace and
# several minutes, and the owner's host has 1.6 GB of RAM. Build the bundle on a
# development machine with scripts/build-web-bundle.sh and put it in ./build/web
# (the helper does exactly that); this Dockerfile only assembles.
#
# TZ: both processes inherit the same TZ from the image environment. This is not
# cosmetic — the collection session/visit ids are UUIDv5 hashes over a salt whose
# period start is computed in the *process* time zone (see src/lib/crypto.ts
# getSalt). Go and Next disagreeing on TZ would mint different session ids for
# the same visitor.

ARG GO_VERSION=1.24
ARG NODE_IMAGE=node:22-alpine

FROM golang:${GO_VERSION}-alpine AS gobuilder
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN go build -trimpath -ldflags="-s -w" -o /out/umamid ./cmd/umamid

FROM ${NODE_IMAGE}
# tzdata so TZ names resolve; curl for the healthcheck; tini as PID 1 so
# signals reach both children.
RUN apk add --no-cache tzdata curl tini && addgroup -S umami && adduser -S -G umami umami

ENV NODE_ENV=production \
    TZ=UTC \
    PORT=3000 \
    FRONTEND_PORT=3001 \
    FRONTEND_URL=http://127.0.0.1:3001 \
    FRONTEND_ROOT=/app/web \
    LOG_FORMAT=json \
    DISABLE_TELEMETRY=1 \
    DISABLE_UPDATES=1 \
    SKIP_BUILD_GEO=1

WORKDIR /app
COPY --from=gobuilder /out/umamid /usr/local/bin/umamid
COPY openapi/openapi.json /app/openapi/openapi.json
# The assembled standalone bundle (server.js + node_modules + public + .next/static).
COPY build/web /app/web
COPY scripts/container-entrypoint.sh /usr/local/bin/container-entrypoint.sh
RUN chmod +x /usr/local/bin/container-entrypoint.sh && chown -R umami:umami /app

USER umami
EXPOSE 3000
HEALTHCHECK --interval=10s --timeout=3s --start-period=40s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${PORT}/api/ready" || exit 1

ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/container-entrypoint.sh"]
