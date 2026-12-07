# Polling, typed telemetry and a `serve` status page — design

Date: 2026-12-07
Size: project (first long-running process in the repo)

## Intent

`ecoflow-stream-manager` can read the Stream AC 5000 once (`capture`) but has
no long-running process. The daemon is split into three designs, in order:
polling and typed telemetry, then MQTT with Home Assistant discovery, then
control. This is the first of them.

It delivers a `serve` command that polls the device continuously and shows
the latest reading on an HTTP status page, with `/healthz` and `/readyz`. The
command is useful on its own: the owner can leave it running against the real
device for days and watch for stalls, reconnects and odd values before
anything is built on top of it.

## Goals

- A `serve` command that polls every readable register over one Modbus TCP
  connection, on two cadences, and keeps running through device stalls,
  dropped connections and refused dials.
- A reading model in two layers: a typed core holding only values whose
  meaning is established, and every polled register kept by name as a raw
  value.
- An HTML status page, `/healthz` and `/readyz`, all read-only.
- Enough evidence on the page and in the logs that a multi-day run answers
  whether the community-reported stalls around :05–:07 past the hour happen
  on this unit.
- `MODE=mock` runs all of it, tests included, with no hardware and no network
  beyond loopback.

## Non-goals

- MQTT, Home Assistant discovery, payload shapes. The next design.
- Control of any kind: the heartbeat, the control point, settings, limits.
  The design after that.
- A JSON endpoint. The owner chose HTML only; a JSON view can come with the
  MQTT design, when payload shapes are decided anyway.
- A stable device identifier for MQTT. Deferred (see Calls made on the
  owner's behalf).
- Derived figures: power balance, net flows, self-consumption, cost.
- Clock-based avoidance of the reported :05–:07 stalls.
- A subscription or push mechanism for snapshot consumers.
- A device simulator. The mock gains runtime controls, nothing more.

## Anti-goals

- Any Modbus write. The poller sends function 03 only, through the existing
  client that cannot produce anything else.
- Reading register 40608 (heartbeat, write-only). No polled span covers it.
- A second device connection held by the daemon, even briefly during a
  reconnect.
- The device address, a full serial number or the system group ID in any
  snapshot, page, log line or error.
- A typed field whose meaning rests on a single unconfirmed sample.
- A test, Makefile target or CI step that reads `.env`, uses `MODE=live` or
  opens a socket to anything other than loopback.

## Constraints

- Go 1.27, stdlib first. This design adds no dependency.
- Modbus TCP on the LAN only; never the EcoFlow cloud.
- Live mode needs both keys: `MODE=live` and `--live` on the same
  invocation. Only the owner runs it.
- Tests use stdlib `testing`, hand-written fakes and `testing/synctest` for
  time.
- `cmd/main.go` stays thin; logic lives in `internal/*`.
- Doc blocks on files, types and functions over inline comments.
- HTTP server code follows the Mat Ryer pattern, and the
  `go-http-pattern-planner` agent is run before the server and `serve` tasks
  are implemented, as `CLAUDE.md` requires.

## Device evidence this design rests on

From the owner's committed capture of 2026-12-06
(`internal/stream/testdata/ac5000-capture.json`, written up in
`docs/specs/01-register-map.md`) and a second, probe run on 2026-12-07 that
is not committed:

- **87 confirmed registers.** Of the 94 in the catalog, 93 are readable;
  six pack 2 and pack 3 registers are `not_fitted` on this one-pack system and
  the heartbeat is `documented` and never read.
- **28 contiguous block reads cover all 93 readable registers**, 163 words in
  all. All 28 were accepted in both runs. A full pass took about 1.4 s of
  device round-trips. Block reads took 15–161 ms in the committed capture
  (per-register reads up to 206 ms) and 20–206 ms in the 2026-12-07 probe
  run, where the slowest block was 40594×2 at 206 ms.
- **Gap-bridging reads are refused.** All three gap probes returned
  exception 02 in both runs, so a block must never span an undocumented
  address.
- **The device accepts a second TCP client** (2026-12-07 probe run, open
  question 8). While the capture's connection was open, a second connection
  read `system_soc` in 319 ms.
- **Nothing stalled** in either run, but both ran outside :05–:07. Community
  reports describe stalls of 3 s or more around :05–:07 past the hour when
  polling at 1 s. That is unconfirmed on this unit.
- **The client gives up on a broken connection.** `internal/modbus` keeps a
  connection after a Modbus exception, but after a timeout, transport or
  protocol error every later call fails until the caller closes and redials.
  It never retries or reconnects by itself.

The second sample, about 30 hours after the first, adds:

- **Energy counters rose plausibly.** Grid import 7.443 → 13.22 kWh, battery
  charge 4.651 → 9.021, battery discharge 6.489 → 11.325, home consumption
  9.077 → 15.114 kWh, solar 0 → 0. About 6 kWh of home consumption in
  30 hours is a believable 200 W average. Two captures agree on the unit
  (kWh) and the direction (rising), which is why the counters are typed.
- **A possible power balance.** In both samples
  `inverter_active_power` ≈ `system_consumption_power` + `grid_power`:
  134 = 140 + (−6) on 2026-12-07, and 147 ≈ 142 + 8 on 2026-12-06. Read
  literally, that would make `grid_power` positive when exporting, against
  the catalog's "+ import / − export". Two samples make this a hypothesis,
  not a finding, and both were taken while discharging at about 140 W, so the
  battery sign under charge is still untested.
- **`bypass_ac1_power` again equals `battery_power`** (−140.15 W against
  −140 W), with `bypass_ac1_switch` 1. Still unexplained.
- **Per-phase powers read 0 W again**, and every limit and control register
  reads 0 again.

## Decisions made with the owner

- **First slice:** `serve` with an HTML status page, `/healthz` and
  `/readyz`. No JSON endpoint.
- **Cadence:** two tiers. Fast (the blocks holding live values) every 5 s by
  default; slow (everything else) every 60 s by default; identity once per
  connection.
- **Reading model:** a typed core holding only values whose meaning is
  established, with signs exactly as the device reports them; plus every
  polled register kept by name as a raw value and shown on the status page.
- **Bind address:** all interfaces by default (`HTTP_ADDR=:8080`).
- **Fast-interval floor (2026-12-07, after the whole-branch review):**
  `POLL_FAST_INTERVAL` may not go below 2 s. EcoFlow's Modbus documentation
  gives, on paper, a 2-second floor on how often the same values should be
  polled; the owner reads it as a per-value refresh floor, so the fast tier
  never repeats faster than every 2 s. `POLL_PACE` is unchanged; whether the
  floor is meant per request is unconfirmed and left open.

## Approaches considered

### What the first slice delivers

1. **`serve` plus a status page** — chosen. Usable and observable on its own;
   costs the HTTP server and lifecycle in this design.
2. **`serve`, logs only.** Smallest thing that runs for days, but watching it
   means reading logs, and health endpoints wait for a later design.
3. **Library only.** Smallest design, but nothing runs against the real
   device until MQTT lands, so stalls and reconnects stay untested in
   practice.
4. **Fold MQTT in now.** Sensors in Home Assistant sooner, but a much larger
   design, and entities would be defined while several meanings are still
   unconfirmed.

### Cadence

1. **Two tiers** — chosen. Only 6 of the 28 blocks hold fast-moving values;
   reading them every 5 s and the rest every minute keeps power fresh enough
   for later control work at about 1.5 requests a second.
2. **One interval, full pass** (for example every 10 s). One snapshot, one
   age, but roughly 3 reads a second against a device reported to stall under
   fast polling, and power no fresher than the interval.
3. **One interval, slow** (30–60 s). Gentlest, but power and SoC up to a
   minute old, too stale for the control design.

### Reading model

1. **Typed core plus raw view** — chosen. Nothing downstream can build on an
   unproven meaning by accident, and the uncertain values are still visible
   for days of watching. Cost: two views of one reading.
2. **Typed, everything in.** One model, but an unproven field looks as
   trustworthy as a proven one, and renaming or re-signing it later breaks
   consumers.
3. **Raw table only.** Smallest and safest, but the MQTT design would have to
   invent the typed layer.

### Bind address and JSON

- **Loopback by default** (`127.0.0.1:8080`, with a warning on a non-loopback
  address) was recommended because the page is unauthenticated and live power
  shows when someone is home. The owner chose **all interfaces**, which works
  in a container and from a phone on the LAN with no config.
- **`/status.json`** was offered for scripting the multi-day run. The owner
  chose **HTML only**.

### Architecture alternatives rejected by the designer

- **An `internal/link` package owning redial and backoff.** Backoff interacts
  with scheduling (ticks during an outage, a full refresh after reconnect);
  splitting them puts connection state in two goroutines.
- **One goroutine per tier sharing the client's one-request semaphore.**
  Ownership of redial becomes ambiguous, the semaphore gives no priority, and
  pacing across tiers is lost.
- **One ticker with a counter** (slow every Nth fast tick). Couples the slow
  interval to the fast one.
- **A hand-written list of block starts per tier.** Reads as if
  `manufacturer` were a live value, and drifts from the table.
- **Tier by `Group` alone.** Would read `utc_time` (a clock, in the identity
  group) only once per connection.
- **Topology (44097) in the identity tier.** Proposed, then moved to slow so
  changes in device counts and the master flag are seen without a reconnect.
- **A mutex and a deep copy per snapshot read.** More code than an atomic
  pointer to an immutable value, and readers outnumber the one writer.

## Design

### Packages and import directions

| Package | Responsibility |
|---|---|
| `internal/stream` (extended) | Block decode, value masking, the tier plan. Still does not import the Modbus client. |
| `internal/telemetry` (new) | Reading model: raw view, typed core, snapshot with link and tier status, readiness, odd-value checks. Pure: no I/O, no goroutines. |
| `internal/poller` (new) | The single poll loop: owns the one connection, tiers, pacing, error classification, reconnect and backoff; publishes an immutable snapshot. |
| `internal/server` (new) | `NewServer(...) http.Handler`, one route table, status page, `/healthz`, `/readyz`. |
| `internal/mockdevice` (extended) | Runtime controls for tests and mock mode. |
| `internal/config` (extended) | Four new variables. |
| `internal/cmd` | The `serve` command: composition and lifecycle. |

Imports:

- `cmd` → everything.
- `poller` → `stream`, `telemetry`. Not `modbus`: the poller sees a `Conn`
  interface and recognises a Modbus exception through
  `stream.ExceptionCode`, which looks for `ExceptionCode() uint8` with a
  non-zero code and which `stream.Capture` also uses, so the check lives
  once.
- `server` → `telemetry`, and `stream` for register metadata types such as
  status and group. It sees the poller only through the snapshot source
  interface it is handed, and never imports `poller` internals or `modbus`.
- `telemetry` → `stream`.

A later MQTT publisher would import `telemetry` only.

The poller's seams, so `synctest` can drive it without sockets:

```go
type Conn interface {
    ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
    Close() error
}
type DialFunc func(ctx context.Context) (Conn, error)
```

`*modbus.Client` satisfies `Conn`. `serve` passes a small adapter that calls
`modbus.Dial` with the configured address, unit ID and timeout. On a dial
error the adapter returns a literal `nil` `Conn`, never a typed-nil
`*modbus.Client` wrapped in the interface, so the poller's nil check holds.

Existing code that changes along the way:

- `checkMode` and `startMock` in `internal/cmd/capture.go` hard-code the
  `capture:` error prefix. They take the command name as a parameter and are
  shared by `capture` and `serve`. `capture`'s `session` (one redial, the
  connection probe) stays with `capture`; `serve` reconnects in the poller.
- The help e2e test and REQ-SC-14 list `serve` as well as `capture`.

### Block decode and tiers (`internal/stream`)

- `RegistersIn(Span) ([]Register, error)` returns the registers that exactly
  tile a span, in address order.
- `DecodeSpan(Span, words []uint16) ([]Field, error)` decodes one block read
  into one `Field` (register plus `Value`) per register.
- Both reject a span that splits a register, covers a gap address or a
  write-only register; `DecodeSpan` also rejects the wrong word count
  (`ErrWordCount`). The span error is a sentinel the builder names.
- `Masked(Register, Value) Value` is the fixture's redaction rule at value
  level: a sensitive `String` keeps its first four bytes and its length, with
  every later byte `X`; any other sensitive value becomes the zero value of
  the register's type (`Value{Type: reg.Type}`), so `Encode` still accepts
  it; a non-sensitive value is returned unchanged. `Fixture.Redact` is refactored
  onto it (its private `mask` becomes `Encode(reg, Masked(reg, decoded))`),
  with the existing redaction tests unchanged.
- `PollPlan() ([]PollBlock, error)` returns every block of `Blocks()` with a
  `Tier` and its registers, in address order:
  - **fast** if it holds any `GroupLive` register;
  - **identity** if every register in it is in an explicit once-set:
    `phase_type`, `serial_number`, `firmware_version`;
  - **slow** otherwise. The topology block (44097) is slow, so changes in
    device counts are seen.

Applied to today's table this gives:

| Tier | Blocks (start × count) | Words |
|---|---|---|
| identity | 40002×1, 40004×10 | 11 |
| fast | 40015×9, 40518×10, 40594×2, 44865×6, 48453×8, 49217×4 | 39 |
| slow | 40514×2, 40536×1, 40540×2, 40546×4, 40552×2, 42049×11, 42081×4, 42161×2, 42177×2, 42225×2, 42241×2, 42257×2, 44097×6, 44609×2, 45121×2, 45633×21, 48209×11, 48705×8, 48961×3, 48977×24 | 113 |

Three fast blocks carry one non-live register each, because `Blocks()` merges
contiguous registers across groups: `manufacturer` (40015), `time_zone`
(40518) and `bypass_ac1_switch` (49217). That is harmless. `utc_time` (40514)
is slow, not identity, because it is a clock.

A golden test lists all 28 `(start, count, tier)` triples, so a table change
cannot silently move a block or change a tier. Invariant tests check that the
plan's spans equal `Blocks()`, every readable register is in exactly one
block, `RegistersIn` succeeds for every span (no multi-word value is split),
and no span covers 40608.

Pack 2 and pack 3 (`not_fitted`) registers sit inside blocks that are read
anyway, so they are read and shown in the raw view with their status; they
never reach the typed core.

### Reading model (`internal/telemetry`)

**Raw view.** One `Raw` per polled register, in address order: the register
(name, address, unit, group, catalog status, sensitive flag), its tier, its
value already passed through `Masked`, the time of the last successful read
of its block (zero if never), and the last error for its block (empty if the
last read succeeded).

**Typed core.** `Reading` holds subsystem structs with pointer fields; nil
means never read, or a float that decoded to NaN or ±Inf. A 0 W reading is
real and is not nil. Typed string fields (manufacturer, firmware version)
hold `Value.String()`, the sanitised form, never the raw `Value.Text`. Values
carry over across connections: a reconnect does not clear the typed core or
the raw view. Typed sources:

| Struct | Field (meaning) | Register |
|---|---|---|
| `Identity` | manufacturer | `manufacturer` |
| | firmware version (dotted) | `firmware_version` |
| | phase type | `phase_type` |
| `System` | device time (Unix seconds, UTC) | `utc_time` |
| | system device count | `system_device_count` |
| | master flag | `master_flag` |
| | online device count | `online_device_count` |
| | online pack count | `online_pack_count` |
| `Battery` | state of charge | `system_soc` |
| | power | `battery_power` |
| | full capacity | `battery_full_capacity` |
| | pack 1 SoC and SoH | `pack1_soc`, `pack1_soh` |
| | cell temperature range | `cell_temperature_min`, `cell_temperature_max` |
| | cell voltage range | `cell_voltage_min`, `cell_voltage_max` |
| `Grid` | power | `grid_power` |
| | on grid (only 0 and 1 map; anything else is nil and an oddity) | `grid_status` |
| `Inverter` | active power | `inverter_active_power` |
| | frequency | `inverter_frequency` |
| `Home` | consumption | `system_consumption_power` |
| `Energy` | six lifetime counters, kWh | `energy_grid_import`, `energy_grid_export`, `energy_battery_charge`, `energy_battery_discharge`, `energy_solar`, `energy_home_consumption` |
| `Faults` | system fault count and the non-zero codes | `system_fault_count`, `system_fault_code_1`–`_10` |
| | device error count and the non-zero codes | `device_error_count`, `device_error_code_1`–`_10` |
| `Settings` | backup reserve | `backup_reserve` |
| | SoC lower and upper limits | `soc_lower_limit`, `soc_upper_limit` |
| | breaker capacity | `breaker_capacity` |
| | LED brightness | `led_brightness` |

That is 55 registers. `Build` is table-driven (register name → setter), so
the source list is data a test can inspect.

**Raw-only on purpose** (the other 38 readable registers):

- `bypass_ac1_power` and `bypass_ac1_switch`: meaning and sign unknown; the
  power mirrors `battery_power` in both samples.
- `phase_a_active_power`, `phase_b_active_power`, `phase_c_active_power`:
  0 W on this single-phase unit, unexplained.
- `pv_power` and `pv1_power`–`pv4_power`: no PV fitted to confirm them.
- The eight limit registers, `battery_charge_limit` to
  `grid_port_input_limit`: whether 0 means "no limit" is unknown.
- `max_active_output_power`, `max_active_input_power`, `charge_capability`,
  `discharge_capability`: ratings or variable, unknown.
- `time_zone` and `host_election_priority`: meaning unconfirmed.
- Control read-backs: `control_point` and the four target powers. There is
  no control feature yet.
- Everything pack 2 and pack 3 (`not_fitted`).
- Anything sensitive: `serial_number`, `pack1_serial_number`,
  `system_group_id` (and the pack 2/3 serials). They appear masked in the raw
  view only.

No derived figures and no power balance.

**Signs.** Every power is exactly as the device reports it, and the package
doc block states the catalog convention once: battery + charge / − discharge,
grid + import / − export, inverter + generation / − charge. Nothing is
re-signed. The two-sample observation that inverter ≈ consumption + grid,
which would contradict the grid sign, is recorded as a hypothesis in the
package doc and in `04-telemetry.md`, and nothing relies on it.

**Snapshot.** `Snapshot` holds:

- the raw table and the typed core built from it;
- per-tier status: interval (none for identity), time of the last complete
  pass, duration of the last pass, and counts of passes, partial passes,
  exceptions and overruns. A pass is **complete** when every block in it was
  attempted without losing the connection; it is **partial** only when a lost
  connection abandons it. A block that fails with a Modbus exception keeps
  its last error in the raw view and adds to the tier's exception count, but
  does not make the pass partial and does not affect readiness;
- link state (connecting, connected, backoff, with since-when and the next
  retry time) and counters: connections (reconnects are connections − 1),
  dial failures, reads, exceptions, timeouts, transport errors, slow reads,
  the slowest read with its block and time, the last error and its time;
- two counters per UTC minute past the hour (0–59), chosen by the request's
  start time: slow reads (a successful read taking 1 s or more) and failures
  (timeouts and other transport or protocol errors). Modbus exceptions and
  dial failures are not bucketed; they have their own counters;
- recent oddities (register, kind, first and last seen, count), capped at a
  small fixed number.

A snapshot is immutable once published. Consumers read it through
`(*Poller).Snapshot()`, which loads an atomic pointer and never returns nil
(before the first read it returns an empty snapshot in the connecting state).
The poller republishes after every read and every link-state change; at
about 93 rows that is cheap. No subscription mechanism is built now; the
later MQTT publisher's notification hook would go in the one publish
function.

`telemetry` also provides `Ready(now)` (true or false with a reason) and
`Stale(raw, now)`, both pure functions of the snapshot and the time.
"Identity has been read" means every identity block has read successfully at
least once since process start; it is not reset by a reconnect. A register
that has never been read is reported as never read, not as stale.

### Scheduling (`internal/poller`)

- One goroutine, one connection, two tickers (fast, slow), plus an hourly
  ticker for the log summary that fires every hour from process start, not
  aligned to the clock hour.
- Pending blocks are queued per tier and taken identity → fast → slow **per
  block**. A fast pass that falls due during a slow pass pre-empts it at the
  next block boundary, so fast jitter is at most one read plus the pace, not a
  whole slow pass. Self-inflicted lateness would otherwise pollute the stall
  record.
- `POLL_PACE` (default 100 ms, the pace of both clean captures) is the
  minimum gap between the end of one response and the next request, across
  tiers and across a reconnect: the first request on a new connection waits
  out the pace from the last response on the old one. Expected load is 6
  fast reads per 5 s plus 20 slow reads per 60 s, about 1.5 requests a
  second. The pace must fit the fast pass: `poller.New` refuses a pace for
  which pace × the number of fast blocks exceeds the fast interval, naming
  both variables and the shortest workable fast interval, because such a
  pair overruns every fast pass, starves the slow tier and flaps `/readyz`.
  (Added in review: the two were validated independently, so fast 2 s with
  pace 1 s was accepted.)
- Immediately after each connect: identity, then a fast pass, then a slow
  pass. On each connect the fast and slow tickers are reset, so a tick that
  was already due does not land on this post-connect sequence as a spurious
  overrun.
- After that, a tick that arrives while its tier still has pending blocks is
  a genuine overrun: counted and dropped, not queued. Tickers keep their
  period, so nothing drifts.
- On connection loss every queue is cleared. While not connected, ticks are
  neither queued nor counted as overruns; the next connect queues everything
  anyway.
- Identity blocks that fail with a Modbus exception stay queued and are
  retried on each fast tick until they succeed on the current connection.
- **No clock-based avoidance of the reported stalls.** `DEVICE_TIMEOUT`
  (default 5 s) stays above the reported 3 s stalls, so a stall shows up as a
  slow read rather than a reconnect. Successful reads of 1 s or more, and
  timeouts and other transport or protocol errors, are counted by the UTC
  minute past the hour in which the request started and shown on the page,
  so a multi-day run answers whether :05–:07 is real on this unit.
- Time comes from the `time` package directly; `synctest` fakes it in tests,
  so no clock seam is needed.

### Failure and reconnect

Classification of a read error, in this order:

1. **Context ended:** stop. Not a failure; nothing is counted. This is
   checked first because the client turns cancellation into a past deadline.
2. **Modbus exception** (`ExceptionCode() != 0`): the block is marked failed
   (its last error is set) and keeps its last-good values; the tier's
   exception count rises; the connection is kept and the pass continues with
   the next block. The pass still counts as complete.
3. **Timeout** (`errors.Is(err, os.ErrDeadlineExceeded)`; the client's
   errors unwrap to it).
4. **Any other transport or protocol error** (EOF, reset, `ErrProtocol`, the
   client's "unusable" error).

Cases 3 and 4 close the connection **before** redialling, so the daemon
never holds two, abandon the rest of the pass (counted as partial) and clear
every queue.

**Backoff:** the first redial is immediate, then 1, 2, 4, 8, 16 s, capped at
30 s, without jitter (one client; tests stay deterministic). Dial failures
follow the same schedule. It resets only once a new connection has
**completed its full first sweep: an identity pass, a fast pass and a slow
pass**; a pass completes when its queue drains, so blocks stuck on a Modbus
exception (identity blocks included) do not hold the reset back. A device
that accepts TCP but never answers keeps backing off, and so does one that
answers a read or two and then drops, or one whose slow pass always loses
the connection (a slow block that always times out, a device that drops
after a dozen requests), which is redialled on the growing schedule up to
the 30 s cap. A connection lost after its full first sweep is redialled at
once.

**Last-good values** are kept per block with their timestamp; nothing is
ever zeroed by a failure, and values carry over across connections. A raw
value is **stale** when its age exceeds 3 × its tier's interval; identity
values are never stale, and a value never read is shown as never read rather
than stale.

**Logging** is by state transition, so a days-long log stays readable:

- connected (connection number, attempts, outage duration);
- connection lost (kind, block, tier, read duration, minute past the hour,
  error);
- dial failed: the first of an outage, then a reminder every 5 minutes, with
  the rest at debug;
- slow read (block, duration, minute);
- block exception on the transition from ok to failing, and block recovered;
- the first overrun of a tier (later ones only in the summary);
- odd value, on the first occurrence per register and kind;
- an hourly summary: reads, slow reads, slowest read, timeouts, transport
  errors, exceptions, reconnects and overruns in the hour.

No line names the device address; all error text comes from `modbus`, which
scrubs it.

**Oddities flagged:** a float that is NaN or ±Inf; a SoC (`system_soc`,
`pack1_soc`) outside 0–100; `grid_status` other than 0 or 1; frequency
outside 45–65 Hz; an energy counter lower than its previous successful
reading in the same process. That comparison holds across reconnects;
nothing is compared across process restarts.

### HTTP surface (`internal/server`)

`NewServer(...) http.Handler` takes a logger, a snapshot source
(`interface{ Snapshot() *telemetry.Snapshot }`) and options (mode, start time,
a `now` function for tests), and builds one route table in `routes.go`:

- `GET /` — the status page: `html/template`, no JavaScript, a meta refresh at
  the fast interval. It shows mode, uptime, link state and counters, the tier
  table (interval, last complete, age, last pass duration, partial passes,
  exceptions, overruns), slow and failure counts by minute past the hour, the
  typed core by subsystem ("—" for nil; each row with its source register's
  age and stale mark, found through telemetry's own source mapping, and a
  "link down since …; values are last-good" banner over the section while
  the link is not connected, so last-good values never read as current;
  `Reading` itself keeps its shape), the full raw table (address, name,
  group, tier, value, unit, catalog status, age or "never read", stale,
  error, and a mark on masked values), and the recent oddities. Text values are rendered through
  `Value.String()`, which already replaces non-printable bytes, and
  `html/template` escapes them.
- `GET /healthz` — 200 while the process runs.
- `GET /readyz` — 200 only when identity has been read (ever, since process
  start) and the fast tier last completed within 3 × the fast interval;
  otherwise 503 with the reason (for example "identity not read" or "fast
  tier stale 42s"). Nothing else counts: not the slow tier, not Modbus
  exceptions, not the link state as such.

Sensitive values are masked when stored in the snapshot, not at render, so no
consumer can leak them. Every response sets `Content-Security-Policy`
(`default-src 'none'; style-src 'unsafe-inline'`),
`X-Content-Type-Options: nosniff` and `Cache-Control: no-store`. Unknown paths
return 404. There are no request bodies, so the pattern's encode, decode and
validator helpers are not needed.

### Config

Added to `config.LoadServe` (validated in every mode, errors joined with the
rest), to `.env.dist` and to `LogValue`. They are serve-only: `config.Load`,
which `capture` uses, neither reads nor validates them and keeps their
defaults, so `capture` is never refused over a variable it does not use
(split in review):

| Variable | Default | Rule |
|---|---|---|
| `POLL_FAST_INTERVAL` | `5s` | 2 s to 1 min |
| `POLL_SLOW_INTERVAL` | `60s` | ≥ fast, ≤ 1 h |
| `POLL_PACE` | `100ms` | 0 to 1 s, and × 6 fast blocks ≤ fast (checked by `poller.New`) |
| `HTTP_ADDR` | `:8080` | `host:port`; an empty host means all interfaces; port 0 allowed for tests |

The readiness age (3 × fast), the staleness factor (3 × tier interval), the
slow-read threshold (1 s) and the backoff schedule are constants. The
per-request timeout stays `DEVICE_TIMEOUT`, which mock mode ignores
(REQ-CF-03), so timeout behaviour is tested at the poller and loopback level,
not end to end.

### Lifecycle (`serve`)

`ecoflow-stream-manager serve [--live]`

1. Load config.
2. Two-key live guard: `MODE=live` and `--live` together; either alone is
   refused before any listener or dial.
3. Logger; log the redacted config.
4. In mock mode, start the mock device on loopback (through `startMock`).
5. Build the poller (a plan error returns).
6. Bind HTTP synchronously; a bind error exits 1 before polling starts. Then
   call `Hooks.OnServe(httpAddr)` with the bound address and serve in a
   goroutine.
7. Start the poller. A failed first dial is not fatal: it backs off and
   `/readyz` reports it.
8. Wait for the context to end or the HTTP server to fail.

One teardown path: stop the poller and wait for it (it closes the
connection), shut down HTTP with a short timeout, close the mock. A signal
exits 0 (`http.ErrServerClosed` is not an error); config, guard, bind and
serve errors exit 1 through `main`. `Hooks` gains `OnServe(httpAddr string)`
for e2e tests. Unlike the existing fields, `OnServe` fires in both modes, so
the `Hooks` doc block in `internal/cmd/root.go` ("Every field applies to
MODE=mock only") is updated to say which fields are mock-only. The bound HTTP
address may be logged at startup: it is the daemon's own address, not the
device's.

### Mock device

Runtime controls on `mockdevice.Server`, all under its mutex (and `respond`
takes the mutex too, since its state can now change):

- `SetWords` — merge new words, so values change between polls.
- `SetDelay` — stall on demand; zero recovers.
- `DropNext` — close the connection that sends the next request.
- `SetRefuse` — while on, accept each connection and close it at once. The
  dial succeeds and the first read fails, so it exercises "dial ok, first
  read fails", not a refused dial.

It stays a static map, not a simulator: in mock mode `serve` shows constant
values with ticking ages. A truly refused dial is covered by the fake
`DialFunc` in unit tests and, over loopback, by closing the mock's listener.

### Testing

Every timing-exact test uses the fake dialler inside `testing/synctest`. The
loopback tests use real sockets, which `synctest` cannot wrap, so they run in
real time with millisecond intervals and timeouts and assert outcomes, not
exact timings. Poller-level tests construct the poller directly, without
`config`, so they may use sub-second intervals; e2e goes through `config`
and so cannot.

- **`poller` under `testing/synctest` with a fake dialler** scripted per
  address (words, exception, sleep then deadline exceeded, EOF):
  - first pass order identity → fast → slow after connect, with no overrun
    counted from a tick that was due at connect time;
  - tier timing (fast every 5 s, slow every 60 s); fast-over-slow priority at
    a block boundary; pacing;
  - overrun: a slow pass longer than 60 s counts one and queues nothing
    extra;
  - an exception keeps the connection and the block's values, sets the
    block's error, adds to the tier's exception count, and the pass still
    completes; readiness is unaffected;
  - an identity block failing with an exception is retried on each fast tick
    until it succeeds;
  - a stall longer than the timeout: connection closed before redial, queues
    cleared, identity re-read after reconnect, values carried over;
  - a drop mid-pass: rest of pass abandoned, last-good kept, partial counted;
  - no overruns counted and nothing queued while disconnected;
  - refuse-then-recover with the exact backoff gaps 0, 1, 2, 4, 8, 16, 30,
    30 s and the reset once the identity, fast and slow passes of the first
    sweep complete; a slow pass that always loses the connection keeps
    backing off to the 30 s cap;
    dial succeeds but every read times out (backoff still grows); every
    connection answers one read then drops (backoff still grows); the pace
    holds across a reconnect;
  - shutdown during a read and during backoff: prompt return, connection
    closed, nothing counted;
  - minute buckets: a slow successful read started at 00:05 UTC lands in
    slow bucket 5, a timeout in failure bucket 5; exceptions and dial
    failures land in no bucket; the hourly summary fires an hour after start;
  - oddities, including an energy decrease across a reconnect.
- **`poller` over the loopback mock with the real client** (real time,
  millisecond intervals and timeouts): changed words seen next pass;
  delay → timeout → reconnect; drop; refuse (accept-then-close) then
  recover; a closed listener (refused dial) then recover; only function 03
  sent.
- **`stream`:** `RegistersIn` and `DecodeSpan` error cases; plan golden and
  invariant tests; `Masked` parity with fixture redaction, including the
  zero value of the register's type for `system_group_id`.
- **`telemetry`:** typed core built from the committed real fixture. The
  fixture's block probes carry no words (`Fixture.Redact` strips them), so the
  test rebuilds each plan span's words from `Fixture.WordMap()` and decodes
  them through `DecodeSpan`; values match the 2026-12-06 capture. Every typed
  source is `confirmed` and not in the raw-only set; typed strings are the
  sanitised form; NaN and Inf give nil; `Ready` and `Stale` tables, including
  identity read on an earlier connection and a never-read value.
- **`config`:** defaults and bounds of the four new variables.
- **`server`:** `httptest` with a fake source and fixed time: routes and 404,
  readiness reasons, headers, refresh tag, a hostile manufacturer string
  escaped, masked serial present and full serial absent, "never read" shown.
- **e2e through `cmd.RunWith`:** mock-mode `serve` with
  `HTTP_ADDR=127.0.0.1:0`, `POLL_FAST_INTERVAL=2s` (the config floor) and
  `POLL_PACE=0` becomes ready from the immediate post-connect pass and shows
  typed and raw values. Neither the mock device's `Addr()` (host:port) nor its
  port appears in stdout, stderr or the page, and nor does the synthetic
  serial (`SYNTH0000001`); the HTTP listen address may appear and is also
  delivered through `OnServe`. Only function 03 reached the mock. Either live
  key alone is refused and neither `OnMock` nor `OnServe` is called. A cancel
  returns cleanly. Help lists `serve`.

## Calls made on the owner's behalf

Not decided by the owner; open to review, and any can be corrected.

1. The daemon holds exactly one connection, although the device accepts a
   second.
2. `pv_power` and the per-string PV values are raw-only until PV is fitted;
   the energy counters are typed (two captures agree on unit and direction).
3. Tier priority is per block; readiness is age-based and ignores the slow
   tier; backoff resets once a connection has completed its full first
   sweep (identity, fast and slow passes), not on a successful dial. It was
   tightened twice in review. First, the whole-branch review found a redial
   loop: resetting on a connection's first good read let a device that
   answers one read and then drops be redialled several times a second.
   Then the code review of the pull request found that resetting after the
   identity and first fast passes still redialled at once, forever, a link
   that always died in its first slow pass, logging `connection lost` and
   `connected` every few seconds.
4. A non-loopback bind logs nothing special, since all-interfaces is the
   chosen default.
5. Deferred to the MQTT design: a stable device identifier (snapshots never
   hold the full serial) and any JSON payload shape.

Refinements made during review of this design, also open to review:

6. A pass is complete when every block was attempted without losing the
   connection, and partial only when a lost connection abandons it. Modbus
   exceptions are tracked per block and as a per-tier count; they neither
   make a pass partial nor affect readiness.
7. Identity blocks that fail with an exception stay queued and are retried
   on each fast tick until they succeed on the current connection.
8. "Identity has been read" means at any time since process start; values
   carry over across connections, so readiness depends only on that and the
   fast tier's age.
9. On connection loss all queues are cleared; while disconnected, ticks are
   neither queued nor counted as overruns; tickers are reset on each connect
   so the post-connect sequence does not record a spurious overrun.
10. The per-minute buckets count slow successful reads (1 s or more) and
    failures (timeouts, transport and protocol errors) by the request's start
    minute in UTC; exceptions and dial failures are not bucketed. The hourly
    summary runs every hour from process start, not on the clock hour.
11. An energy counter decrease is judged against the previous successful
    reading in the same process, across reconnects, never across restarts.
    The SoC range check applies to `system_soc` and `pack1_soc`.
12. Typed string fields hold the sanitised `Value.String()`, never raw text.
13. `Masked` turns a non-string sensitive value into the zero value of the
    register's type.
14. `server` may import `stream` for register metadata types.
15. `OnServe` fires in both modes, and the bound HTTP listen address may be
    logged; the device address never is.
16. A never-read value is shown as "never read", not as stale.

## Left to the builder

- Exact Go type shapes, field names and file split within packages.
- The name of the span error sentinel and error wording.
- The status page's markup and styling, within the content listed above.
- The cap on recent oddities and the HTTP shutdown timeout.
- Requirement numbering within each new prefix.

## Verification

- Per task: `make build vet test test-e2e lint fmt-check` and
  `go test -race ./...` clean.
- After the `serve` task: `MODE=mock ./bin/ecoflow-stream-manager serve`,
  then fetch `/readyz` (200) and `/` (typed and raw tables, masked serial) on
  loopback.
- End of branch: `/spec-reconcile` reports no drift; CI green on the pull
  request.
- Owner, after merge: `serve --live` left running for several days; the
  status page's per-minute table and the hourly log summaries show whether
  stalls and reconnects occur.

## After this design

1. The implementation plan in
   `docs/superpowers/plans/2026-12-07-polling-telemetry-serve.md`: about
   twelve tasks, one commit each, in the order stream decode → poll plan →
   config → typed core → snapshot → poller scheduling → poller failure
   handling → mock controls → server → `serve` command → e2e → product specs
   and requirements.
2. Execution as before: one implementer and one reviewer per task, fixes
   folded into the task's commit, a whole-branch review, `/spec-reconcile`,
   then a pull request.
3. Product docs in the last task: `docs/specs/03-polling.md`,
   `04-telemetry.md`, `05-serve.md`; new `REQ` prefixes `PL` (polling), `TM`
   (telemetry), `HS` (HTTP status surface), `LC` (`serve` lifecycle), with
   `CF`, `RM`, `CP` and `SC` extended where existing behaviour changes.
   `00-overview.md`, `README.md` and `.env.dist` are updated to match.
4. `docs/specs/01-register-map.md` gains the answer to question 8 (a second
   client is accepted) and the second-sample observations from the
   2026-12-07 probe run above, described in prose; the probe file itself is
   not committed.
