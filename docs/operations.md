# Operations: observability, health, performance

## Health and readiness

| Path | Meaning |
|---|---|
| `GET /api/heartbeat` | process is up (matches the reference's `{ok:true}`) |
| `GET /api/ready` | process is up **and** the database answers; `503` with the error otherwise |

`/api/ready` is ours, not part of the upstream API: the container healthcheck
and any orchestrator probe use it, because a container that cannot reach
PostgreSQL must not receive traffic.

## Structured logging

`LOG_FORMAT=json` (the container default) emits one JSON object per request on
stderr:

```json
{"time":"2026-11-29T06:14:58Z","level":"INFO","msg":"http","method":"GET",
 "path":"/login","route":"","status":200,"bytes":10059,"duration_ms":591.5,
 "ip":"","user_agent":"curl/8.5.0"}
```

Levels: `INFO` for 2xx/3xx, `WARN` for 4xx, `ERROR` for 5xx. Health probes are
not logged. `LOG_LEVEL=debug` also emits startup detail. Set `LOG_FORMAT=text`
for a human-readable stream during development.

## Connection pool

The pgx pool is bounded by `DB_MAX_CONNS` (default 10) and warmed to
`DB_MIN_CONNS` (default 0), with a 5-minute idle / 30-minute lifetime and a
1-minute health check. On a small host set `DB_MAX_CONNS` to roughly
`web_concurrency + 2`; raising it past PostgreSQL's `max_connections` only adds
error latency.

## Slow queries and indexes

Indexes come from the reference migrations verbatim (51 across
`website_event`/`session` and the report tables), so a query the reference runs
fast runs fast here too. To inspect:

```sql
-- PostgreSQL needs the extension loaded at server start:
--   shared_preload_libraries = 'pg_stat_statements'
create extension if not exists pg_stat_statements;
select calls, round(total_exec_time::numeric,1) as total_ms,
       round(mean_exec_time::numeric,2) as mean_ms, rows,
       left(regexp_replace(query, '\s+', ' ', 'g'), 90) as q
from pg_stat_statements order by total_exec_time desc limit 12;
```

The compose file sets conservative Postgres memory parameters
(`shared_buffers=64MB`, `work_mem=4MB`) for a 1.6 GB host.

## Ingest write path (stage-7 follow-up)

`/api/send` used to commit once per statement, so its ceiling was the
database's single-row commit rate (measured ~900/s with fsync on, `dbbench`).
Now:

- the whole write set of one request runs in **one transaction**;
- `WriteBatcher` groups up to 32 concurrent requests into **one transaction**,
  so one WAL fsync covers a batch. Each handler still returns only after its
  rows are committed (read-your-writes is unchanged); if a batched commit fails,
  every job is retried on its own so only the failing request reports an error.
  `UMAMI_WRITE_BATCHERS` sets the number of flushers (default 4, `0` disables).
- UA parsing (`BrowserName`/`DetectOS`/`DeviceType`) and the bot check are
  memoised in bounded caches (4096 entries, cleared wholesale when full);
- the decoded payload is passed straight from validation into the collector
  instead of being re-marshalled/unmarshalled;
- the ingest website-existence check is cached for 5 s (a create/delete is
  picked up within that window);
- the CSP header string is built once at startup;
- `GOGC=400` / `GOMEMLIMIT=64MiB` (image and compose defaults) cut GC CPU
  roughly in half while keeping RSS bounded.

Measured effect is in `~/workspace/notes/umami-go-perf-brand.md`.

## Load smoke

`tools/loadgen` posts to `/api/send` from Go (a scripted client maxes out before
the server does):

```bash
go run ./tools/loadgen -url http://127.0.0.1:3200 -website <uuid> -n 5000 -c 100
# → sent 5000 in ...s = ... rps, errors 0
#   p50 ... p95 ... p99 ...
```

Run it against a disposable database: every request writes a row.

## Graceful shutdown

SIGTERM stops accepting, lets in-flight requests finish (15 s budget), then
closes the pool and terminates the Next child. In the container, `docker stop`
sends SIGTERM to PID 1, which is the Go process.
