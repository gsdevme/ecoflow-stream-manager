# Scaffolding and Stream AC 5000 register map — design

Date: 2026-12-05
Size: project (first Go code in the repo)

## Intent

`ecoflow-stream-manager` will bridge an EcoFlow Stream AC 5000 to MQTT with
Home Assistant autodiscovery, over local Modbus TCP. Nothing can be built on
the device until two things exist: a project skeleton that the `make` targets
in `CLAUDE.md` promise, and a register map that has been checked against the
owner's real unit. This design delivers both, plus the read-only tool that
does the checking.

The register map does not need reverse-engineering. EcoFlow publishes an
official catalog; what is unknown is how this unit and firmware behave when
asked. The owner's rule stands: no register is trusted until confirmed
against the device.

## Goals

- `make build`, `make vet`, `make test`, `make test-e2e`, `make lint` and
  `gofmt -l .` all work and pass, locally and in CI on every pull request.
- The full documented register map for the STREAM 5000 series (94 registers)
  exists as one typed Go table with a per-register confirmation status.
- A read-only `capture` command that the owner runs against the real device
  and that writes a JSON fixture answering the open questions below.
- `MODE=mock` runs everything, tests included, with no hardware and no
  network beyond loopback.
- After the owner's capture: the fixture is committed, statuses are updated
  from it, and tests decode real data.

## Non-goals

- The polling daemon, `serve` command, MQTT, Home Assistant discovery, HTTP
  health endpoints. Each is a later design.
- Any write to the device: settings, limits, control point, heartbeat.
- Dockerfile, docker-compose, release-please, image publishing. They arrive
  with the daemon, when there is something to ship.
- mDNS discovery (`_ecoflow._tcp.local.`); the address comes from config.
- Meaning of fault codes (EcoFlow's JT303/JT321/RE307 documents are not
  public). The codes are captured as raw numbers only.
- Typed telemetry structs (Battery, Grid, …). The polling design shapes those
  once it knows which registers are confirmed.

## Anti-goals

- Any code path in the binary that can send a Modbus write (function 05, 06,
  15, 16, 22, 23). The client implements function 03 only.
- A device address, serial number or system group ID in any tracked file,
  including capture fixtures.
- A register marked confirmed without a capture that shows it.
- A test, Makefile target or CI step that reads `.env`, uses `MODE=live` or
  opens a socket to anything other than loopback.
- Sibling-specific content (sidecar, Solarman, inverter naming).

## Constraints

- Go 1.27, stdlib first; every dependency needs a stated reason.
- Modbus TCP on the LAN only; never the EcoFlow cloud.
- Only the owner runs anything against the real device, via a `!` line.
- Tests use stdlib `testing`, hand-written fakes, `testing/synctest` for time.
- `cmd/main.go` stays thin; logic lives in `internal/*`.
- Doc blocks on files, types and functions over inline comments.

## What is known about the device

The owner's installation is a single standalone Stream AC 5000 with one
battery pack: no other STREAM units, no PV input.

Sources, with the confidence each carries:

- **Official:** "EcoFlow Local API – Modbus Integration Guide",
  <https://cdn-fe.ecoflow.com/69dc953de3f384f94257f6a2/20261117/local-api.html>.
  Embedded register JSON dated 2026-11-16, 208 registers, 94 tagged
  "STREAM 5000 Series".
- **EcoFlow's integration:**
  <https://github.com/ecoflow-oasis-official/ha-ecoflow-official> (v1.3.2).
  Its register schema matches the official catalog exactly. Its issue tracker
  is the source of the community observations below.
- **Community:** issue reports from STREAM 5000 owners. None found from an
  AC 5000 owner.

Protocol facts (official unless noted):

- Port 502, unit ID 1, no authentication.
- All registers are holding registers, read with function 03.
- **The catalog address goes on the wire as-is.** Reading "40519" sends
  address 40519, not 518 or 40518. The official example, the integration and
  community captures agree.
- Big-endian bytes; 32-bit values and floats are high word first. Strings are
  two ASCII characters per register, high byte first (integration behaviour;
  the catalog's wording is ambiguous).
- No scale factors: integers and IEEE-754 floats are already in the stated
  unit.
- Unassigned addresses return exception 02 (community). Register 40608 is
  write-only and errors on read (community).
- Not SunSpec, as far as anyone has tested: 40001 returns exception 02.
- Enabled in the EcoFlow app under Third-party control. Requires firmware
  around 1.1.7.28 or later.

Known trouble, recorded so later designs do not rediscover it: at a 1 s poll
some users see stalls of 3 s or more near :05–:07 past the hour; EcoFlow staff
say battery-point control has firmware issues; one user reports discharge
continuing for minutes after the control link dropped despite the 60 s
heartbeat rule; system consumption power can drift from the app's figure.

### Open questions the capture must answer

1. Does address-as-is hold on this AC 5000 (40519 returns plausible floats)?
2. Which documented registers exist on the AC 5000, and which return an
   exception? In particular PV1–PV4 (48453–48459) and PV power (40523) on a
   unit with no PV input.
3. Phase type (40002): a single-phase STREAM 5000 owner read 1, which the
   catalog documents as three-phase. What does this unit return?
4. Which block reads are accepted: each contiguous run, and reads that bridge
   a gap between documented registers?
5. String byte order and firmware-version decoding (40004, 40012, 40015).
6. SunSpec: do 40000, 40001 or 50000 answer?
7. Typical response time per read, and whether any read stalls.
8. Optional, behind a flag: does the device accept a second TCP client while
   the first is connected?

Not answered by this design because they need writes or long observation:
heartbeat timeout behaviour, whether "View only" rejects writes, the hourly
stall pattern.

## Approaches

1. **Typed Go table plus a small stdlib Modbus client** — chosen by the
   owner. The map is a Go table in `internal/stream`; `internal/modbus` is a
   stdlib client that implements only function 03; the mock is an in-process
   Modbus TCP server on loopback. Costs about 200 lines of protocol code to
   own and test; buys zero new dependencies and a binary that cannot write.
2. **Same, with a Modbus library** (for example `simonvetter/modbus`). Less
   code, but a dependency whose write calls are one line away, and the
   EcoFlow quirks still need our own handling and tests.
3. **Map as an embedded JSON file from EcoFlow's catalog.** Easy to re-sync,
   but types and status are checked at runtime, and the sibling's pattern of
   named constants with typed decode is lost.

## Design

### Layout

```
cmd/main.go                 thin: load .env, call internal/cmd, exit code
internal/cmd/               cobra root and the capture subcommand
internal/config/            env parsing, mode, validation, redacted logging
internal/modbus/            Modbus TCP client, function 03 only
internal/stream/            register table, decode, capture logic, fixtures
internal/mockdevice/        loopback Modbus TCP server backed by a fixture
e2e/                        end-to-end tests of the built command path
docs/specs/                 product specs and REQUIREMENTS.md
.github/workflows/          checks.yml, ci.yml
Makefile  .golangci.yml  .env.dist  README.md  go.mod  go.sum
```

Module path `github.com/gsdevme/ecoflow-stream-manager`, `go 1.27.0`, no
`toolchain` line (as the sibling).

### Dependencies

- `github.com/spf13/cobra` — subcommand CLI, same as the sibling; `capture`
  now, `serve` later.
- `github.com/joho/godotenv` — loads `.env` for the owner's runs, same as the
  sibling.

No Modbus library, no MQTT client yet, no godog (see Calls made by the
designer).

### `internal/modbus`

A Modbus TCP client over `net.Conn`.

- `Dial(ctx, addr, unitID, timeout)` returns a `*Client`; `Close()` ends it.
- `ReadHolding(ctx, addr, count uint16) ([]uint16, error)` — function 03,
  count 1–125, rejected before sending if out of range.
- MBAP framing with an incrementing transaction ID; a response with the wrong
  transaction ID, unit ID, function or byte count is an error.
- A Modbus exception response becomes `*ExceptionError{Function, Code}`,
  matchable with `errors.As`.
- Calls are serialised: one request in flight at a time, and a call queued
  behind another stays cancellable. Each call honours the context
  deadline and the configured timeout. No automatic retry or reconnect; the
  caller decides.
- No write function exists in the package. A test asserts that every request
  frame the client can produce carries function code 03.

### `internal/stream`

The register map and everything that interprets it. No I/O beyond a small
consumer-side interface:

```go
type Reader interface {
    ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
}
```

- **Table.** One `Register` per catalog entry: `Name` (stable snake_case
  key), `Address`, `Type` (`U16`, `S16`, `U32`, `S32`, `Float32`, `String`),
  `Words`, `Unit`, `Access` (`ReadOnly`, `ReadWrite`, `WriteOnly`), `Group`,
  `Sensitive` (identifier to redact), `Status`, and a one-line description.
  Named address constants back the table. `All()` iterates it in address
  order; `ByName` and `ByAddress` look up.
- **Status.** `Documented` (in the catalog, unseen), `Confirmed` (a committed
  capture shows a successful read that decodes plausibly), `Absent` (the
  capture shows an exception on this model), `NotFitted` (the capture shows
  an exception or an empty value that the installation explains — a pack 2
  or pack 3 register on a one-pack system — so nothing is learned about the
  model), `Mismatch` (reads, but disagrees with the catalog; the spec says
  how). Everything ships as `Documented`.
- **Decode.** Pure functions from words to a typed value per `Type`:
  big-endian, high word first, two's-complement for signed, IEEE-754 for
  floats, strings trimmed of NUL and trailing space. Errors for wrong word
  count. Table tests cover each type including negative and boundary values.
- **Wire address.** The catalog address is used as-is. This lives in exactly
  one function so a contrary capture result is a one-line change.
- **Table integrity tests.** No overlapping registers, `Words` matches
  `Type`, names unique, exactly 94 entries, exactly one `WriteOnly`.

### `capture` subcommand

`ecoflow-stream-manager capture --out <file> [--live] [--pace 100ms] [--probe-connections]`

Reads only. In order, over one TCP connection:

0. **Topology first.** Reads system device count (44097), master flag
   (44098), online device count (44099) and online pack count (42081) and
   records them at the top of the fixture, so every later exception can be
   judged against the installation. If these reads fail the capture still
   continues and says so.
1. **Per-register pass.** For every register that is not `WriteOnly`, one
   function-03 read of exactly its width. Records the raw words, or the
   exception code, or the transport error, and the round-trip time. Waits
   `--pace` between reads. A transport error triggers one reconnect, then the
   pass continues with the next register.
2. **Block pass.** Reads each contiguous run of documented registers as one
   block and records success or failure.
3. **Gap pass.** A fixed, small list of reads that bridge an undocumented gap
   (for example 40514–40527) to learn whether gaps poison a block.
4. **SunSpec probe.** Single-register reads of 40000, 40001 and 50000.
5. **Connection probe** (only with `--probe-connections`): opens a second
   connection, reads one register, closes it, and records the outcome.

Register 40608 is never read or written. No probe touches an address outside
the catalog other than the three SunSpec addresses and the gap reads.

**Fixture.** JSON, written atomically to `--out`:

- `captured_at`, `catalog_date` (`2026-11-16`), `unit_id`, pace, and the
  decoded model-independent facts (firmware version, phase type).
- `registers`: per register `name`, `address`, `words` as hex strings, or
  `exception`, or `error`, plus `duration_ms`.
- `blocks`, `gaps`, `sunspec`, `connections`: start, count, outcome, duration.
- Never the device host or port.

**Redaction.** Registers flagged `Sensitive` — system serial (40004), pack
serials (48977, 48985, 48993), system group ID (44101) — are masked before
writing: strings keep their first four characters (the model prefix, `ES22`)
and length, the rest become `X`; the group ID becomes zero. The fixture
records that redaction happened. There is no flag to disable it.

**Output for the owner.** A summary table on stdout: per register the decoded
value or the failure, then the answers to the open questions. Serial numbers
are masked there too. Logs go to stderr via `slog`.

### Modes and config

Environment variables, documented in `.env.dist`:

| Variable | Default | Meaning |
|---|---|---|
| `MODE` | `mock` | `mock` or `live`; anything else is an error |
| `DEVICE_HOST` | – | Device IP or hostname; required in `live` |
| `DEVICE_PORT` | `502` | Modbus TCP port |
| `DEVICE_UNIT_ID` | `1` | Modbus unit ID |
| `DEVICE_TIMEOUT` | `5s` | Per-request timeout |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `text` | `text` or `json` |

- `config.Load(getenv)` takes a lookup function, collects every problem with
  `errors.Join`, and returns a `*Config` that implements `slog.LogValuer`.
  The device host is logged as `REDACTED`: it is not a credential, but the
  rule is that it never leaves `.env`.
- **`mock`:** `capture` starts `internal/mockdevice` on `127.0.0.1:0`, serving
  a synthetic fixture embedded in the binary, and captures from it through
  the real client. `DEVICE_*` are ignored.
- **`live`:** `capture` dials `DEVICE_HOST`. Only the owner runs this.
- **Live needs two keys** (decided by the owner): `MODE=live` *and* the
  `--live` flag on that invocation. `MODE=live` without `--live` is refused
  with an error before any socket is opened; `--live` with `MODE=mock` is
  refused the same way. A bare run therefore never reaches the device,
  whatever `.env` says. Agents never pass `--live`.
- `.env` is loaded by `cmd/main.go` alone, with godotenv, and a missing file
  is not an error. Everything below `main` takes its environment, args and
  writers as parameters, so no test can reach `.env`.

### `internal/mockdevice`

A Modbus TCP server for tests, e2e and mock mode.

- Backed by a map of address to word, loadable from a capture fixture.
- Function 03: returns the words if every address in the range is assigned,
  otherwise exception 02. Addresses flagged write-only return exception 02.
  This models the community-reported behaviour and is itself unconfirmed
  until the capture; the spec says so.
- Any other function code: exception 01, and the attempt is counted so tests
  can assert no write was ever sent.
- Options for tests: inject a delay, drop the connection (the client's
  handling of a wrong transaction ID is tested against a scripted fake in
  `internal/modbus` instead).
- The synthetic fixture models the owner's installation — one standalone
  AC 5000, master, one pack, about 5,024 Wh, zero PV — with made-up serials,
  clearly labelled synthetic. Pack 2 and pack 3 registers hold zero and empty
  strings; what the real device returns there is unknown until the capture.

### Scaffolding

**Makefile**

| Target | Runs |
|---|---|
| `build` | `go build -o bin/ecoflow-stream-manager ./cmd` |
| `vet` | `go vet ./...` |
| `test` | `go test` over every package except `./e2e/...` |
| `test-e2e` | `go test ./e2e/...` |
| `lint` | `bin/golangci-lint run`, installing the pinned v2 release into `./bin` on first use |
| `fmt-check` | fails if `gofmt -l .` prints anything |

No target reads `.env`, sets `MODE=live` or runs the binary against a
configured device.

**`.golangci.yml`:** `version: "2"`, `run.go: "1.27"`, `linters.default:
standard`, gofmt formatter — the sibling's config.

**CI**

- `checks.yml`: reusable (`workflow_call`), top-level `permissions: {}`, jobs
  with `contents: read`: `lint` (`fmt-check`, `vet`, `lint`), `test`, `e2e`,
  `build`. Go version from `go.mod`.
- `ci.yml`: on `pull_request` to `master`, concurrency group that cancels
  superseded runs, calls `checks.yml`.
- No release workflow yet. CI sets `MODE=mock` explicitly.

**e2e.** Stdlib tests that drive the same entry function `main` calls, in
mock mode: run `capture` to a temp file, then assert the fixture has all
readable registers, redaction applied, no host recorded, and that the mock
device saw only function 03. Another asserts that `MODE=live` without
`--live`, and `--live` without `MODE=live`, both fail without dialling. A
further test loads that fixture back into the
mock device and captures again, proving the fixture round-trips.

**Product docs**, written with the code:

- `docs/specs/00-overview.md` — what exists so far and what does not.
- `docs/specs/01-register-map.md` — the 94-register table with status, the
  protocol facts, sources, and the open questions with their answers once
  known.
- `docs/specs/02-capture.md` — the capture procedure, fixture format,
  redaction and the owner's run line.
- `docs/specs/REQUIREMENTS.md` — `REQ-XX-NN` lines with `→ file` pointers,
  prefixes `SC` (scaffolding), `MB` (Modbus client), `RM` (register map),
  `CP` (capture), `CF` (config).
- `README.md` — what the project is, the make targets, how to run a capture.

### Confirming the map (owner step)

Agents cannot run this. Once the implementation is merged or ready on its
branch, the owner runs, from the repo root with `.env` holding `MODE=live`
and `DEVICE_HOST`:

```
! make build && ./bin/ecoflow-stream-manager capture --live --out internal/stream/testdata/ac5000-capture.json
```

Then, as a follow-up change by an agent working only from the fixture:

- Commit the fixture after checking it carries no serial, group ID or host.
- Set each register's status from it, reading the recorded topology first:
  pack 2 and pack 3 registers on this one-pack system become `NotFitted`,
  never `Absent`. Record every `Absent`, `NotFitted` and `Mismatch` in
  `01-register-map.md` with what was seen.
- Add a test that decodes the real fixture and checks plausibility (SoC
  0–100, frequency near 50 Hz, capacity near 5,024 Wh, manufacturer string).
- Adjust the mock device's gap behaviour and the wire-address function if the
  capture contradicts the assumptions.
- Write the answers to the open questions into the spec.

The design is complete when that follow-up lands.

## Register map (documented, all unconfirmed)

Function 03, holding registers. `F32` is an IEEE-754 float over two words,
`STR8` an eight-word string. Access R, RW or W.

**Identity and system**

| Address | Type | Access | Unit | Meaning |
|---|---|---|---|---|
| 40002 | U16 | R | – | Phase type: 1 three-phase, 2 single-phase |
| 40004 | STR8 | R | – | Serial number (sensitive) |
| 40012 | U32 | R | – | Firmware version, four bytes |
| 40015 | STR8 | R | – | Manufacturer |
| 40514 | U32 | R | s | UTC time |
| 40518 | S16 | R | – | Time zone, UTC offset × 4 (documented as unused) |
| 44097 | U16 | R | – | System device count |
| 44098 | U16 | R | – | Master flag |
| 44099 | U16 | R | – | Online device count |
| 44100 | U16 | RW | – | Host election priority |
| 44101 | U32 | R | – | System group ID (sensitive) |

**Live power and state**

| Address | Type | Access | Unit | Meaning |
|---|---|---|---|---|
| 40023 | S16 | R | W | Inverter total active power, + generation / − charge |
| 40519 | F32 | R | W | System consumption power |
| 40521 | F32 | R | W | Grid power, + import / − export |
| 40523 | F32 | R | W | PV power |
| 40525 | F32 | R | W | Battery power, + charge / − discharge |
| 40527 | U16 | R | % | System state of charge |
| 40594 | F32 | R | Hz | Inverter frequency |
| 44865, 44867, 44869 | F32 | R | W | Phase A, B, C active power |
| 48453, 48455, 48457, 48459 | F32 | R | W | PV1–PV4 power |
| 49217 | U16 | R | – | Grid status: 0 off grid, 1 on grid |
| 49218 | F32 | R | W | Bypass AC1 power |

**Battery**

| Address | Type | Access | Unit | Meaning |
|---|---|---|---|---|
| 40552 | U32 | R | Wh | Full capacity |
| 42081 | U16 | R | – | Online pack count (0–12) |
| 42082, 42083, 42084 | U16 | R | % | Pack 1–3 state of charge |
| 45121, 45122 | U16 | R | W | Charge, discharge capability |
| 48707, 48709 | F32 | R | °C | Minimum, maximum cell temperature |
| 48711, 48712 | U16 | R | mV | Maximum, minimum cell voltage |
| 48961, 48962, 48963 | U16 | R | % | Pack 1–3 state of health |
| 48977, 48985, 48993 | STR8 | R | – | Pack 1–3 serial numbers (sensitive) |

**Lifetime energy** (F32, R, kWh): 42161 grid import, 42177 grid export,
42225 battery charge, 42241 battery discharge, 42257 solar, 44609 home
consumption.

**Faults** (U16, R): 42049 system fault count, 42050–42059 system fault codes
1–10; 48209 device error count, 48210–48219 device error codes 1–10.

**Settings and limits**

| Address | Type | Access | Unit | Meaning |
|---|---|---|---|---|
| 40536 | U16 | RW | % | Backup reserve, 0–100 |
| 40540 | U16 | RW | A | Breaker capacity, 0–120, default 32 |
| 40541 | U16 | RW | % | LED brightness |
| 40546 | U32 | R | W | Maximum active output power |
| 40548 | U32 | R | W | Maximum active input power |
| 45633, 45635 | U32 | RW | W | Battery charge, discharge limit |
| 45637, 45639 | U32 | RW | W | Meter import, export (feed-in) limit |
| 45641, 45643 | U32 | RW | W | Inverter output, input limit |
| 45645, 45647 | U32 | RW | W | Grid-port output, input limit |
| 48705 | U16 | RW | % | Lower state-of-charge limit |
| 48706 | U16 | RW | % | Upper state-of-charge limit |
| 49220 | U16 | RW | – | Bypass AC1 switch |

**Control**

| Address | Type | Access | Unit | Meaning |
|---|---|---|---|---|
| 40608 | U16 | W | – | Heartbeat; write 1 at least every 60 s. Never read |
| 45649 | U16 | RW | – | Control point: 0 none, 1 battery, 2 meter, 3 inverter, 4 grid port |
| 45650 | S16 | RW | W | Battery target power |
| 45651 | S16 | RW | W | Meter target power |
| 45652 | S16 | RW | W | Inverter target power |
| 45653 | S16 | RW | W | Grid-port target power |

RW registers are in the table so the map is complete and so `capture` can
read their current values. Nothing in this design writes them.

## Calls made by the designer

Not decided by the owner; correct any of these on review.

- The `NotFitted` status and the topology-first read, added after review so a
  missing pack is not mistaken for a missing register.
- `MODE` defaults to `mock` in code (the sibling defaults to `live`), so a
  bare run can never reach the device.
- e2e tests are stdlib `testing` in `e2e/`, not godog in `features/` as the
  sibling. The project rule is stdlib tests, and godog would be a dependency
  with no reason yet.
- The device host is redacted in logs although it is not a credential.
- Serial redaction keeps the four-character model prefix.
- `--probe-connections` is opt-in, because a second client could disturb
  another integration already connected to the device.
- A `fmt-check` and a `build` job are added beyond the `CLAUDE.md` contract.
- No `run` target and no version stamping yet.
- Package names `stream` and `mockdevice`.

## Left to the builder

- Exact Go type shapes, file split within packages, and error wording.
- The precise gap-pass read list, kept small and inside catalog ranges.
- Fixture JSON field names beyond those listed.
- The pinned golangci-lint and GitHub Action versions (current stable).
- Synthetic fixture values.
- Requirement numbering within each prefix.
