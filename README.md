# ecoflow-stream-manager

A Go daemon that will bridge an EcoFlow STREAM system (the Stream AC 5000) to
MQTT with Home Assistant autodiscovery. Today it reads the device only: a
`capture` command that confirms the register map, and a `serve` command that
polls the device and shows the latest reading on a status page. It talks to the device over local
Modbus TCP only, never the EcoFlow cloud.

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

## Capture

`capture` reads every documented register once, read-only, and writes a
redacted JSON fixture plus a summary on stdout. It is how the register map is
confirmed against the real device. The procedure, fixture format and
redaction are in [`docs/specs/02-capture.md`](docs/specs/02-capture.md).

In mock mode it reads a synthetic device on loopback, so anyone can run it:

```sh
make build
MODE=mock ./bin/ecoflow-stream-manager capture --out /tmp/stream-capture.json
```

`MODE=mock` on the command line wins over any `.env`, since `.env` never
overrides a variable that is already set.

Reading the real device is for the owner only. From the repo root, with
`.env` holding `MODE=live` and `DEVICE_HOST`:

```
! make build && ./bin/ecoflow-stream-manager capture --live --out internal/stream/testdata/ac5000-capture.json
```

## Serve

`serve` polls the device continuously, read-only, and serves the latest
reading over HTTP until interrupted:

| Endpoint | What it answers |
|---|---|
| `/` | The status page: link state, tier timings, slow reads and failures by minute past the hour, typed readings, oddities and every polled register |
| `/healthz` | `200 ok` while the process runs |
| `/readyz` | `200 ready` once identity has been read and the fast tier is fresh, otherwise `503 not ready: <reason>` |

In mock mode it polls a synthetic device on loopback:

```sh
make build
MODE=mock ./bin/ecoflow-stream-manager serve
```

then open <http://localhost:8080/>. Polling the real device is for the owner
only. From the repo root, with `.env` holding `MODE=live` and `DEVICE_HOST`:

```
! make build && ./bin/ecoflow-stream-manager serve --live
```

The page is unauthenticated and, by default (`HTTP_ADDR=:8080`), listens on
all interfaces; set `HTTP_ADDR=127.0.0.1:8080` to keep it on the machine.
Polling, telemetry and the HTTP surface are specified in
[`docs/specs/03-polling.md`](docs/specs/03-polling.md),
[`docs/specs/04-telemetry.md`](docs/specs/04-telemetry.md) and
[`docs/specs/05-serve.md`](docs/specs/05-serve.md).

## Specs

- [`docs/specs/00-overview.md`](docs/specs/00-overview.md): what exists and
  what does not yet.
- [`docs/specs/01-register-map.md`](docs/specs/01-register-map.md): the 94
  documented registers with their statuses from the owner's capture, protocol
  facts, sources and the answers to the open questions.
- [`docs/specs/02-capture.md`](docs/specs/02-capture.md): the capture command.
- [`docs/specs/03-polling.md`](docs/specs/03-polling.md): the poll loop,
  tiers, failures, backoff and logs.
- [`docs/specs/04-telemetry.md`](docs/specs/04-telemetry.md): the raw view,
  the typed core, the snapshot and readiness.
- [`docs/specs/05-serve.md`](docs/specs/05-serve.md): the `serve` command,
  its configuration, endpoints and status page.
- [`docs/specs/REQUIREMENTS.md`](docs/specs/REQUIREMENTS.md): requirement IDs
  with pointers to the code.
