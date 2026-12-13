# 08 — Device control

With `CONTROL_ENABLED=true`, Home Assistant queues timed charge and
discharge windows over MQTT, and `serve` applies them to the device over
local Modbus TCP. The app's own schedule stays the everyday baseline; a
window is a timed exception to it. The daemon holds the plan and runs it on
its own clock: inside a window it sets the control point to the battery (1),
writes the window's battery target and heartbeats every 20 s; at the
window's end, on failure and at shutdown it releases (control point 0), and
if it dies the device's own watchdog drops the override within about 65 s.
Outside a window it holds no control and sends nothing. An accepted plan
survives a Home Assistant outage, a broker blip and a daemon restart: the
daemon recovers it from its own retained plan document, with no disk.
Control is off by default; with it off no write method is reachable, nothing
is subscribed and no control register is read.

It writes only three registers, with function 06: `control_point` (45649,
0 or 1), `battery_target_power` (45650, within ±2500 W) and `heartbeat`
(40608, 1). It does not:

- edit the app's schedule, which Modbus cannot reach;
- write settings, limits, the backup reserve, SOC limits or any other
  register;
- use control points 2 to 4 (meter, inverter, grid port) or function 16;
- offer `number`, `select` or `switch` entities that set the device
  directly: the plan is the only way in, and the one button only cancels;
- compare measured power with the target (no closed loop);
- take commands over HTTP: the status page stays read-only;
- open a second Modbus connection, or use the EcoFlow cloud.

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

## The plan

`internal/control` holds the plan. It is pure: no I/O, no goroutines, no
clock (every method that reads or changes plan state takes `now`;
`RecoveryClosed` and `Changed` take none), and it imports no internal
package.

### Command

Home Assistant publishes a plan on `<MQTT_TOPIC_PREFIX>/<device id>/plan/set`,
QoS 1, not retained:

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
| `power` | integer, required | Whole watts, 0 or more, at most `CONTROL_MAX_CHARGE_POWER` for `charge` or `CONTROL_MAX_DISCHARGE_POWER` for `discharge`, checked on the value as sent, then rounded towards zero to a multiple of 50. The mode gives the direction; the number is never signed. |
| `from` | string, optional | RFC 3339 with an offset. Missing or in the past means now. |
| `until` | string, required | RFC 3339 with an offset. |

The payload is at most 16384 bytes; a larger one is rejected before it is
decoded. One larger than the MQTT client's advertised 64 KiB Maximum Packet
Size is dropped by the broker and never reaches the daemon, so it is
neither rejected nor logged.

- A plan is accepted or rejected whole. An accepted plan replaces the current
  one whole; a rejected plan leaves the current plan running and is recorded,
  with its time, as the last rejection. A later accepted plan does not clear
  the last rejection.
- Times are normalised to UTC and truncated to the whole second as they are
  parsed, before any other rule, since the plan document keeps whole
  seconds: a recovered plan then equals the command it came from, so an
  identical re-send after a restart keeps the revision. The accepted plan
  shows the truncated times. Windows are sorted by `from`. Touching windows
  (one's `until` equals the next one's `from`) are allowed.
- `charge` at power P sets the battery target to +P, `discharge` to −P; 0 W
  holds the battery idle under control. Rounding happens after the cap check,
  so `1020` with a 1000 W cap is rejected, `175` becomes `150` and `40`
  becomes `0`.
- **An identical plan** keeps the current revision and window IDs: the
  current plan's windows not yet ended, each with `from` clamped to now,
  equal (mode, rounded power, from, until) to the new windows likewise
  clamped. A re-send therefore changes nothing. A current window in its
  last 60 s, which validation drops from the new plan as ending too soon,
  is compared with the windows the command dropped instead: re-sent, it is
  ignored, so the re-send keeps the revision and the window runs to its
  end; left out (a cancel, or a plan without it) or changed, the plans
  differ and the new one replaces the current one.
- **A changed plan carries over a re-sent window in its last 60 s.** When
  the plans differ elsewhere, a current window the command re-sent
  unchanged but validation dropped as ending within 60 s stays in the new
  revision (with `from` clamped to now and a new window ID), so it runs to
  its `until` rather than ending early with `plan_changed`. It is carried
  only when it ends by the first new window's `from`; a new window that
  overlaps it replaces it, so the plan never holds overlapping windows.
  A carried window adds nothing to the 48-window or 48 h limits, since it
  was among the windows sent and ends within 60 s.

### Strict decoding

The command is decoded with `encoding/json/v2` (standard library in
Go 1.27, no `GOEXPERIMENT`) into a typed wire struct with
`RejectUnknownMembers(true)`, `MatchCaseInsensitiveNames(false)`,
`AllowDuplicateNames(false)` and `AllowInvalidUTF8(false)`; the last three are
v2's defaults, passed so the intent is in the code. v1's `encoding/json`
would accept `{"Windows":[]}` (it matches names case-insensitively) and a
duplicate name (the last one wins), so it is not used for parsing. The whole
payload's syntax is checked before the typed decode, so a syntax error
anywhere wins over a type error before it. `power` is kept as a raw JSON
value and parsed with `strconv.Atoi`, so a fraction or exponent gets a fixed
reason rather than the decoder's text.

Decoder errors map to fixed reasons by type: a syntax error for a duplicate
name is rule 4, any other syntax error rule 2 (with its byte offset); a
semantic error for an unknown name is rule 3, any other rule 5 (with its JSON
pointer). The member name is the pointer's last token.

### Validation

The first failing rule wins. `N` is the window's 1-based position as sent.
Quoted user text is shown with `%q` after being cut to 40 runes, and a reason
is cut to 200 runes, so both stay valid UTF-8.

| # | Rule | Reason |
|---|---|---|
| 1 | Payload at most 16384 bytes | `plan larger than 16384 bytes` |
| 2 | Valid JSON, nothing after the object | `not valid JSON at byte <offset>` |
| 3 | No unknown member at any level, names matched with exact case | `unknown field "<name>"` |
| 4 | No duplicate member name in any object | `duplicate field "<name>"` |
| 5 | Each member has its type (object, array, strings; `power` a JSON number) | `field "<pointer>" has the wrong type` |
| 6 | `windows` present and not null | `missing "windows"` |
| 7 | At most 48 windows | `too many windows: <n>, at most 48` |
| 8 | `mode` present | `window N: missing "mode"` |
| 9 | `mode` is `charge` or `discharge` | `window N: mode "<m>" is not charge or discharge` |
| 10 | `power` present | `window N: missing "power"` |
| 11 | `power` is a whole number (no fraction or exponent) | `window N: power <p> is not a whole number of watts` |
| 12 | `power` ≥ 0 | `window N: power <p> is negative; the mode gives the direction` |
| 13 | `power` within the mode's cap | `window N: charge power <p> W is over the <cap> W limit` (or `discharge`) |
| 14 | `until` present | `window N: missing "until"` |
| 15 | `until`, then `from`, parse as RFC 3339 with an offset | `window N: until "<t>" is not an RFC 3339 time with an offset` (same for `from`) |
| 16 | `from` before `until` | `window N: from is not before until` |
| — | Windows with `until` ≤ now + 60 s are dropped, not rejected | — |
| 17 | `until` at most 48 h after now | `window N: until is more than 48 h ahead` |
| 18 | At least 60 s from `max(from, now)` to `until` | `window N: lasts <d> s, at least 60 s` |
| 19 | No overlap after sorting | `windows <a> and <b> overlap` (positions as sent, smaller first) |

- **Rule-major.** Rules 8 to 16 are checked rule by rule across all windows
  as sent, so the lowest-numbered failing rule wins, ties going to the lowest
  `N`; then rules 17 and 18 likewise over the kept windows, then 19. Rule 5's
  check that `power` is a JSON number runs across all windows before rule 8,
  so a `"200"` in window 2 beats a missing `mode` in window 1.
- **Null is missing.** A member set to `null` counts as absent (rules 6, 8,
  10 and 14); a null `from` means now.
- **Large integers.** A whole `power` too large for an `int` keeps its rule
  by sign, with the number as sent: positive fails rule 13, negative rule 12.
- **Ended windows are dropped, not rejected.** A plan Home Assistant re-sends
  may hold windows that ended while the daemon was down, so every window that
  has ended or ends within 60 s is dropped and the rest validated. If none
  remain, the result is the empty plan, which cancels. A malformed window
  (rules 8 to 16) is still an error even if it has ended.

### Recovered plan

The retained message on `<MQTT_TOPIC_PREFIX>/<device id>/plan` is the
daemon's own plan state document. Recovery decodes it in two steps, because
`RejectUnknownMembers` applies to the whole value, not one level: the top
level decodes into a map of raw values with the strict options (duplicate
names and invalid UTF-8 still fail), then the exact key `windows` decodes
strictly into the window wire type, its error pointers prefixed with
`/windows`. Other top-level members are ignored. It then applies rules 1 to
19 (rule 3 only below the top level) with the current caps, dropping ended
windows and clamping `from` to now. A recovered plan that fails is discarded
whole and recorded as the last rejection. A recovered plan gets a new
process-local revision and source `recovered`; one with no windows left is
identical to the empty start plan (revision 0, source `none`).

### Recovery sequencing

Recovery happens once per process. It starts `pending` and closes on the
first of:

1. a retained message on `plan`: it is parsed as above and recovery closes
   whatever the outcome (`recovered`, or `discarded` when it fails);
2. an accepted command on `plan/set`: the command wins and recovery closes as
   `none`, since nothing was recovered (the plan's source is `command`);
3. `CloseRecovery`, which the MQTT bridge calls 5 s after the broker granted
   both subscriptions with no retained message delivered: recovery closes as
   `none`. It reports whether it closed recovery.

A refused subscription moves an open recovery to `unavailable`; a later fully
granted subscription makes it `pending` again. `CloseRecovery` and an
accepted command also close it from `unavailable`, and a retained plan that
arrives while unavailable is taken. While recovery is not closed `Want`
holds nothing. Once closed, later retained messages are ignored. A rejected
command does not close recovery.

### The store

`Store` keeps the current plan as an immutable value swapped atomically, and,
under a mutex, the last rejection and the recovery state. `Changed` returns
a 1-buffered channel signalled without blocking after every change that can
change `Want`: a plan swap (an accepted different command, a cancel, a
recovered plan) and recovery closing by any path. An identical re-send and
a rejection do not signal. Window IDs are `revision<<8 | (index+1)` over the
sorted windows. `View(now)` returns a copy of the plan, its windows not yet
ended, the active window, the last rejection, the recovery state and the
limits.

### Want

`Store.Want(now)` answers "should we hold control now, and at what target?":

- `Hold`: a window contains now (from inclusive, until exclusive) and
  recovery has closed.
- `TargetW`: +power for charge, −power for discharge.
- `Window`: the active window's ID, or 0 for none.
- `Until`: the active window's end.
- `Next`: the next instant at which `Want` changes (the active window's end
  or the next window's start), zero when none.

### The plan state document

Published by the daemon on `<MQTT_TOPIC_PREFIX>/<device id>/plan`, retained:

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

| Field | Meaning |
|---|---|
| `revision` | Process-local: 0 before any plan, +1 for each accepted or recovered plan that differs from the current one. |
| `accepted_at` | When that revision was accepted or recovered; `null` at 0. |
| `source` | `command`, `recovered` or `none`. |
| `windows` | The windows not yet ended when the document is built, sorted, rounded, UTC; `[]` when none. |
| `active` | The window containing now, or `null`. |
| `rejected` | `{"at": …, "reason": …}` for the last rejection, or `null`. |
| `control` | The reconcile `state` and `since`, plus `last_release_reason` and `last_release_at`, both `null` until the first release in this process. |

The fields are a typed struct encoded with `encoding/json` in that order, so
two builds of the same view are byte-equal. Times are RFC 3339 in UTC. The
last release is process-local: recovery reads only `windows`, never the
release fields.

**Release reasons**, as `last_release_reason` shows them:

| Value | Release because |
|---|---|
| `window_ended` | the active window ended and no window holds now |
| `plan_changed` | a new plan or a cancel left no window holding now |
| `start_up` | the first cycle of the process found a non-zero control point |
| `stale_override` | the first cycle after a reconnect found registers that do not match what the plan wants now (including "nothing") |
| `fault` | the third consecutive failed write, or the third drop of the held control point in a window |
| `target_not_held` | the target read back other than the daemon's a third time in the window (after two rewrites), whatever the control point read |
| `shutdown` | the context ended (usually seen only in the log: see Notes for the owner) |

## Reconcile

The poller (`internal/poller`) applies the plan to the device from inside its
poll loop, over its one Modbus connection, so the daemon never holds a second
connection. It writes only `battery_target_power` (45650), `control_point`
(45649, 0 or 1) and `heartbeat` (40608, 1), with function 06.

### Seams

The poller imports neither `internal/control` nor `internal/modbus`. It sees
the plan through `Controller` (`Want(now)` and a 1-buffered `Changed()`
channel) and the write through `RegisterWriter` (`WriteRegister(ctx, addr,
value)`), which it asserts on each connection only when control is on.
`Options.Control` nil means control off; `Options.Heartbeat` (zero means
`DefaultHeartbeat`, 20 s) and `Options.MinChange` (zero means
`DefaultMinChange`, 30 s) are for tests, not environment variables. With control on, a connection that
does not implement `RegisterWriter` leaves control `off` with reason
`connection cannot write`, logged at Error once per process; reads continue
and no control register is read.

### Where reconcile runs

Each session holds a control queue taken before identity, fast and slow, so
a control operation pre-empts other work at the next block boundary. Each
operation is one request behind the same pace gate as every read, so
`POLL_PACE` holds across reads and writes.

A **control cycle** is one read of `45649x2` (control point and battery
target; it refreshes those two raw rows and counts as a read) followed by the
decision. Every target or control point write is followed at once by a
verify read of `45649x2`, and the decision runs again on it; the heartbeat
is not verified, because 40608 cannot be read. A full take is: read, target
write, verify, point write, verify, heartbeat. A cycle starts:

- at every session start (connect or reconnect), queued before identity;
- on a `Changed()` signal, which replaces anything queued with a fresh read;
- when the control timer fires and finds something owed (below).

When idle with nothing owed no cycle runs and no control request is sent.
With control off the poller never reads `45649x2` on its own; the slow tier
still reads `45633x21`.

A control read answered with a Modbus exception fails the two rows, counts
in `Link.Exceptions`, keeps the connection and tries the cycle again 5 s
later. Any other failure of a control request, or an undecodable read, goes
through the existing loss path, which also clears the control queue; a lost
write leaves the point unknown.

### The decision

`decide` is pure: from the read, `Want(now)` and the poller's memory (which
survives reconnects) it chooses at most one write, in priority order:

1. **Release**: the read shows the control point ≠ 0 and no hold is wanted,
   the window is in fault, the window was given up on, or a release is owed
   → write the control point 0, nothing else; the target is left as it is.
   Never delayed by a floor. A release keeps the reason it was first
   decided with across its retries.
2. **Nothing while not holding**: no hold wanted (or the window in fault or
   given up on) and point 0 → no write.
3. **Target not kept**: whatever the control point reads, a target that
   reads back other than the one the daemon wrote or confirmed for this
   window (the device changed it, or never kept it) is logged
   `control target changed by device` at Warn (`want_w`, `got_w`,
   `rewrites`) and rewritten (target floor), at most 2 times per window;
   the next time the window is given up: released with `target_not_held`
   if the point is non-zero, state `idle` with reason `target not held` for
   the rest of the window, no fault. A target is the daemon's for a window
   once its write is acknowledged, or once a read shows it equal to the
   window's target while holding (a target that already matched at the take
   or carried over from a touching window).
4. **Take or repair**: a hold is wanted and the target read differs from
   the wanted target → write the target (target floor); only once a read
   shows the target register equal to the wanted target, with point ≠ 1,
   write point 1 (take floor). So point 1 is never written over a target no
   read has confirmed: if the target write is held back or failed, the take
   waits.
   With point 1 and a target the plan changed (a new target, or a touching
   window), write the target (target floor); no point write.
5. **Heartbeat**: only when the read shows point 1 and the wanted target,
   and at least `Heartbeat` (20 s) has passed since the last acknowledged
   heartbeat or none was sent → write 40608 = 1. The spacing also applies
   to a resume after a reconnect and to the first heartbeat after a take
   that follows an earlier hold.

Any read that shows point 0 clears an owed release and an unknown point.
The memory's last heartbeat, last target write and last take are set only
after the device acknowledged the write, and the daemon's target as rule 3
says, never by the decision.

### Floors

A target write goes out at most once per `MinChange` (30 s) since the last
acknowledged target write, and a take (control point 0 → 1) at most once
per `MinChange` since the last acknowledged take; the first take of the
process has no floor. A release never waits. A write held back by a floor
sets the control wake for the floor's expiry, and that wake reads first. A
retry after a failed write waits for its retry time instead of a floor;
retries are bounded by the fault. The retry is over once a send of it is
acknowledged: if the verify read then shows a different target (the device
clamped it, say), sending it again is a rewrite like any other, counted
against the window's two rewrites and held to the floor, so a write that
fails once and is then not kept gets at most four sends in the window (the
failed one, its retry and two rewrites) before the window is given up.

### Failures and the fault

A **failed write** is a Modbus exception on a write, a transport or protocol
error during a write, or a control point that does not read back as written
("will not stick"), on the verify read or, as a **drop**, on a later read
while holding when the daemon did not release it. The point counts as held
from any read showing 1 while holding with nothing owed, a take's verify
read and the reads after a reconnect resume alike. One write is at most one
failure: the verify read after a write that failed adds nothing. Each
failure is counted (`Writes`, `WriteFailures`, `Streak`, `LastError`) and
logged `control write failed` (`register`, `streak`, `err`). A verified
write (the register reads back as written) resets the streak; an
acknowledged heartbeat, which cannot be read back, resets only a streak made
of heartbeat failures, never one holding a target or control point failure.

- **After an exception, a point that will not stick, or a write the
  connection refused before sending it** (an error wrapping
  `poller.ErrWriteRefused`, as the control adapter's refusal does) the
  connection stays and the same write (same register, value and window) is
  retried 5 s later, then 10 s after that; each retry is a wake that reads first.
  Other writes, a release among them, are not held back. No heartbeat goes
  out while a write is owed, so a device that refuses writes drops any
  override by its watchdog.
- **After a transport or protocol error** the existing loss path runs and
  the point is unknown; the first read after the reconnect settles it (see
  Start-up and every reconnect).
- **A drop** is retaken through the normal take, on the retry schedule; a
  window allows two retakes, and the third drop in the window enters
  `fault` whatever the streak.
- **The third consecutive failure**, or the third drop in a window, enters
  `fault` for the current window:
  `control fault` at Error (`streak`, `err`), a release owed with reason
  `fault`, and a read queued at once so the release goes out. No take while
  `Want.Window` is unchanged; a new plan with other windows, the next
  window, the window's end or a cancel clears the fault and its streak
  (`control fault cleared` at Info); an identical re-send keeps the window
  IDs and so the fault. A release that fails is retried after 5, 10, 20,
  then every 30 s until a read shows point 0; those failures count but
  cannot raise a second fault.

A device that refuses every write, or a point that will not stick, reaches
`fault` about 15 s after the first failure (5 + 10 s plus the round trips).
A point that the device applies late and then drops reaches it within two
takes, and a point that something keeps clearing within three (the take and
two retakes).

### Requests while control is on

With control on, every request on the session, reads included, runs under
`context.WithoutCancel` (each still bounded by `DEVICE_TIMEOUT`), because a
cancelled context would abort the request in flight and leave the client
unusable, killing the connection the shutdown release needs. The session
checks the context between requests and while waiting; a response that
completes after the context ended is recorded like any other. With control
off, or on a connection that cannot write, requests keep today's
cancellation.

### Shutdown

When the context ends on a controlling session, the request in flight
completes; then, unless the last read or write on this connection left the
control point known to be 0, the session reads `45649x2` and writes point 0
if it is non-zero, the two requests bounded together by `ShutdownRelease`
(3 s) on a context the cancellation does not reach, with no pace wait and no
re-check of `Want`. The release records reason `shutdown` and logs
`control release`; a failure logs
`control shutdown release failed; device reverts within about 65 s` at Warn,
and there is no redial. A session with no connection (backing off or
dialling), or one whose connection was lost, has nothing to release. The
poller side takes at most `DEVICE_TIMEOUT` + 3 s.

### Watchdog margin

With control on, `DEVICE_TIMEOUT` (`T`) is at most 10 s, `POLL_PACE` at most
1 s, and the measured watchdog is 61 to 66 s (the mock uses 60 s). A control
operation waits for at most one block read in flight, since it pre-empts
only at a block boundary.

- *Steady hold*: the next heartbeat is due 20 s after the last, then waits
  for a block in flight (≤ T), the read (≤ T) and the heartbeat (≤ T), with
  two pace gaps (≤ 2 s): 20 + 10 + 10 + 10 + 2 = **52 s** at the 10 s cap,
  37 s at the default 5 s, about 21 s with measured response times. Below
  60 s in every case, which is why `DEVICE_TIMEOUT` is capped at 10 s with
  control on.
- *A target change held back by the floor*: no heartbeat goes out while the
  target read differs from the wanted one. The floor counts from the last
  target write, which came before the last heartbeat, so the change waits
  at most 30 s, then needs a block in flight, the target write, its verify
  read and the heartbeat (4 × T) and three pace gaps: 30 + 40 + 3 = 73 s at
  the 10 s cap, 53 s at 5 s, about 31 s with measured response times. Past
  60 s the device drops the override and runs the app schedule until the
  heartbeat after the verified target revives it with the new target: a gap
  in continuity, never an unsafe state.

### Start-up and every reconnect

The first cycle of every session reads before any write. At process start a
release is owed, so any non-zero control point is released (`start_up`)
before any heartbeat, whatever the registers hold, even when they match what
the plan wants: registers left by an earlier process or another tool are
never trusted. A window still open is then taken again through the normal
take.

On a reconnect within the same process, the first cycle resumes only if the
read shows control point 1 and the target the plan wants *now*; it then
heartbeats when the 20 s spacing allows. Otherwise it releases
(`stale_override`) before any heartbeat, and a still-wanted window is taken
again through the normal take. Here a **stale override** is registers that
do not match what the plan wants now, including a non-zero point when the
plan wants nothing. That release stays owed until a read shows point 0, so
a release that does not land is sent again rather than repaired. The same
rule settles a write whose outcome was lost with its connection.

### States

`Snapshot.Control.State`:

| State | Meaning |
|---|---|
| `off` | Control disabled, or the connection cannot write. |
| `idle` | No hold wanted and the last read showed the control point 0 (or nothing is owed). Includes a window given up on (reason `target not held`). |
| `holding` | A hold is wanted and the window is not in fault: taking, holding, repairing or retrying. |
| `releasing` | A release is owed or under way (point not yet read back as 0), including at start-up before the first read and at shutdown. |
| `fault` | The current window hit three consecutive failed writes, or a third drop of the held control point; the reason is the last failure's error. |

### Transition table

| From | Event | Action | To |
|---|---|---|---|
| any | session start | queue a control read before identity | per the read |
| any | read: point ≠ 0, and no hold, fault, give-up or owed release | write point 0 at once; verify | `releasing` |
| `releasing` | verify: point 0 | clear the owed release; no heartbeat | `idle` (or `fault` until the window changes) |
| `releasing` | release write fails | retry 5, 10, 20, 30 s…; count the failure | `releasing` (or `fault` on the third) |
| `idle` | read: point 0, no hold | nothing | `idle` |
| `idle` | window starts or plan accepted with a window now (`Changed` or timer) | read; if the target differs, write it (target floor) and verify; once a read shows the target, write point 1 (take floor) and verify | `holding` |
| `holding` | target write held back or failed during a take | wait; no point write until a read shows the target | `holding` |
| any | before any queued write: `Want(now)` window or target differs from the one the write was queued for | drop the control queue; queue a read | per the read |
| any (reconnect) | read: point 1 and target as the current window wants | heartbeat (resume) | `holding` |
| any (reconnect) | read: anything else with point ≠ 0 | write point 0 before any heartbeat | `releasing` |
| `holding` | verify or read: point 1, target as wanted, heartbeat due | write heartbeat 40608 = 1; wake in 20 s | `holding` |
| `holding` | heartbeat timer | read; heartbeat if it matches, else repair | `holding` |
| `holding` | read: target differs, plan changed it or touching window began | write target (target floor); verify; heartbeat | `holding` |
| `holding` | read (any point): target differs from the one the daemon wrote or confirmed for the window | Warn; rewrite (floor), at most 2 per window | `holding` |
| `holding` | third time in a window | Warn; write point 0 if non-zero | `releasing` → `idle` for the rest of the window |
| `holding` | read: point ≠ 1 though held and not released (a drop) | count a failure; write point 1 when its retry is due | `holding` (or `fault` on the third failure or the third drop in the window) |
| `holding` | window ends, next window touching | write target (floor) | `holding` |
| `holding` | window ends, no window now | read; write point 0 | `releasing` |
| `holding` | plan cancelled (`{"windows":[]}`) | read; write point 0 | `releasing` |
| any | write exception | count; retry after 5 s, then 10 s; no heartbeat while owed | unchanged (or `fault` on the third) |
| any | third consecutive failed write, or third drop in the window | Error; release owed; no take this window | `fault` |
| `fault` | `Want.Window` changes (new plan, next window, window end, cancel) | clear fault and streak | per the next read |
| any | transport or protocol error | existing loss path; the point is unknown | per the read after reconnect: resume on a match, else release before any heartbeat |
| any | context ends | finish the request in flight; read; write point 0 if non-zero, within 3 s | exit |

### The control timer

The decision also gives the next wake: the earliest of the next heartbeat
due while holding, a failed write's retry time, a floor's expiry that holds
back a write, `Want.Next`, and 5 minutes from now. Go timers run on the
monotonic clock while windows are wall-clock instants, so the 5-minute cap
bounds how late a wall-clock step can make a boundary. A wake evaluates `Want(now)` and queues a read only if
the wanted hold, window or target differs from what the last decision acted
on, or a heartbeat, retry or held-back write is due; so the 5-minute wakes
send nothing while idle. A write that leaves nothing queued (a heartbeat,
or a failed write awaiting its retry) may outlast the wake the timer was
armed for, such as the window's end, so afterwards the poller evaluates
`Want(now)` afresh: if the wanted hold, window or target has moved it reads
at once, else it sets the next wake from that fresh `Want`. A slow response
therefore never delays a release or a touching window's target.

### Queued writes are re-checked

Each queued write carries the `Want.Window` and `Want.TargetW` it was
decided for. Immediately before sending any write (target, control point or
heartbeat) the poller evaluates `Want(now)`; if the window or target
differs, or the window has ended, it drops the whole control queue and
queues a fresh read, sending nothing. So no take or heartbeat can follow a
cancel or a window end, even one with no `Changed()` signal (a wall-clock
step), and a queued release is re-derived from the fresh read. The shutdown
release is exempt.

### Release reasons

Every acknowledged release records its reason and time in
`Snapshot.Control` (`LastReleaseReason`, `LastReleaseAt`) and logs
`control release` with the same `reason`. The reasons are the ones listed
under the plan state document, defined once in `telemetry.ReleaseReasons`.
A release because no hold is wanted is `window_ended` when the window the
last decision acted on has ended, and `plan_changed` otherwise. A release
keeps the reason it was first decided with across its retries, and a
release already owed (`start_up`, `fault`) keeps its reason after a
reconnect rather than becoming `stale_override`.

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

## Configuration

`config.LoadServe` reads three variables in every mode, so mock mode and
tests can turn control on; `capture` (`config.Load`) neither reads nor
validates them. All three are in `.env.dist` and in the logged config
(`control_enabled`, `control_max_charge_power`,
`control_max_discharge_power`).

| Variable | Default | Rule |
|---|---|---|
| `CONTROL_ENABLED` | `false` | Empty, `false` or `true`; anything else is an error. |
| `CONTROL_MAX_CHARGE_POWER` | `1000` | Whole watts, 50 to 2500, a multiple of 50. |
| `CONTROL_MAX_DISCHARGE_POWER` | `800` | Whole watts, 50 to 2500, a multiple of 50. |

- In live mode, `CONTROL_ENABLED=true` with no `MQTT_BROKER_URL` is refused:
  `CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode`. A plan can only
  arrive over MQTT, so control without a broker would only ever release.
- With `CONTROL_ENABLED=true`, a `DEVICE_TIMEOUT` above 10 s is refused:
  `DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true`. It bounds both
  the shutdown release and the heartbeat margin. In mock mode
  `DEVICE_TIMEOUT` is not read, so the default 5 s applies.
- `Config.ControlEnabled()` is true when `CONTROL_ENABLED` is true and either
  the mode is mock or MQTT is enabled.
- The caps are the limits of validation rule 13: a window above its cap is
  rejected, never reduced. 2500 W is below both capability registers and
  well inside `s16`.

## Serve wiring

`internal/cmd` is the only package that sees the store, the Modbus client
and the MQTT client together.

**The dial adapters.** With control off, `dialFunc` wraps each connection in
`readOnlyConn` (`ReadHolding` and `Close` only), so no type assertion can
reach a write method and the poller, which asserts `RegisterWriter` only
with control on, never writes. With control on, `controlDialFunc` returns a
`controlConn`, which adds `WriteRegister` and refuses, before sending, any
address outside `stream.ControlWritable`, a control point other than 0 or
1, a heartbeat other than 1 and a target beyond ±2500 W, with
`errNotWritable` (the poller counts it as a failed write; it would be a
bug). Dial errors never name the device address.

**The controller adapter.** `storeController` adapts the store to
`poller.Controller`: `Want` is copied field for field into `poller.Want`,
and `Changed` is the store's channel. With control off the poller gets a nil
`Controller`, never a typed nil.

**Start-up.** With control on, `serve` logs `control on` (Info,
`max_charge_w`, `max_discharge_w`) after `serve starting`, builds the store
with the caps and the default limits, dials through `controlDialFunc`, and
gives the store to the poller and to the MQTT bridge, and its status
(`controlStatus`) to the status page. The poller starts as
before; its first cycle releases any stale override before MQTT has
connected.

**The bridge with control on.** The publisher service gets
`ha.Control = true`, so discovery carries the eight control configs, and
`Options.Plan` is `planDocument(store, poller)`: not available while
recovery is open (`pending` or `unavailable`), afterwards the plan state
document of the store's view with the snapshot's reconcile state and last
release. With a broker the client subscribes, on every connection, to:

| Topic | Retain handling | Handler |
|---|---|---|
| `<base>/plan/set` | 2 (a retained command is never replayed) | a retained message is ignored with `control plan command retained; ignored` (Warn); otherwise `Store.Command`, logged as `control plan accepted` (Info, `revision`, `windows`, `active`), `control plan unchanged` (Debug, `revision`) or `control plan rejected` (Warn, `reason`, `bytes`) |
| `<base>/plan` | 0 | a retained message while recovery is open goes to `Store.Recover`, logged as `control plan recovered` (Info, `revision`, `windows`) or `control plan recovery discarded` (Warn, `reason`); a live message (the daemon's own publish echoed back) and anything after recovery has closed are ignored |

The handlers run on the MQTT client's routing goroutine: they only parse,
validate, swap the plan and log, and never block or publish. Plans are
logged as summaries, never in full.

**The recovery timer.** `OnSubscribed(true)` while recovery is not closed
calls `Store.Subscribed` (an `unavailable` recovery is `pending` again) and
starts a fresh 5 s `time.AfterFunc` in place of any pending grace. When it
fires it calls `Store.CloseRecovery` and, if that closed recovery, logs
`control plan recovery: none` (Info). The client's `OnConnectionDown` stops
a pending grace, so a grace cannot close recovery while the connection is
down; the retained plan the broker sends after the next granted subscribe
is still recovered. A granted subscribe after recovery has closed starts
nothing. Teardown stops the timer, and no grace starts after it.

**Unavailable.** `OnSubscribed(false)` while recovery is not closed calls
`Store.Unavailable`, stops a pending grace (so only a granted subscribe can
close recovery with no plan) and logs `control plan recovery unavailable`
(Error, `topic` the plan topic) once per failure streak; a granted subscribe
ends the streak. While unavailable no plan document is published and `Want`
holds nothing. The client retries the subscribe every 5 minutes and on every
reconnect; an accepted command still closes recovery. A broker-mode bridge
that goes idle without ever subscribing (the device reported no serial
number, or the client could not be built or started) also calls
`Store.Unavailable`, so recovery reads `unavailable` rather than `pending`
for the rest of the run; nothing is held.

**Mock mode.** There is no broker: `serve` closes recovery at start-up and
logs `control plan recovery: none`. Once the bridge's service exists it
calls `Hooks.OnInbound(deliver)`; `deliver(topic, payload, retained)`
dispatches the two plan topics to the same handlers. `OnInbound` is never
called with control off.

**The bridge with control off.** No subscription, no `OnInbound`, no plan
document; every republish pass publishes the control removal (empty retained
payloads on the eight control discovery topics and on `<base>/plan`).

**Shutdown.** The poller's context derives from the signal context, so its
shutdown release runs as soon as the context ends, concurrently with the
MQTT teardown, and the poller closes the device connection (and `serve` the
mock device) only after it. At the 10 s `DEVICE_TIMEOUT` cap the release is
done by 13 s; the MQTT teardown takes at most 15 s and HTTP shutdown 5 s
more, 20 s in all.

## Status page

The status page shows a read-only **Control** section after MQTT.
`server.Options.Control` is a `func() ControlStatus`, nil with control off;
`ControlStatus` and `ControlWindow` are plain values defined in
`internal/server`, so the server imports neither the store nor
`internal/cmd`. `controlStatus(store)` in `internal/cmd` copies the store's
view at the current time into one: recovery, revision, source, accepted at,
the windows not yet ended (the active one included), the active window, the
last rejection and its time, and the two caps. The device side is the
snapshot's `Control`. The function is called once per render, and both the
rows and the table come from that one value.

| Row | Shows |
|---|---|
| State | `off` with control off; else the state, `: <reason>` when set (for example `off: connection cannot write`), and ` since <time> (<age>)` |
| Plan | the recovery, with `unavailable` shown as `unavailable: plan not subscribed` (a refused subscribe or an idle bridge); then `, revision <n>, <source>, accepted <time>` once a plan has a revision |
| Active window | `<mode> <power> W until <time>`, or `—` |
| Last rejection | `<reason> at <time>`, or `—` |
| Last release | `<reason> at <time> (<age>)`, or `—` before the first release in this process |
| Read-back | `point <p>, target <t> W, <age>` from the last control read, or `—` before it |
| Heartbeat | `<time> (<age>), <count>`, or `—` before the first heartbeat |
| Writes | `<writes>, <failures> failed, streak <n>` |
| Last error | `<text> at <time>`, or `—` |
| Limits | `charge <n> W, discharge <n> W` |

With control off (no function, or a snapshot whose `Control` is not
enabled) every row but `State` is `—`. Below the rows, under
**Queued windows**, a table of mode, power, from and until lists the
windows other than the active one (matched by its from and until, not by
the server's clock), or `None queued.`

No form, no JavaScript and no new route; every value, a rejection reason
included, is escaped template text. `/readyz` ignores control entirely.

## Home Assistant

Discovery gives Home Assistant eight control entities, listed in
[`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md#control-entities):
Control state, mode, power, until, plan, last rejection, Last release, and
the Cancel plan button, which publishes `{"windows":[]}` on `plan/set`.
With control off the republish pass removes them.

In the examples below `ecoflow-stream` is the default `MQTT_TOPIC_PREFIX`
and `<device id>` is the device ID shown on the status page.

**Sending a plan.** Keep the plan in one script that builds and publishes
it:

```yaml
script:
  ecoflow_send_plan:
    alias: EcoFlow send plan
    sequence:
      - action: mqtt.publish
        data:
          topic: ecoflow-stream/<device id>/plan/set
          qos: 1
          retain: false
          payload: >-
            {"windows":[
              {"mode":"charge","power":200,"until":"{{ today_at('13:00') | as_utc | as_timestamp | timestamp_custom('%Y-%m-%dT%H:%M:%SZ', false) }}"}
            ]}
```

Never publish a command retained: the daemon ignores a retained message on
`plan/set` with a warning. Keeping the plan's source in a script rather than
an `input_text` avoids the 255-character limit of `input_text`.

**The re-send automation.** A command sent while the daemon is down is lost
(the broker keeps no session and the command is not retained), so run the
script whenever the bridge comes back:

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

The daemon publishes bridge `online` on a connection only after its
subscribe step has finished, so a re-send is never lost to a subscription
that does not exist yet. A re-send of the same plan is a no-op in the
daemon: same revision, no write, and windows that ended while it was down
are dropped, not rejected.

## Logging

Fixed messages, with no device or broker address; plans are logged as a
summary, never in full.

| Message | Level | Keys | When |
|---|---|---|---|
| `control on` | Info | `max_charge_w`, `max_discharge_w` | start-up, control on |
| `control plan accepted` | Info | `revision`, `windows`, `active` | a command changed the plan |
| `control plan unchanged` | Debug | `revision` | an identical re-send |
| `control plan rejected` | Warn | `reason`, `bytes` | a command failed validation |
| `control plan command retained; ignored` | Warn | — | a retained message on `plan/set` |
| `control plan recovered` | Info | `revision`, `windows` | recovery took a retained plan |
| `control plan recovery discarded` | Warn | `reason` | the retained plan failed validation |
| `control plan recovery: none` | Info | — | the 5 s grace closed recovery with no retained plan; mock mode's start-up close |
| `control plan recovery unavailable` | Error | `topic` | a subscribe failed while recovery was not closed; once per failure streak |
| `control take` | Info | `target_w`, `until` | control point written to 1 |
| `control target` | Info | `target_w` | target rewritten while holding |
| `control release` | Info | `reason` (a release reason above) | control point written to 0, the shutdown release included |
| `control target changed by device` | Warn | `want_w`, `got_w`, `rewrites` | a target read back other than the daemon's |
| `control write failed` | Warn | `register`, `streak`, `err` | each failed write |
| `control fault` | Error | `streak`, `err` | the third consecutive failure, or the third drop in a window |
| `control fault cleared` | Info | — | the wanted window changed |
| `control heartbeat` | Debug | — | each acknowledged heartbeat |
| `control connection cannot write` | Error | — | once, control on with a connection that cannot write |
| `control shutdown release failed; device reverts within about 65 s` | Warn | `err` | the shutdown release failed |
| `mqtt subscribe refused` | Warn | `topic`, `reason_code` | a SUBACK refusal, one line per refused topic |
| `mqtt subscribe failed` | Warn | `err` | a SUBSCRIBE that got no SUBACK within 5 s or failed outright |

## Failure modes

| Failure | What happens |
|---|---|
| Daemon crashes or is killed mid-window | Heartbeats stop; the device drops the override within 61 to 66 s and resumes the app's schedule. On restart the first cycle releases the stale control point (`start_up`) before any heartbeat; a still-open recovered window is taken again. |
| Graceful stop mid-window | The poller releases (`shutdown`) within `DEVICE_TIMEOUT` + 3 s; if that fails, the watchdog reverts the device within about 65 s. |
| Device unreachable mid-window | The poller backs off and redials; the override lapses by watchdog if the outage passes 60 s; on reconnect the cycle resumes only if the registers match what the plan wants now, and otherwise releases (`stale_override`) before any heartbeat. |
| Device refuses writes ("View only", or any exception) | Each write fails with an exception and is retried 5 s, then 10 s later; no heartbeat while a write is owed; `fault` on the third, about 15 s after the first. A release, if the control point is non-zero, keeps being retried. |
| Control point will not stick | Counted as a failed write; `fault` on the third consecutive failure, or on the third drop of a held control point in a window, whatever the streak. |
| Device changes or does not keep a target the daemon wrote | Whatever the control point reads: Warn and a rewrite, at most 2 per window; the third time the window is given up without a fault: released with `target_not_held` if the control point is non-zero, state `idle` with reason `target not held` until the window changes. |
| Broker refuses a subscription, or sends no SUBACK | Logged `mqtt subscribe refused` or `mqtt subscribe failed`. While recovery is open: recovery `unavailable`, a pending 5 s grace is stopped (only a granted subscribe can close recovery with no plan), no plan document is published and control holds nothing; an accepted command still closes recovery. After recovery has closed, the current plan keeps running but no new command arrives. The readings keep publishing; the subscribe is retried every 5 minutes and on reconnect. |
| Wall-clock step on the host | Window boundaries move with the wall clock; the control wake is capped at 5 minutes (20 s while holding), which bounds how late a start or end is seen. |
| Broker down or Home Assistant down | The accepted plan keeps running on the daemon's clock; plan state reaches Home Assistant on reconnect. |
| Cancel sent while the daemon is down | Lost (session expiry 0, command not retained); the daemon recovers the old plan; the re-send automation sends the current plan once the bridge is back online. |
| Broker loses retained messages | Recovery finds none; the device stays on the app's schedule until Home Assistant re-sends. |
| Forged retained plan or command | Treated as a command: validated with the same caps and limits; only the three registers can be touched. Broker permissions are the defence (Security). |
| Clock wrong on the daemon's host | Windows run at the wrong wall-clock time. The daemon uses its own clock, never the device's `utc_time`; the host must be NTP-synchronised. |
| Battery at the backup reserve or an SOC limit | Untested. The daemon does not compare measured power with the target; the status page shows both. |
| Two daemons during a deploy | They starve each other's Modbus reads and fight over one broker session. The deployment must stop the old container first (`Recreate`). |

## Security

- **Who may command the device.** Anyone who can publish to
  `<base>/plan/set`, or plant a retained `<base>/plan`, can command it.
  MQTT 5 carries no authenticated publisher identity, so the daemon cannot
  tell who sent a message. Restricting who may publish (only Home
  Assistant's user on `plan/set`, only the daemon's user on `plan`) is a
  deployment change on the broker, recommended before enabling control.
  TLS is recommended.
- **What a command can do** is bounded in the daemon: two power caps, 48
  windows, 48 h ahead, 60 s minimum, three writable registers with value
  checks in the dial adapter, no settings, limits, reserve or schedule.
- **No secret in a plan.** Plans and rejections are logged as summaries and
  shown on the unauthenticated status page; they reveal the owner's
  intentions, not credentials.
- **No new HTTP surface.** The page stays read-only: no form, no
  JavaScript, no new route.
- **The mock device listens on loopback only**, including `mock-device`.
- **Agents never write to the real device.** The live checklist below is run
  by the owner; agents prepare commands and hand them over.

## Notes for the owner

Accepted risks:

- **The 5 s recovery grace** could, on a very slow broker that delivers the
  retained plan more than 5 s after the SUBACK, let the daemon close
  recovery with no plan and then publish an empty plan document over the
  retained one. Brokers send retained messages straight after the SUBACK on
  the same connection, so this is not expected; the re-send automation
  would restore the plan.
- **A charge or discharge below 50 W rounds to 0 W**, which still takes
  control and holds the battery idle for that window, suppressing the app's
  schedule (a scheduled charge included) until the window ends.
- **An identical re-send does not clear a fault**, since it keeps the window
  IDs. To retry a faulted window, send a changed plan, or cancel and then
  re-send.
- **With slow but successful requests near the 10 s cap**, a target change
  held back by the 30 s floor can let the override lapse to the app's
  schedule for a few seconds before the new target is heartbeated (see
  Watchdog margin). With measured response times this does not happen.
- **A restart mid-window** drops the override for a few seconds (start-up
  always releases), then a recovered window is taken again.
- **`shutdown` usually appears only in the log.** The shutdown release runs
  while the MQTT teardown publishes `offline`, so no plan document carries
  it; Last release in Home Assistant keeps its previous value, and the next
  process starts with no last release.

## Untested on the device

The control probe recorded in `01-register-map.md` measured the watchdog,
the release and the sign of the target with control point 1 at small
powers. Not tested, all for the owner's later checklist:

- control points 2 to 4 (never written by the daemon);
- powers above 150 W;
- function 16 (not used);
- behaviour at the backup reserve and the SOC limits;
- what "View only" access returns for a write;
- which exception a write to a read-only register returns, to align the
  mock's exception 02.

## Dependencies outside the daemon

- **Broker permissions.** Only Home Assistant's user may publish to
  `<base>/plan/set`, only the daemon's user to `<base>/plan`. This is the
  owner's deployment change on the broker.
- **Stop grace period** of at least 20 s, 30 s recommended (see
  [`06-container.md`](06-container.md#configuration)): the device is
  released by 13 s and the whole shutdown takes at most 20 s at the 10 s
  `DEVICE_TIMEOUT` cap.
- **No overlap on deploy.** The old container stops before the new one
  starts (`Recreate`): the device serves one Modbus client and the broker
  one session per client ID.
- **The Home Assistant re-send automation** above.
- **NTP on the host**, since windows run on the daemon's clock.

## The owner's live checklist

Run by the owner only, after the release that contains device control.
Agents never run these commands, nor anything with `MODE=live`; they
prepare commands and hand them over. Each command below is a line for the
owner to run with the `!` prefix in the Claude Code prompt, or in their own
terminal; placeholders only:

- `<broker>`: the broker's host;
- `<topic prefix>/<device id>`: `MQTT_TOPIC_PREFIX` (default
  `ecoflow-stream`) and the device ID shown on the status page;
- `<now + 3 min, RFC 3339>`: a UTC time such as `2026-12-13T12:03:00Z`.

With the broker permissions in place, `mosquitto_pub` must publish as a
user allowed on `plan/set` (add `-u <user> -P <password>`; typing a
password in your own terminal rather than the prompt keeps it out of the
session), or send the same payload from Home Assistant with the
`mqtt.publish` action.

Before starting: the deployment uses `Recreate`; its stop grace period is
at least 20 s (30 s recommended, as `06-container.md` says); the broker
restricts who may publish to the plan topics; and `CONTROL_ENABLED=true` is
set in the deployment.

1. **Start.** The log shows `control on` with the caps; the status page's
   Control section reads `idle`, plan `none`; Home Assistant shows the
   eight control entities, Control state `idle`, Control plan 0, Last
   release unknown (or `start_up` if a stale override was cleared).
2. **One 150 W window.** Send a three-minute charge window:

   ```
   ! mosquitto_pub -h <broker> -q 1 -t '<topic prefix>/<device id>/plan/set' -m '{"windows":[{"mode":"charge","power":150,"until":"<now + 3 min, RFC 3339>"}]}'
   ```

   Check: `control plan accepted` and `control take` in the log; the
   retained plan on `<topic prefix>/<device id>/plan`:

   ```
   ! mosquitto_sub -h <broker> -v -C 1 -t '<topic prefix>/<device id>/plan'
   ```

   Control state `holding`; `battery_power` about +150 W within 10 s;
   heartbeat age under 20 s on the page.
3. **Release at the end.** At `until`: `control release` with reason
   `window_ended`, and Last release `window_ended` in Home Assistant and on
   the page; `battery_power` back to the app's schedule within about 6 s;
   Control state `idle`.
4. **Release on shutdown.** Start a ten-minute window, then stop the
   deployment. The log shows `control release` with reason `shutdown`; the
   device is back on its schedule within about 10 s.
5. **Fallback when killed.** Start a window, then kill the process without
   a grace period. The device drops the override within about 65 s. On the
   next start the log shows `control release` with reason `start_up` before
   any heartbeat, then `control plan recovered` and a new `control take` if
   the window is still open.
6. **Cancel.** Start a window and press Cancel plan in Home Assistant: a
   release within one cycle, Last release `plan_changed`.
7. **Rejection.** With the default 1000 W charge cap, send a charge window
   of 1200 W: Control last rejection reads
   `window 1: charge power 1200 W is over the 1000 W limit`; the current
   plan is unchanged.

Later, also owner-run: powers above 150 W up to the caps; behaviour at the
backup reserve and the SOC limits; "View only" access (expect `fault` about
15 s after the first refused write, and no override); and the exception a
write to a read-only register returns, to align the mock.
