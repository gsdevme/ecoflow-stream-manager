# 08 — Device control

Home Assistant queues timed charge and discharge windows over MQTT, and the
daemon applies them to the device over local Modbus TCP. This file grows with
the feature and is completed at the end of the branch.

## Package import rules

Each package may import only the internal packages in its row; imports from
outside the module are not checked.

| Package | May import (internal) |
|---|---|
| `cmd` | `internal/cmd` |
| `internal/cmd` | any internal package |
| `internal/buildinfo` | none |
| `internal/config` | none |
| `internal/stream` | none |
| `internal/modbus` | none |
| `internal/mqtt` | none |
| `internal/control` | none |
| `internal/telemetry` | `stream` |
| `internal/telemetry/telemetrytest` | `telemetry`, `stream`, `mockdevice` |
| `internal/mockdevice` | `stream` |
| `internal/poller` | `stream`, `telemetry` |
| `internal/homeassistant` | `telemetry`, `stream` |
| `internal/publisher` | `homeassistant`, `telemetry` |
| `internal/server` | `telemetry`, `stream` |

The table guarantees that only `internal/cmd` imports `modbus`, `mqtt` or
`control`, and that the poller imports neither `control` nor `modbus`.
`internal/archtest` enforces it on every non-test `.go` file in the module,
failing on a forbidden internal import or on a package with no row.
Test files and the `e2e` suite are exempt.
A new package needs a row here and in the test's table before it can land.

## The mock device

The mock device (`internal/mockdevice`) is a behavioural simulator over real
Modbus TCP on loopback. The simulation is always on; with no write ever sent
it serves exactly the words it was given, so every read test is unchanged. A
`Sim` holds the words (the baseline, standing in for the app's schedule), the
control point, the battery target, the last heartbeat and the ramp state. It
has no goroutines and is evaluated lazily on each request from its clock.
The `Server` delegates to it, and tests can drive a `Sim` directly with no
sockets.

### Requests

- Function 03: words when every address in the range is assigned, exception
  02 otherwise; the heartbeat (40608) is never served. The control point and
  battery target read their simulated values; battery, grid and inverter
  power read their ramped values.
- Function 06 where `stream.ControlWritable` is false: exception 02. This is
  mock policy, possibly stricter than the device, which was not tested.
- Function 06 on `control_point` (45649): values 0 to 4 are stored (2 to 4
  have no effect and are untested on the device); anything else is
  exception 03.
- Function 06 on `battery_target_power` (45650): any `s16` is stored.
- Function 06 on `heartbeat` (40608): value 1 records a heartbeat at the
  clock's time; anything else is exception 03.
- Every accepted 06 answers with the exact echo of the request. Every refused
  06 answers with exception function code 0x86; a refused 03 keeps 0x83.
- Function 16 and any other code: exception 01 with that function's code and
  the exception bit, counted and never acted on.
- `FunctionCounts` counts every request, refused or dropped included.

### Behaviour

The model comes from the control probe recorded in
`01-register-map.md`.

- The override is active exactly when the control point is 1 and the last
  heartbeat was within the watchdog (`WithWatchdog`, default 60 s), so it is
  inactive at exactly 60 s.
- A watchdog timeout clears no register; a later heartbeat revives the
  override with the registers as they stand.
- `battery_power` ramps linearly over the ramp time (`WithRamp`, default
  6 s) to the target while active, and back to the baseline word's value when
  inactive. `grid_power` moves by the same delta and `inverter_active_power`
  by its negative; `system_consumption_power` and the state of charge do not
  change. A ramp interrupted mid-way starts from the current value.
- A ramp caused by a write starts at that write's clock time; a ramp caused
  by a watchdog expiry starts at the last heartbeat plus the watchdog, so the
  values are the same whenever the next request comes.
- The control point and battery target start as the words given for 45649
  and 45650, so a test can preload a stale override; `SetWords` changes them
  the same way. No heartbeat has been sent at start.
- **Exclusive-client mode** (`WithExclusiveClient()`, opt-in): the newest
  open connection owns the device, as the device behaves under contention.
  A request on any other connection is read and counted in
  `FunctionCounts` but never answered, so that client times out, until its
  connection is the newest open one again; a skipped request is never
  answered later. Off by default, so tests that open several connections are
  unaffected.
- **Injected clock** (`WithClock`, default `time.Now`, which `synctest`
  fakes): socket-level tests outside a bubble advance a fake clock to make
  "wait 60 s" instant.
- **State for tests** (`Control()` on the `Sim` and the `Server`): the
  simulated control point, target, last heartbeat and whether the override is
  active.

### Standalone

`Server.StartAt(addr)` listens on `addr` and refuses, before anything
listens, any host but `localhost` or a literal loopback IP (`127.0.0.0/8`,
`::1`). Since `localhost` is resolved by the listen, the bound address is
checked too: one that is not loopback is closed and refused with the same
error. A refused call leaves the server startable. `Start()` stays
`127.0.0.1:0`, and the two share the once-only rules.

```
ecoflow-stream-manager mock-device [--listen 127.0.0.1:5020] [--exclusive]
```

serves the synthetic installation (`Synthetic()`) through the simulator
until interrupted. `--listen` (default `127.0.0.1:5020`) takes a loopback
`host:port` under the same rule as `StartAt`; a refused address is an error
starting `mock-device:`. `--exclusive` turns on exclusive-client mode. It
logs text to stderr at Info: `mock-device listening` with the bound address
as `addr`, then `mock-device stopped` on the way out. It ignores `MODE` and
every environment variable. It exists so other local tools can be tried
against the simulator; pointing `serve` at it needs `MODE=live`, which only
the owner runs.
