# ecoflow-stream-manager

A Go daemon that bridges an EcoFlow STREAM system (the Stream AC 5000) to MQTT
with Home Assistant autodiscovery. It talks to the device over local Modbus
TCP only, never the EcoFlow cloud.

## Make targets

| Target | What it does |
|---|---|
| `make build` | Compile the binary to `bin/ecoflow-stream-manager` |
| `make vet` | `go vet ./...` |
| `make test` | Run every package's tests except the e2e suite |
| `make test-e2e` | Run the end-to-end suite in `e2e/` |
| `make lint` | Run golangci-lint, installing the pinned version into `bin/` on first use |
| `make fmt-check` | Fail if any Go file needs `gofmt` |

## Mock and live

Configuration comes from environment variables, listed with their defaults in
`.env.dist`; copy it to `.env` for local runs.

- `MODE=mock` (the default) needs no hardware and no network: a loopback mock
  device stands in for the Stream. Tests and CI always run in mock mode.
- `MODE=live` talks to the real device at `DEVICE_HOST` and also needs the
  `--live` flag on the same invocation. Only the owner runs live.

The `capture` command will be documented in `docs/specs/02-capture.md`.
