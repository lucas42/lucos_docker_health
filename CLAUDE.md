# CLAUDE.md — lucos_docker_health

## Overview

A Go binary that runs on each Docker host, reads healthcheck status from the Docker socket, and reports to `lucos_schedule_tracker` every 60 seconds (push model). There is no HTTP server — this service only ever makes outbound HTTP requests.

See [ADR-0001](docs/adr/0001-push-model-via-schedule-tracker.md) for the architectural decision.

## Language

Go. Single binary, no CGO (`CGO_ENABLED=0`), suitable for a scratch/distroless image.

## Architecture

Push model: the binary polls Docker, then POSTs to `SCHEDULE_TRACKER_ENDPOINT` with a JSON payload containing `system`, `frequency`, and `status` (`"success"` or `"error"`). No inbound ports. No state persisted.

Each poll also reads every disk's kernel I/O error counter (`/sys/block/*/device/ioerr_cnt`, needs no extra mounts or privileges) and reports it as a separate job, `<job_name>-disk`. A disk fails on 10 errors within 24 hours and recovers after 24 hours without a new one; the history is in memory, so a restart clears it. Hosts with no counters (SD cards) send no `-disk` report (#118).

Containers without a configured healthcheck are ignored, except for the "Stuck paused" check (paused on 3 consecutive polls), which covers every container. An `unhealthy` status with `FailingStreak` 0 is not counted: Docker sets it on a paused container, and keeps it for one healthcheck interval after unpause, without any probe having failed (#117).

## Docker socket

The Docker socket is mounted read-only (`/var/run/docker.sock:/var/run/docker.sock:ro`). The binary only calls `ContainerList` and `ContainerInspect` — no write operations.

## Environment variables

| Variable | Required | Description |
|---|---|---|
| `SYSTEM` | Yes | Owning system name (e.g. `lucos_docker_health`) — sent as `system` in the v2 schedule_tracker payload |
| `HOSTDOMAIN` | Yes | Host domain (e.g. `avalon.s.l42.eu`) — prefix before first `.` is used as `job_name` in the v2 payload (e.g. `avalon`) |
| `SCHEDULE_TRACKER_ENDPOINT` | Yes | Full URL to the `/v2/report-status` endpoint |
| `REPORT_FREQUENCY` | No | Reporting interval in seconds (default: 60) |

`SYSTEM`, `HOSTDOMAIN`, and `SCHEDULE_TRACKER_ENDPOINT` are provided by lucos_creds with per-host values.

## Local testing

Always build and run the container locally before pushing. The full CI build+deploy cycle takes 10+ minutes; a local test catches startup failures in ~2 minutes.

```bash
# Build
docker build -t lucos_docker_health_local .

# Run (mirrors production docker-compose)
docker run --rm \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -e SYSTEM=lucos_docker_health \
  -e HOSTDOMAIN=test.local \
  -e SCHEDULE_TRACKER_ENDPOINT=http://localhost:9999/v2/report-status \
  lucos_docker_health_local
```

Expected output: the binary starts, connects to the docker socket, and attempts to POST to schedule_tracker. A connection-refused error on the dummy endpoint is fine — it means everything up to the HTTP call worked. Any other error on startup is a problem.

## Known limitations

### `restart: always` does not restart on `unhealthy` status

Docker's `restart: always` policy only restarts a container when it exits. If the binary deadlocks without crashing, the container stays running indefinitely — it will be reported as `unhealthy` (via the heartbeat healthcheck) but will not be automatically restarted.

In this scenario, the schedule_tracker stale-check provides alerting coverage: if the binary stops reporting, the check goes stale after 180 seconds (3× the 60s frequency) and monitoring flags it. Manual intervention (e.g. `docker restart lucos_docker_health_app`) is then required.

This is a known, accepted limitation — a deadlock-without-exit failure mode is low probability for a simple poll-and-POST binary.

## Tests

`crashloop_test.go`, `paused_test.go` and `disk_test.go` cover the crash-loop, stuck-paused and disk-error detectors' state machines and the `FailingStreak` rule (`go test ./...`), run in CI via a `test` job. The rest of the binary is small and straightforward; coverage there is provided by CI build verification and production monitoring (stale-check via schedule_tracker).

## Architectural reviews

Architectural reviews are in `docs/reviews/`.
