# Tavrel

Lightweight, self-hosted observability for OpenTelemetry traces and logs.

[![CI](https://img.shields.io/github/actions/workflow/status/ztmbuilds/tavrel/ci.yml?branch=master&style=flat-square&label=CI)](https://github.com/ztmbuilds/tavrel/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/ztmbuilds/tavrel?style=flat-square)](https://github.com/ztmbuilds/tavrel/releases)
[![License](https://img.shields.io/github/license/ztmbuilds/tavrel?style=flat-square)](LICENSE)

![Tavrel trace detail view showing the trace waterfall](.github/assets/trace-waterfall.png)

Tavrel is a self-hosted trace and log explorer. It is one Go binary with an embedded web UI and a local SQLite database: point any OpenTelemetry SDK or Collector at it and investigate requests in the browser. One binary, one data file. There is no Kafka, Elasticsearch, or Tempo to operate, and no hosted account.

Tavrel is early software (0.x). Breaking changes land in minor releases; see [CHANGELOG.md](CHANGELOG.md).

## Table of contents

- [Features](#features)
- [Quick start](#quick-start)
- [Usage](#usage)
- [Configuration](#configuration)
- [Operations](#operations)
- [Development](#development)
- [Scope and limitations](#scope-and-limitations)
- [License](#license)

## Features

- **Overview** — trace volume, error rate, active services, recent failed traces, and error logs for the selected time window.
- **Traces** — filter by service, environment, status, duration, and time; search by root operation or trace ID; live refresh and cursor pagination.
- **Trace detail** — a waterfall with call depth, service colors, and the originating error, plus a span panel for attributes, events, links, and logs.
- **Spans** — find slow or failing operations across traces.
- **Logs** — search log bodies, filter by level, service, environment, and time, and jump to the owning trace.
- **Services** — a topology derived from parent-child spans, with jump-offs to traces and logs.
- **Ergonomics** — URL-persisted filters and time range, keyboard navigation, copy controls, and a responsive layout.

## Quick start

### Requirements

- Docker with the Compose plugin
- Ports `5678`, `4318`, and `4317` available
- `linux/amd64` or `linux/arm64` container support

### Start Tavrel

Download the Compose file from the [latest release](https://github.com/ztmbuilds/tavrel/releases/latest) and start the stack:

```sh
curl -fsSLo compose.yaml https://github.com/ztmbuilds/tavrel/releases/latest/download/compose.yaml
docker compose up -d
```

Open [http://localhost:5678](http://localhost:5678). Send OTLP telemetry to the host on port `4318` (HTTP) or `4317` (gRPC).

Verify the server is up:

```sh
curl -i http://localhost:5678/healthz
```

It returns `204 No Content`. If the container does not start, check `docker compose logs -f tavrel`.

| Port     | Purpose        |
| -------- | -------------- |
| `5678` | Web UI and API |
| `4318` | OTLP/HTTP      |
| `4317` | OTLP/gRPC      |

Telemetry is stored in the default `tavrel_tavrel-data` volume at `/data`. The image is published as `ghcr.io/ztmbuilds/tavrel` for `linux/amd64` and `linux/arm64`.

To pin a release, create a `.env` next to `compose.yaml`:

```dotenv
TAVREL_VERSION=0.2.0
```

`latest` tracks the newest stable release. `TAVREL_VERSION` is read by Compose, not by the binary.

Stop Tavrel with `docker compose down`. `docker compose down -v` also deletes the volume and all telemetry.

## Usage

### Send telemetry

Point an OpenTelemetry exporter at Tavrel. For OTLP/HTTP:

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_SERVICE_NAME=checkout
export OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=staging
```

For OTLP/gRPC, use port `4317` and `OTEL_EXPORTER_OTLP_PROTOCOL=grpc`. OTLP/HTTP accepts protobuf or JSON and optional gzip compression.

Use an address your service can reach; `localhost` works when the service runs on the same host as Tavrel.

Services are identified by `service.name`. The environment is read from `deployment.environment.name`; `deployment.environment` is accepted for older instrumentation.

An existing OpenTelemetry Collector can forward with an `otlphttp` or `otlp` exporter pointed at the same host and port.

If `INGEST_TOKEN` is set, exporters must send it as `X-API-Key` (HTTP) or `x-api-key` metadata (gRPC). For the OpenTelemetry SDKs:

```sh
export OTEL_EXPORTER_OTLP_HEADERS=x-api-key=<token>
```

### HTTP API

The UI is a client of the JSON API under `/api/v1`. Data routes (traces, trace detail, spans, span links, logs, services, service graph, stats, and environments) are read-only; the auth routes handle login and logout. When `AUTH_TOKEN` is set, send `Authorization: Bearer <token>`. Routes are defined in [`internal/api/server.go`](internal/api/server.go).

### CLI

| Command                | Purpose                                                      |
| ---------------------- | ------------------------------------------------------------ |
| `tavrel`             | Start the server                                             |
| `tavrel version`     | Print version, commit, and build date                        |
| `tavrel healthcheck` | Check the local app port; used by the container health check |

## Configuration

`compose.yaml` reads these from the environment or a `.env` file. Copy [.env.example](.env.example) to `.env` and adjust.

| Variable                  | Default     | Purpose                                                  |
| ------------------------- | ----------- | -------------------------------------------------------- |
| `APP_PORT`              | `5678`    | Web UI and API port                                      |
| `OTLP_HTTP_PORT`        | `4318`    | OTLP/HTTP ingest port                                    |
| `OTLP_GRPC_PORT`        | `4317`    | OTLP/gRPC ingest port                                    |
| `RETENTION_DAYS`        | `30`      | Delete telemetry older than this; `0` keeps everything |
| `WORKER_COUNT`          | `4`       | Concurrent ingest workers                                |
| `OTLP_MAX_REQUEST_SIZE` | `8388608` | Maximum decompressed OTLP request body in bytes (8 MiB)  |
| `AUTH_TOKEN`            | empty       | Protect the UI and API; empty disables authentication    |
| `INGEST_TOKEN`          | empty       | Require `X-API-Key` / `x-api-key` on OTLP ingest     |

`AUTH_TOKEN` and `INGEST_TOKEN` must be 16–512 printable ASCII characters with no whitespace. An invalid value stops startup.

The database path is fixed at `data/store.db` (`/data/store.db` in the container). `DB_PATH` and `TASK_QUEUE_SIZE` were removed in 0.2.0 and are no longer configurable.

### Authentication and security

The UI/API and the OTLP receivers use separate tokens.

- **`AUTH_TOKEN`** protects the UI and `/api/v1`. Open the UI and enter the token, or send `Authorization: Bearer <token>` to the API. A successful login sets a seven-day session cookie. Rotating the token invalidates existing sessions.
- **`INGEST_TOKEN`** protects OTLP ingest. HTTP exporters send `X-API-Key`; gRPC exporters send the same value as `x-api-key` metadata.

If both are empty, Tavrel is open. Keep the ingest ports on a trusted network or set `INGEST_TOKEN` before exposing them.

> [!WARNING]
> Tavrel has no built-in TLS and no user accounts. The token is shared by everyone who can reach the UI, and telemetry is stored as received. Run Tavrel on a trusted network or behind a TLS-terminating reverse proxy; do not expose it directly to the public internet.

## Operations

### Data

Tavrel stores telemetry in a SQLite database at `/data/store.db`. The container runs as a non-root user with a read-only root filesystem; `/data` is the durable path. The default Compose volume is `tavrel_tavrel-data`.

`docker compose down` keeps the volume. `docker compose down -v` deletes it and all telemetry.

### Backup and restore

Stop the container before copying the database so SQLite is consistent:

```sh
docker compose stop tavrel
docker run --rm \
  -v tavrel_tavrel-data:/data \
  -v "$PWD":/backup \
  alpine tar czf "/backup/tavrel-$(date +%F).tgz" -C /data .
docker compose start tavrel
```

To restore, stop the container, replace the volume contents, and start it again:

```sh
docker compose stop tavrel
docker run --rm \
  -v tavrel_tavrel-data:/data \
  -v "$PWD":/backup \
  alpine sh -c 'rm -rf /data/* && tar xzf /backup/tavrel-YYYY-MM-DD.tgz -C /data'
docker compose start tavrel
```

Replace `tavrel-YYYY-MM-DD.tgz` with the archive name. The volume name assumes the `tavrel` Compose project from the provided file. Restoring replaces the current database.

### Retention

`RETENTION_DAYS` deletes traces, spans, and logs older than the configured age. The period is also the cleanup interval: cleanup runs at startup and then once per period, so data can outlive the window until the next sweep. Logs attached to a live trace are kept until that trace expires; unreferenced resources are pruned after a one-hour grace period. `0` disables retention.

### Upgrading

```sh
docker compose pull
docker compose up -d
```

Migrations run automatically at startup. Back up the volume before upgrading: migrations are forward-only, so rolling back the binary after a migration requires restoring the backup. Pin `TAVREL_VERSION` if you need reproducible installs.

### Reverse proxy

Terminate TLS at the proxy and forward the UI/API to port `5678`. Forward OTLP/HTTP to `4318`; exporters send to `/v1/traces` and `/v1/logs` under the endpoint you configure. gRPC ingest on `4317` needs HTTP/2 end to end.

Set `X-Forwarded-Proto: https` on proxied requests so session cookies are issued as `Secure`.

## Development

### Requirements

- Go 1.26 or newer (see [`go.mod`](go.mod))
- Node.js 24 and pnpm 11.5.3 (Corepack)
- `air` for backend live reload (`go install github.com/air-verse/air@latest`)
- Docker (optional; required for the local image)

### Commands

| Command                 | Purpose                                                             |
| ----------------------- | ------------------------------------------------------------------- |
| `make install`        | Install frontend dependencies with pnpm                             |
| `make dev`            | Run Vite on `:5173` and the backend on `:5678` with live reload |
| `make build`          | Build the frontend into the Go binary and compile `tmp/main`      |
| `make test`           | Run Go tests                                                        |
| `make vet`            | Run `go vet ./...`                                                |
| `make check-frontend` | Run ESLint and `vue-tsc` for `web/`                             |
| `make compose-dev`    | Build `tavrel:local` and start the Compose stack                  |
| `make clean`          | Remove build outputs                                                |

Run `make install` once before `make dev` or `make build`.

`make dev` serves the UI at [http://localhost:5173](http://localhost:5173); Vite proxies `/api/v1` to the backend. `make build` embeds `internal/web/dist` into the binary via `go:embed`, so run it after frontend changes. Start the built binary with `./tmp/main`.

Format frontend changes with `pnpm --dir web format`; `make check-frontend` runs ESLint and `vue-tsc`. See the [`Makefile`](Makefile) for the full command set.

To build and run the image locally:

```sh
make compose-dev
docker run --rm tavrel:local version
```

### Layout

| Path                  | Contents                             |
| --------------------- | ------------------------------------ |
| `cmd/tavrel`        | Entry point and CLI                  |
| `internal/api`      | HTTP API, auth, and query handlers   |
| `internal/otlp`     | OTLP/HTTP and OTLP/gRPC receivers    |
| `internal/pipeline` | Ingest queue and processors          |
| `internal/store`    | SQLite store and migrations          |
| `internal/web`      | Embedded UI handler and built assets |
| `web/`              | Vue 3, Vite, and Tailwind frontend   |

## Scope and limitations

Tavrel is intentionally small. It does not provide:

- **High availability.** It runs as a single node with a local SQLite file; there is no clustering, replication, or failover.
- **A full APM.** It accepts traces and logs only. There are no metrics, alerting, SLOs, profiling, RUM, or session replay.
- **Multi-user access control.** Authentication is a shared token per surface, with no SSO, RBAC, audit trail, or per-user accounts.
- **Built-in TLS.** There is no TLS listener; terminate TLS at a reverse proxy.
- **Continuous retention.** Cleanup runs at startup and once per retention period, not continuously.
- **A query language or saved views.** Filters live in the URL; there is no ad-hoc query surface.

It is a good fit for a developer or small team running a handful of services on their own infrastructure, especially for development and staging. It is not a fit for compliance-sensitive, multi-tenant, or production-scale always-on observability.

## License

Apache License 2.0. See [LICENSE](LICENSE).
