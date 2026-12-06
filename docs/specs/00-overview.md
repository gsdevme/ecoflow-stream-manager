# 00 — Overview

`ecoflow-stream-manager` will bridge an EcoFlow STREAM system to MQTT with
Home Assistant autodiscovery. The supported device is the Stream AC 5000,
reached over local Modbus TCP only, never the EcoFlow cloud.

This page says what exists today and what does not. Requirement IDs live in
[`REQUIREMENTS.md`](REQUIREMENTS.md).

## What exists

- **Project skeleton.** Go 1.27 module with two dependencies (`cobra` for the
  command tree, `godotenv` to load `.env`). `make build`, `vet`, `test`,
  `test-e2e`, `lint` and `fmt-check`, and a CI workflow that runs all of them
  on every pull request to `master` and again on every push to `master`, in
  mock mode. After the checks pass on `master`, release-please maintains a
  Release PR; merging it cuts the version tag, the GitHub Release and the
  changelog entry.
- **Configuration** (`internal/config`). Environment variables listed in
  `.env.dist`. `MODE` is `mock` by default; `live` needs the device host. The
  device host is printed as `REDACTED` wherever a config is logged or
  formatted.
- **Read-only Modbus TCP client** (`internal/modbus`). Function 03 (read
  holding registers) only; no code path can send a write. Errors never name
  the device's address.
- **Register map** (`internal/stream`). The 94 registers EcoFlow documents for
  the STREAM 5000 series, as one typed Go table, with decode rules for each
  type. The owner's capture of 2026-12-06 confirms 87 registers; the six
  pack 2 and pack 3 registers are `not_fitted` on this one-pack system, and
  the write-only heartbeat stays `documented`. See
  [`01-register-map.md`](01-register-map.md).
- **Mock device** (`internal/mockdevice`). A Modbus TCP server on loopback
  that serves a synthetic installation, or the words of a capture fixture. It
  answers function 03 only and counts anything else, so tests can prove no
  write was sent.
- **`capture` command.** Reads every documented register once, plus block,
  gap, SunSpec and optional second-connection probes, and writes a redacted
  JSON fixture and a plain-text summary. In mock mode it reads the mock
  device; reading the real device needs `MODE=live` and `--live` together.
  See [`02-capture.md`](02-capture.md).

## What does not exist yet

- The polling daemon and a `serve` command.
- MQTT publishing and Home Assistant discovery.
- HTTP health endpoints.
- Any control of the device: settings, limits, control point, heartbeat. No
  code writes a register.
- Typed telemetry (battery, grid and so on), built on the confirmed
  registers.
- Container images, published build artefacts and version stamping in the
  binary. Releases are tags and GitHub Releases only.

## What comes next

The owner's capture is committed, each register's status is set from it,
and the answers to the open questions are in
[`01-register-map.md`](01-register-map.md). Later designs build the daemon on
the confirmed registers only.
