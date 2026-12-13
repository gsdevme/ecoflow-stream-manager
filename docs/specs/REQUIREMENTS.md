# Requirements

Stable requirement IDs for `ecoflow-stream-manager`. Each line is one
requirement with a pointer to the file that implements it; `/spec-reconcile`
parses these lines and reports drift between them and the code.

IDs are never renumbered or reused. A retired requirement keeps its ID and is
marked retired; a new one takes the next free number in its prefix. Update
this file in the same change as the behaviour.

| Prefix | Area |
|---|---|
| `SC` | Scaffolding: module, make targets, CI, entry point |
| `CF` | Configuration |
| `MB` | Modbus TCP client |
| `RM` | Register map and decoding |
| `CP` | Capture command, fixture, redaction and the mock device |
| `PL` | Polling: the poll loop, scheduling, failures, backoff and observability |
| `TM` | Telemetry: raw view, typed core, snapshot, readiness and oddities |
| `HS` | HTTP status surface: routes, status page, probes and headers |
| `LC` | `serve` lifecycle: live guard, startup order and teardown |
| `DP` | Deployment: container image, build context and image publishing |
| `MQ` | MQTT: the broker client, the publisher service, the publish loop and its status |
| `HA` | Home Assistant payloads: entities, topics, discovery, state and availability |
| `CT` | Device control: the plan, its validation, the store, recovery and the plan document |
| `MD` | The behavioural mock device: simulation, watchdog, ramp, exclusive mode, `mock-device` |

## SC — Scaffolding

- **REQ-SC-01** The module is `github.com/gsdevme/ecoflow-stream-manager` at `go 1.27.0` with no `toolchain` line, and its only direct dependencies are `github.com/spf13/cobra`, `github.com/joho/godotenv` and `github.com/eclipse/paho.golang` (MQTT 5 with automatic reconnect for the Home Assistant bridge; the standard library has no MQTT client). → `go.mod`
- **REQ-SC-02** `make build` compiles `./cmd` to `bin/ecoflow-stream-manager`, stamping `VERSION` into `buildinfo.Version` with a quoted `-ldflags -X`; `VERSION` is taken from the make command line only (`make build VERSION=v0.2.0`), an environment `VERSION` is ignored, and the default is `dev`. → `Makefile`
- **REQ-SC-03** `make vet` runs `go vet ./...`. → `Makefile`
- **REQ-SC-04** `make test` runs the tests of every package except `./e2e/...`. → `Makefile`
- **REQ-SC-05** `make test-e2e` runs `go test ./e2e/...`. → `Makefile`
- **REQ-SC-06** `make lint` runs `bin/golangci-lint`, installing the pinned v2 release into `./bin` on first use. → `Makefile`
- **REQ-SC-07** `make fmt-check` fails, listing the files, if `gofmt -l .` prints anything. → `Makefile`
- **REQ-SC-08** golangci-lint uses config version 2, Go 1.27, the `standard` linter set and the gofmt formatter. → `.golangci.yml`
- **REQ-SC-09** CI runs on every pull request to `master`, cancels a superseded run on the same ref, grants only `contents: read`, calls the reusable checks workflow and builds the image without pushing it (see DP). → `.github/workflows/ci.yml`
- **REQ-SC-10** The reusable checks workflow has top-level `permissions: {}`, sets `MODE=mock` in every job, takes the Go version from `go.mod`, pins every action to a full commit SHA, checks out without persisted credentials, caps every job at 10 minutes, and runs a `fmt-check vet lint` job, separate `test`, `test-e2e` and `build` jobs, and an `mqtt` job that runs `make test-mqtt` against Mosquitto on loopback (REQ-MQ-14). → `.github/workflows/checks.yml`
- **REQ-SC-11** `main` loads `.env` with godotenv (a missing file is not an error), cancels its context on SIGINT or SIGTERM, calls `cmd.Run`, and on error prints `error: <message>` to stderr and exits 1. → `cmd/main.go`
- **REQ-SC-12** A malformed `.env` is reported as `.env: parse failed (contents withheld)`, never with the file's contents. → `cmd/main.go`
- **REQ-SC-13** Nothing below `main` reads the process arguments, environment, standard streams or `.env`: `Run` and `RunWith` take args, a getenv function and stdout/stderr writers, and `Hooks` lets tests replace the mock device's words and options and the MQTT publisher (`MockWords`, `MockOptions`, `OnMock`, `MQTTPublisher`, mock mode only) and learn `serve`'s bound HTTP address (`OnServe`, fired in both modes). → `internal/cmd/root.go`
- **REQ-SC-14** Run bare, the root command prints its help listing `capture`, `mock-device` and `serve`; `--version` (or `-v`) prints `ecoflow-stream-manager version <version>`; an unknown positional argument is an error; cobra prints no usage or error itself. → `internal/cmd/root.go`
- **REQ-SC-15** Every push to `master` re-runs the reusable checks workflow and, only if it passes, runs release-please (pinned by commit SHA, `contents: write` and `pull-requests: write` on that job alone) to maintain the Release PR and cut the tag and GitHub Release; runs on the same ref queue and are never cancelled, and only the `image` job (see DP) builds or publishes anything. → `.github/workflows/release.yml`
- **REQ-SC-16** release-please uses the `go` release type for the repository root, makes `0.1.0` the first release, bumps the minor version for breaking changes while below `1.0.0`, and titles its Release PR `build: release <version>`. → `release-please-config.json`
- **REQ-SC-17** `buildinfo.Version` is `dev` unless the linker sets it with `-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>`, and an empty stamp also reads `dev`; `make build` and the `Dockerfile` set it from `VERSION`. → `internal/buildinfo/buildinfo.go`
- **REQ-SC-18** `make test-mqtt` runs the real-broker tests of `internal/mqtt` uncached and fails unless `MQTT_TEST_BROKER_URL` is set; `make test` skips them. → `Makefile`
- **REQ-SC-19** An architecture test enforces the internal package import table of `docs/specs/08-device-control.md` on every non-test file, failing on a package missing from the table. → `internal/archtest/imports_test.go`

## CF — Configuration

- **REQ-CF-01** `config.Load` reads `MODE` into `Mode`, which defaults to `ModeMock` (`mock`); the only other accepted value is `ModeLive` (`live`), and anything else is an error. → `internal/config/config.go`
- **REQ-CF-02** An unset or empty variable takes its default: `DEVICE_PORT` 502, `DEVICE_UNIT_ID` 1, `DEVICE_TIMEOUT` 5s, `LOG_LEVEL` info, `LOG_FORMAT` text. → `internal/config/config.go`
- **REQ-CF-03** `DEVICE_*` variables are read only when `MODE=live`; in mock mode they are ignored and `DeviceHost` is empty. → `internal/config/config.go`
- **REQ-CF-04** In live mode `DEVICE_HOST` is required and must be a bare host or IP literal without a port; `DEVICE_PORT` must be 1–65535, `DEVICE_UNIT_ID` 0–255 and `DEVICE_TIMEOUT` a positive Go duration. → `internal/config/config.go`
- **REQ-CF-05** `LOG_LEVEL` accepts `debug`, `info`, `warn` or `error`, and `LOG_FORMAT` accepts `text` or `json`. → `internal/config/config.go`
- **REQ-CF-06** `Load` reports every invalid variable at once with `errors.Join` and returns a nil `Config` when there is any. → `internal/config/config.go`
- **REQ-CF-07** The device host is never printed: `LogValue`, `String` and `GoString` show `device_host` as `REDACTED`, with value receivers so a copied `Config` is redacted too, and no validation error quotes the host. → `internal/config/config.go`
- **REQ-CF-08** `DeviceAddr` joins host and port for dialling, bracketing an IPv6 host. → `internal/config/config.go`
- **REQ-CF-09** Logs are written with `log/slog` to stderr, using a JSON handler when `LOG_FORMAT=json` and a text handler otherwise, at `LOG_LEVEL`. → `internal/cmd/root.go`
- **REQ-CF-10** `.env.dist` lists every variable with its default and ships `MODE=mock`, an empty `DEVICE_HOST` and an empty `MQTT_BROKER_URL`. → `.env.dist`
- **REQ-CF-11** `config.LoadServe` reads `POLL_FAST_INTERVAL`, which defaults to 5s and must be a Go duration from 2s to 1m. → `internal/config/config.go`
- **REQ-CF-12** `POLL_SLOW_INTERVAL` defaults to 60s and must be a Go duration from the effective fast interval to 1h. → `internal/config/config.go`
- **REQ-CF-13** `POLL_PACE` defaults to 100ms and must be a Go duration from 0 to 1s. → `internal/config/config.go`
- **REQ-CF-14** `HTTP_ADDR` defaults to `:8080` and must be `host:port` with a decimal port 0–65535; an empty host means all interfaces and port 0 is allowed. → `internal/config/config.go`
- **REQ-CF-15** The polling, HTTP and MQTT variables are serve-only: `config.LoadServe` validates `POLL_FAST_INTERVAL`, `POLL_SLOW_INTERVAL`, `POLL_PACE`, `HTTP_ADDR`, `MQTT_TOPIC_PREFIX`, `HA_DISCOVERY_PREFIX` and `HA_OBJECT_ID_PREFIX` in every mode and the other MQTT variables in live mode, their errors joined with the rest; `config.Load` (used by `capture`) neither reads nor validates any of them and keeps their defaults; `LogValue` logs them. → `internal/config/config.go`
- **REQ-CF-16** `config.LoadServe` reads `MQTT_BROKER_URL`, `MQTT_USERNAME`, `MQTT_PASSWORD` and `MQTT_CLIENT_ID` (default `ecoflow-stream-manager`) only when `MODE=live`; a set broker URL must have one of the schemes `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws`, `wss`, a host and no user information, each failure reported with a fixed message that neither wraps the `url.Parse` error nor quotes the URL; the client ID must be 1–23 characters of `[0-9A-Za-z_-]`. → `internal/config/config.go`
- **REQ-CF-17** `MQTT_TOPIC_PREFIX` (default `ecoflow-stream`) and `HA_DISCOVERY_PREFIX` (default `homeassistant`) are read in every mode and must be non-empty, without `+`, `#`, NUL or a leading or trailing `/`; `HA_OBJECT_ID_PREFIX` (default `ecoflow_stream`) must match `^[a-z0-9_]+$`. → `internal/config/config.go`
- **REQ-CF-18** Neither the MQTT password nor the broker host is ever printed: `LogValue`, `String` and `GoString` show the password as `REDACTED` when set and the broker URL with its host replaced by `REDACTED`, and no validation error quotes either. → `internal/config/config.go`

## MB — Modbus client

- **REQ-MB-01** The `Client` sends function 03, and function 06 only through `WriteRegister`; one function builds every frame from those two fixed codes; there is no function 16 and no generic way to send another code. → `internal/modbus/client.go`
- **REQ-MB-02** `ReadHolding` rejects a count of 0, above `MaxReadCount` (125), or one that runs past register 65535 with `ErrCount`, before sending anything. → `internal/modbus/client.go`
- **REQ-MB-03** Requests use MBAP framing with an incrementing transaction ID and the configured unit ID, and the address goes on the wire as given. → `internal/modbus/client.go`
- **REQ-MB-04** A Modbus exception response is returned as `*ExceptionError{Function, Code}`, matchable with `errors.As`, naming codes 1–4, exposing `ExceptionCode()`, and leaving the client usable. → `internal/modbus/errors.go`
- **REQ-MB-05** A response whose transaction ID, protocol ID, MBAP length, unit ID, function code or byte count does not match the request is an error wrapping `ErrProtocol`. → `internal/modbus/client.go`
- **REQ-MB-06** After a transport or protocol error, or cancellation mid-request, the client is unusable and every later call fails; there is no automatic retry or reconnect. → `internal/modbus/client.go`
- **REQ-MB-07** Calls are serialised with a channel semaphore so one request is in flight at a time and a queued call stays cancellable. → `internal/modbus/client.go`
- **REQ-MB-08** Each call is bounded by the earlier of its context deadline and the client timeout, and cancelling the context unblocks it; `Dial` is bounded by the timeout and its context. → `internal/modbus/client.go`
- **REQ-MB-09** Errors from `Dial`, reads, writes and `Close` never contain the device address: network errors are reduced to their operation and cause and the host is replaced with `REDACTED`. → `internal/modbus/client.go`
- **REQ-MB-10** `WriteRegister` sends function 06 with the address and value as given; a response that is not function 06 echoing both exactly, or an exception with a function code other than 0x86, is an error wrapping `ErrProtocol`; a 0x86 exception is `*ExceptionError{Function: 0x06}`; the semaphore, timeout, cancellation and unusable-after-error rules of reads apply. → `internal/modbus/client.go`

## RM — Register map

- **REQ-RM-01** The table holds exactly 94 `Register` entries, the registers the catalog of `CatalogDate` (2026-11-16) tags "STREAM 5000 Series", in address order, with unique snake_case names, no overlapping words and `Words` matching `Type`. → `internal/stream/table.go`
- **REQ-RM-02** Exactly one register is write-only: `heartbeat` at 40608. → `internal/stream/table.go`
- **REQ-RM-03** Five registers are sensitive: `serial_number` (40004), `system_group_id` (44101) and `pack1_serial_number` to `pack3_serial_number` (48977, 48985, 48993). → `internal/stream/table.go`
- **REQ-RM-04** `All` yields every register in address order, and `ByName` and `ByAddress` look one up by name or starting address. → `internal/stream/table.go`
- **REQ-RM-05** The catalog address is sent on the wire as-is, decided in the one function `WireAddress`; the 2026-12-06 capture confirms it on the AC 5000. → `internal/stream/register.go`
- **REQ-RM-06** Status is one of `documented`, `confirmed`, `absent`, `not_fitted` or `mismatch`. → `internal/stream/register.go`
- **REQ-RM-07** `Type`, `Access`, `Status` and `Group` have snake_case string forms (`u16`, `float32`, `read_only`, `write_only`, `not_fitted`, `identity`, …). → `internal/stream/register.go`
- **REQ-RM-08** `Decode` returns a `Value`, reading `u16` as unsigned, `s16` as two's complement, `u32` and `s32` high word first, `float32` as IEEE-754 high word first (NaN and ±Inf without error), and `string` as sixteen bytes high byte first with trailing NUL and space trimmed. → `internal/stream/decode.go`
- **REQ-RM-09** `Decode` returns an error wrapping `ErrWordCount` when the word count does not match the type. → `internal/stream/decode.go`
- **REQ-RM-10** `Value.String` prints floats in the shortest float32 form and replaces every byte outside printable ASCII in text with `?`. → `internal/stream/decode.go`
- **REQ-RM-11** `Encode` is the inverse of `Decode` for the mock device and tests, rejecting a mismatched type, an out-of-range integer or text over sixteen bytes. → `internal/stream/decode.go`
- **REQ-RM-12** `FirmwareVersion` formats the firmware register as four dotted decimal bytes, most significant first. → `internal/stream/decode.go`
- **REQ-RM-13** Each register's status is set from the committed capture `internal/stream/testdata/ac5000-capture.json` (2026-12-06, firmware 1.1.7.34): a pack 2 or pack 3 register that raises an exception or reads zero or empty is `not_fitted`, any other exception is `absent`, a read that disagrees with the catalog is `mismatch`, any other successful read is `confirmed`, and the never-read `heartbeat` stays `documented`. → `internal/stream/table.go`
- **REQ-RM-14** `RegistersIn` and `DecodeSpan` accept only a span that exactly tiles readable registers, rejecting an empty span, a split register, a gap address or a write-only register with an error wrapping `ErrSpan`; `DecodeSpan` then rejects a word count other than the span's with `ErrWordCount`. → `internal/stream/span.go`
- **REQ-RM-15** `Masked` hides a sensitive value: a sensitive string keeps its first four bytes and its length with every later byte `X`, any other sensitive value becomes the zero value of its type, and a non-sensitive value is unchanged; `Fixture.Redact` applies the same rule. → `internal/stream/mask.go`
- **REQ-RM-16** `ControlWritable` is true for exactly `control_point` (45649), `battery_target_power` (45650) and `heartbeat` (40608). → `internal/stream/table.go`

## CP — Capture

- **REQ-CP-01** `capture` reads the real device only when `MODE=live` and `--live` are both given; either alone is refused before any listener or socket is opened. → `internal/cmd/capture.go`
- **REQ-CP-02** `--out` is required, must not be a directory, and its parent must exist, be a directory and be writable; `--pace` defaults to 100 ms, 0 means no pause, and a negative value is refused; both flags are checked before anything connects. → `internal/cmd/capture.go`
- **REQ-CP-03** In mock mode `capture` starts the mock device on loopback serving the synthetic installation, captures from it through the real Modbus client, and marks the fixture synthetic. → `internal/cmd/capture.go`
- **REQ-CP-04** `Capture` reads through a `Reader`, configured by `CaptureOptions`, the topology first (44097, 44098, 44099, 42081), records it at the top of the fixture, and continues past a failed topology read, recording the first failure. → `internal/stream/capture.go`
- **REQ-CP-05** The per-register pass reads every register that is not write-only once at exactly its width, recording words, exception code or error text, and the round-trip time. → `internal/stream/capture.go`
- **REQ-CP-06** The heartbeat register is never read: the per-register pass skips write-only registers and no block covers one. → `internal/stream/capture.go`
- **REQ-CP-07** After the per-register pass the capture reads each of `Blocks` (maximal contiguous runs of readable registers, at most 125 words each), the three `GapReads` and the `SunSpecReads` of 40000, 40001 and 50000, each recorded as a `Span` outcome. → `internal/stream/capture.go`
- **REQ-CP-08** The capture waits `--pace` before every read but the first. → `internal/stream/capture.go`
- **REQ-CP-09** A Modbus exception is recorded and the capture continues on the same connection; the first transport or protocol error triggers exactly one reconnect through `Redial`, and later errors are recorded without reconnecting. → `internal/stream/capture.go`
- **REQ-CP-10** The second-connection probe (`ProbeConnection`) runs only with `--probe-connections`: it opens a second connection while the first is open, reads `system_soc` (40527, count 1) and closes it, and is recorded as `second_connection`. → `internal/cmd/capture.go`
- **REQ-CP-11** If the context ends, the capture stops promptly, fails with `capture: interrupted, nothing written`, and leaves no fixture or temporary file. → `internal/cmd/capture.go`
- **REQ-CP-12** If no register read returned words (`Successes` is zero), the fixture and summary are still written and the command fails with `capture: no register could be read`. → `internal/cmd/capture.go`
- **REQ-CP-13** The `Fixture` records `synthetic`, `redacted`, `captured_at`, `catalog_date`, `unit_id`, `pace_ms`, `topology`, `facts`, `registers`, `blocks`, `gaps`, `sunspec` and `connections`, with `Topology` and `Facts` objects, a `Read` per register with words as hex strings that `Read.Raw` parses back, and a `Probe` per probe. → `internal/stream/fixture.go`
- **REQ-CP-14** The fixture has no field for the device host or port. → `internal/stream/fixture.go`
- **REQ-CP-15** Before writing, `Redact` masks every sensitive identifier: sensitive strings keep their first four bytes and decoded length with every later byte, embedded NUL and non-printable bytes included, replaced by `X`; other sensitive registers become zero; unmaskable sensitive words are dropped; block, gap and connection probes keep no words; SunSpec words overlapping a sensitive register are dropped; and the fixture records `redacted`. There is no way to disable it. → `internal/stream/fixture.go`
- **REQ-CP-16** `WriteFile` writes atomically: a temporary file in the same directory, synced, then renamed over the target; on error the temporary file is removed and an existing target is untouched. → `internal/stream/fixture.go`
- **REQ-CP-17** `ReadFile` rejects a fixture that does not record redaction with `ErrNotRedacted`. → `internal/stream/fixture.go`
- **REQ-CP-18** `WriteSummary` prints the summary on stdout, from the redacted fixture: header, topology, facts, one line per register, every probe, and answers to the open questions, with every non-printable byte shown as `?`. → `internal/stream/summary.go`
- **REQ-CP-19** (amended) The mock device `Server` (`New`, `Start`, `StartAt`, `Addr`, `Close`) listens on loopback only and answers function 03 with the words when every address in the range is assigned and exception 02 otherwise; write-only registers are never served. → `internal/mockdevice/server.go`
- **REQ-CP-20** (amended) The mock device answers function 06 as REQ-MD-01 says and any other function code but 03 with exception 01, counted and never acted on; `FunctionCounts` lets tests prove which functions were sent. → `internal/mockdevice/server.go`
- **REQ-CP-21** Each `Option` injects a test condition: `WithDelay`, `WithDropAfter`, `WithFailAddress` and `WithMaxConnections`; `Connections` counts accepted connections; and `FromFixture` serves a fixture's `WordMap`, so a fixture round-trips. → `internal/mockdevice/server.go`
- **REQ-CP-22** `Synthetic` returns the words of a made-up installation: one standalone AC 5000, master, with one pack of 5,024 Wh and no PV, made-up serials, every other readable register zero and every pack 2 and pack 3 register zero or empty. → `internal/mockdevice/synthetic.go`
- **REQ-CP-23** The mock device has runtime controls, all under its mutex: `SetWords` merges new words, `SetDelay` changes the response delay, `DropNext` closes the connection that sends the next request, and `SetRefuse` closes every newly accepted connection at once. → `internal/mockdevice/server.go`
- **REQ-CP-24** `capture` logs `capture starting` with the redacted config, the version, the pace and whether connections are probed. → `internal/cmd/capture.go`

## PL — Polling

- **REQ-PL-01** `PollPlan` gives every block of `Blocks` a tier (fast if it holds any live register; identity if every register is `phase_type`, `serial_number` or `firmware_version`; slow otherwise): 28 blocks, none covering 40608. → `internal/stream/plan.go`
- **REQ-PL-02** One goroutine owns one device connection and never holds two: the session's deferred `Close` closes a connection before the next dial. → `internal/poller/schedule.go`
- **REQ-PL-03** After each connect the identity, fast and slow passes are queued in that order, and the fast and slow tickers are created per connection. → `internal/poller/schedule.go`
- **REQ-PL-04** Pending work is taken one request at a time in control, identity, fast, slow order, so a control operation or a fast pass pre-empts a slow pass at the next block boundary. → `internal/poller/schedule.go`
- **REQ-PL-05** `POLL_PACE` is the minimum gap between the end of one response and the next request, across tiers, including the first request after a reconnect. → `internal/poller/schedule.go`
- **REQ-PL-06** A tick that arrives while its tier has blocks pending is an overrun, counted and dropped; while disconnected there are no tickers, so nothing is queued or counted. → `internal/poller/schedule.go`
- **REQ-PL-07** A Modbus exception keeps the connection and the block's values, sets the block's error, adds to the tier's exception count and leaves the pass complete; a failed identity block joins a retry list that each fast tick that starts a pass re-queues when no identity pass is pending (an overrun tick does not). → `internal/poller/schedule.go`
- **REQ-PL-08** A lost connection (a timeout, transport or protocol error, or an undecodable response) sets the block's error, abandons the pass (partial for every tier in progress) and clears every queue and the identity retry list; a context that ended is not a failure and counts nothing. → `internal/poller/schedule.go`
- **REQ-PL-09** Before each dial the poller waits 0, 1, 2, 4, 8, 16 s, then 30 s, by dials since the last reset, without jitter; every dial adds to the count and it resets only once a connection has completed its full first sweep, an identity, a fast and a slow pass (each complete when its queue drains, exceptions included), so a connection always lost before that is redialled on the growing schedule. → `internal/poller/schedule.go`
- **REQ-PL-10** Slow successful reads (1 s or more) and failures are counted in 60 buckets by the UTC minute past the hour of the request start, for the whole run; exceptions and dial failures are not bucketed. → `internal/poller/observe.go`
- **REQ-PL-11** The poller logs by state transition (`connected`, `connection lost`, `dial failed` with a Warn reminder every 5 minutes, `slow read`, `block exception`, `block recovered`, the first `tier overrun` per tier, `odd value`) and an `hourly summary` of the hour's changes every hour from its start. → `internal/poller/observe.go`
- **REQ-PL-12** `Snapshot` loads an atomic pointer and never returns nil; a snapshot is published at construction and after every read, write and link change, and carries the raw table's device ID and the reconcile status. → `internal/poller/poller.go`
- **REQ-PL-13** The poller imports neither the Modbus client nor the control package; it sees `Conn`, `DialFunc`, `RegisterWriter` and `Controller` and recognises an exception through `stream.ExceptionCode`. → `internal/poller/poller.go`
- **REQ-PL-14** After the context and exception checks, a lost connection is counted as a timeout when it wraps `os.ErrDeadlineExceeded` and as a transport error otherwise, and recorded as the last error. → `internal/poller/observe.go`
- **REQ-PL-15** `poller.New` refuses a pace for which `Pace` × the number of fast blocks exceeds `FastInterval`, with an error naming `POLL_PACE`, `POLL_FAST_INTERVAL` and the shortest workable fast interval, so `serve` fails with `serve: poller: …` before it binds or dials. → `internal/poller/poller.go`
- **REQ-PL-16** With control on, a control cycle reads `45649x2` before any write, updating the two raw rows; it runs at every session start (before identity), when the control timer fires and on `Changed`; when idle with nothing owed no control request is sent; with control off the poller never reads `45649x2` on its own. → `internal/poller/control.go`
- **REQ-PL-17** A take writes the target when it differs and writes the control point 1 only after a read in the cycle shows the target register equal to the window's target, waiting when the target write is held back or failed; a hold rewrites the target only when it differs; a release writes the control point 0 and nothing else; every target or control point write is followed at once by a verify read of `45649x2`, and a heartbeat is not. → `internal/poller/control.go`
- **REQ-PL-18** The heartbeat (40608 = 1) is written only while holding, only when the last read in the same cycle shows control point 1 and the wanted target, and at most once per `Heartbeat` (default 20 s), on a timer independent of the poll intervals. → `internal/poller/control.go`
- **REQ-PL-19** The first cycle of the process releases any non-zero control point before any heartbeat; after a reconnect the first cycle reads, resumes with a heartbeat only if the registers match what the plan wants now, and otherwise releases before any heartbeat. → `internal/poller/control.go`
- **REQ-PL-24** With control on, a connection that does not implement `RegisterWriter` leaves control `off` with an Error log; reads continue. → `internal/poller/control.go`
- **REQ-PL-25** Immediately before sending any queued write (target, control point or heartbeat) the poller evaluates `Want(now)`; if the window or target differs from the one the write was queued for, or the window has ended, it drops the control queue and queues a read; the shutdown release is exempt. → `internal/poller/control.go`
- **REQ-PL-26** With control on, the control wake is at most 5 minutes away; a wake sends a request only when the wanted hold, window or target differs from the last decision, or a heartbeat, retry or held-back write is due. → `internal/poller/control.go`
- **REQ-PL-27** Every release records its `telemetry.ReleaseReason` and time in `Snapshot.Control` and logs `control release` with the same value as `reason`; a release in the first cycle of the process is `start_up` and one in the first cycle after a reconnect is `stale_override`. → `internal/poller/control.go`

## TM — Telemetry

- **REQ-TM-01** The raw view has one row per polled register in address order, with its register, tier, masked value, last successful read time and last block error. → `internal/telemetry/raw.go`
- **REQ-TM-02** The typed core is built table-driven from 55 confirmed source registers: a field is nil when never read or not finite, strings hold the sanitised `Value.String()`, and powers keep the device's sign. → `internal/telemetry/reading.go`
- **REQ-TM-03** The raw-only registers (bypass, per-phase and PV powers, limits, ratings, time zone, election priority, control read-backs, pack 2 and pack 3, sensitive registers) are never typed. → `internal/telemetry/reading.go`
- **REQ-TM-04** A failed read sets the block's error and keeps its values and read time; values carry over across connections and are never zeroed. → `internal/telemetry/raw.go`
- **REQ-TM-05** `Ready` is true only when identity has been read since process start and the fast tier last completed within 3 × its interval, with the reasons `identity not read`, `fast tier never completed` and `fast tier stale <age>`. → `internal/telemetry/snapshot.go`
- **REQ-TM-06** `Stale` is true when a row's age is strictly greater than 3 × its tier's interval; a never-read row and an identity row are never stale. → `internal/telemetry/snapshot.go`
- **REQ-TM-07** Oddities (non-finite float, SoC outside 0–100, unknown grid status, frequency outside 45–65 Hz, an energy counter decrease within the process) are kept once per register and kind, at most 32, evicting the least recently seen. → `internal/telemetry/oddity.go`
- **REQ-TM-08** The telemetry package is pure, with no I/O or goroutines, and imports no internal package but `stream`. → `internal/telemetry/doc.go`
- **REQ-TM-09** `SourcesOf` maps a typed field to the registers it is built from, from the typed core's one source table, and `Snapshot.SourceRows` returns those rows; `Link.Reconnects` and `Snapshot.Readiness` (`ready` or `not ready: <reason>`) are the only places those derived facts are computed. → `internal/telemetry/snapshot.go`
- **REQ-TM-10** `Table.Update` sets the device ID, the first 12 hex characters of `sha256` of the decoded serial text, when it stores `serial_number`, then masks the value as before; `Snapshot.DeviceID` carries it, `""` until read or when the serial is empty, and it is the only form of the serial a snapshot holds besides the masked raw row. → `internal/telemetry/raw.go`
- **REQ-TM-11** `Snapshot.Control` carries the reconcile status (state, reason, since, read-back, wanted hold and target, heartbeat, write counts, last error, last release reason and time), zero when control is off; it is not part of the typed core. → `internal/telemetry/snapshot.go`
- **REQ-TM-12** `ReleaseReason` and `ReleaseReasons` are the one definition of the release reasons: `window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`, `target_not_held`, `shutdown`. → `internal/telemetry/snapshot.go`

## HS — HTTP status surface

- **REQ-HS-01** `NewServer(log, src, opts)` returns one `http.Handler` serving the route table, reading one snapshot per request from a `SnapshotSource`. → `internal/server/server.go`
- **REQ-HS-02** `GET /` renders the status page with `html/template`, no JavaScript and a meta refresh at the fast interval: readiness, mode, version (`—` when empty), uptime, link, tiers, minute buckets, typed core, oddities and the raw table, with `—` for a value never read; each typed row shows its source register's age and stale mark, and a `link down since …; values are last-good` banner tops the typed section while the link is not connected. → `internal/server/page.go`
- **REQ-HS-03** `GET /healthz` answers 200 `ok`. → `internal/server/handlers.go`
- **REQ-HS-04** `GET /readyz` answers 200 `ready`, or 503 `not ready: <reason>`, as `text/plain; charset=utf-8`. → `internal/server/handlers.go`
- **REQ-HS-05** Every response, 404 and 405 included, sets `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'`, `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`. → `internal/server/middleware.go`
- **REQ-HS-06** Device text reaches the page only as escaped template text, never as trusted HTML. → `internal/server/status.html.tmpl`
- **REQ-HS-07** All routes are registered in one route table, `addRoutes`. → `internal/server/routes.go`
- **REQ-HS-08** An unknown path gets 404 and a wrong method 405; every GET route also answers HEAD. → `internal/server/routes.go`
- **REQ-HS-09** The status page has an MQTT section (state, including `waiting for device identity`, device ID, last publish, publish failures, last error and its time), shown as off when the server has no MQTT status function; the typed section labels `system_consumption_power` and `energy_home_consumption` as "AC output"; `/readyz` ignores MQTT. → `internal/server/page.go`

## LC — `serve` lifecycle

- **REQ-LC-01** `serve` polls the real device only when `MODE=live` and `--live` are both given; either alone is refused before any listener is bound or any connection dialled. → `internal/cmd/serve.go`
- **REQ-LC-02** `serve` loads config, applies the guard, logs the redacted config and the version (and `mqtt off` in live mode without a broker URL), starts the mock in mock mode, builds the poller, binds `HTTP_ADDR` synchronously (a bind error exits 1 before any dial), calls `OnServe` with the bound address, starts the poller, then, unless MQTT is off, starts a goroutine that waits for the device ID and connects to the broker under `context.WithoutCancel` (live) or uses the discarding or hooked publisher (mock) and runs the republish pass and the loop; a failed first dial is not fatal, and a broker that is down never stops start-up. → `internal/cmd/serve.go`
- **REQ-LC-03** Once serving, every exit takes one teardown path (exits before serving close only what was started): the MQTT goroutine is stopped and awaited; connection-up hooks are stopped, cancelled and drained; device `offline` and bridge `offline` are published and the client disconnected, each within 5 s of a context derived with `context.WithoutCancel`; then the poller is stopped and awaited, HTTP is shut down within 5 s, and the mock is closed; a signal exits 0. → `internal/cmd/serve.go`
- **REQ-LC-04** The dial adapter returns a literal nil `Conn` on error, never a typed-nil client. → `internal/cmd/serve.go`
- **REQ-LC-05** The device address is never logged, rendered or put in an error; the HTTP listen address may be logged. → `internal/cmd/serve.go`
- **REQ-LC-06** MQTT is on in live mode only when `MQTT_BROKER_URL` is set, and `mqtt off` is logged otherwise; mock mode never builds a broker client. → `internal/cmd/mqtt.go`

## DP — Deployment

- **REQ-DP-01** The image is two-stage, `golang:1.27` to `gcr.io/distroless/static:nonroot`, both pinned by multi-platform index digest with no `# syntax=` line: the build stage runs on `$BUILDPLATFORM` and cross-compiles a static `CGO_ENABLED=0`, `-trimpath`, `-s -w` binary for `$TARGETOS`/`$TARGETARCH`, stamped from the `VERSION` build argument (default `dev`); no `MODE` set (so `mock`), `EXPOSE 8080`, `USER 65532:65532`, `ENTRYPOINT ["/ecoflow-stream-manager"]`, `CMD ["serve"]`. → `Dockerfile`
- **REQ-DP-02** The build context is an allowlist holding only `go.mod`, `go.sum`, `cmd/` and `internal/`, with `.env` and `.env.*` excluded everywhere; `.env` never enters the context, a cache or an image. → `.dockerignore`
- **REQ-DP-03** `make image` builds the image for the local platform, tagged `ecoflow-stream-manager:$(VERSION)` (default `dev`), and never pushes. → `Makefile`
- **REQ-DP-04** The pull-request `image` job builds the image with Buildx for `linux/amd64` and `linux/arm64` without QEMU, `push: false`, reading but never writing the GHA layer cache, with `contents: read` only and its actions pinned by commit SHA. → `.github/workflows/ci.yml`
- **REQ-DP-05** The release `image` job runs after release-please only when it created a release (or on a `tag` dispatch) and is the only job granted `packages: write` (alongside `contents: read`); it checks out `refs/tags/<tag>`, builds `linux/amd64` and `linux/arm64` without QEMU with `VERSION=<tag>` and the `org.opencontainers.image.source` label, pushes `ghcr.io/gsdevme/ecoflow-stream-manager:<tag>`, and pushes `:latest` if and only if the GitHub API reports that tag as the newest release, failing if it cannot tell. → `.github/workflows/release.yml`
- **REQ-DP-06** A manual dispatch with the `tag` input rebuilds and pushes the image for that existing tag, after checking the whole value is exactly `vX.Y.Z`; it moves `latest` only under the newest-release rule (REQ-DP-05), and a release created by the same run takes precedence. → `.github/workflows/release.yml`
- **REQ-DP-07** Deployment manifests are not carried in this repository and no tracked file names the device address; the intended deployment shape is documented with placeholders only. → `docs/specs/06-container.md`

## MQ — MQTT

- **REQ-MQ-01** The broker client uses `autopaho` (MQTT 5) with a 20 s keepalive, clean start, session expiry 0 and a Last Will of `offline`, QoS 1, retained, on the bridge availability topic, with no Will delay. → `internal/mqtt/client.go`
- **REQ-MQ-02** `Connect` starts the connection manager under `context.WithoutCancel` of its context and returns without waiting for the broker; only `Disconnect` ends the manager; `autopaho` reconnects by itself, `OnConnectionDown` always returns true, and `Connected` reports the connection from the up and down callbacks, and false once `Disconnect` has told the manager to stop. → `internal/mqtt/client.go`
- **REQ-MQ-03** `OnConnectionUp` runs the hook in a tracked goroutine under a cancellable hook context, only while the client is not closing; `StopHooks` stops new hooks, cancels and drains running ones within its context, and `Disconnect` calls it before ending the manager with a normal DISCONNECT. → `internal/mqtt/client.go`
- **REQ-MQ-04** The client publishes at QoS 1 and subscribes to nothing. → `internal/mqtt/client.go`
- **REQ-MQ-05** Errors the client returns or logs never contain the broker's host, `host:port`, resolved or local address, URL path or query, or a certificate's or CA's names: the URL `autopaho` prints becomes `<scheme>://REDACTED`, DNS and certificate-verification errors are reduced to fixed reasons, a `*net.OpError` to its operation and cause, and the host and `host:port` are replaced with `REDACTED`, with the original error kept in the chain. → `internal/mqtt/client.go`
- **REQ-MQ-06** `Publisher` is the only seam between the service and a transport; `Discard` logs each message at Debug and drops it; `Recording` keeps every message in order with a copy of its payload. → `internal/publisher/publisher.go`
- **REQ-MQ-07** The service serialises every publishing method with a one-slot channel semaphore acquired under the caller's context, so no call blocks past its context behind another. → `internal/publisher/service.go`
- **REQ-MQ-08** The republish pass publishes, in order, every discovery config, bridge `online`, device availability and the state document for the current snapshot, retained, regardless of what was published before; it publishes nothing without a snapshot, checks its context before each message and stops when the context has ended; a failing publish is counted and logged as in REQ-MQ-11 and does not stop the rest. → `internal/publisher/service.go`
- **REQ-MQ-09** The loop ticks once per `POLL_FAST_INTERVAL`; a tick does nothing while the broker is disconnected; otherwise, in republish order, it publishes every discovery config when they were never all published or the firmware differs from the one they were published with, bridge `online` when its last attempt failed or none was made, device availability when unknown or changed, and the state document when its bytes differ from the last published; a failed publish forgets the remembered value, so the next tick publishes it again. → `internal/publisher/service.go`
- **REQ-MQ-10** `AwaitDeviceID` returns the snapshot's device ID once non-empty, checking at once and then every interval, or `ErrNoSerial` once the identity has been read with an empty ID; the service keeps the ID it was built with for the process, and a snapshot with a different ID is logged at Error once while its readings keep being published under the first ID. → `internal/publisher/service.go`
- **REQ-MQ-11** Each publish is bounded by a 5 s timeout; only publish errors are counted, they are logged by transition (first failure, recovery), and they never affect `/readyz` or the poller; a payload build failure is logged at Error as `mqtt build failed`, not counted, and skips that step. → `internal/publisher/service.go`
- **REQ-MQ-12** `Offline` publishes device `offline`, then bridge `offline`, and also clears an owed bridge `online` and the remembered availability. → `internal/publisher/service.go`
- **REQ-MQ-13** `Status` reports the mode (`mock` or `broker`), the broker connection (always true without a `Connected` function, as in mock mode), the device ID, the last successful publish, the failure count and the last error with its time, under its own mutex so it never waits on a publish. → `internal/publisher/service.go`
- **REQ-MQ-14** The real-broker tests (`TestBroker*`) skip unless `MQTT_TEST_BROKER_URL` is set and fail unless its host is loopback; CI's `mqtt` job (REQ-SC-10) runs them against `eclipse-mosquitto` pinned by digest, started with `docker run`, published on `127.0.0.1` only with the image's no-authentication config, once an MQTT CONNECT through that port is answered with an accepting CONNACK. → `internal/mqtt/integration_test.go`
- **REQ-MQ-15** serve's MQTT bridge builds no service and publishes nothing until `AwaitDeviceID` returns an ID; `ErrNoSerial` logs `mqtt off: device reported no serial number` at Warn and leaves MQTT off for the run; a broker client that cannot be built or started is logged at Warn (`mqtt client failed`) and leaves the bridge idle; the status page state is `waiting for device identity`, `off: device reported no serial number`, `mock (discarding)`, `connected` or `disconnected`. → `internal/cmd/mqtt.go`
- **REQ-MQ-16** `New` refuses a broker URL that does not parse or carries credentials with fixed errors that never quote it, and gives a URL without a port its scheme's default (1883 `mqtt`/`tcp`, 8883 `mqtts`/`ssl`/`tls`, 80 `ws`, 443 `wss`); the client logs `mqtt connected` at Info, `mqtt connection lost` at Warn, and `mqtt connection attempt failed` at Warn on the first failure of an outage and every 5 minutes after, Debug between. → `internal/mqtt/client.go`

## HA — Home Assistant payloads

- **REQ-HA-01** The entity table has one row per typed field except the manufacturer, plus `device_connected` and `last_update`: 38 rows, 14 enabled by default, unique keys, and every register of `telemetry.Sources` feeding exactly one row except `manufacturer`. → `internal/homeassistant/entities.go`
- **REQ-HA-02** Topics are `<MQTT_TOPIC_PREFIX>/<id>/state`, `/availability`, `/device` and `<HA_DISCOVERY_PREFIX>/<component>/<id>_<key>/config`, where `<id>` is the snapshot's device ID. → `internal/homeassistant/topics.go`
- **REQ-HA-03** Each discovery config carries `~`, `name`, `unique_id` `<id>_<key>`, `object_id` `<HA_OBJECT_ID_PREFIX>_<key>`, `default_entity_id` `<component>.<object_id>`, `state_topic` `~/state`, a `value_template` reading `value_json.<key>`, the row's non-empty `device_class`, `state_class`, `unit_of_measurement` and `entity_category`, `suggested_display_precision` when set, `enabled_by_default: false` for a disabled row, and one shared device block (identifiers `[<id>]`, manufacturer `EcoFlow`, model `STREAM AC 5000`, name `EcoFlow STREAM`, and `sw_version` from the firmware when known). → `internal/homeassistant/discovery.go`
- **REQ-HA-04** Reading entities list the bridge and device availability topics in full with `availability_mode: all`; bridge-health entities use only the bridge topic. → `internal/homeassistant/discovery.go`
- **REQ-HA-05** Binary sensors render `ON`, `OFF`, or `None` for a null value, with `payload_on: ON` and `payload_off: OFF`. → `internal/homeassistant/discovery.go`
- **REQ-HA-06** The state document holds every entity key, sorted; a reading value is `null` when never read, not finite or stale at `now` (any source row stale, including a code list's count rows), and never a substituted zero; fault and error codes are `null` while their count is unread and no code is set, else `none` or the codes joined with `, `; bridge-health values are never nulled for staleness and `last_update` is `null` only before the first fast pass; floats are the shortest float32 form, times RFC 3339 UTC, and powers keep the device's sign. → `internal/homeassistant/state.go`
- **REQ-HA-07** Device availability is `online` exactly when `Snapshot.Ready(now)` is true. → `internal/homeassistant/state.go`
- **REQ-HA-08** The six lifetime energy counters are `device_class: energy`, `state_class: total_increasing`, `kWh`, with no `last_reset`. → `internal/homeassistant/entities.go`
- **REQ-HA-09** No topic, payload or unique ID contains the serial number, full or masked; the device ID is the only identifier. → `internal/homeassistant/discovery.go`
- **REQ-HA-10** The package is pure: no I/O, no clock, no goroutines, and imports no internal package but `telemetry` and `stream`. → `internal/homeassistant/doc.go`

## CT — Control

- **REQ-CT-01** A plan command is at most 16384 bytes and is decoded with `encoding/json/v2` rejecting unknown members, case-mismatched names, duplicate names, invalid UTF-8 and trailing data: a JSON object with only `windows`, each window with only `mode`, `power`, `from` and `until`. → `internal/control/plan.go`
- **REQ-CT-02** `mode` is `charge` or `discharge`; `power` is a whole number of watts, not negative, at most `CONTROL_MAX_CHARGE_POWER` or `CONTROL_MAX_DISCHARGE_POWER` for its mode as sent, then rounded towards zero to a multiple of 50; 0 is allowed. → `internal/control/plan.go`
- **REQ-CT-03** `until` is required and `from` optional, both RFC 3339 with an offset, normalised to UTC and truncated to the whole second before any other rule, `from` before `until`; windows that have ended or end within 60 s are dropped, not rejected, and if none remain the result is the empty plan; of the rest, a missing or past `from` is now, `until` is at most 48 h ahead, each lasts at least 60 s from `max(from, now)`, at most 48 windows are sent, and windows are sorted and may touch but not overlap. → `internal/control/plan.go`
- **REQ-CT-04** A command is accepted or rejected whole with the first failing rule's fixed reason (at most 200 characters); an accepted plan replaces the current one, `{"windows":[]}` cancels it, a rejection keeps it and is recorded with its time, and an identical plan keeps the current revision and window IDs, a current window in its last 60 s counting as identical when the command re-sent it; a changed plan that re-sent such a window unchanged carries it into the new revision, unless a new window overlaps it, so it runs to its end. → `internal/control/store.go`
- **REQ-CT-05** Recovery decodes a retained plan document with the same options except that unknown top-level members are ignored, then applies the command rules (ended windows dropped, `from` clamped); a failing recovered plan is discarded whole and recorded as a rejection. → `internal/control/plan.go`
- **REQ-CT-06** Recovery happens once per process and closes on a retained plan, an accepted command, or the bridge's `CloseRecovery` 5 s after the first fully granted subscribe; a refused subscribe makes it `unavailable` until a later grant; while not closed, `Want` holds nothing and no plan document is available. → `internal/control/store.go`
- **REQ-CT-07** `Want(now)` is a pure function of the plan and now: hold exactly when a window contains now, target +power for charge and −power for discharge, the window's ID (0 for none), its end and the next boundary. → `internal/control/store.go`
- **REQ-CT-08** The store swaps an immutable plan atomically, signals `Changed` through a 1-buffered channel without blocking, and every method that reads or changes plan state takes now; the package has no I/O, no goroutines and imports no internal package. → `internal/control/doc.go`
- **REQ-CT-09** The plan document carries `revision`, `accepted_at`, `source`, the windows not yet ended, `active`, `rejected` and `control` (state and since) in a fixed field order, so equal views encode to equal bytes. → `internal/control/document.go`
- **REQ-CT-10** The plan document's `control` block carries `last_release_reason` and `last_release_at`, both `null` until the first release in this process; they are never read back by recovery. → `internal/control/document.go`

## MD — Mock device

- **REQ-MD-01** The mock answers function 06 only where `stream.ControlWritable` is true, echoing the request; elsewhere exception 02; a control point outside 0–4 or a heartbeat other than 1 gets exception 03; a refused 06 carries function code 0x86 and a refused 03 keeps 0x83; function 16 and other codes get exception 01 with their own code and the exception bit; `FunctionCounts` counts every request. → `internal/mockdevice/sim.go`, `internal/mockdevice/server.go`
- **REQ-MD-02** The override is active exactly when the control point is 1 and the last heartbeat is within the watchdog (default 60 s); a timeout clears no register, and a later heartbeat revives the override. → `internal/mockdevice/sim.go`
- **REQ-MD-03** While active, `battery_power` ramps linearly over the ramp time (default 6 s) to the target, and back to the baseline word when inactive; `grid_power` follows by the same delta and `inverter_active_power` by its negative; nothing else changes. → `internal/mockdevice/sim.go`
- **REQ-MD-04** The simulator has no goroutines and reads time from its clock (`WithClock`, default `time.Now`); `Sim` can be driven without sockets. → `internal/mockdevice/sim.go`
- **REQ-MD-05** With no write, the mock serves exactly the words it was given, as before. → `internal/mockdevice/server.go`
- **REQ-MD-06** `Control` reports the simulated control point, target, last heartbeat and whether the override is active. → `internal/mockdevice/server.go`
- **REQ-MD-07** `WithExclusiveClient` answers only the newest open connection; requests on others are never answered. → `internal/mockdevice/server.go`
- **REQ-MD-08** `StartAt` refuses any address that is not a literal loopback IP or `localhost`, and closes and refuses a listener whose bound address is not loopback. → `internal/mockdevice/server.go`
- **REQ-MD-09** `mock-device` serves the synthetic installation on `--listen` (default `127.0.0.1:5020`), with `--exclusive` for exclusive mode, ignores `MODE` and the environment, and runs until interrupted. → `internal/cmd/mockdevice.go`
