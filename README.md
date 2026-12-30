# InfraWatch

InfraWatch is an observability platform for infrastructure you own or operate. This local slice collects Linux CPU and memory measurements and checks an explicitly configured HTTP lab service. Repeated failures open one incident. The first successful sample resolves that incident, and subsequent failures can open a new one.

## Run locally

Requirements are Linux and a supported Go 1.26 or later toolchain. Python 3 runs the local fixture. No external service or account is required.

```sh
go test ./...
go build -trimpath -o bin/infra-watch .
python3 scripts/verify-local.py bin/infra-watch
```

The verification script observes the compiled process against a disposable loopback HTTP server. It checks real Linux CPU and memory readings, temporarily returns HTTP 503, verifies that one incident opens and checks that recovery resolves the same incident.

For an existing lab service listening on port 8788, run:

```sh
./bin/infra-watch -target http://127.0.0.1:8788/health
curl -fsS http://127.0.0.1:8787/api/v1/status
curl -fsS http://127.0.0.1:8787/metrics
```

The default sample interval is one second. Tune it with `-interval`, with a minimum of 100 ms. Set consecutive failed checks with `-failures`, default 2. Each check has a 750 ms timeout and accepts any HTTP 2xx status. The latest status is `unknown` before the first check, `up` on success, `unexpected_status` on non-2xx, or `unreachable` on network error or timeout.

## Architecture

```mermaid
flowchart LR
  Proc[Linux /proc] --> Collector[Sequential sampler]
  Lab[Owned loopback HTTP service] --> Collector
  Collector --> Incidents[Threshold and incident history]
  Incidents --> API[Status JSON and Prometheus scrape]
```

CPU usage uses the busy tick delta divided by the total delta. Idle and I/O wait count as idle. Linux guest ticks already appear in user and nice, so the sampler excludes the separate guest counters from the sum. A missing interval, reset or invalid counter produces JSON `null` and omits the corresponding series. Memory usage is `(MemTotal - MemAvailable) / MemTotal`.

The service keeps the latest sample and up to 32 incidents in memory. It starts with empty state on each restart. Incident times record detection and recovery as observed by the sampler.

## API

| Method and route | Response |
|---|---|
| `GET /health/live` | HTTP 204 while the process can respond. |
| `GET /api/v1/status` | HTTP 200 with the latest sample and bounded incident history. |
| `GET /metrics` | HTTP 200 with gauges for target availability, an open incident, CPU usage ratio and memory usage ratio. Gauges for unavailable measurements are omitted. |

The JSON incident includes an integer ID, detected cause and opening timestamp. The resolution timestamp appears after recovery. The status route is read-only.

## Scope

This version is a single-process lab service. The listener and target accept explicit loopback IP literals. The probe disables redirects and proxy use. See [SECURITY.md](SECURITY.md) for the trust boundary.

Release work includes enrolled agents, durable storage and recovery, scoped access, hybrid ingestion, statistical detection, dashboards, approved remediation, and measured performance. Follow the AION portfolio release backlog before expanding deployment scope.
