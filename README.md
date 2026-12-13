# ecoflow-stream-manager

A Go daemon that bridges an EcoFlow STREAM system (the Stream AC 5000) to
MQTT with Home Assistant autodiscovery: a `capture` command that confirms the
register map, and a `serve` command that polls the device, shows the latest
reading on a status page and publishes it to an MQTT broker. With
`CONTROL_ENABLED=true`, `serve` also applies timed charge and discharge
windows that Home Assistant sends over MQTT; otherwise it only reads the
device. It talks to the device over local Modbus TCP only, never the
EcoFlow cloud.

## Make targets

| Target | What it does |
|---|---|
| `make build` | Compile the binary to `bin/ecoflow-stream-manager`, stamped with `VERSION` from the make command line, e.g. `make build VERSION=v0.2.0` (default `dev`) |
| `make vet` | `go vet ./...` |
| `make test` | Run every package's tests except the e2e suite (and the real-broker MQTT tests too if `MQTT_TEST_BROKER_URL` is exported) |
| `make test-e2e` | Run the end-to-end suite in `e2e/` |
| `make test-mqtt` | Run the real-broker MQTT tests; needs `MQTT_TEST_BROKER_URL` on loopback |
| `make lint` | Run golangci-lint, installing the pinned version into `bin/` on first use |
| `make fmt-check` | Fail if any Go file needs `gofmt` |
| `make image` | Build the container image `ecoflow-stream-manager:$(VERSION)` for this machine |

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
`--version` prints the build's version, which the status page and the
`serve starting` log line also show.
Polling, telemetry and the HTTP surface are specified in
[`docs/specs/03-polling.md`](docs/specs/03-polling.md),
[`docs/specs/04-telemetry.md`](docs/specs/04-telemetry.md) and
[`docs/specs/05-serve.md`](docs/specs/05-serve.md).

## MQTT and Home Assistant

`serve` publishes the reading to an MQTT broker with Home Assistant
discovery, configured by seven variables (see `.env.dist`):
`MQTT_BROKER_URL`, `MQTT_USERNAME`, `MQTT_PASSWORD`, `MQTT_CLIENT_ID`,
`MQTT_TOPIC_PREFIX`, `HA_DISCOVERY_PREFIX` and `HA_OBJECT_ID_PREFIX`. It
connects only with `MODE=live` and `MQTT_BROKER_URL` set; live mode without a
broker URL leaves MQTT off. Mock mode never connects to a broker: it
publishes into a discarding publisher, whose messages show in the log with
`LOG_LEVEL=debug`.

Topics and unique IDs are keyed by a device ID, the first 12 hex characters
of the `sha256` of the serial number, so the serial never appears on the
broker. Home Assistant gets one device with 38 entities, 14 of them enabled
by default; the other 24 are disabled by default (mostly diagnostics);
enable them in Home Assistant.

The grid port entities measure the unit's own AC connection to the house
circuit, not the house's meter. Use them as the Energy dashboard's grid
consumption and return only if nothing else in the house draws from or feeds
the grid. Topics, entities, payloads and availability are in
[`docs/specs/07-mqtt-home-assistant.md`](docs/specs/07-mqtt-home-assistant.md).

## Device control

`CONTROL_ENABLED` (default `false`) turns on device control. Home Assistant
publishes a plan of up to 48 timed windows, each `charge` or `discharge` at
a power with an end time, on `<MQTT_TOPIC_PREFIX>/<device id>/plan/set`;
plans come only over MQTT, never over HTTP. `serve` runs the plan on its own
clock and writes only the control point, the battery target and the
heartbeat, holding control only inside a window and releasing it at the
window's end, on failure and at shutdown; if the daemon dies, the device's
watchdog drops the override within about 65 s. A window above
`CONTROL_MAX_CHARGE_POWER` (default 1000 W) or
`CONTROL_MAX_DISCHARGE_POWER` (default 800 W) is rejected, never reduced.
Home Assistant gets eight control entities, among them a Cancel plan
button, and the status page a read-only Control section. In live mode
control needs `MQTT_BROKER_URL`; in mock mode it runs against a behavioural
simulator of the device. `mock-device` serves that simulator on loopback on
its own:

```sh
make build
./bin/ecoflow-stream-manager mock-device --listen 127.0.0.1:5020
```

Restrict who may publish to the plan topics on the broker before enabling
control. The plan format, reconcile rules, Home Assistant examples, failure
modes and the owner's live checklist are in
[`docs/specs/08-device-control.md`](docs/specs/08-device-control.md).

## Container image

`serve` is packaged as `ghcr.io/gsdevme/ecoflow-stream-manager` (distroless,
non-root, `linux/amd64` and `linux/arm64`). Releases publish it, tagged
`vX.Y.Z` and `latest`. The image runs in mock mode by default, so a local
build needs no device:

```sh
make image
docker run --rm -p 8080:8080 ecoflow-stream-manager:dev
```

Polling the real device from a container needs `MODE=live`, `DEVICE_HOST`
and the command `serve --live`. Defaults, configuration, publishing and the
reference deployment shape are in
[`docs/specs/06-container.md`](docs/specs/06-container.md).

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
- [`docs/specs/06-container.md`](docs/specs/06-container.md): the container
  image, its defaults, build and publishing, and the reference deployment
  shape.
- [`docs/specs/07-mqtt-home-assistant.md`](docs/specs/07-mqtt-home-assistant.md):
  MQTT topics, Home Assistant entities and payloads, availability, the broker
  client, and testing against a broker.
- [`docs/specs/08-device-control.md`](docs/specs/08-device-control.md): device
  control: the plan, reconcile in the poll loop, the mock device simulator,
  Home Assistant examples, failure modes and the owner's live checklist.
- [`docs/specs/REQUIREMENTS.md`](docs/specs/REQUIREMENTS.md): requirement IDs
  with pointers to the code.
