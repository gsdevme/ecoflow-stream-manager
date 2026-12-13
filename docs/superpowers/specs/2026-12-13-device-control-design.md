# Device control: timed overrides from a queued plan — design

Date: 2026-12-13
Size: project (the first code that writes to the device; no new dependency)

## Intent

`serve` reads the Stream AC 5000 and publishes it to Home Assistant; the
owner has confirmed that works on 0.3.0. This is the third of the three
daemon designs (polling, then MQTT, then control): it lets Home Assistant
queue timed exceptions to the app's own schedule, which the daemon applies
over local Modbus.

The app's schedule stays the everyday baseline: charge 23:30 to 05:30 and
0 W discharge otherwise, with no gaps, because a gap makes the device output
a base 200 W. The schedule cannot be read or written over local Modbus. What
Modbus offers is an override: a control point, a target power and a
heartbeat that must be written at least every 60 s. Home Assistant
automations publish a plan such as "charge 200 W until 13:00, then discharge
400 W from 15:00 to 16:00"; the daemon holds the queue and runs it on its
own clock, taking control only inside a window and letting go at its end.

## Goals

- Home Assistant can queue up to 48 timed windows, each "charge" or
  "discharge" at a power, with an end time, in one MQTT message, and cancel
  them with one button.
- Outside a window the device is on the app's schedule: the daemon holds no
  control and sends no heartbeat.
- An accepted plan survives a Home Assistant outage, a broker blip and a
  daemon restart (recovered from the broker, no disk).
- The device always falls back to the app's schedule on its own when the
  daemon stops: the release at shutdown, and the device's 60 s watchdog
  when the daemon dies.
- Few writes: nothing at all on a normal day, and during a window a
  heartbeat every 20 s plus a write only when something must change.
- Everything, the reconcile loop included, runs in `MODE=mock` and in tests
  against a behavioural simulator of the device built from measurements.

## Non-goals

- Editing the app's schedule. It is not reachable over Modbus.
- Settings, limits, the backup reserve, SOC limits or any register other
  than the control point, the battery target and the heartbeat.
- Control points 2 to 4 (meter, inverter, grid port). Only the battery point
  (1) and none (0) are ever written.
- Function 16 (write multiple registers).
- `number`, `select` or `switch` entities that set the device directly. The
  plan is the only way in; the button only cancels.
- Closed-loop control on measured power. The daemon sets a target; it does
  not compare `battery_power` with it.
- A command path over HTTP. The status page stays read-only.
- Retiring the 38 existing entities or changing the state document.

## Anti-goals

- A write to any register outside the three-register allowlist, from the
  daemon or accepted by the mock.
- A heartbeat that revives a stale override: no heartbeat is sent unless a
  read in the same cycle shows the control point and target the plan wants.
- An override with no end. Every window has an `until`; a plan without one
  is rejected whole.
- A plan clamped silently. A window over its power cap is rejected, never
  reduced.
- An empty plan published over the retained one before the retained one has
  been read back.
- Bridge `online` published on a connection before its subscriptions are in
  place, so a plan Home Assistant re-sends on `online` is never lost to a
  subscription that does not exist yet.
- A take or a heartbeat sent after the plan was cancelled or the window
  ended, because it was queued before.
- Any write while `CONTROL_ENABLED` is false: no write method reachable, no
  subscription, no control read.
- A second Modbus connection, for control or anything else.
- A test, Makefile target or CI step that writes to the real device, reads
  `.env` or uses `MODE=live`. Agents never write to the real device; the
  owner runs every live step.
- The device address, the broker address or anything about the owner's
  network in a log line, error, page, tracked file or commit.

## Constraints

- Go 1.27, stdlib first. No new dependency: `paho.golang` already in
  `go.mod` provides subscriptions, and `encoding/json/v2` (generally
  available in Go 1.27, no `GOEXPERIMENT`) decodes the plan strictly.
- Read before write: every control write follows a read of that register in
  the same cycle and is skipped when the register already holds the value.
  The heartbeat is the one exception, because the register is write-only.
- No cloud: local Modbus TCP and the owner's broker only.
- Tests use stdlib `testing`, hand-written fakes and `testing/synctest`;
  the mock device gains an injected clock for the socket-level tests.
- Doc blocks on files, types and functions over inline comments.
- `.claude/skills/home-assistant-mqtt-discovery` is the source of truth for
  payload conventions; where this design goes beyond it (buttons, `enum`
  sensors, JSON attributes, entity removal), the skill is updated in the
  same branch.
- `go-http-pattern-planner` runs before the `serve` wiring and status page
  tasks, as `CLAUDE.md` requires.

## Decisions made with the owner

These are settled. This design elaborates them and does not reopen them.

1. **Override with an end time.** The app's schedule is the baseline and is
   never touched. Outside a window the daemon holds no control and sends no
   heartbeat.
2. **The daemon holds the queue.** Home Assistant publishes a whole plan (a
   list of windows: mode, power, optional `from`, required `until`) to
   `<topic prefix>/<device id>/plan/set`, not retained. The daemon accepts
   or rejects it whole, runs it on its own clock, publishes the accepted
   plan back retained on `<topic prefix>/<device id>/plan`, and shows it on
   the status page. A Home Assistant outage does not affect an accepted
   plan.
3. **50 W steps**, power rounded towards zero, the accepted plan showing the
   rounded value. 0 W is allowed and holds the battery idle.
4. **Restart recovery from the broker's retained plan.** No disk.
5. **Reconcile inside the poll loop.** Each cycle compares the control
   registers it read with what the plan wants now and writes only the
   differences. One goroutine, one connection.
6. **`CONTROL_ENABLED`, default false.** When false the daemon cannot write,
   subscribes to nothing and exposes no plan entities.
7. **Few writes.** Write only on change; a target or a take-control at most
   once per 30 s; a release never delayed; a heartbeat every 20 s and only
   while holding.
8. **A behavioural mock device** speaking real Modbus TCP on loopback, built
   from the probe's measurements, used by mock mode and tests, and runnable
   on its own (`mock-device`).
9. **Two power caps.** `CONTROL_MAX_CHARGE_POWER` (import) defaults to
   1000 W and `CONTROL_MAX_DISCHARGE_POWER` (export) to 800 W. A window
   asking for more is rejected, not clamped.
10. **A cancel lost while the daemon is down** is handled by a documented
    Home Assistant automation that re-sends the current plan whenever the
    daemon comes back online. Nothing extra in the daemon.

Calls the owner accepted with the approach summary:

- Heartbeat every 20 s (the watchdog measured 61 to 66 s, so two may be
  lost).
- At most 48 windows, none ending more than 48 h ahead, each at least 60 s
  long.
- Three consecutive failed writes release control and hold off until a new
  plan or the next window.
- Control needs `MODE=live`, MQTT on and `CONTROL_ENABLED=true`; in mock
  mode it runs against the simulator with no broker.
- No function 16.
- A target the device changes is a warning with a capped number of
  rewrites, not a fault; a control point that will not stick is a fault.
- Turning control off removes its entities from Home Assistant.
- An architecture test enforces the documented package import rules.
- The throwaway probe (`bin/probe` and its scratch source) is deleted; its
  findings move into `docs/specs/01-register-map.md`, including the
  correction that a second Modbus connection does not work.

## What the probe established

The owner ran a throwaway, stdlib-only probe against the real device on
2026-12-13 (firmware 1.1.7.34), with the deployed daemon stopped for the
power tests. Every writing step was a dry run unless confirmed, read each
register first, skipped a write that already matched, read it back after,
and restored the original values at the end. Durations below are relative;
the probe printed a sample every 5 s.

Registers used, all at their catalog address on the wire (`stream.WireAddress`):

| Address | Register | Type | Written |
|---|---|---|---|
| 40608 | `heartbeat` | `u16`, write-only | `1` |
| 45649 | `control_point` | `u16` | `1` (battery), then `0` (none) |
| 45650 | `battery_target_power` | `s16`, W | `+150`, `-150`, then `0` |

| Question | Measured answer |
|---|---|
| Are writes accepted? | Yes, with function 06; every write was acknowledged and confirmed by read-back, with "View and control" access in the app |
| A heartbeat with no control point | Changes nothing: three heartbeats at 20 s intervals, battery idle, registers unchanged |
| Sign on the battery point | Positive charges, negative discharges. +150 W gave `battery_power` +147 to +151 W with `grid_power` +147 to +150 W and `inverter_active_power` −147 to −151 W; −150 W gave −147 to −151 W with `grid_power` and the inverter mirrored. `system_consumption_power` stayed about 0 W |
| 50 W steps | Honoured: a 150 W target held within a few watts; it was not rounded to 100 or 200 |
| Response time | +137 W 5 s after taking control, on target by 10 s |
| Releasing (control point to 0) | Battery at 0 W at the next sample, about 6 s later; back on the app schedule |
| Heartbeats stop | Override dropped 61 to 66 s after the last heartbeat, ramping from about −150 W to −4 W within one 5 s sample; app schedule resumed |
| Registers after the timeout | Not cleared: `control_point` still read 1 and the target −150 for five minutes, ignored by the device |
| Heartbeat after a timeout | Revives the stale override: heartbeats alone, 90 s after the timeout, brought the battery back to −141 W within 6 s, then about −148 W |
| Two Modbus clients | Not workable. With the daemon polling, the probe's reads timed out for 20 s while the daemon read, then the reverse; a read-only probe (no writes at all) reproduced it, so it is connection contention, not the writes |

Consequences carried into this design:

- The heartbeat is the dead-man's switch and it works: a dead daemon leaves
  the device on the app's schedule within about 65 s.
- Because the registers are not cleared and a heartbeat revives them, the
  daemon must clear the control point explicitly at the end of every window
  and at start-up before its first heartbeat.
- Control shares the daemon's one connection. `docs/specs/01-register-map.md`
  question 8 ("a second connection works", from one 319 ms read on
  2026-12-07) is wrong under sustained polling and is rewritten.
- The battery point is enough for "charge" and "discharge". The firmware
  issues reported by EcoFlow staff for battery-point control did not show.
- The grid reading works without a smart meter (it read 0 W earlier only
  because nothing flowed), and its sign matched the catalog's "+ import /
  − export" in both directions. See Open questions on whether to lift the
  "unconfirmed" label.

Not tested: control points 2 to 4, powers above 150 W, function 16, whether
an override respects the backup reserve and the SOC limits, what "View
only" access returns for a write, and which exception a write to a
read-only register returns.

## Approaches considered

### How the control path reaches the device

1. **Reconcile in the poll loop** — chosen by the owner. The poller already
   owns the only connection. Each control cycle reads the two control
   registers, compares them with what the plan wants now, and writes only
   the differences. It repairs itself after a restart or a lost connection,
   because every decision starts from a read.
2. **A command queue.** The control package pushes individual commands for
   the poller to run between reads. Slightly faster to apply, but a lost or
   failed command needs separate repair logic, and nothing re-derives the
   right state after a reconnect.
3. **A shared connection.** Pull the connection out of the poller so a
   control loop takes turns on it. The largest change, and the shape the
   polling design already rejected.

### Where the queue lives

1. **In the daemon** — chosen. One message carries the whole plan, the
   daemon validates it as a whole and runs it on its own clock, and an
   accepted plan survives a Home Assistant restart.
2. **In Home Assistant**, with mode, power and until entities that each
   automation sets at its start time. Native controls, but a window whose
   start falls in a Home Assistant outage never starts.

### Restart recovery

1. **From the broker's retained plan** — chosen. The daemon already
   publishes it for Home Assistant; reading it back keeps the container
   stateless, and what the daemon recovers is exactly what Home Assistant
   showed. If the broker loses retained messages, the plan is gone and the
   device stays on the app's schedule.
2. **Forget it.** A routine restart at 14:00 silently cancels a 15:00
   window.
3. **A file on a volume.** Independent of the broker, but the deployment
   gains a volume.

## Design

### Packages and import directions

| Package | Responsibility |
|---|---|
| `internal/control` (new) | The plan: types, strict parsing and validation of a command, lenient parsing of a recovered plan, 50 W rounding, the active window and next boundary, the store (atomically swapped immutable plan, last rejection, recovery state), and the plan state document. Pure: no I/O, no goroutines, no clock (every method that reads or changes plan state takes `now`), imports no internal package. |
| `internal/poller` (extended) | Reconcile inside the poll loop: the control operation queue, the decision function, the heartbeat timer, write floors, failure and fault policy, the shutdown release, and the reconcile status in the snapshot. Two new seams, `RegisterWriter` and `Controller`. Still imports neither `control` nor `modbus`. |
| `internal/modbus` (extended) | `WriteRegister`, function 06, with an exact echo check. One frame builder for the two fixed function codes. |
| `internal/stream` (extended) | `ControlWritable`, the one allowlist of the three writable registers. |
| `internal/telemetry` (extended) | `Snapshot.Control`, the reconcile status the poller publishes. Still pure, still imports only `stream`. |
| `internal/mockdevice` (extended) | The behavioural simulator (`Sim`) behind the server: function 06 on the allowlist, the watchdog, stale registers, the power ramp, the injected clock, the exclusive-client mode and a loopback-only `StartAt`. |
| `internal/mqtt` (extended) | Subscriptions on every connection, SUBACK checks, inbound delivery to handlers, and `Connected` reporting true only once the connection's subscriptions have completed. Still knows nothing of Home Assistant or the plan. |
| `internal/homeassistant` (extended) | The control entity table, a `button` component, JSON attributes, the plan topics, and removal configs when control is off. |
| `internal/publisher` (extended) | Publishes the plan state document (when recovery has finished and its bytes changed) and the control discovery or removal configs. |
| `internal/server` (extended) | A read-only Control section on the status page. |
| `internal/config` (extended) | `CONTROL_ENABLED`, `CONTROL_MAX_CHARGE_POWER`, `CONTROL_MAX_DISCHARGE_POWER`. |
| `internal/cmd` | Wiring: the read-only and control dial adapters, the controller adapter, the inbound handlers, the plan document function, the `mock-device` subcommand, `Hooks.OnInbound`. |
| `internal/archtest` (new, tests only) | The architecture test: the package import rules. |

The exact import rules are in [Architecture test](#architecture-test).

### The write path and the allowlist

**`stream.ControlWritable(addr uint16) bool`** is true for exactly three
addresses: `AddrControlPoint` (45649), `AddrBatteryTargetPower` (45650) and
`AddrHeartbeat` (40608). It is the one allowlist; the daemon's control
adapter and the mock device both call it. No settings, limits or reserve
values are writable in this work.

**`modbus.Client.WriteRegister(ctx, addr, value uint16) error`** sends
function 06 (write single register):

- `FuncWriteSingle uint8 = 0x06` joins `FuncReadHolding`. `roundTrip` takes
  an unexported `request{fn, addr, word}`, where `word` is the count for 03
  and the value for 06; `fn` is only ever one of the two constants, and
  there is no exported way to send another code. No function 16.
- The response must be function 06 echoing the address and value exactly,
  with MBAP length 6; anything else is `ErrProtocol` and makes the client
  unusable, as for a malformed read.
- An exception response carries function code 0x86 (0x06 with the
  exception bit) and returns `*ExceptionError{Function: 0x06, Code}`,
  keeping the client usable (REQ-MB-04 already allows any function). The
  function-06 decoder accepts only 0x06 or 0x86; a 0x83 or any other code
  in answer to a write is `ErrProtocol`.
- The same semaphore, deadline, cancellation and `broken` rules as
  `ReadHolding`; errors name no address.
- The package doc changes from "function 03 only, no write function" to
  "function 03, and function 06 only through `WriteRegister`".

**The daemon's adapters** (`internal/cmd`):

- **Control off:** `dialFunc` wraps the client in `readOnlyConn{ReadHolding,
  Close}`, so no type assertion can reach a write method.
- **Control on:** `controlConn` adds `WriteRegister`, which refuses, before
  sending, any address outside `stream.ControlWritable`, a control point
  other than 0 or 1, a heartbeat other than 1, and a target beyond ±2500 W,
  with `errNotWritable` (counted as a failed write; it would be a bug).
- **`capture` cannot write:** its session holds connections as
  `interface{ stream.Reader; io.Closer }`, not `*modbus.Client`.

### The plan (`internal/control`)

#### Command: `<prefix>/<id>/plan/set`

Published by Home Assistant, QoS 1, not retained:

```json
{"windows":[
  {"mode":"charge","power":200,"until":"2026-12-13T13:00:00Z"},
  {"mode":"discharge","power":400,"from":"2026-12-13T15:00:00Z","until":"2026-12-13T16:00:00Z"}
]}
```

| Field | Type | Rule |
|---|---|---|
| `windows` | array, required | 0 to 48 windows. `[]` cancels everything. |
| `mode` | string, required | `charge` or `discharge`. |
| `power` | integer, required | Whole watts, 0 or more, at most `CONTROL_MAX_CHARGE_POWER` for `charge` or `CONTROL_MAX_DISCHARGE_POWER` for `discharge`, checked on the value as sent. Then rounded towards zero to a multiple of 50. The mode gives the direction; the number is never signed. |
| `from` | string, optional | RFC 3339 with an offset. Missing or in the past means "now". |
| `until` | string, required | RFC 3339 with an offset. A window that has already ended, or ends within 60 s, is dropped (see below). |

The payload is at most 16384 bytes; a larger one is rejected before it is
decoded. The MQTT client advertises a Maximum Packet Size of 64 KiB on
CONNECT, so the broker drops anything larger instead of sending it and the
client never reads a huge packet whole; such a command is neither rejected
nor logged.

Semantics:

- A plan is accepted or rejected whole. An accepted plan replaces the
  current one whole; there is no merging. A rejected plan leaves the
  current plan running and is recorded as the last rejection.
- Times are normalised to UTC and truncated to the whole second as they
  are parsed, before any other rule, since the plan document keeps whole
  seconds; otherwise a recovered plan would differ from the command it came
  from and an identical re-send after a restart would look like a new
  revision. Windows are sorted by `from`. Touching
  windows (one's `until` equals the next one's `from`) are allowed and
  hand over without a release.
- Gaps between windows fall back to the app's schedule.
- `charge` at power P sets the battery target to +P; `discharge` to −P;
  0 W holds the battery idle under control.
- **An accepted plan identical to the current one** (same windows after
  normalisation, rounding and clamping `from` to now for windows already
  running) keeps the current revision and window IDs. A re-send therefore
  writes nothing, clears no fault and resets no rewrite cap. A current
  window in its last 60 s, which validation drops from the re-sent plan,
  counts as matched when the command carried it too, so a re-send in a
  window's last minute does not end it early with `plan_changed`; a cancel
  or a plan without it still replaces.
- A message on `plan/set` that arrives with the retain flag set is ignored
  and logged at Warn (`control plan command retained; ignored`): commands
  must not be retained.

#### Strict decoding

The plan is decoded with `encoding/json/v2` into a typed wire struct:

```go
json.Unmarshal(payload, &wire,
    json.RejectUnknownMembers(true),
    json.MatchCaseInsensitiveNames(false),
    jsontext.AllowDuplicateNames(false),
    jsontext.AllowInvalidUTF8(false),
)
```

The last three are v2's defaults and are passed anyway, so the intent is
in the code. Checked against the Go 1.27.1 toolchain with no
`GOEXPERIMENT`: `{"Windows":[]}` fails with an unknown member,
`{"windows":[],"windows":[]}` with a duplicate name, and trailing data with
a syntax error. v1's `encoding/json` would accept the first two (it matches
keys case-insensitively and lets a duplicate key win), which is why it is
not used here. `power` is decoded as a `jsontext.Value` and parsed with
`strconv.Atoi`, so a fraction or exponent gets a fixed reason rather than
v2's error text. The `go-1.27` skill, which still says v2 needs
`GOEXPERIMENT`, is corrected in the same commit.

Decoder errors map to fixed reasons by type: a `*jsontext.SyntacticError`
wrapping `jsontext.ErrDuplicateName` is rule 4, any other
`*jsontext.SyntacticError` is rule 2 (using its `ByteOffset`); a
`*json.SemanticError` wrapping `json.ErrUnknownName` is rule 3; any other
`*json.SemanticError` is rule 5 (using its `JSONPointer`). The member name
is the last token of the error's `JSONPointer`.

#### Validation, in order, with the rejection reason

The first failing rule wins. `N` is the window's 1-based position in the
message as sent. Quoted user text is shown with `%q` and cut to 40
characters. Rules 1 to 7 apply to the message and rules 8 to 16 to every
window as sent; then windows that have already ended or end within 60 s
are dropped; rules 17 to 19 apply to the windows kept.

| # | Rule | Reason text |
|---|---|---|
| 1 | Payload at most 16384 bytes | `plan larger than 16384 bytes` |
| 2 | Valid JSON, nothing after the object | `not valid JSON at byte <offset>` |
| 3 | No unknown member at any level, names matched with exact case (`{"Windows":…}` fails) | `unknown field "<name>"` |
| 4 | No duplicate member name in any object | `duplicate field "<name>"` |
| 5 | Each member has its type (object, array, strings; `power` a JSON number) | `field "<pointer>" has the wrong type` |
| 6 | `windows` present and not null | `missing "windows"` |
| 7 | At most 48 windows | `too many windows: <n>, at most 48` |
| 8 | `mode` present | `window N: missing "mode"` |
| 9 | `mode` is `charge` or `discharge` | `window N: mode "<m>" is not charge or discharge` |
| 10 | `power` present | `window N: missing "power"` |
| 11 | `power` is a whole number (no fraction or exponent) | `window N: power <p> is not a whole number of watts` |
| 12 | `power` ≥ 0 | `window N: power <p> is negative; the mode gives the direction` |
| 13 | `power` within the mode's cap | `window N: charge power <p> W is over the <cap> W limit` or `window N: discharge power <p> W is over the <cap> W limit` |
| 14 | `until` present | `window N: missing "until"` |
| 15 | `until` and `from` parse as RFC 3339 with an offset | `window N: until "<t>" is not an RFC 3339 time with an offset` (same for `from`) |
| 16 | `from` before `until` | `window N: from is not before until` |
| — | *Windows with `until` ≤ now + 60 s are dropped, not rejected* | — |
| 17 | `until` at most 48 h after now | `window N: until is more than 48 h ahead` |
| 18 | At least 60 s from `max(from, now)` to `until` | `window N: lasts <d> s, at least 60 s` |
| 19 | No overlap after sorting | `windows <a> and <b> overlap` (positions as sent, smaller first) |

Rounding happens after rule 13, so `1020` with a 1000 W cap is rejected and
`175` becomes `150`; `40` becomes `0` (a 0 W hold, see Notes for the owner).

**Ended windows are dropped, not rejected.** A plan Home Assistant re-sends
on `online` (decision 10) may contain windows that ended while the daemon
was down; rejecting the whole plan for them would defeat the re-send. So a
command drops every window that has ended or ends within 60 s, exactly as
recovery does, and validates the rest. If nothing remains, the result is
the empty plan, which cancels. The published plan document shows only what
was kept. A malformed window (rules 8 to 16) is still an error even if it
has ended.

A reason is at most 200 characters in the plan document and in logs.

#### Recovered plan

The retained message on `<prefix>/<id>/plan` is the daemon's own plan state
document (below). Recovery decodes it with the same options except that
unknown top-level members are ignored, reading only `windows`, since the
document carries more members; duplicate and case rules still apply, and
unknown members inside a window are still rejected. Because v2's
`RejectUnknownMembers` applies to the whole value, not one level, this is
two steps: the top level decodes into `map[string]jsontext.Value` with the
strict options, then the exact key `windows` decodes strictly. It then
applies the command rules exactly as for a command (ended windows dropped,
`from` clamped to now) with the current caps, as REQ-CT-05 says. A recovered
plan that fails is discarded whole, logged at Warn
(`control plan recovery discarded`) and recorded as the last rejection; the
device stays on the app's schedule. A recovered plan gets a new
process-local revision and `source: "recovered"`.

#### Recovery sequencing

Recovery happens once per process and is open until the first of:

1. a message on `plan` with the retain flag set: it is parsed as above and
   recovery closes, whatever the outcome;
2. an accepted command on `plan/set`: the command wins and recovery closes;
3. 5 s after the broker granted both subscriptions with no retained message
   delivered: recovery closes with no plan (`source: "none"`).

Rule 3 closes a gap: with no retained plan the broker sends nothing, so
without it recovery would never finish and no plan state would ever be
published. The broker sends retained messages straight after the SUBACK on
the same connection, so 5 s is ample (the residual risk is in Notes for the
owner). The store stays pure and has no timer: on each fully granted
SUBACK while recovery is open the bridge starts a fresh `time.AfterFunc` of
5 s, in place of any pending one, that calls `store.CloseRecovery(now)`;
that call reports whether it closed recovery, and if so the bridge logs
`control plan recovery: none`. A lost connection stops a pending grace, so
it cannot close recovery while the bridge is offline and the retained plan
that arrives after the next granted SUBACK is still recovered. The timer
is stopped in teardown.

**A refused subscription** (any SUBACK reason code ≥ 0x80, including a
SUBACK that grants one topic and refuses the other) is a subscribe failure.
Rule 3 never fires on it, so the daemon could not tell "no retained plan"
from "could not read it", and publishing would risk overwriting a plan it
never saw. Instead recovery moves to `unavailable`: `Want` holds nothing,
no plan document is published, the status page shows
`unavailable: plan not subscribed`, and `control plan recovery
unavailable` is logged at Error. It is not final: the bridge retries the
SUBSCRIBE every 5 minutes on the same connection and on every reconnect,
and a later fully granted SUBACK starts rule 3's 5 s grace as normal. If
`plan/set` was granted, an accepted command still closes recovery by
rule 2, since a command wins over whatever is retained. A bridge that goes
idle without ever subscribing (the device reported no serial number, or
the MQTT client could not be built or started) marks recovery
`unavailable` the same way, for the rest of the run.

While recovery is open, `Want` reports no hold and nothing is published to
`plan`, so an empty plan can never overwrite the retained one. Later
messages on `plan` (the daemon's own publishes echoed back, since `NoLocal`
is off) are ignored. A rejected command does not close recovery.

In mock mode there is no broker: `serve` closes recovery at start-up with
no plan.

#### The plan state document: `<prefix>/<id>/plan`

Published by the daemon, QoS 1, retained, only once recovery has closed,
and whenever its bytes change (checked on every publisher tick and in every
republish pass):

```json
{
  "revision": 3,
  "accepted_at": "2026-12-13T12:00:05Z",
  "source": "command",
  "windows": [
    {"mode": "charge", "power": 200, "from": "2026-12-13T12:00:05Z", "until": "2026-12-13T13:00:00Z"},
    {"mode": "discharge", "power": 400, "from": "2026-12-13T15:00:00Z", "until": "2026-12-13T16:00:00Z"}
  ],
  "active": {"mode": "charge", "power": 200, "from": "2026-12-13T12:00:05Z", "until": "2026-12-13T13:00:00Z"},
  "rejected": null,
  "control": {
    "state": "holding",
    "since": "2026-12-13T12:00:12Z",
    "last_release_reason": "start_up",
    "last_release_at": "2026-12-13T11:58:40Z"
  }
}
```

- `revision`: process-local, 0 before any plan, +1 for each accepted or
  recovered plan that differs from the current one.
- `accepted_at`: when that revision was accepted or recovered; `null` at 0.
- `source`: `command`, `recovered` or `none`.
- `windows`: the windows not yet ended at the time of the build, sorted,
  rounded, UTC. Ended windows drop out, so the document changes at window
  boundaries.
- `active`: the window containing now, or `null`.
- `rejected`: `{"at": "<RFC 3339>", "reason": "<text>"}` for the last
  rejection, or `null`. It stays until the next rejection; a later
  accepted plan does not clear it (Home Assistant shows when it happened).
- `control`: the reconcile state from the snapshot (`off`, `idle`,
  `holding`, `releasing`, `fault`) and when it entered it, plus the last
  release: `last_release_reason` (one of the reasons below) and
  `last_release_at`, both `null` until the first release in this process.
  No heartbeat time or counter, so the document does not change every
  20 s.
- **The last release is process-local.** It is not recovered from the
  retained topic (recovery reads only `windows`). After a restart it is
  `null` until the first release, and the start-up release, when there was
  a non-zero control point to clear, sets it to `start_up`. A `shutdown`
  release is recorded in the snapshot but is rarely published, because the
  publish loop stops at the same signal; it shows in the log.

**Release reasons.** One definition, in `internal/telemetry`
(`ReleaseReason` constants), used by the poller for the snapshot, by the
`control release` log line's `reason` key, and copied into the plan
document. The values are snake_case so they work as a Home Assistant enum
and in templates; the log uses the same strings rather than the spaced
wording used elsewhere in this document:

| Value | Release because |
|---|---|
| `window_ended` | the active window ended and no window holds now |
| `plan_changed` | a new plan or a cancel left no window holding now |
| `start_up` | the first cycle of the process found a non-zero control point |
| `stale_override` | the first cycle after a reconnect found registers that do not match what the plan wants now (including "nothing") |
| `fault` | the third consecutive failed write, or the third drop of the held control point in a window |
| `target_not_held` | the device changed the target past the rewrite cap |
| `shutdown` | the context ended |

Fields are a typed struct, encoded with `encoding/json` in that order, so
two builds of the same view are byte-equal. 48 windows encode to about
6 KB.

#### Want

`Store.Want(now)` answers "should we hold control now, and at what target?"
as a pure function of the current immutable plan and `now`:

- `Hold`: a window contains now and recovery has closed.
- `TargetW`: +power for charge, −power for discharge; 0 for idle.
- `Window`: the active window's ID, assigned at acceptance as
  `revision<<8 | (index+1)`, or 0 for none. Identical re-sends keep IDs.
- `Until`: the active window's end.
- `Next`: the next instant at which `Want` changes (the active window's end
  or the next window's start), zero when none.

### Reconcile in the poll loop (`internal/poller`)

#### Seams

```go
// RegisterWriter is a connection that can write one holding register with
// function 06. The poller asserts it on each connection only when control
// is on.
type RegisterWriter interface {
    WriteRegister(ctx context.Context, addr, value uint16) error
}

// Controller is the plan as the poller sees it.
type Controller interface {
    Want(now time.Time) Want
    // Changed receives a value, without blocking the sender, whenever the
    // plan changes; it is 1-buffered.
    Changed() <-chan struct{}
}

type Want struct {
    Hold    bool
    TargetW int16
    Window  uint64
    Until   time.Time
    Next    time.Time
}
```

`Options` gains `Control Controller` (nil means control off),
`Heartbeat time.Duration` (zero means `DefaultHeartbeat`, 20 s) and
`MinChange time.Duration` (zero means `DefaultMinChange`, 30 s). They are
options for tests, not environment variables. `internal/cmd` adapts
`*control.Store` to `Controller`.

With control on, a connection that does not implement `RegisterWriter` puts
control in state `off` with `Reason "connection cannot write"`, logged at
Error once; reads continue.

#### Where reconcile runs

`session` gains a control operation queue `ctl []ctlOp`, ahead of identity,
fast and slow: `next()` takes the head of `ctl` first, so a control
operation pre-empts other work at the next block boundary. Each operation is
one request, behind the existing pace gate, so `POLL_PACE` holds across
reads and writes. `drainTicks` and `waitTick` gain two cases: the control
timer `ctlT` and `Controller.Changed()`.

A **control cycle** is one read of `45649x2` (control point and battery
target; `DecodeSpan` accepts it and `Table.Update` refreshes those two raw
rows) followed by the decision. Every target write and every control point
write is followed at once by a verify read of `45649x2`, and the decision
runs again on that read; a heartbeat is not verified (the register cannot
be read). So a full take is: read, target write, verify, point write,
verify, heartbeat. A cycle is started by:

- every session start (connect or reconnect), queued before identity;
- the control timer firing, when it finds something to do (below);
- a signal on `Changed()`.

When idle with nothing owed, no cycle is scheduled: no control traffic at
all. With control off, the poller never reads `45649x2` on its own (the slow
tier still reads `45633x21`, as today).

**The control timer and wall time.** Go timers run on the monotonic clock;
window times are wall-clock instants, and `Want` is always evaluated at
`time.Now()`. A wall-clock step (an NTP correction) therefore shifts window
boundaries relative to a timer already set. To bound the error, the wake is
capped at 5 minutes while control is on. A wake only evaluates
`Want(time.Now())` and the owed work; it queues a read only if the wanted
hold, window or target differs from what the last decision acted on, or a
heartbeat, retry or held-back write is due. So the 5-minute wakes send
nothing while idle. While holding, the 20 s heartbeat wake re-evaluates
`Want` anyway, so a window end is seen within 20 s of a clock step.

**Queued writes are re-checked.** Each queued operation carries the
`Want.Window` and `Want.TargetW` it was decided for. Immediately before
sending any write (target, control point or heartbeat), the session
evaluates `Want(time.Now())`; if the window or target differs, or the
window has ended, it drops the whole control queue and queues a fresh read,
so no take or heartbeat can follow a cancel or a window end. A queued
release is dropped the same way and re-derived from the fresh read (which
releases again if still needed). The shutdown release is not subject to
this check.

The control registers are in the slow tier (`45633x21`, up to an hour), so
reconcile never relies on the slow tier's values; its own read is the
read-before-write.

**Requests while control is on** are sent under `context.WithoutCancel(ctx)`
(each still bounded by `DEVICE_TIMEOUT`, capped at 10 s with control on),
and the session checks `ctx` between requests and in `waitTick`. Today a
cancelled context aborts the request in flight and makes the client
unusable (`internal/modbus/client.go` `exchange`), which would kill the
connection the shutdown release needs. `session.read` today also discards a
finished result when `ctx` has ended (`internal/poller/schedule.go`, the
`ctx.Err()` check after `ReadHolding`); with control on that check moves
after the outcome is recorded, so a response that completes after the
signal is decoded, stored and counted like any other, and the loop then
goes to the shutdown release. A cancellation can no longer surface as a
request error with control on, so the "context ended is not a failure"
rule of REQ-PL-08 applies only with control off. Control off keeps today's
behaviour exactly.

#### The decision

`decide` is a pure function in `internal/poller/control.go`:

```go
func decide(rb readback, w Want, m *memory, now time.Time) (ops []ctlOp, wake time.Time)
```

`readback` is the point and target just read; `memory` survives reconnects
and holds `releaseOwed` (true at process start), `lastTargetWrite`,
`lastTake`, `lastHeartbeat`, `lastWrittenTarget`, `streak`, `faultWindow`
(the window ID a fault belongs to; fault ends when `Want.Window` differs),
`rewrites` (per window ID), `retryAt`, and `pointUnknown` (a write's
outcome is unknown because its connection was lost). `lastTargetWrite`,
`lastTake` and `lastWrittenTarget` are set by the session only when the
device acknowledged the write, never by `decide`. Any read showing control
point 0 clears `releaseOwed` and `pointUnknown`. The session runs the
operations and calls `decide` again after each read.

Rules, in priority order:

1. **Release** — when `!w.Hold`, or the window is in fault, or the window
   gave up on its target, or `releaseOwed`, and the read shows point ≠ 0:
   write point 0. Never delayed by a floor. No heartbeat follows in that
   cycle or afterwards until a take. Only the control point is written; the
   target is left as it is (the next take rewrites it when it differs).
   Any read that shows 0 clears `releaseOwed`.
2. **Nothing to do while not holding** — when the read shows point 0 and no
   hold is wanted: no write, no heartbeat, `releaseOwed` clears.
3. **Take** — when `w.Hold` and the read shows point ≠ 1:
   - if the target read differs from `w.TargetW`, write the target (subject
     to the target floor); its verify read re-runs the decision;
   - only when a read in this cycle shows the target register equal to
     `w.TargetW`, write point 1 (subject to the take floor).
   If the target write is held back by the floor or failed, the take waits:
   point 1 is never written over a target the read has not confirmed, so
   the device never acts on a stale target.
4. **Target differs** — when `w.Hold` and target ≠ `w.TargetW`, whatever
   the control point reads (during a take as well as a hold):
   - if `lastWrittenTarget == w.TargetW` for this window (the daemon wrote
     the wanted value, or a read while holding confirmed it, a target that
     already matched at the take or carried over from a touching window,
     and the device changed it or never kept it): log
     `control target changed by device` at Warn; rewrite, subject to the
     target floor, at most 2 times per window; the next time, give up on
     the target for the rest of this window (release with reason
     `target_not_held` if the point is non-zero, state `idle`). Not a
     fault.
   - otherwise (the plan changed the target, or a touching window began):
     write the target, subject to the target floor.
5. **Heartbeat** — only when the last read in this cycle (the read or the
   verify) shows point = 1 and target = `w.TargetW`, and at least
   `Heartbeat` (20 s) has passed since the last heartbeat (or none was sent
   since the take): write 40608 = 1. This is the one write not preceded by
   a read of its own register, because 40608 is write-only; it is gated on
   the control point's read instead.

**Floors.** A target write at most once per `MinChange` (30 s) since the
last target write; a take (point 0 → 1) at most once per `MinChange` since
the last take; a release never waits. Both floors count from the last
acknowledged write only. A write held back by a floor sets the wake for the
floor's expiry. A retry after a failed write waits for `retryAt` (see
Failures), not for a floor; retries are bounded by the three-failure fault.
The retry is over once a send of it is acknowledged; a target that then
reads back different is a rewrite (rule 4's cap and the floor apply), not
another retry.

**The wake** is the earliest of: `lastHeartbeat + Heartbeat` while holding;
`retryAt` while a write is owed after a failure; `w.Next`; a floor expiry
that holds back an owed write; and, always while control is on, 5 minutes
from now (the cap under "The control timer and wall time"). So with
control on there is always a timer. A wake queues a read first: no write
goes out without a read in the same cycle.

**Watchdog margin.** With control on, `DEVICE_TIMEOUT` is at most 10 s
(`T` below), `POLL_PACE` at most 1 s, and the measured watchdog is 61 to
66 s (the mock uses 60 s). A control operation waits for at most one
in-flight block read, since it pre-empts only at a block boundary.

- *Steady hold* (plan unchanged): the next heartbeat is due 20 s after the
  last, then waits for an in-flight block (≤ T), sends the read (≤ T) and
  the heartbeat (≤ T), with two pace gaps (≤ 2 s). Worst case
  20 + 10 + 10 + 10 + 2 = **52 s** at the 10 s cap, 37 s at the default
  5 s, and about 21 s with the measured response times (16 to 206 ms).
  Below 60 s in every case; this is why the cap is 10 s.
- *A target change held back by the floor*: no heartbeat is sent while the
  target read differs from the wanted one. The floor counts from the last
  target write, which came before the last heartbeat, so the change waits
  at most 30 s, then needs an in-flight block, the target write, its
  verify read and the heartbeat (4 × T) and three pace gaps. Worst case
  30 + 40 + 3 = 73 s at the 10 s cap, 53 s at 5 s, about 31 s with measured
  response times. Past 60 s the device drops the override and runs the app
  schedule until the heartbeat after the verified target revives it, with
  the new target, since the target is written first. That is a gap in
  continuity, never an unsafe state. This assumes the plan does not change
  again between the target write and its verify read; if it does, the
  verify shows a mismatch, no heartbeat follows, and the floor restarts
  the wait.

#### Failures and the fault

- **A failed write** is a Modbus exception on a write, a transport or
  protocol error during a write (including a bad echo), or a control point
  that does not read back as written on the verify read or, as a **drop**,
  on a hold read when the daemon did not release it ("will not stick"). The
  point counts as held from any read showing 1 while holding with nothing
  owed, including the reads after a reconnect resume. Each adds to
  `streak`; a verified successful write resets it to 0; an acknowledged
  heartbeat, which cannot be read back, resets only a streak made of
  heartbeat failures, never one holding a target or control point failure.
  The verify read after a failed write does not count as a separate "will
  not stick" failure: one write is at most one failure.
- **After an exception** the connection stays; the owed write is retried
  after 5 s, then 10 s (`retryAt`). A retry is a wake that queues a read
  first and re-runs the decision; no write goes out without that read. No
  heartbeat is sent while a write is owed, so a device that refuses writes
  drops any override by its watchdog. The third failure comes on the
  second retry, so a device that refuses every write reaches `fault` about
  15 s after the first failure (5 + 10 s, plus the round trips of three
  writes and the two reads before the retries).
- **A control point that will not stick** (acknowledged, but the verify
  read shows another value) follows the same schedule: failure on the
  verify, retry 5 s later (read, write, verify), again 10 s after that, so
  the fault also comes about 15 s after the first failure.
- **A drop** is retaken through the normal take on the retry schedule; a
  window allows two retakes, and the third drop in the window enters
  `fault` whatever the streak, so a point that something keeps clearing
  faults within three takes and one the device applies late and then drops
  within two.
- **A write the connection refused before sending it** (an error wrapping
  `poller.ErrWriteRefused`, as the control adapter returns) is counted and
  retried like an exception; the connection stays.
- **After a transport or protocol error** the existing loss path runs
  (`lose`). Whether the write landed is unknown (`pointUnknown`); the first
  read after the reconnect settles it by the reconnect rule (see Start-up
  and every reconnect, decision 37): resume only when the registers match
  what the plan wants now, otherwise release before any heartbeat.
- **The third consecutive failure**, or the third drop in a window, enters
  `fault` for the current window: `control fault` at Error, `releaseOwed` set, no take until `Want.Window`
  changes (a new plan with different windows, or the next window, or the
  window's end). A cancel clears a fault, because the cancelled plan has no
  window; an identical re-send does not (it keeps the window IDs). Release
  attempts continue at 5, 10, 20, then every 30 s until a read shows point
  0; failures of those count but cannot raise a second fault.
- **A connection lost mid-window** reconnects with the existing backoff.
  The first cycle reads, then resumes with a heartbeat only if the
  registers match what the plan wants now, and otherwise releases before
  any heartbeat (and takes again through the normal take if a window is
  still open). With backoff at its 30 s cap
  an override can lapse by watchdog meanwhile; that is the safe direction.

#### Start-up and every reconnect

The first cycle of every session reads before any write. At process start
`releaseOwed` is true, so any non-zero control point, a stale override left
by an earlier process or by a tool, is released before any heartbeat. In
live mode `Want` reports no hold until recovery closes, so the start-up
release happens anyway; a window still open after recovery is then taken
again (no take floor applies to the first take of the process). A restart
mid-window therefore drops the override for a few seconds, which is the safe
direction and is documented.

On a reconnect within the same process, the first cycle also reads before
any write, and then:

- if the read shows control point 1 and the target the window that is
  current *now* wants, the daemon resumes: it heartbeats (reviving the
  override if the watchdog dropped it during the outage);
- otherwise it releases before any heartbeat, and a still-wanted window is
  then taken again through the normal take (target, verify, point).

Here **"stale override" means registers that do not match what the plan
wants now**. Start-up always clears, whatever the registers hold, because
no plan is known yet and registers left by an earlier process or another
tool are never trusted; a reconnect clears only when they do not match.
This reads the approved text ("start-up and every reconnect: read first
and clear any stale override before any heartbeat") as allowing a matching
override to be resumed after a reconnect, which avoids a needless drop to
the app schedule on every network blip. It is listed under Decisions for
the owner's sign-off.

#### Shutdown

When `ctx` ends with control on: the request in flight (if any) completes
under its own `DEVICE_TIMEOUT`; then, if the last read or write left the
control point non-zero or unknown, the session reads `45649x2` and writes
point 0 if non-zero, the two requests bounded together by
`ShutdownRelease` (3 s) on `context.WithTimeout(context.WithoutCancel(ctx),
3*time.Second)`; then the deferred `Close` runs. No pace wait applies to the
shutdown requests. A failed release logs
`control shutdown release failed; device reverts within about 65 s` at Warn;
there is no redial. A session with no connection (backing off or dialling)
has nothing to release.

`pollCtx` derives from the signal context (`internal/cmd/serve.go`), so the
release starts as soon as the signal arrives, concurrently with the MQTT
teardown; the teardown order of REQ-LC-03 is otherwise unchanged. The poller
side takes at most `DEVICE_TIMEOUT` + 3 s: 13 s at the 10 s cap that
applies with control on, 8 s at the default 5 s.

#### Reconcile states

`telemetry.Control.State`, shown on the page and in the plan document:

| State | Meaning |
|---|---|
| `off` | Control disabled, or the connection cannot write. |
| `idle` | No hold wanted, and the last read showed the control point 0 (or nothing is owed). Includes "gave up on the target for this window". |
| `holding` | A hold is wanted and the window is not in fault: taking, holding, repairing or retrying. |
| `releasing` | A release is owed (point not yet read back as 0), including start-up and shutdown. |
| `fault` | The current window hit three consecutive failed writes, or a third drop of the held control point. |

#### Transition table

| From | Event | Action | To |
|---|---|---|---|
| any | session start | queue a control read before identity | per the read |
| any | read: point ≠ 0, and no hold, fault, give-up or `releaseOwed` | write point 0 at once; verify | `releasing` |
| `releasing` | verify: point 0 | clear `releaseOwed`; no heartbeat | `idle` (or `fault` until the window changes) |
| `releasing` | release write fails | retry 5, 10, 20, 30 s…; count failure | `releasing` (or `fault` on the third) |
| `idle` | read: point 0, no hold | nothing | `idle` |
| `idle` | window starts or plan accepted with a window now (`Changed` or timer) | read; if the target differs, write it (target floor) and verify; once a read shows the target, write point 1 (take floor) and verify | `holding` |
| `holding` | target write held back or failed during a take | wait; no point write until a read shows the target | `holding` |
| any | before any queued write: `Want(now)` window or target differs from the one the write was queued for | drop the control queue; queue a read | per the read |
| any (reconnect) | read: point 1 and target as the current window wants | heartbeat (resume) | `holding` |
| any (reconnect) | read: anything else with point ≠ 0 | write point 0 before any heartbeat | `releasing` |
| `holding` | verify or read: point 1, target as wanted, heartbeat due | write heartbeat 40608 = 1; wake in 20 s | `holding` |
| `holding` | heartbeat timer | read; heartbeat if it matches, else repair | `holding` |
| `holding` | read: target differs, plan changed it or touching window began | write target (target floor); verify; heartbeat | `holding` |
| `holding` | read (any point): target differs from the value the daemon wrote or confirmed for the window | Warn; rewrite (floor), at most 2 per window | `holding` |
| `holding` | third time in a window | Warn; write point 0 if non-zero | `releasing` → `idle` for the rest of the window |
| `holding` | read: point ≠ 1 though held and not released (a drop) | count a failure; write point 1 when its retry is due | `holding` (or `fault` on the third failure or the third drop in the window) |
| `holding` | window ends, next window touching | write target (floor) | `holding` |
| `holding` | window ends, no window now | read; write point 0 | `releasing` |
| `holding` | plan cancelled (`{"windows":[]}`) | read; write point 0 | `releasing` |
| any | write exception | count; retry after 5 s, then 10 s; no heartbeat while owed | unchanged (or `fault` on the third) |
| any | third consecutive failed write, or third drop in the window | Error; `releaseOwed`; no take this window | `fault` |
| `fault` | `Want.Window` changes (new plan, next window, window end) | clear fault and streak | per the next read |
| any | transport or protocol error | existing loss path; the point is unknown | per the read after reconnect: resume on a match, else release before any heartbeat |
| any | `ctx` ends | finish request in flight; read; write point 0 if non-zero, within 3 s | exit |

### The mock device (`internal/mockdevice`)

The server becomes a behavioural simulator over real Modbus TCP on
loopback. The simulation is always on; with no write ever sent it serves
exactly what it serves today, so every existing read test is unchanged.

**`Sim`** holds the word map (the "baseline", standing in for the app's
schedule), the control point, the battery target, the last heartbeat time
and the ramp state. It has no goroutines; it is evaluated lazily on each
request from its clock. `Server` delegates to it, and poller tests drive a
`Sim` directly through their fake connection, with no sockets, inside a
synctest bubble.

**Requests:**

- Function 03: as today (words when every address is assigned, exception 02
  otherwise; 40608 never served). The control point and battery target read
  their simulated values; the three power registers read the ramped values.
- Function 06 on an address where `stream.ControlWritable` is false:
  exception 02. This is mock policy, possibly stricter than the device
  (Open questions).
- Function 06 on 45649: values 0 to 4 are stored (2 to 4 have no effect and
  are marked untested on the device); anything else is exception 03.
- Function 06 on 45650: any `s16` is stored.
- Function 06 on 40608: value 1 records a heartbeat at the clock's now;
  anything else is exception 03.
- Every accepted 06 answers with the exact echo. Every refused 06 answers
  with exception function code 0x86 (0x06 with the exception bit), which
  the client's function-06 decoder expects. Today `exception()` in
  `internal/mockdevice/server.go` always builds 0x83; it takes the request's
  function code instead, so reads keep 0x83.
- Function 16 and any other code: exception 01 with that function's code
  and the exception bit, counted, never acted on (as today).
- `FunctionCounts` counts every request, refused or dropped included.

**Behaviour, from the probe:**

- The override is active exactly when the control point is 1 and the last
  heartbeat was within `Watchdog` (default 60 s).
- On a watchdog timeout the registers are not cleared; a later heartbeat
  revives the override.
- `battery_power` ramps linearly over `Ramp` (default 6 s) to the target
  while active, and back to the baseline word's value when inactive;
  `grid_power` moves by the same delta and `inverter_active_power` by its
  negative, as measured; `system_consumption_power` and the state of charge
  do not change. A ramp interrupted mid-way starts from the current value.
- **Exclusive-client mode** (`WithExclusiveClient()`, opt-in): the newest
  open connection owns the device; requests on any other connection are read
  but never answered, so that client times out, until it becomes the newest
  open connection again. Off by default, so tests that open several
  connections are unaffected.
- **Injected clock** (`WithClock(func() time.Time)`, default `time.Now`,
  which synctest fakes): socket-level tests outside a bubble advance a fake
  clock to make "wait 60 s" instant.
- **State for tests** (`Control()`): the simulated control point, target,
  last heartbeat and whether the override is active. Ordering assertions
  ("every write follows a read") are made on the poller's fake connection,
  which records its operations, not on the mock.

**Standalone:** `Server.StartAt(addr string)` listens on `addr` and refuses
anything but a literal loopback IP (`127.0.0.0/8`, `::1`) or `localhost`,
and closes and refuses a listener whose bound address (`localhost` is
resolved by the listen) is not loopback; `Start()` stays `127.0.0.1:0`.
The new subcommand

```
ecoflow-stream-manager mock-device [--listen 127.0.0.1:5020] [--exclusive]
```

serves `Synthetic()` until interrupted, logging text to stderr
(`mock-device listening` with the loopback address, and `mock-device
stopped`). It ignores `MODE` and every environment variable. It exists so
other local tools can be tried against the simulator; pointing `serve` at it
needs `MODE=live`, which only the owner runs.

### MQTT (`internal/mqtt`, `internal/cmd/mqtt.go`)

**Client changes:**

```go
type Message struct {
    Topic    string
    Payload  []byte
    Retained bool
}
type Subscription struct {
    Topic          string
    RetainHandling byte // MQTT 5: 0 send retained, 2 never
    Handle         func(Message)
}
// Options gains:
//   Subscriptions []Subscription
//   OnSubscribed  func(granted bool)
```

- `New` installs one `paho.ClientConfig.OnPublishReceived` handler when
  there are subscriptions; autopaho copies the config for each connection,
  so it survives reconnects. The handler runs on paho's routing goroutine:
  it copies topic, payload and the retain flag, dispatches by exact topic,
  and returns. Handlers must not block or publish; the plan handlers only
  parse, validate and swap a pointer.
- The connection-up hook goroutine first subscribes to every subscription in
  one SUBSCRIBE, QoS 1, `NoLocal` false, bounded by 5 s, checks every SUBACK
  reason code (any code ≥ 0x80, on any topic, is `mqtt subscribe refused`
  at Warn, scrubbed, and makes the whole subscribe a failure), calls
  `OnSubscribed(allGranted)`, and only then runs `OnConnectionUp`. Session
  expiry 0 drops subscriptions with the connection, so this happens on every
  connection. After a failure the client retries the SUBSCRIBE every
  5 minutes while the connection lasts.
- **`Connected()` is true only once the connection's subscriptions have
  completed.** Today `onConnectionUp` sets the connected flag before the
  hook goroutine starts (`internal/mqtt/client.go`), and the publisher's
  `Tick` publishes bridge `online` as soon as `Connected()` is true (a new
  service starts with `bridgeOwed` set, `internal/publisher/service.go`).
  With subscriptions, a tick between the CONNACK and the SUBACK would
  publish `online` while the daemon cannot yet receive the plan Home
  Assistant re-sends in response. So `onConnectionUp` records the
  connection as up (with a generation number) but leaves `Connected()`
  false; the hook goroutine sets it true after the subscribe step finishes
  (granted, refused or timed out after 5 s), and only if the generation is
  unchanged, so a connection lost mid-subscribe never reads as connected.
  The republish pass runs after that. A refused subscription still ends
  with `Connected()` true, so the readings keep publishing; only control's
  input is unavailable. With no subscriptions `Connected()` becomes true
  as today, before the hook. `onConnectionDown` and `Disconnect` clear it
  as today.
- With no subscriptions the client subscribes to nothing, as today.
- The package still imports nothing internal.

**`NoLocal` stays off** on the `plan` subscription: the previous process
used the same client ID, and whether a broker applies `NoLocal` to the
retained messages it sends on subscribe varies; it could suppress the very
message recovery needs. The real-broker test checks the recovery path.

**The bridge with control on:**

| Topic | Direction | QoS | Retain | Subscription |
|---|---|---|---|---|
| `<base>/plan/set` | Home Assistant → daemon | 1 | no | retain handling 2 (never replay a retained command) |
| `<base>/plan` | daemon → broker, read back once | 1 | yes | retain handling 0 |

- `plan/set` handler: retained → ignore with Warn; otherwise
  `store.Command(payload, time.Now())`, then log accepted or rejected.
- `plan` handler: retained → `store.Recover(payload, time.Now())` (a no-op
  once recovery has closed); live → ignore.
- `OnSubscribed(true)` → on the first granted subscribe of the process
  while recovery is open or `unavailable`, `store.Subscribed(time.Now())`
  and a 5 s `time.AfterFunc` that calls `store.CloseRecovery` and logs
  `control plan recovery: none` when that closed it.
- `OnSubscribed(false)` → `store.Unavailable(time.Now())` while recovery is
  not closed, logged once at Error (`control plan recovery unavailable`).
- Subscribing completes before `Connected()` turns true and before the
  republish pass, so bridge `online` (which the Home Assistant re-send
  automation reacts to) is never published, by a tick or by the pass,
  before the daemon can receive the re-sent plan.

**Publishing (`internal/publisher`).** `Options` gains
`Plan func(now time.Time) (payload []byte, ok bool)`: `ok` is false until
recovery has closed. After the state document, `pass` publishes the plan
document to `PlanTopic` when `ok` and (forced, or its bytes differ from the
last published); a state document that cannot be built skips only its own
step, never the plan document's. It is checked on every tick
(`POLL_FAST_INTERVAL`), so a change reaches Home Assistant within one fast interval; there is no separate
notify path. Discovery adds the control entities' configs when control is
on. When control is off, the republish pass instead publishes an empty
retained payload to each control discovery topic (removing the entities)
and to `<base>/plan` (removing the retained plan, so turning control on
later never recovers a forgotten plan). These eight plus one empty messages
go out on every republish pass while control is off; they are cheap and
idempotent.

**Mock mode.** No broker client is built. The bridge closes recovery at once
(`store.CloseRecovery(now)`) and publishes into `Discard` or
`Hooks.MQTTPublisher`. `Hooks` gains
`OnInbound func(deliver func(topic string, payload []byte, retained bool))`,
mock mode only, called once the mock bridge's service exists; `deliver`
dispatches to the same two handlers. Tests and the end-to-end suite inject
plans this way. Plain `MODE=mock` with `CONTROL_ENABLED=true` reconciles
against the simulator with an empty plan and stays idle.

### Home Assistant entities (`internal/homeassistant`)

The 38 existing entities and the state document do not change. With control
on, a second table `ControlEntities()` adds eight entities, all reading
`~/plan`, all bridge-availability entities (`availability_topic:
~/availability`), since they describe the daemon, not the device's
readings:

| Key | Comp | Name | Class | Cat | Value / config |
|---|---|---|---|---|---|
| `control_state` | sensor | Control state | `enum`, options `off`, `idle`, `holding`, `releasing`, `fault` | — | `{{ value_json.control.state }}` |
| `control_mode` | sensor | Control mode | `enum`, options `none`, `charge`, `discharge` | — | `{{ value_json.active.mode if value_json.active else 'none' }}` |
| `control_power` | sensor | Control power | `power`, `measurement`, `W`, precision 0 | — | signed like `battery_power`: `{% if value_json.active %}{{ value_json.active.power if value_json.active.mode == 'charge' else -value_json.active.power }}{% else %}None{% endif %}` |
| `control_until` | sensor | Control until | `timestamp` | — | `{{ value_json.active.until if value_json.active else None }}` |
| `control_plan` | sensor | Control plan | — | — | `{{ value_json.windows \| count }}`, with `json_attributes_topic: ~/plan` and `json_attributes_template: {{ {'windows': value_json.windows, 'revision': value_json.revision, 'accepted_at': value_json.accepted_at, 'source': value_json.source} \| tojson }}` |
| `control_last_rejection` | sensor | Control last rejection | — | `diagnostic` | `{{ value_json.rejected.reason if value_json.rejected else None }}` |
| `control_last_release` | sensor | Last release | `enum`, options from `telemetry.ReleaseReasons()`: `window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`, `target_not_held`, `shutdown` | `diagnostic` | `{{ value_json.control.last_release_reason if value_json.control.last_release_reason else None }}` (unknown until the first release), with `json_attributes_topic: ~/plan` and `json_attributes_template: {{ {'at': value_json.control.last_release_at} \| tojson }}` |
| `control_cancel` | button | Cancel plan | — | — | `command_topic: ~/plan/set`, `payload_press: {"windows":[]}`, `qos: 1`, `retain: false`; no state topic or template |

All enabled by default. Every config carries `~`, `name`, `unique_id`
(`<id>_<key>`), `object_id`, `default_entity_id` (`sensor.…` or
`button.…`), the shared device block and the bridge availability block, as
REQ-HA-03 and REQ-HA-04 describe for bridge-health entities. A sensor
carries `state_topic: ~/plan` and its `value_template`; the button carries
neither. Discovery topics are
`<HA_DISCOVERY_PREFIX>/sensor/<id>_control_*/config` and
`<HA_DISCOVERY_PREFIX>/button/<id>_control_cancel/config`.

`control_power` is `None` (unknown) when no window is active, never a
substituted 0: a 0 W window is a real target and must stay distinguishable.

Example, `control_state`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "availability_topic": "~/availability",
  "default_entity_id": "sensor.ecoflow_stream_control_state",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "device_class": "enum",
  "name": "Control state",
  "object_id": "ecoflow_stream_control_state",
  "options": ["off", "idle", "holding", "releasing", "fault"],
  "payload_available": "online",
  "payload_not_available": "offline",
  "state_topic": "~/plan",
  "unique_id": "0123456789ab_control_state",
  "value_template": "{{ value_json.control.state }}"
}
```

Example, `control_cancel`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "availability_topic": "~/availability",
  "command_topic": "~/plan/set",
  "default_entity_id": "button.ecoflow_stream_control_cancel",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "name": "Cancel plan",
  "object_id": "ecoflow_stream_control_cancel",
  "payload_available": "online",
  "payload_not_available": "offline",
  "payload_press": "{\"windows\":[]}",
  "qos": 1,
  "retain": false,
  "unique_id": "0123456789ab_control_cancel"
}
```

**Code changes:** a `Button` component constant; `Entity` gains optional
`Options []string`, `StateTopic`, `JSONAttributesTemplate`, `CommandTopic`,
`PayloadPress`; `discovery()` branches by component, because today it always
sets `state_topic` and `value_template`. `Config` gains `Control bool`,
`PlanTopic()` (`<base>/plan`) and `PlanCommandTopic()` (`<base>/plan/set`).
`BuildDiscovery` appends the control configs when `Control` is true;
`BuildControlRemoval()` returns the eight empty payloads plus the empty plan
message. The package stays pure and imports only `telemetry` and `stream`;
it never sees the plan, only its topic.

**Sending a plan from Home Assistant** (documented in 08 and 07):

```yaml
action: mqtt.publish
data:
  topic: ecoflow-stream/<device id>/plan/set
  qos: 1
  retain: false
  payload: >-
    {"windows":[
      {"mode":"charge","power":200,"until":"{{ today_at('13:00') | as_utc | as_timestamp | timestamp_custom('%Y-%m-%dT%H:%M:%SZ', false) }}"}
    ]}
```

**The re-send automation** (decision 10): keep the plan in one script that
builds and publishes it, and run that script whenever the bridge comes back:

```yaml
automation:
  - alias: EcoFlow re-send plan when the daemon is back
    triggers:
      - trigger: mqtt
        topic: ecoflow-stream/<device id>/availability
        payload: online
    actions:
      - action: script.turn_on
        target:
          entity_id: script.ecoflow_send_plan
```

A re-send of the same plan is a no-op in the daemon (same revision, no
write). Keeping the plan's source in a script rather than an `input_text`
avoids the 255-character limit of `input_text`.

### Status page (`internal/server`)

`server.Options` gains `Control func() ControlStatus`; nil shows control as
off. `ControlStatus` is a plain struct defined in `server` (recovery state,
revision, accepted at, source, windows, active window, last rejection and
its time, the two caps), adapted in `cmd` from the store's view; the device
side comes from `Snapshot.Control`, which the server already receives. A new
**Control** section after MQTT shows:

- **State**: `off`, or the reconcile state with its reason and since when.
- **Plan**: recovery (`pending`, `recovered`, `none`, `discarded`,
  `unavailable: plan not subscribed`), revision, source, accepted at.
- **Active window**: mode, power, until, or `—`.
- **Queued windows**: a table of mode, power, from, until.
- **Last rejection**: reason and time, or `—`.
- **Last release**: reason and time, or `—` before the first release in
  this process.
- **Read-back**: control point and battery target from the last control
  read, with its age.
- **Heartbeat**: last heartbeat time and age, count.
- **Writes**: count, failures, current streak; last error and its time.
- **Limits**: the two caps.

No forms, no JavaScript, no new route (REQ-HS-02 stands); everything is
escaped template text. `/readyz` ignores control entirely.

### Configuration (`internal/config`)

Added to `LoadServe` only, read in every mode (so mock mode and tests can
turn control on), to `.env.dist` and to `LogValue`:

| Variable | Default | Rule |
|---|---|---|
| `CONTROL_ENABLED` | `false` | Empty, `false` or `true`; anything else is an error. |
| `CONTROL_MAX_CHARGE_POWER` | `1000` | Whole watts, 50 to 2500, a multiple of 50. |
| `CONTROL_MAX_DISCHARGE_POWER` | `800` | Whole watts, 50 to 2500, a multiple of 50. |

- In live mode, `CONTROL_ENABLED=true` with no `MQTT_BROKER_URL` is refused:
  `CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode`. A plan can only
  arrive over MQTT, so control without a broker would only ever release.
- With `CONTROL_ENABLED=true`, a `DEVICE_TIMEOUT` above 10 s is refused:
  `DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true`. Today
  `DEVICE_TIMEOUT` has no upper bound (`internal/config/config.go`
  `loadDevice`), and with control on it bounds both the shutdown time and
  the heartbeat margin (see the arithmetic under Watchdog margin and
  Start-up and teardown). In mock mode `DEVICE_TIMEOUT` is not read, so the
  default 5 s applies. The rule is checked in `LoadServe`, which sees both
  variables.
- `Config.ControlEnabled()` is true when `CONTROL_ENABLED` is true and
  either the mode is mock or MQTT is enabled.
- 2500 W is below both capability registers the capture read
  (`charge_capability` 2500, `discharge_capability` 2657) and well inside
  `s16`. There is no runtime clamp to the capability registers: over-cap is
  rejected at validation, never reduced.
- `capture` (`config.Load`) neither reads nor validates them.

### Start-up and teardown (`serve`)

Changed steps only:

1. Load config (the three new variables). Log `serve starting`; with control
   on, log `control on` at Info with the two caps.
2. Build the dial adapter: `readOnlyConn` when control is off, `controlConn`
   when on.
3. With control on, build the `control.Store` with the caps and limits; in
   mock mode close its recovery at once. Pass the controller adapter to
   `poller.New`, the plan document function and the subscriptions to the
   MQTT bridge, and the control status function to the server.
4. The poller starts as today; with control on its first cycle releases any
   stale override, before MQTT has even connected.
5. The MQTT bridge, once the device ID is known, builds the client with the
   two subscriptions and `OnSubscribed`, or in mock mode calls
   `Hooks.OnInbound`.

Teardown is unchanged in order. On a signal the poller's shutdown release
runs at once, concurrently with the MQTT teardown, and the deferred
`stopPoll(); wg.Wait()` waits for it. The defers run MQTT teardown, then
the poller wait, then HTTP. Worst case, with control on and
`DEVICE_TIMEOUT` at its 10 s cap:

- the poller finishes by 10 s (a request in flight) + 3 s (the release)
  = 13 s after the signal;
- the MQTT teardown takes at most 3 × 5 s = 15 s, in parallel;
- the poller wait therefore ends by max(15, 13) = 15 s, and HTTP shutdown
  adds at most 5 s: **20 s in total**, the device released by 13 s.

At the default 5 s timeout the poller is done by 8 s and the total is
still bounded by the MQTT side at 20 s. `docs/specs/06-container.md`'s stop
grace guidance (at least 20 s, 30 s recommended) stands: the release is
done by 13 s and the whole shutdown by 20 s.

### Logging

Fixed messages, no device or broker address, plans logged as a summary,
never in full:

| Message | Level | Keys | When |
|---|---|---|---|
| `control on` | Info | `max_charge_w`, `max_discharge_w` | start-up, control on |
| `control plan accepted` | Info | `revision`, `windows`, `active` | a command changed the plan |
| `control plan unchanged` | Debug | `revision` | an identical re-send |
| `control plan rejected` | Warn | `reason`, `bytes` | a command failed validation |
| `control plan command retained; ignored` | Warn | — | a retained message on `plan/set` |
| `control plan recovered` | Info | `revision`, `windows` | recovery took a retained plan |
| `control plan recovery discarded` | Warn | `reason` | the retained plan failed validation |
| `control plan recovery: none` | Info | — | the bridge's 5 s timer closed recovery with no retained plan (`CloseRecovery` reported it closed); mock mode's start-up close logs it too |
| `control plan recovery unavailable` | Error | `topic` | a subscribe failed while recovery was not closed; once per failure streak |
| `control take` | Info | `target_w`, `until` | point written to 1 |
| `control target` | Info | `target_w` | target rewritten while holding |
| `control release` | Info | `reason` (`window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`, `target_not_held`, `shutdown`, from `telemetry.ReleaseReasons`) | point written to 0 |
| `control target changed by device` | Warn | `want_w`, `got_w`, `rewrites` | rule 4 |
| `control write failed` | Warn | `register`, `streak`, `err` | each failed write |
| `control fault` | Error | `streak`, `err` | third consecutive failure |
| `control fault cleared` | Info | — | the window changed |
| `control heartbeat` | Debug | — | each heartbeat |
| `control connection cannot write` | Error | — | once, control on with a read-only connection |
| `control shutdown release failed; device reverts within about 65 s` | Warn | `err` | shutdown release failed |
| `mqtt subscribe refused` | Warn | `topic`, `reason_code` | a SUBACK refusal |

The hourly summary is unchanged.

## Failure modes

| Failure | What happens |
|---|---|
| Daemon crashes or is killed mid-window | Heartbeats stop; the device drops the override within 61 to 66 s and resumes the app's schedule. On restart the first cycle releases the stale point before any heartbeat; a still-open recovered window is taken again. |
| Graceful stop mid-window | The poller releases within `DEVICE_TIMEOUT` + 3 s; if that fails, the watchdog reverts the device within about 65 s. |
| Device unreachable mid-window | The poller backs off and redials; the override lapses by watchdog if the outage passes 60 s; on reconnect the cycle resumes only if the registers match what the plan wants now, and otherwise releases before any heartbeat. |
| Device refuses writes ("View only", or any exception) | Each write fails with an exception; no heartbeat while a write is owed; fault on the third, about 15 s after the first; release keeps being retried. |
| Broker refuses a subscription | Recovery `unavailable`; no plan document published; control holds nothing; the readings keep publishing; the subscribe is retried every 5 minutes and on reconnect. |
| Wall-clock step on the host | Window boundaries move with the wall clock; the control wake is capped at 5 minutes (20 s while holding), which bounds how late a start or end is seen. |
| Device changes or does not keep a target the daemon wrote | Warn, up to 2 rewrites per window, during a take or a hold, then the daemon lets go for the rest of the window. |
| Control point will not stick | Counted as a failed write; fault after three, or on the third drop of a held point in a window. |
| Broker down or Home Assistant down | The accepted plan keeps running on the daemon's clock; plan state reaches Home Assistant on reconnect. |
| Cancel sent while the daemon is down | Lost (session expiry 0, command not retained); the daemon recovers the old plan; the Home Assistant re-send automation sends the current plan once the bridge is back online. |
| Broker loses retained messages | Recovery finds none; the device stays on the app's schedule until Home Assistant re-sends. |
| Forged retained plan or command | Treated as a command: validated with the same caps and limits; only the three registers can be touched. Broker permissions are the defence (Security). |
| Clock wrong on the daemon's host | Windows run at the wrong wall-clock time. The daemon uses its own clock, never the device's `utc_time`; the host must be NTP-synchronised. |
| Battery at the backup reserve or an SOC limit | Untested. The daemon does not compare measured power with the target; the status page shows both. |
| Two daemons during a deploy | They starve each other's Modbus reads and fight over one broker session. The deployment must stop the old container first (`Recreate`). |

## Security

- **Who may command the device.** Anyone who can publish to
  `<base>/plan/set`, or plant a retained `<base>/plan`, can command it.
  MQTT 5 carries no authenticated publisher identity, so the daemon cannot
  tell who sent a message. The broker has no login today; restricting who
  may publish (only Home Assistant's user on `plan/set`, only the daemon's
  user on `plan`) is a deployment change for the owner, recommended before
  enabling control. TLS is recommended.
- **What a command can do** is bounded in the daemon: two power caps, 48
  windows, 48 h ahead, 60 s minimum, three writable registers with value
  checks, no settings, limits, reserve or schedule.
- **No secret in a plan.** Plans and rejections are logged as summaries and
  shown on the unauthenticated status page; they reveal the owner's
  intentions, not credentials.
- **No new HTTP surface.** The page stays read-only.
- **The mock device listens on loopback only**, including `mock-device`.
- **Agents never write to the real device.** The live checklist below is run
  by the owner; agents prepare commands and hand them over.

## Architecture test

`internal/archtest/imports_test.go` (package `archtest_test`, stdlib only)
walks every directory under the module, parses non-test `.go` files with
`go/parser` (`ImportsOnly`), and checks the package import rules only.
Each package may import only the internal packages listed; a package not in
the table fails the test, so a new package needs a decision. Imports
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

So: only `internal/cmd` imports `modbus`, `mqtt` or `control`; the poller
imports neither `control` nor `modbus`. The write path is contained by
these rules plus the read-only dial adapter and `capture`'s read-only
interface, which are covered by their own unit tests.

Test files and `e2e` are exempt. The test is listed as REQ-SC-19.

## Go API sketch

Shapes for the implementer; names may change within the package.

```go
// Package control holds the device control plan: parsing and validating a
// plan command, recovering a retained plan, the active window, and the plan
// state document. It is pure: no I/O, no goroutines, no clock (callers pass
// now), and it imports no internal package.
package control

type Mode string

const (
    Charge    Mode = "charge"
    Discharge Mode = "discharge"
)

type Window struct {
    Mode   Mode
    PowerW int // rounded, non-negative
    From   time.Time
    Until  time.Time
    ID     uint64
}

// TargetW is +PowerW for Charge and -PowerW for Discharge.
func (w Window) TargetW() int16

type Source string

const (
    SourceNone      Source = "none"
    SourceCommand   Source = "command"
    SourceRecovered Source = "recovered"
)

type Plan struct {
    Revision   uint64
    AcceptedAt time.Time
    Source     Source
    Windows    []Window // sorted; never modified after the store swaps it in
}

type Limits struct {
    MaxChargeW, MaxDischargeW int
    MaxWindows                int           // 48
    Horizon                   time.Duration // 48 h
    MinWindow                 time.Duration // 60 s
    StepW                     int           // 50
    MaxPayload                int           // 16384
}

func DefaultLimits(maxChargeW, maxDischargeW int) Limits

// Rejection is a validation failure; its Reason is the fixed text of the
// rule that failed.
type Rejection struct {
    At     time.Time
    Reason string
}
func (r *Rejection) Error() string

func ParseCommand(payload []byte, now time.Time, l Limits) ([]Window, error)
func ParseRecovered(payload []byte, now time.Time, l Limits) ([]Window, error)

type Want struct {
    Hold    bool
    TargetW int16
    Window  uint64
    Until   time.Time
    Next    time.Time
}

type Recovery string // "pending", "recovered", "none", "discarded", "unavailable"

// Store holds the current plan, swapped atomically, the last rejection and
// the recovery state. Safe for concurrent use.
type Store struct{ /* atomic.Pointer[Plan], mu, rejected, recovery, changed chan struct{} */ }

func NewStore(l Limits) *Store
func (s *Store) Command(payload []byte, now time.Time) (accepted, changed bool, err error)
func (s *Store) Recover(payload []byte, now time.Time) error
func (s *Store) Subscribed(now time.Time)
func (s *Store) Unavailable(now time.Time)
// CloseRecovery closes an open or unavailable recovery with no plan and
// reports whether it did; the bridge calls it from its 5 s timer.
func (s *Store) CloseRecovery(now time.Time) bool
func (s *Store) RecoveryClosed() bool
func (s *Store) Want(now time.Time) Want
func (s *Store) Changed() <-chan struct{}
func (s *Store) View(now time.Time) View

type View struct {
    Plan     Plan
    Windows  []Window // not yet ended at now
    Active   *Window
    Rejected *Rejection
    Recovery Recovery
    Limits   Limits
}

// Runtime is the reconcile state as the document shows it; a zero
// LastReleaseAt encodes the two last_release fields as null.
type Runtime struct {
    State             string
    Since             time.Time
    LastReleaseReason string
    LastReleaseAt     time.Time
}

// Document returns the plan state document.
func Document(v View, r Runtime) ([]byte, error)
```

```go
// internal/poller
const (
    DefaultHeartbeat = 20 * time.Second
    DefaultMinChange = 30 * time.Second
    ShutdownRelease  = 3 * time.Second
)

type RegisterWriter interface {
    WriteRegister(ctx context.Context, addr, value uint16) error
}
type Controller interface {
    Want(now time.Time) Want
    Changed() <-chan struct{}
}
type Want struct {
    Hold    bool
    TargetW int16
    Window  uint64
    Until   time.Time
    Next    time.Time
}
// Options gains: Control Controller; Heartbeat, MinChange time.Duration
```

```go
// internal/telemetry
const (
    ControlOff       = "off"
    ControlIdle      = "idle"
    ControlHolding   = "holding"
    ControlReleasing = "releasing"
    ControlFault     = "fault"
)

// Control is the poller's reconcile status; the zero value (Enabled false)
// means control is off.
type Control struct {
    Enabled                bool
    State, Reason          string
    Since                  time.Time
    PointRead, TargetRead  int64
    ReadAt                 time.Time // zero: never read
    WantHold               bool
    WantTargetW            int64
    Until                  time.Time
    LastHeartbeat          time.Time
    Heartbeats             int
    Writes, WriteFailures  int
    Streak                 int
    LastError              string
    LastErrorAt            time.Time
    LastReleaseReason      ReleaseReason // "" until the first release
    LastReleaseAt          time.Time
}
// Snapshot gains: Control Control

// ReleaseReason is why the poller wrote the control point to 0; its values
// are the published enum and the log's reason key.
type ReleaseReason string

const (
    ReleaseWindowEnded   ReleaseReason = "window_ended"
    ReleasePlanChanged   ReleaseReason = "plan_changed"
    ReleaseStartUp       ReleaseReason = "start_up"
    ReleaseStaleOverride ReleaseReason = "stale_override"
    ReleaseFault         ReleaseReason = "fault"
    ReleaseTargetNotHeld ReleaseReason = "target_not_held"
    ReleaseShutdown      ReleaseReason = "shutdown"
)

// ReleaseReasons returns every reason, in the order above; the Home
// Assistant enum options are built from it.
func ReleaseReasons() []ReleaseReason
```

```go
// internal/modbus
const FuncWriteSingle uint8 = 0x06
func (c *Client) WriteRegister(ctx context.Context, addr, value uint16) error

// internal/stream
func ControlWritable(addr uint16) bool
```

```go
// internal/mockdevice
type Sim struct{ /* … */ }
type SimControl struct {
    Point         uint16
    TargetW       int16
    LastHeartbeat time.Time
    Active        bool
}
func NewSim(words map[uint16]uint16, opts ...Option) *Sim
func (s *Sim) Read(addr, count uint16) ([]uint16, uint8) // exception code, 0 for none
func (s *Sim) Write(addr, value uint16) uint8
func (s *Sim) Control() SimControl

func WithClock(now func() time.Time) Option
func WithWatchdog(d time.Duration) Option // default 60 s
func WithRamp(d time.Duration) Option     // default 6 s
func WithExclusiveClient() Option

func (s *Server) StartAt(addr string) (string, error) // loopback only
func (s *Server) Control() SimControl
```

```go
// internal/mqtt
type Message struct {
    Topic    string
    Payload  []byte
    Retained bool
}
type Subscription struct {
    Topic          string
    RetainHandling byte
    Handle         func(Message)
}
// Options gains: Subscriptions []Subscription; OnSubscribed func(granted bool)
// Connected reports true only once the current connection's subscribe step
// has finished (immediately on connect when there are no subscriptions).
func (c *Client) Connected() bool
```

```go
// internal/homeassistant
const Button = "button"
func ControlEntities() []Entity
func (c Config) PlanTopic() string        // <base>/plan
func (c Config) PlanCommandTopic() string // <base>/plan/set
func (c Config) BuildControlRemoval() []Message
// Config gains: Control bool

// internal/publisher
// Options gains: Plan func(now time.Time) ([]byte, bool)

// internal/server
type ControlStatus struct { /* recovery, revision, source, accepted at, windows, active, rejection, caps */ }
// Options gains: Control func() ControlStatus

// internal/config
// Config gains: ControlEnabledVar bool; ControlMaxChargeW, ControlMaxDischargeW int
func (c *Config) ControlEnabled() bool

// internal/cmd
// Hooks gains (mock mode only):
//   OnInbound func(deliver func(topic string, payload []byte, retained bool))
```

## Requirement IDs proposed

New prefixes in `REQUIREMENTS.md`, and a new product spec
`docs/specs/08-device-control.md` (the plan schema and rules, the plan
document, reconcile, the states, the entities, the live checklist, the
Home Assistant examples):

| Prefix | Area |
|---|---|
| `CT` | Device control: the plan, its validation, the store, recovery and the plan document |
| `MD` | The behavioural mock device: simulation, watchdog, ramp, exclusive mode, `mock-device` |

### CT — Control

- **REQ-CT-01** A plan command is at most 16384 bytes and is decoded with `encoding/json/v2` rejecting unknown members, case-mismatched names, duplicate names, invalid UTF-8 and trailing data: a JSON object with only `windows`, each window with only `mode`, `power`, `from` and `until`. → `internal/control/plan.go`
- **REQ-CT-02** `mode` is `charge` or `discharge`; `power` is a whole number of watts, not negative, at most `CONTROL_MAX_CHARGE_POWER` or `CONTROL_MAX_DISCHARGE_POWER` for its mode as sent, then rounded towards zero to a multiple of 50; 0 is allowed. → `internal/control/plan.go`
- **REQ-CT-03** `until` is required and `from` optional, both RFC 3339 with an offset, normalised to UTC and truncated to the whole second before any other rule, `from` before `until`; windows that have ended or end within 60 s are dropped, not rejected, and if none remain the result is the empty plan; of the rest, a missing or past `from` is now, `until` is at most 48 h ahead, each lasts at least 60 s from `max(from, now)`, at most 48 windows are sent, and windows are sorted and may touch but not overlap. → `internal/control/plan.go`
- **REQ-CT-04** A command is accepted or rejected whole with the first failing rule's fixed reason (at most 200 characters); an accepted plan replaces the current one, `{"windows":[]}` cancels it, a rejection keeps it and is recorded with its time, and an identical plan keeps the current revision and window IDs, a current window in its last 60 s counting as identical when the command re-sent it. → `internal/control/store.go`
- **REQ-CT-05** Recovery decodes a retained plan document with the same options except that unknown top-level members are ignored, then applies the command rules (ended windows dropped, `from` clamped); a failing recovered plan is discarded whole and recorded as a rejection. → `internal/control/plan.go`
- **REQ-CT-06** Recovery happens once per process and closes on a retained plan, an accepted command, or the bridge's `CloseRecovery` 5 s after the latest fully granted subscribe unless the connection is lost first; a refused subscribe makes it `unavailable` until a later grant; while not closed, `Want` holds nothing and no plan document is available. → `internal/control/store.go`
- **REQ-CT-07** `Want(now)` is a pure function of the plan and now: hold exactly when a window contains now, target +power for charge and −power for discharge, the window's ID (0 for none), its end and the next boundary. → `internal/control/store.go`
- **REQ-CT-08** The store swaps an immutable plan atomically, signals `Changed` through a 1-buffered channel without blocking, and every method that reads or changes plan state takes now; the package has no I/O, no goroutines and imports no internal package. → `internal/control/doc.go`
- **REQ-CT-09** The plan document carries `revision`, `accepted_at`, `source`, the windows not yet ended, `active`, `rejected` and `control` (state and since) in a fixed field order, so equal views encode to equal bytes. → `internal/control/document.go`
- **REQ-CT-10** The plan document's `control` block carries `last_release_reason` and `last_release_at`, both `null` until the first release in this process; they are never read back by recovery. → `internal/control/document.go`

### PL — Polling (reconcile)

- **REQ-PL-16** With control on, a control cycle reads `45649x2` before any write, updating the two raw rows; it runs at every session start (before identity), when the control timer fires and on `Changed`; when idle with nothing owed no control request is sent; with control off the poller never reads `45649x2` on its own. → `internal/poller/control.go`
- **REQ-PL-17** A take writes the target when it differs and writes the control point 1 only after a read in the cycle shows the target register equal to the window's target, waiting when the target write is held back or failed; a hold rewrites the target only when it differs; a release writes the control point 0 and nothing else; every target or control point write is followed at once by a verify read of `45649x2`, and a heartbeat is not. → `internal/poller/control.go`
- **REQ-PL-18** The heartbeat (40608 = 1) is written only while holding, only when the last read in the same cycle shows control point 1 and the wanted target, and at most once per `Heartbeat` (default 20 s), on a timer independent of the poll intervals. → `internal/poller/control.go`
- **REQ-PL-19** The first cycle of the process releases any non-zero control point before any heartbeat; after a reconnect the first cycle reads, resumes with a heartbeat only if the registers match what the plan wants now, and otherwise releases before any heartbeat. → `internal/poller/control.go`
- **REQ-PL-20** A target write and a take each happen at most once per `MinChange` (default 30 s), counted from the last acknowledged write; a retry after a failed write waits for its retry time instead (REQ-PL-21) until a send of it is acknowledged, after which sending it again is a new write under the floor and, for a target, the rewrite cap (REQ-PL-22); a release is never delayed. → `internal/poller/control.go`
- **REQ-PL-21** A failed write (exception, refusal before sending, transport or protocol error, or a control point not reading back as written; one write is at most one failure; only a transport or protocol error loses the connection) is retried after 5 s, then 10 s (a failed release keeps retrying, at 20 s and then every 30 s), each retry reading first, with no heartbeat while owed, and an acknowledged heartbeat resets only a streak of heartbeat failures; the third consecutive failure, or the third drop of a held control point in one window (after two retakes), releases, enters `fault` and takes nothing until the wanted window changes (a cancel clears it; an identical re-send does not); a control read answered with an exception is retried after 5 s. → `internal/poller/control.go`
- **REQ-PL-22** A target that reads back other than the one the daemon wrote or confirmed for the window, whatever the control point reads, is logged at Warn and rewritten at most twice per window; the next time the daemon stops for the rest of that window, releasing if the control point is non-zero, without a fault. → `internal/poller/control.go`
- **REQ-PL-23** With control on, requests run under `context.WithoutCancel` bounded by `DEVICE_TIMEOUT`, and a response that completes after the context ended is still recorded; when the context ends, the request in flight completes, then a non-zero control point is read and written to 0 within 3 s before the connection closes. → `internal/poller/schedule.go`
- **REQ-PL-24** With control on, a connection that does not implement `RegisterWriter` leaves control `off` with an Error log; reads continue. → `internal/poller/control.go`
- **REQ-PL-25** Immediately before sending any queued write (target, control point or heartbeat) the poller evaluates `Want(now)`; if the window or target differs from the one the write was queued for, or the window has ended, it drops the control queue and queues a read; the shutdown release is exempt. → `internal/poller/control.go`
- **REQ-PL-27** Every release records its `telemetry.ReleaseReason` and time in `Snapshot.Control` and logs `control release` with the same value as `reason`, keeping the reason it was first decided with across its retries; a release in the first cycle of the process is `start_up` and one in the first cycle after a reconnect is `stale_override`, unless a release was already owed, which keeps its reason. A take logs `control take`, a target rewrite `control target`, a target read back other than the daemon's `control target changed by device`, and a fault that ends `control fault cleared`. → `internal/poller/control.go`
- **REQ-PL-26** With control on, the control wake is at most 5 minutes away; a wake sends a request only when the wanted hold, window or target differs from the last decision, or a heartbeat, retry or held-back write is due. → `internal/poller/control.go`
- **REQ-PL-08** (amended) adds: with control on, a cancellation cannot surface as a request error (requests run under `context.WithoutCancel`), so the context check moves after the outcome is recorded. → `internal/poller/schedule.go`
- **REQ-PL-04** (amended) Pending work is taken one request at a time in control, identity, fast, slow order, so a control operation or a fast pass pre-empts a slow pass at the next block boundary. → `internal/poller/schedule.go`
- **REQ-PL-05** (amended) `POLL_PACE` is the minimum gap between the end of one response and the next request, reads and writes alike, across tiers, including the first request after a reconnect; the shutdown release is exempt. → `internal/poller/schedule.go`
- **REQ-PL-12** (amended) `Snapshot` loads an atomic pointer and never returns nil; a snapshot is published at construction and after every read, write and link change, and carries the raw table's device ID and the reconcile status. → `internal/poller/poller.go`
- **REQ-PL-13** (amended) The poller imports neither the Modbus client nor the control package; it sees `Conn`, `DialFunc`, `RegisterWriter` and `Controller` and recognises an exception through `stream.ExceptionCode`. → `internal/poller/poller.go`

### MB, RM, TM

- **REQ-MB-01** (amended) The `Client` sends function 03, and function 06 only through `WriteRegister`; one function builds every frame from those two fixed codes; there is no function 16 and no generic way to send another code. → `internal/modbus/client.go`
- **REQ-MB-10** `WriteRegister` sends function 06 with the address and value as given; a response that is not function 06 echoing both exactly, or an exception with a function code other than 0x86, is an error wrapping `ErrProtocol`; a 0x86 exception is `*ExceptionError{Function: 0x06}`; the semaphore, timeout, cancellation and unusable-after-error rules of reads apply. → `internal/modbus/client.go`
- **REQ-RM-16** `ControlWritable` is true for exactly `control_point` (45649), `battery_target_power` (45650) and `heartbeat` (40608). → `internal/stream/table.go`
- **REQ-TM-11** `Snapshot.Control` carries the reconcile status (state, reason, since, read-back, wanted hold and target, heartbeat, write counts, last error, last release reason and time), zero when control is off; it is not part of the typed core. → `internal/telemetry/snapshot.go`
- **REQ-TM-12** `ReleaseReason` and `ReleaseReasons` are the one definition of the release reasons: `window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`, `target_not_held`, `shutdown`. → `internal/telemetry/snapshot.go`

### MD — Mock device

- **REQ-MD-01** The mock answers function 06 only where `stream.ControlWritable` is true, echoing the request; elsewhere exception 02; a control point outside 0–4 or a heartbeat other than 1 gets exception 03; a refused 06 carries function code 0x86 and a refused 03 keeps 0x83; function 16 and other codes get exception 01 with their own code and the exception bit; `FunctionCounts` counts every request. → `internal/mockdevice/sim.go`, `internal/mockdevice/server.go`
- **REQ-MD-02** The override is active exactly when the control point is 1 and the last heartbeat is within the watchdog (default 60 s); a timeout clears no register, and a later heartbeat revives the override. → `internal/mockdevice/sim.go`
- **REQ-MD-03** While active, `battery_power` ramps linearly over the ramp time (default 6 s) to the target, and back to the baseline word when inactive; `grid_power` follows by the same delta and `inverter_active_power` by its negative; nothing else changes. → `internal/mockdevice/sim.go`
- **REQ-MD-04** The simulator has no goroutines and reads time from its clock (`WithClock`, default `time.Now`); `Sim` can be driven without sockets. → `internal/mockdevice/sim.go`
- **REQ-MD-05** With no write, the mock serves exactly the words it was given, as before. → `internal/mockdevice/server.go`
- **REQ-MD-06** `Control` reports the simulated control point, target, last heartbeat and whether the override is active. → `internal/mockdevice/server.go`
- **REQ-MD-07** `WithExclusiveClient` answers only the newest open connection; requests on others are never answered. → `internal/mockdevice/server.go`
- **REQ-MD-08** `StartAt` refuses any address that is not a literal loopback IP or `localhost`, and closes and refuses a listener whose bound address is not loopback. → `internal/mockdevice/server.go`
- **REQ-MD-09** `mock-device` serves the synthetic installation on `--listen` (default `127.0.0.1:5020`), with `--exclusive` for exclusive mode, ignores `MODE` and the environment, and runs until interrupted. → `internal/cmd/mockdevice.go`
- **REQ-CP-19** (amended) The mock device `Server` (`New`, `Start`, `StartAt`, `Addr`, `Close`) listens on loopback only and answers function 03 with the words when every address in the range is assigned and exception 02 otherwise; write-only registers are never served. → `internal/mockdevice/server.go`
- **REQ-CP-20** (amended) The mock device answers function 06 as REQ-MD-01 says and any other function code but 03 with exception 01, counted and never acted on; `FunctionCounts` lets tests prove which functions were sent. → `internal/mockdevice/server.go`

### MQ, HA

- **REQ-MQ-04** (amended) The client publishes at QoS 1; it subscribes only to its `Subscriptions`, on every connection, in one SUBSCRIBE at QoS 1 with `NoLocal` off, bounded by 5 s, before the connection-up hook; any refused SUBACK code makes the subscribe a failure, logged at Warn and retried every 5 minutes on that connection, the wait ending as soon as the connection does; it reports `OnSubscribed` and, when an established connection is lost, `OnConnectionDown`; its CONNECT advertises a Maximum Packet Size of 65536 bytes; with none it subscribes to nothing. → `internal/mqtt/client.go`
- **REQ-MQ-17** Inbound messages are copied (topic, payload, retain flag) on paho's routing goroutine and handed to the subscription with the exact topic; handlers do not block. → `internal/mqtt/client.go`
- **REQ-MQ-18** With control on, the bridge subscribes to `<base>/plan/set` (retain handling 2) and `<base>/plan` (retain handling 0); a retained command is ignored with a Warn; a retained plan goes to recovery; a live plan message is ignored; a granted subscribe starts a fresh 5 s recovery timer, a lost connection stops a pending one, and a refused subscribe, or a bridge that goes idle without subscribing (no serial number, or a client that cannot be built or started), makes recovery `unavailable`. → `internal/cmd/mqtt.go`
- **REQ-MQ-20** With subscriptions, `Connected` turns true only after the current connection's subscribe step has finished (granted, refused or timed out) and only if that connection is still the current one, so neither a tick nor the republish pass can publish bridge `online` before the subscriptions exist; without subscriptions it turns true on connect, as before. → `internal/mqtt/client.go`
- **REQ-MQ-19** The service publishes the plan document retained on `<base>/plan` only once recovery has closed, after the state document (and also when the state document could not be built), in every republish pass and in a tick when its bytes differ; with control off the republish pass publishes empty retained payloads to the control discovery topics and to `<base>/plan`. → `internal/publisher/service.go`
- **REQ-MQ-08** (amended) The republish pass publishes, in order, every discovery config (with the control configs when control is on, or their removals when off), bridge `online`, device availability, the state document and the plan document when available, for the current snapshot, retained; … (rest unchanged). → `internal/publisher/service.go`
- **REQ-HA-11** With control on, `ControlEntities` adds eight entities reading `~/plan` with bridge availability: `control_state` and `control_mode` (`enum` with fixed options), `control_power` (signed W, unknown with no active window), `control_until` (`timestamp`), `control_plan` (window count with JSON attributes), `control_last_rejection` (diagnostic, unknown with no rejection), `control_last_release` (diagnostic, REQ-HA-15) and the `control_cancel` button. → `internal/homeassistant/control.go`
- **REQ-HA-12** `control_plan` carries `json_attributes_topic: ~/plan` and a template exposing `windows`, `revision`, `accepted_at` and `source`. → `internal/homeassistant/control.go`
- **REQ-HA-13** `control_cancel` is a `button` with `command_topic: ~/plan/set`, `payload_press: {"windows":[]}`, `qos: 1`, `retain: false` and no state topic. → `internal/homeassistant/control.go`
- **REQ-HA-14** With control off, `BuildControlRemoval` returns an empty payload for each control discovery topic and for `<base>/plan`. → `internal/homeassistant/control.go`
- **REQ-HA-15** `control_last_release` is a diagnostic `enum` sensor named "Last release" whose options are `telemetry.ReleaseReasons()`, reading `value_json.control.last_release_reason` (unknown when null), with `last_release_at` as its `at` attribute through `json_attributes_topic: ~/plan`. → `internal/homeassistant/control.go`
- **REQ-HA-02** (amended) adds `<base>/plan` and `<base>/plan/set`. → `internal/homeassistant/topics.go`
- **REQ-HA-03** (amended) The `state_topic` `~/state` and `value_template` reading `value_json.<key>` apply to the rows of `Entities`; control sensors use `state_topic` `~/plan` with their own templates, and the control button has neither; the other keys, the device block and `enabled_by_default` apply to every entity. → `internal/homeassistant/discovery.go`

### CF, LC, HS, SC

- **REQ-CF-19** `config.LoadServe` reads `CONTROL_ENABLED` in every mode: empty or `false` (default) or `true`, anything else an error. → `internal/config/config.go`
- **REQ-CF-20** `CONTROL_MAX_CHARGE_POWER` (default 1000) and `CONTROL_MAX_DISCHARGE_POWER` (default 800) are whole watts from 50 to 2500 in multiples of 50. → `internal/config/config.go`
- **REQ-CF-21** In live mode `CONTROL_ENABLED=true` without `MQTT_BROKER_URL` is refused; `ControlEnabled` is true when `CONTROL_ENABLED` is true and the mode is mock or MQTT is on. → `internal/config/config.go`
- **REQ-CF-22** With `CONTROL_ENABLED=true`, `LoadServe` refuses a `DEVICE_TIMEOUT` above 10 s. → `internal/config/config.go`
- **REQ-CF-10** (amended) `.env.dist` also lists `CONTROL_ENABLED=false` and the two caps. → `.env.dist`
- **REQ-CF-15** (amended) the control variables join the serve-only set. → `internal/config/config.go`
- **REQ-LC-07** With control off the dial adapter returns a connection with no write method; with control on it refuses, before sending, any address outside `stream.ControlWritable`, a control point other than 0 or 1, a heartbeat other than 1 and a target beyond ±2500 W, with an error wrapping `poller.ErrWriteRefused`. → `internal/cmd/conn.go`, `internal/cmd/control.go`
- **REQ-LC-08** With control on, `serve` builds the store with the caps, passes its adapter to the poller, the plan document and subscriptions to the bridge and its status to the page, and logs `control on`; in mock mode it closes recovery at start and calls `Hooks.OnInbound` with a dispatcher for the two plan topics. → `internal/cmd/serve.go`
- **REQ-LC-03** (amended) adds: the poller's shutdown release runs as soon as the context ends, concurrently with the MQTT teardown. → `internal/cmd/serve.go`
- **REQ-SC-13** (amended) `Hooks` adds `OnInbound` to the mock-mode fields. → `internal/cmd/root.go`
- **REQ-SC-14** (amended) the root help lists `capture`, `mock-device` and `serve`. → `internal/cmd/root.go`
- **REQ-SC-19** An architecture test enforces the internal package import table of `docs/specs/08-device-control.md` on every non-test file, failing on a package missing from the table. → `internal/archtest/imports_test.go`
- **REQ-HS-10** The status page has a Control section (state, plan and recovery, active and queued windows, last rejection, last release with its time, read-back, heartbeat, write counts, last error, caps), shown as off when the server has no control function; it has no form; `/readyz` ignores control. → `internal/server/page.go`

## Decisions made in this document

Calls the codebase forced that the approved summary did not settle. Each can
be vetoed.

1. **Recovery closes 5 s after a fully granted subscribe** when no retained
   plan arrives; otherwise "publish nothing until recovery has finished"
   would never finish on a broker with no retained plan. The timer lives in
   the bridge (`time.AfterFunc` calling `CloseRecovery`) so the store stays
   pure and the `control plan recovery: none` log has a trigger.
2. **Control entities read `<base>/plan`**, whose document carries the
   reconcile state; the 38-entity state document is untouched.
3. **Control entities use bridge availability only.**
4. **`control_power` is signed like `battery_power`** and unknown when no
   window is active.
5. **Control off also clears the retained plan topic** (empty retained
   payload) as well as the control discovery configs, so re-enabling
   control never recovers a forgotten plan.
6. **An identical re-sent plan keeps its revision and window IDs**, so the
   re-send automation causes no write and does not clear a fault. A cancel
   does clear a fault (the window changes to none), so "cancel, then
   re-send" is the way to retry a faulted window with the same plan.
7. **The cap is checked on the power as sent, before rounding.**
8. **Ended windows are dropped, not rejected, in commands as in recovery.**
   A window that has ended or ends within 60 s is dropped from a command
   exactly as from a recovered plan; the rest is validated by the other
   rules; if nothing remains, the result is the empty plan (a cancel). The
   published plan shows what was kept. Rejecting such a plan would defeat
   the re-send automation (decision 10), which re-sends whatever Home
   Assistant last built. A malformed ended window is still an error. A
   recovered plan that fails validation is discarded whole and recorded as
   a rejection.
9. **Limits:** payload 16384 bytes; reasons at most 200 characters; the
   `power` field is never signed.
10. **Device-changed target: two rewrites per window, then release for the
    rest of the window**, state `idle`, reason `target_not_held`.
11. **A control point that will not stick counts as a failed write**; the
    fault comes on the third consecutive failure.
12. **A release writes only the control point**; the target is left.
13. **Retry backoff:** 5 s then 10 s for owed writes (the third failure is
    the fault, about 15 s after the first, for an exception and for a
    point that will not stick alike); 5, 10, 20, then every 30 s for
    releases. A retry waits for `retryAt`, not for a floor; floors count
    from acknowledged writes only.
14. **Heartbeat and floor are poller options with defaults**, not
    environment variables; the three variables stay the only new ones.
15. **Config rules:** `CONTROL_ENABLED` strictly `true`/`false`; caps 50 to
    2500 W in 50 W steps; live control without a broker refused at
    start-up.
16. **Mock-mode control** closes recovery at start; plans arrive only
    through `Hooks.OnInbound`.
17. **The simulator is always on** in the mock device; reads are unchanged
    until something writes.
18. **Simulator model:** linear 6 s ramp; grid by the battery's delta,
    inverter by its negative; consumption and SOC fixed; heartbeat value 1
    only; control point 0 to 4; exception 02 off the allowlist, 03 for a
    bad value, 01 for other functions; every exception carries the
    request's function code with the exception bit (0x86 for a write,
    0x83 for a read).
19. **Exclusive mode:** the newest open connection is served.
20. **`mock-device`:** default `127.0.0.1:5020`, flags `--listen` and
    `--exclusive`, ignores the environment.
21. **REQ prefixes `CT` and `MD`**; the reconcile requirements stay under
    `PL`; the product spec is `docs/specs/08-device-control.md`.
22. **Value checks in the control adapter** (point 0 or 1, heartbeat 1,
    target within ±2500 W) on top of the address allowlist.
23. **The plan document is published on the publisher's tick** (at most one
    fast interval late), with no separate notify path.
24. **No runtime clamp to the capability registers**, and no comparison of
    measured power with the target.
25. **`control on` is logged; nothing is logged when control is off.**
26. **Control never affects `/readyz`.**
27. **`OnSubscribed` callback** on the MQTT client rather than a changed
    `OnConnectionUp` signature.
28. **The architecture test checks the internal import table only**; no
    third-party or identifier rules. The write path is held by the import
    rules, the read-only dial adapter and `capture`'s read-only interface.
29. **`capture` holds connections behind a read-only interface.**
30. **`Connected()` turns true only after the connection's subscribe step**
    (with subscriptions), so neither a publisher tick nor the republish
    pass can publish bridge `online` before the daemon can receive a
    re-sent plan.
31. **A refused or partly refused SUBACK** makes recovery `unavailable`
    (no plan document, nothing held, Error log, retry every 5 minutes and on
    reconnect) instead of leaving it open silently or closing it as "no
    plan"; an accepted command still closes recovery.
32. **A take writes the control point only after a read shows the target**;
    a held-back or failed target write makes the take wait.
33. **Every queued write re-checks `Want(now)`** and drops the queue on a
    changed window or target, so no take or heartbeat follows a cancel.
34. **`DEVICE_TIMEOUT` is capped at 10 s with control on**, which bounds the
    poller's shutdown at 13 s and the steady heartbeat gap at 52 s.
35. **Plan decoding uses `encoding/json/v2`** (GA in Go 1.27, no
    `GOEXPERIMENT`) with unknown members, case-mismatched names and
    duplicate names rejected; the `go-1.27` skill is corrected.
36. **The control wake is capped at 5 minutes**, bounding the effect of a
    wall-clock step on window starts, with no request sent unless something
    is due.
37. **Reconnect resumes a matching override (owner sign-off needed).** The
    approved text says "start-up and every reconnect: read first and clear
    any stale override before any heartbeat". This design reads "stale" as
    "does not match what the plan wants now": start-up always clears; after
    a reconnect, registers that match the current window are resumed with a
    heartbeat, and anything else is released before any heartbeat. The
    stricter reading (always release after a reconnect, then take again)
    would drop to the app schedule for a few seconds on every network blip
    and add a take per reconnect against the 30 s floor. The same rule
    settles a write lost with its connection: its outcome is unknown, and
    the reconnect read resumes only on a match and otherwise releases
    before any heartbeat. An earlier draft also set `releaseOwed` on a lost
    write, which contradicted this rule; it was removed.
38. **Last release reasons are snake_case** (`window_ended`, `start_up`,
    …), defined once in `internal/telemetry` and used for the snapshot, the
    `control release` log and the published enum, so the log no longer uses
    the spaced wording. `stale_override` covers every release in the first
    cycle after a reconnect. The last release is process-local, not
    recovered; its time is an attribute (`at`) of the enum sensor rather
    than a second timestamp entity.
39. **No per-request log in the mock**; ordering is asserted on the
    poller's fake connection.

## Notes for the owner (accepted risks)

- **The 5 s recovery grace** could, on a very slow broker that delivers the
  retained plan more than 5 s after the SUBACK, let the daemon close
  recovery with no plan and then publish an empty plan document over the
  retained one. Brokers send retained messages straight after the SUBACK on
  the same connection, so this is not expected; the re-send automation
  would restore the plan.
- **A charge or discharge below 50 W rounds to 0 W**, which takes control
  and holds the battery idle for that window, suppressing the app's
  schedule (including the night charge) until the window ends.
- **An identical re-send does not clear a fault.** To retry a faulted
  window, send a changed plan, or cancel and then re-send.
- **With slow but successful requests near the 10 s cap**, a target change
  held back by the 30 s floor can let the override lapse to the app
  schedule for a few seconds before the new target is heartbeated (see
  Watchdog margin). With measured response times this does not happen.
- **A restart mid-window** drops the override for a few seconds (start-up
  always clears), then a recovered window is taken again.

## Open questions and untested items

For the owner, none blocking:

- **Grid sign.** The probe's grid readings matched the catalog's "+ import
  / − export" in both directions. Should commit 2 lift "unconfirmed" from
  the grid sign in `docs/specs/01-register-map.md`, `04-telemetry.md`,
  `07-mqtt-home-assistant.md` and `internal/telemetry/doc.go`? The design
  assumes the label stays until the owner says otherwise.
- **Untested on the device** (owner checklist, later): control points 2 to
  4 (never written by this work); powers above 150 W; function 16 (not
  used); behaviour at the backup reserve and the SOC limits; what "View
  only" access returns for a write; which exception a write to a read-only
  register returns, to align the mock's exception 02.

## Verification

- Every task: `make build vet test test-e2e lint fmt-check` and
  `go test -race ./...` clean before its commit.
- **Control off sends no writes:** the existing "only function 03" tests
  (`internal/poller/loopback_test.go`, `internal/cmd/serve_test.go`,
  `e2e/serve_test.go`) stay and now prove it; plus no subscription (the MQTT
  fake records none), no `45649x2` read in the poller fake connection's
  operation log, and the dialled connection has no `WriteRegister`.
- **`control`:** table tests for every validation rule and its exact
  reason, including `{"Windows":[]}` (case mismatch → unknown field) and
  `{"windows":[],"windows":[]}` (duplicate field), a payload of 16385
  bytes, trailing data, a fractional and an exponent power; rounding
  (175 → 150, 40 → 0, 1020 over a 1000 cap rejected); ended and
  ending-within-60 s windows dropped from a command, a plan of only ended
  windows becoming the empty plan, and a malformed ended window still
  rejected; touching versus overlapping windows; `from` clamping; the
  48-window and 48 h limits; identical re-send keeps the revision; `Want`
  and `Next` across boundaries; recovery: retained plan, command first,
  `CloseRecovery` closing once and reporting it, `unavailable` then a later
  grant, discarded plan, ended windows dropped; the document golden file
  and byte-equality.
- **Poller under synctest against `mockdevice.Sim`** (fake connection, no
  sockets), each asserting on an operation log:
  - a window starts, holds and is released within one cycle of its end;
  - a stale override (Sim preloaded with point 1) is cleared before the
    first heartbeat;
  - heartbeats stop (control removed mid-window) and the Sim drops the
    override after 60 s;
  - shutdown mid-window leaves the control point at 0, within 3 s, even
    with a request in flight;
  - a plan spammed every second for 24 h (alternating targets and cancels)
    stays within the bounds: at most one target write and one take per
    30 s, releases at most takes + 1, heartbeats at least 20 s apart;
  - every write follows a read of its register in the same cycle, and every
    heartbeat follows a matching read;
  - only allowlisted registers are written;
  - three exceptions → fault, no take until the window changes; a
    device-changed target → two rewrites then release; a point that will
    not stick → fault; a lost connection mid-window resumes or releases;
  - touching windows hand over with a target write and no release;
  - the longest heartbeat gap while holding stays under 60 s (steady hold,
    with the fake adding a 10 s delay to each request);
  - a take whose target write is held back by the floor, or fails, writes
    no control point until a read shows the target;
  - a cancel arriving between a queued target write and its point write
    (and between a read and its heartbeat) drops the queue: no point 1 and
    no heartbeat are sent after the cancel;
  - after a reconnect, matching registers are resumed with a heartbeat and
    non-matching ones are released before any heartbeat;
  - a response completing after the context ended is recorded, then the
    shutdown release runs;
  - each release path records its reason and time in `Snapshot.Control`
    and logs the same value: `window_ended`, `plan_changed` (cancel),
    `start_up`, `stale_override` (reconnect with non-matching registers),
    `fault`, `target_not_held`, `shutdown`; the reason stays empty with no
    release;
  - a wall-clock step is simulated by a `Controller` whose windows move:
    the start is seen within the 5-minute wake cap, and 5-minute idle wakes
    send no request.
- **`modbus`:** function 06 frame bytes; echo mismatch of address, value,
  function or length → `ErrProtocol` and unusable; a 0x86 exception →
  `*ExceptionError{Function: 6}`, usable; a 0x83 answer to a write →
  `ErrProtocol`; timeout and cancellation; no address in errors.
- **`mqtt`:** with a subscribe that blocks on a fake SUBACK, `Connected()`
  stays false and a publisher tick fired during the subscribe publishes
  nothing (in particular no bridge `online`); once the SUBACK arrives,
  `Connected()` is true and the republish pass publishes `online`; a
  connection lost mid-subscribe never reads as connected; a partly refused
  SUBACK reports `OnSubscribed(false)` and is retried after 5 minutes; with
  no subscriptions `Connected()` behaves as today.
- **`config`:** `DEVICE_TIMEOUT=11s` with `CONTROL_ENABLED=true` refused,
  accepted with control off.
- **`mockdevice`:** every exception case, with 0x86 for refused writes and
  0x83 for refused reads; watchdog with the injected clock;
  no clear on timeout; revive on heartbeat; ramp values at 0, 3 and 6 s;
  exclusive mode starves the older connection; `StartAt` refuses
  non-loopback; reads unchanged with no write.
- **Plan handling end to end in `cmd`:** valid, overlapping, over-cap,
  misspelt and empty plans through the inbound handler; a retained command
  ignored; recovery from a retained plan; no plan document published
  before recovery completes, nor while it is `unavailable` (`Recording`);
  the 5 s timer closing recovery and logging `control plan recovery: none`.
- **`homeassistant`:** golden discovery payloads for `control_state`,
  `control_plan`, `control_last_release` (options equal to
  `telemetry.ReleaseReasons()`) and `control_cancel`; eight removal
  messages plus the plan topic; the existing 38 goldens unchanged.
- **`control` document:** goldens with the last release null and set; a
  recovered document's `last_release_*` ignored.
- **Real broker in CI** (`make test-mqtt`): subscribe and receive; a
  retained `plan` delivered on subscribe with `NoLocal` off; a retained
  `plan/set` not delivered (retain handling 2); resubscribe after
  `TerminateConnectionForTest`; SUBACK checked; `Connected()` true only
  after the SUBACK.
- **End to end in mock mode** (`e2e`): `serve` with `CONTROL_ENABLED=true`,
  a plan injected through `Hooks.OnInbound`, the mock's control point and
  target change and `FunctionCounts` shows bounded function 06; the control
  discovery configs and the plan document appear in `Recording`; the cancel
  payload releases (point 0); with control off, the removal messages appear
  and no function 06 is sent.
- **Architecture test** passes on the branch and fails on a deliberate
  `poller` → `modbus` import (checked once by hand, not committed).
- **Status page:** the Control section for off, idle, holding with queued
  windows, and fault, with the Last release line as `—` and as a reason
  with its time; browser QA with before/after screenshots in mock mode
  for the pull request.
- **Owner-run on the real device after release**, never by an agent: the
  checklist below.

## Commits

Sequential, test-first, one task and one commit each, with the spec and
`REQ-*` lines in the same commit as the behaviour:

| # | Commit | Contents | Requirements |
|---|---|---|---|
| 1 | `test(arch): enforce package import rules` | `internal/archtest`; the internal import table written against today's code (`internal/control` listed ahead of its creation) | SC-19 |
| 2 | `feat(modbus): add function 06 single-register write` | `WriteRegister`, the shared frame builder, the 0x86 exception decoding, `stream.ControlWritable`, `capture` narrowed to a read-only interface; the probe findings and the rewritten question 8 in `01-register-map.md`; `bin/probe` deleted locally (git-ignored) with its scratch source | MB-01 amended, MB-10, RM-16 |
| 3 | `feat(mockdevice): simulate control point, watchdog and power ramp` | `Sim`, function 06, exceptions with the request's function code, `WithClock`, `WithWatchdog`, `WithRamp`, `Control`; the existing function 06 test in `server_test.go` updated | CP-20 amended, MD-01 to MD-06 |
| 4 | `feat(mockdevice): add exclusive-client mode and standalone mock-device command` | `WithExclusiveClient`, `StartAt`, the cobra subcommand | CP-19 amended (it names `StartAt`), MD-07 to MD-09, SC-14 amended |
| 5 | `feat(control): plan model, validation and atomic store` | `internal/control` with the `encoding/json/v2` decoder; `08-device-control.md` started (plan, rules, document with the last-release fields); the `go-1.27` skill's json/v2 note corrected | CT-01 to CT-10 |
| 6 | `feat(poller): reconcile control registers in the poll loop` | seams, control queue priority, cycles, take (target confirmed first), hold, release, start-up clear and reconnect resume, heartbeat timer, queued-write re-check, 5-minute wake cap, `telemetry.Control` with `ReleaseReason` and the last release (`window_ended`, `plan_changed`, `start_up`, `stale_override`) | PL-04, PL-12, PL-13 amended, PL-16 to PL-19, PL-24 to PL-27, TM-11, TM-12 |
| 7 | `feat(poller): bound control writes and release on failure and shutdown` | floors, retries, fault, device-changed target, `WithoutCancel` requests and late responses recorded, shutdown release (reasons `fault`, `target_not_held`, `shutdown`) | PL-05, PL-08 amended, PL-20 to PL-23 |
| 8 | `feat(mqtt): subscribe on every connection and deliver inbound messages` | `Subscriptions`, `OnSubscribed`, SUBACK checks and retry, `Connected` after the subscribe step, inbound dispatch, real-broker cases | MQ-04 amended, MQ-17, MQ-20 |
| 9 | `feat(homeassistant): control entities, button and json attributes` | `ControlEntities`, `Button`, plan topics, removal; the MQTT spec's control section; the skill updated | HA-02, HA-03 amended, HA-11 to HA-15 |
| 10 | `feat(serve): wire device control behind CONTROL_ENABLED` | config and `.env.dist`; publisher plan document and removal; the plan document's runtime (state and last release) adapted from `Snapshot.Control`; the dial adapters; the controller adapter; inbound handlers; `Hooks.OnInbound`; mock-mode e2e. `go-http-pattern-planner` runs first | CF-19 to CF-22, CF-10, CF-15 amended, MQ-08 amended, MQ-18, MQ-19, LC-07, LC-08, LC-03 amended, SC-13 amended |
| 11 | `feat(server): control section on the status page` | `ControlStatus`, the section with the Last release line, its tests. `go-http-pattern-planner` runs first | HS-10 |
| 12 | `docs: document device control and the owner's live checklist` | `00-overview.md` (control exists; the "no code path can send a write" lines), `03-polling.md` ("function 03 only"), `05-serve.md`, `06-container.md` (control variables, broker permissions, stop grace, `Recreate`), `07-mqtt-home-assistant.md` (no longer publish-only), `08-device-control.md` completed with the Home Assistant examples and the live checklist, `README.md`, `CLAUDE.md` ("Control is not built yet"), the root `Short` and serve `Long` texts | — |

## The owner's live checklist

After the release that contains this work, run by the owner only. Before
starting: the deployment uses `Recreate` with a stop grace period of at
least 20 s (30 s recommended), broker permissions restrict who may publish
to the plan topics, and `CONTROL_ENABLED=true` is set in the deployment.
`<id>` is the device ID shown on the status page.

1. **Start.** The log shows `control on` with the caps; the status page's
   Control section reads `idle`, recovery `none`; Home Assistant shows the
   eight control entities, Control state `idle`, Control plan 0, Last
   release unknown (or `start_up` if a stale override was cleared).
2. **One 150 W window.** Send a three-minute charge window:

   ```sh
   mosquitto_pub -h <broker> -q 1 -t 'ecoflow-stream/<id>/plan/set' \
     -m '{"windows":[{"mode":"charge","power":150,"until":"<now + 3 min, RFC 3339>"}]}'
   ```

   Check: `control plan accepted` and `control take` in the log; the
   retained plan on `ecoflow-stream/<id>/plan` (`mosquitto_sub -v -C 1`);
   Control state `holding`; `battery_power` about +150 W within 10 s;
   heartbeat age under 20 s on the page.
3. **Release at the end.** At `until`: `control release` with reason
   `window_ended`, and Last release `window_ended` in Home Assistant and on
   the page; `battery_power` back to the app's schedule within about
   6 s; Control state `idle`.
4. **Release on shutdown.** Start a ten-minute window, then stop the
   deployment. The log shows `control release` reason `shutdown`; the
   device is back on its schedule within about 10 s.
5. **Fallback when killed.** Start a window, then kill the process without
   a grace period. The device drops the override within about 65 s. On the
   next start the log shows a release reason `start_up` before any
   heartbeat, then `control plan recovered` and a new take if the window is
   still open.
6. **Cancel.** Start a window and press Cancel plan in Home Assistant:
   release within one cycle, Last release `plan_changed`.
7. **Rejection.** Send a charge window of 1200 W: Control last rejection
   reads `window 1: charge power 1200 W is over the 1000 W limit`; the
   current plan is unchanged.

Later, also owner-run: powers above 150 W up to the caps; behaviour at the
backup reserve and the SOC limits; "View only" access (expect a fault
about 15 s after the first refused write, and no override); and the exception a write to a
read-only register returns, to align the mock.

## Dependencies outside the daemon

- **Broker permissions.** Only Home Assistant's user may publish to
  `<base>/plan/set`, only the daemon's user to `<base>/plan`. The broker
  has no login today; this is the owner's deployment change.
- **Stop grace period** of at least 20 s (30 s recommended, as
  `docs/specs/06-container.md` already says): the device is released by
  13 s and the whole shutdown takes at most 20 s.
- **No overlap on deploy.** The old container stops before the new one
  starts (`Recreate`): the device serves one Modbus client and the broker
  one session per client ID.
- **The Home Assistant re-send automation** from decision 10.
- **NTP on the host**, since windows run on the daemon's clock.

## After this design

1. The implementation plan in
   `docs/superpowers/plans/2026-12-13-device-control.md`, reviewed by an
   independent reader and committed alone, one task per commit above, with
   a table assigning every requirement ID to exactly one task.
2. `go-http-pattern-planner` before tasks 10 and 11.
3. Execution as before: one implementer and one reviewer per task, a
   whole-branch review, `/spec-reconcile`, `/code-review`, browser QA of the
   status page with before/after screenshots, then the pull request.
   Merging, the release and the rollout stay with the owner.
