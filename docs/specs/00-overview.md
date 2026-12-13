# 00 — Overview

`ecoflow-stream-manager` bridges an EcoFlow STREAM system to MQTT with
Home Assistant autodiscovery, and, when `CONTROL_ENABLED=true`, applies
timed charge and discharge windows that Home Assistant sends over MQTT. The
supported device is the Stream AC 5000, reached over local Modbus TCP only,
never the EcoFlow cloud.

This page says what exists today and what does not. Requirement IDs live in
[`REQUIREMENTS.md`](REQUIREMENTS.md).

## What exists

- **Project skeleton.** Go 1.27 module with three dependencies (`cobra` for
  the command tree, `godotenv` to load `.env`, `paho.golang` for MQTT).
  `make build`, `vet`, `test`, `test-e2e`, `lint` and `fmt-check`, and a CI
  workflow that runs all of them on every pull request to `master` and again
  on every push to `master`, in mock mode, plus an `mqtt` job that runs
  `make test-mqtt` against a digest-pinned Mosquitto on loopback; on every
  pull request CI also builds the container image, without pushing it.
  After the checks pass on `master`, release-please
  maintains a Release PR; merging it cuts the version tag, the GitHub
  Release and the changelog entry.
- **Configuration** (`internal/config`). Environment variables listed in
  `.env.dist`. `MODE` is `mock` by default; `live` needs the device host. The
  device host is printed as `REDACTED` wherever a config is logged or
  formatted.
- **Modbus TCP client** (`internal/modbus`). Function 03 (read holding
  registers), and function 06 (write single register) only through
  `WriteRegister`, which is reachable only through the control adapter when
  `CONTROL_ENABLED=true`; with control off every connection is held behind a
  read-only adapter with no write method. Errors never name the device's
  address.
- **Register map** (`internal/stream`). The 94 registers EcoFlow documents for
  the STREAM 5000 series, as one typed Go table, with decode rules for each
  type. The owner's capture of 2026-12-06 confirms 87 registers; the six
  pack 2 and pack 3 registers are `not_fitted` on this one-pack system, and
  the write-only heartbeat stays `documented`. See
  [`01-register-map.md`](01-register-map.md).
- **Mock device** (`internal/mockdevice`). A Modbus TCP server on loopback
  that serves a synthetic installation, or the words of a capture fixture,
  through a behavioural simulator of the control point, the heartbeat
  watchdog and the power ramp. It answers function 03, and function 06 on
  the three control registers only, and counts every request, so tests can
  prove which writes were sent. `mock-device` serves it standalone on
  loopback.
- **`capture` command.** Reads every documented register once, plus block,
  gap, SunSpec and optional second-connection probes, and writes a redacted
  JSON fixture and a plain-text summary. In mock mode it reads the mock
  device; reading the real device needs `MODE=live` and `--live` together.
  See [`02-capture.md`](02-capture.md).
- **Polling** (`internal/poller`). One goroutine reads every readable
  register over one connection in three tiers (identity once per connection,
  fast every 5 s, slow every 60 s by default), with pacing, reconnect and
  backoff, and counts slow reads and failures by minute past the hour. See
  [`03-polling.md`](03-polling.md).
- **Typed telemetry** (`internal/telemetry`). A raw view of every polled
  register, with sensitive values masked, and a typed core of 55 confirmed
  registers grouped by subsystem; readiness, staleness and odd-value checks.
  See [`04-telemetry.md`](04-telemetry.md).
- **`serve` command and HTTP surface** (`internal/server`). Runs the poller
  and a read-only HTTP server: a status page at `/`, `/healthz` and
  `/readyz`. In mock mode it polls the mock device; polling the real device
  needs `MODE=live` and `--live` together. See [`05-serve.md`](05-serve.md).
- **Container image.** `serve` packaged on distroless, non-root, `MODE=mock`
  by default, published to `ghcr.io/gsdevme/ecoflow-stream-manager`
  (`linux/amd64`, `linux/arm64`) on each release; the version shows in
  `--version`, the start-up log and the status page. See
  [`06-container.md`](06-container.md).
- **MQTT and Home Assistant** (`internal/homeassistant`,
  `internal/publisher`, `internal/mqtt`). `serve` publishes 38 discovery
  configs (14 entities enabled by default), a retained state document, and
  two availability topics, one for the bridge (also the Last Will) and one
  for the device, to an MQTT broker. It runs only with `MODE=live` and
  `MQTT_BROKER_URL`; in mock mode it publishes into a discarding publisher
  instead. See [`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md).
- **Device control** (`internal/control`, reconcile in `internal/poller`).
  With `CONTROL_ENABLED=true` (default `false`), `serve` takes a plan of
  timed charge and discharge windows from Home Assistant on an MQTT topic,
  runs it on its own clock and, inside its poll loop over its one Modbus
  connection, writes only three registers: `control_point`,
  `battery_target_power` and `heartbeat`. It holds control only inside a
  window and releases it at the window's end, on failure and at shutdown.
  Home Assistant gets eight control entities, among them a Cancel plan
  button, and the status page a Control section. Everything runs in mock
  mode against the simulator. See
  [`08-device-control.md`](08-device-control.md).

## What does not exist yet

- A JSON view of the reading.
- Any control beyond the timed windows: no settings, limits, backup reserve,
  SOC limit or app schedule is ever written.
- Deployment manifests: the deployment lives in the owner's infrastructure
  repository.

## What comes next

The owner runs a release image with `MODE=live`, `--live` and
`MQTT_BROKER_URL` pointing at their own broker, and checks the device in Home
Assistant: 14 enabled entities, the energy counters accepted by the Energy
dashboard, the readings unavailable within 3 × the fast interval when the
device drops off the network while "Device connected" reads off, and both
availability topics `offline` after a graceful stop. Then, after the
release that contains device control, the owner runs the live checklist in
[`08-device-control.md`](08-device-control.md#the-owners-live-checklist).
