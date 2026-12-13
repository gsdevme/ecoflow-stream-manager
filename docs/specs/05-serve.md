# 05 — Serve

`serve` runs the poller (see [`03-polling.md`](03-polling.md)) and a
read-only HTTP server with a status page, a liveness probe and a readiness
probe, until it is interrupted. The poller reads with function 03, and the
HTTP server takes no request bodies and changes nothing. With
`CONTROL_ENABLED=true` it also takes timed charge and discharge windows from
the MQTT plan topic and the poller writes the three control registers (see
[`08-device-control.md`](08-device-control.md)); with control off nothing
writes to the device.

```
ecoflow-stream-manager serve [--live]
```

| Flag | Default | Meaning |
|---|---|---|
| `--live` | off | Poll the real device. Also requires `MODE=live`. |

## Modes and the two-key live rule

- **`MODE=mock`** (the default). `serve` starts the mock device on
  `127.0.0.1` at a free port, serving the same synthetic installation as
  `capture`, and polls it through the real Modbus client. `DEVICE_*`
  variables are ignored. The mock's values do not change, so the page shows
  constant values with ticking ages.
- **`MODE=live`** polls `DEVICE_HOST:DEVICE_PORT`. Only the owner runs this.

Polling the real device needs `MODE=live` **and** `--live` on the same
invocation. Either one alone is refused before any listener is bound or any
connection is dialled:

| Given | Refusal |
|---|---|
| `MODE=live` without `--live` | `serve: MODE=live also requires the --live flag` |
| `--live` without `MODE=live` | `serve: --live requires MODE=live` |

## Configuration

Besides `MODE`, the `DEVICE_*` and the `LOG_*` variables (see `.env.dist`),
`serve` uses the four polling and HTTP variables, seven MQTT variables and
three device control variables, read by `config.LoadServe`. Every invalid
variable is reported at once with the rest, and the logged config shows all
fourteen. Only `serve` reads them: `capture` loads its configuration with
`config.Load`, which leaves their defaults in place, so a bad `HTTP_ADDR`,
`MQTT_TOPIC_PREFIX` or `CONTROL_ENABLED` never stops a capture.

| Variable | Default | Rule |
|---|---|---|
| `POLL_FAST_INTERVAL` | `5s` | A Go duration from 2 s to 1 min; see the fast-interval floor in [`03-polling.md`](03-polling.md). |
| `POLL_SLOW_INTERVAL` | `60s` | A Go duration from `POLL_FAST_INTERVAL` to 1 h. |
| `POLL_PACE` | `100ms` | A Go duration from 0 to 1 s, and at most `POLL_FAST_INTERVAL` divided by the 6 fast blocks; see pacing in [`03-polling.md`](03-polling.md). |
| `HTTP_ADDR` | `:8080` | `host:port`; an empty host means all interfaces; port 0 picks a free port. |
| `MQTT_BROKER_URL` | empty (MQTT off) | Live mode only. When set: a URL with scheme `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws` or `wss`, a host, and no user information. |
| `MQTT_USERNAME` | empty | Live mode only. Any string. |
| `MQTT_PASSWORD` | empty | Live mode only. Any string. |
| `MQTT_CLIENT_ID` | `ecoflow-stream-manager` | Live mode only. 1 to 23 characters of `[0-9A-Za-z_-]`. |
| `MQTT_TOPIC_PREFIX` | `ecoflow-stream` | Every mode. Non-empty; no `+`, `#`, NUL or leading or trailing `/`. |
| `HA_DISCOVERY_PREFIX` | `homeassistant` | Every mode. As `MQTT_TOPIC_PREFIX`. |
| `HA_OBJECT_ID_PREFIX` | `ecoflow_stream` | Every mode. Lower-case letters, digits and underscores only (`^[a-z0-9_]+$`). |
| `CONTROL_ENABLED` | `false` | Every mode. Empty, `false` or `true`; anything else is an error. |
| `CONTROL_MAX_CHARGE_POWER` | `1000` | Every mode. Whole watts, 50 to 2500, a multiple of 50. |
| `CONTROL_MAX_DISCHARGE_POWER` | `800` | Every mode. Whole watts, 50 to 2500, a multiple of 50. |

The polling and HTTP variables and the three prefixes are validated in every
mode. MQTT is on only in live mode with `MQTT_BROKER_URL` set. The broker
variables are ignored in mock mode, as the `DEVICE_*` variables are. The
password and the broker host are logged as `REDACTED`, and no validation
error quotes either.

`DEVICE_TIMEOUT` (default 5 s) is the per-request timeout in live mode.

With `CONTROL_ENABLED=true` two cross-checks apply:

- in live mode without `MQTT_BROKER_URL` start-up is refused with
  `CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode`, since a plan can
  only arrive over MQTT;
- a `DEVICE_TIMEOUT` above 10 s is refused with
  `DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true`, since it bounds
  the shutdown release and the heartbeat margin (in mock mode it is not
  read and stays 5 s).

Control runs when `CONTROL_ENABLED` is true and the mode is mock or MQTT is
on. See [`08-device-control.md`](08-device-control.md#configuration).

## Lifecycle

In this order:

1. Load the configuration; an invalid one fails with `serve: …`.
2. Apply the two-key rule above.
3. Build the logger and log `serve starting` with the redacted config and
   the version (see [`06-container.md`](06-container.md#version)). With
   control on, log `control on` at Info with `max_charge_w` and
   `max_discharge_w`. In live mode without `MQTT_BROKER_URL`, log `mqtt off`
   at Info.
4. In mock mode, start the mock device.
5. Build the poller. With control off it dials through the read-only
   adapter, whose connection has no write method. With control on, build the
   plan store with the two caps (in mock mode closing its recovery at once,
   logged as `control plan recovery: none`), dial through the control
   adapter and give the poller the store, so its first cycle releases any
   stale override before MQTT has connected. Options the poller refuses,
   such as a `POLL_PACE` too long for the fast pass to fit
   `POLL_FAST_INTERVAL`, fail with `serve: poller: …` before the bind or any
   dial.
6. Bind `HTTP_ADDR` synchronously. A bind error fails with `serve: listen: …`
   before any dial. Then log `serve listening` with the bound address and
   start serving HTTP.
7. Start the poller. A failed first dial is not fatal: the poller backs off
   and `/readyz` reports not ready.
8. Unless MQTT is off, start the MQTT goroutine: wait for the device ID,
   then either build the broker client and connect under
   `context.WithoutCancel` (live mode) or use the discarding or hooked
   publisher (mock mode), run the republish pass and run the loop. A broker
   that is down never stops start-up or the poller. With control on the
   broker client carries the two plan subscriptions, and in mock mode the
   bridge calls `Hooks.OnInbound`. See
   [`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md#start-up-and-teardown)
   and [`08-device-control.md`](08-device-control.md#serve-wiring).
9. Wait for the context to end (SIGINT or SIGTERM) or the HTTP server to
   fail (`serve: http: …`).

Once serving, every exit takes one teardown path. The MQTT steps run first,
so `offline` is published while the poller and the page still run: stop the
MQTT goroutine and wait for it; stop the client's connection-up hooks,
cancelling and draining any running republish pass; publish device
`offline`, then bridge `offline`; disconnect from the broker. Each MQTT step
runs within 5 s of a context derived with `context.WithoutCancel`, is
skipped when its client or service was never built, and on failure is
logged at Warn (`mqtt offline failed`, `mqtt disconnect failed`) without
changing the exit status. Then stop the poller and wait for it, which closes
the device connection; with control on the poller's shutdown release runs
first, as soon as the context ends, concurrently with the MQTT teardown,
and the connection closes only after it. The release finishes within
`DEVICE_TIMEOUT` plus 3 s of the signal (13 s at the 10 s cap), while the
MQTT teardown takes at most 15 s, so the poller wait ends by 15 s and the
whole shutdown, HTTP included, by 20 s. Shut HTTP down gracefully within 5 s (if that fails,
the server is closed and `http shutdown failed` is logged at Warn); close the
mock device. A failure in steps 5 or 6 closes the mock
device if it was started. A signal logs `serve stopping` and exits 0.
Any returned error is printed as `error: <message>` on stderr and exits 1.

The HTTP server has a 5 s read-header timeout, 10 s read and write timeouts,
a 60 s idle timeout and a 16 KiB header limit.

## Endpoints

| Route | Status | Body | `Content-Type` |
|---|---|---|---|
| `GET /` | 200 | The status page. | `text/html; charset=utf-8` |
| `GET /healthz` | 200 | `ok\n` | `text/plain; charset=utf-8` |
| `GET /readyz` | 200 | `ready\n` | `text/plain; charset=utf-8` |
| `GET /readyz` | 503 | `not ready: <reason>\n` | `text/plain; charset=utf-8` |

- `/healthz` answers 200 while the process serves.
- `/readyz` reports `Snapshot.Ready` (see
  [`04-telemetry.md`](04-telemetry.md#ready-and-stale)): the reason is
  `identity not read`, `fast tier never completed` or
  `fast tier stale <age>`. The `not ready: ` text is built once, by
  `Snapshot.Readiness`, for both `/readyz` and the page header.
- The readiness limit is 3 × the fast interval. A fast pass slowed by
  stalled but successful reads can exceed it, so `/readyz` may answer 503
  during a stall even though no read failed.
- Every `GET` route also answers `HEAD`. Any other method on a known path
  gets 405; any other path gets 404.
- If the status page fails to render, the request gets a bare 500 and
  `status page render failed` is logged at Error.

Every response, 404 and 405 included, carries:

| Header | Value |
|---|---|
| `Content-Security-Policy` | `default-src 'none'; style-src 'unsafe-inline'` |
| `X-Content-Type-Options` | `nosniff` |
| `Cache-Control` | `no-store` |

Each request reads one snapshot, so a page or a probe always shows one
consistent moment.

## The status page

Plain HTML from `html/template`, no JavaScript, with a meta refresh every
fast interval (in whole seconds, at least 1). From top to bottom:

- **Header**: mode, version (`—` when empty), uptime, readiness (`ready` or
  `not ready: <reason>`, as `/readyz` reports it) and the time the page was
  rendered.
- **Link**: state, since when, next retry, connections, reconnects, dial
  failures, reads, exceptions, timeouts, transport errors, slow reads, the
  slowest read (block, duration and when), and the last error with its time.
- **MQTT**: state, device ID (or `—`), last publish (time and age, or `—`),
  publish failures, and the last error (or `—`) with its time. The state is
  `off` (live mode without `MQTT_BROKER_URL`),
  `off: device reported no serial number`, `waiting for device identity`
  (until the first identity read), `mock (discarding)` (mock mode),
  `connected` or `disconnected` (with a broker, as the client reports it; a
  client that could not be built shows `disconnected`). The serial number,
  the broker's host and the MQTT password never appear. `/readyz` ignores
  MQTT.
- **Control**: rows for state, plan, active window, last rejection, last
  release, read-back, heartbeat, writes, last error and limits, then a
  **Queued windows** table (mode, power, from, until, the active window
  left out) or `None queued.` With control off every row but `State: off`
  is `—`. The rows' table has a fixed 9.5rem label column, unlike Link and
  MQTT, so the short values start beside their labels whether control is on
  or off, and the section's long values wrap anywhere rather than overflow
  a narrow screen. The plan side comes from `Options.Control`, a function returning
  a plain `ControlStatus` called once per render; the device side from the
  snapshot's `Control`. Read-only: no form, no JavaScript, no new route;
  every value is escaped template text. `/readyz` ignores control. See
  `08-device-control.md` `## Status page`.
- **Tiers**: for identity, fast and slow, the interval, last complete pass,
  its age, the last pass's duration, and passes, partial passes, exceptions
  and overruns.
- **Slow reads and failures by minute past the hour (UTC)**: one row per
  minute with a non-zero count, and a total.
- **Typed readings** by subsystem, with the sign convention in the labels;
  `—` for a value never read or not finite. The labels follow the Home
  Assistant entity names: the `AC output` group's `Power`
  (`system_consumption_power`) and the Energy group's `AC output`
  (`energy_home_consumption`). Each row shows the age (or
  `never read`) and stale mark of the raw register it is built from, found
  through the typed core's own source mapping (`Snapshot.SourceRows`) and
  formatted as the raw table formats them; a row built from several
  registers (the fault and error codes) shows the oldest age and is stale
  when any of them is. While the link is not connected, a banner at the top
  of the section reads `link down since <time> (<age> ago); values are
  last-good`.
- **Oddities**: register, kind, value, first and last seen, count.
- **Raw registers**: every polled register with address, name, group, tier,
  value, unit, catalog status, age or `never read`, a stale mark, the
  block's last error, and a `masked` mark on sensitive registers. A value
  never read shows `—`.

Times are shown in UTC to the second.

## Security

- The page and probes are **unauthenticated**, and the default `HTTP_ADDR`
  (`:8080`) listens on **all interfaces**, so anyone on the network can see
  live power, which shows when someone is home. Set `HTTP_ADDR` to
  `127.0.0.1:8080` to keep it on the machine.
- Sensitive values are masked when the snapshot is built, not when the page
  is rendered, so no consumer can show a full serial or the system group ID.
- Device text is rendered through `Value.String()`, which replaces every byte
  outside printable ASCII, and escaped by `html/template`; it is never
  trusted HTML. The content security policy forbids scripts and external
  resources.
- The device address is never logged, rendered or put in an error; Modbus
  errors never name it. The HTTP listen address is the daemon's own and is
  logged at startup.

## The owner's run

Agents never run this. From the repo root, with `.env` holding `MODE=live`
and `DEVICE_HOST`, the owner runs:

```
! make build && ./bin/ecoflow-stream-manager serve --live
```

and leaves it running for several days, watching the status page and the
`hourly summary` lines as [`03-polling.md`](03-polling.md#the-owners-multi-day-run)
describes. To run the published image instead of a local build, see
[`06-container.md`](06-container.md).
