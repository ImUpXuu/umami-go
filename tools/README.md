# tools

Development-only helpers. They are separate modules / small programs and are not
part of the server binary.

| Tool | Purpose | Run |
|---|---|---|
| `loadgen` | `/api/send` load smoke: achieved RPS, error count, latency percentiles | `go run ./tools/loadgen -url http://127.0.0.1:3200 -website <uuid> -n 5000 -c 100` |
| `imagetool` | Daemonless image config writer used by `scripts/build-image.sh` (env, user, workdir, entrypoint, healthcheck, docker-save tar, `--inspect`) | `go build -o ~/workspace/tools/bin/imagetool ./tools/imagetool` (module of its own) |

`imagetool` lives in its own module so the server's `go.mod` does not carry
`go-containerregistry`; build it from inside `tools/imagetool`.
