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

## SC — Scaffolding

- **REQ-SC-01** The module is `github.com/gsdevme/ecoflow-stream-manager` at `go 1.27.0` with no `toolchain` line, and its only direct dependencies are `github.com/spf13/cobra` and `github.com/joho/godotenv`. → `go.mod`
- **REQ-SC-02** `make build` compiles `./cmd` to `bin/ecoflow-stream-manager`. → `Makefile`
- **REQ-SC-03** `make vet` runs `go vet ./...`. → `Makefile`
- **REQ-SC-04** `make test` runs the tests of every package except `./e2e/...`. → `Makefile`
- **REQ-SC-05** `make test-e2e` runs `go test ./e2e/...`. → `Makefile`
- **REQ-SC-06** `make lint` runs `bin/golangci-lint`, installing the pinned v2 release into `./bin` on first use. → `Makefile`
- **REQ-SC-07** `make fmt-check` fails, listing the files, if `gofmt -l .` prints anything. → `Makefile`
- **REQ-SC-08** golangci-lint uses config version 2, Go 1.27, the `standard` linter set and the gofmt formatter. → `.golangci.yml`
- **REQ-SC-09** CI runs on every pull request to `master`, cancels a superseded run on the same ref, grants only `contents: read`, and calls the reusable checks workflow. → `.github/workflows/ci.yml`
- **REQ-SC-10** The reusable checks workflow has top-level `permissions: {}`, sets `MODE=mock` in every job, takes the Go version from `go.mod`, pins every action to a full commit SHA, checks out without persisted credentials, caps every job at 10 minutes, and runs a `fmt-check vet lint` job and separate `test`, `test-e2e` and `build` jobs. → `.github/workflows/checks.yml`
- **REQ-SC-11** `main` loads `.env` with godotenv (a missing file is not an error), cancels its context on SIGINT or SIGTERM, calls `cmd.Run`, and on error prints `error: <message>` to stderr and exits 1. → `cmd/main.go`
- **REQ-SC-12** A malformed `.env` is reported as `.env: parse failed (contents withheld)`, never with the file's contents. → `cmd/main.go`
- **REQ-SC-13** Nothing below `main` reads the process arguments, environment, standard streams or `.env`: `Run` and `RunWith` take args, a getenv function and stdout/stderr writers, and `Hooks` (`MockWords`, `MockOptions`, `OnMock`) lets tests replace the mock device's words and options. → `internal/cmd/root.go`
- **REQ-SC-14** Run bare, the root command prints its help listing `capture`; an unknown positional argument is an error; cobra prints no usage or error itself. → `internal/cmd/root.go`
- **REQ-SC-15** Every push to `master` re-runs the reusable checks workflow and, only if it passes, runs release-please (pinned by commit SHA, `contents: write` and `pull-requests: write` on that job alone) to maintain the Release PR and cut the tag and GitHub Release; runs on the same ref queue and are never cancelled, and nothing is built or published. → `.github/workflows/release.yml`
- **REQ-SC-16** release-please uses the `go` release type for the repository root, makes `0.1.0` the first release, bumps the minor version for breaking changes while below `1.0.0`, and titles its Release PR `build: release <version>`. → `release-please-config.json`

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
- **REQ-CF-10** `.env.dist` lists every variable with its default and ships `MODE=mock` and an empty `DEVICE_HOST`. → `.env.dist`

## MB — Modbus client

- **REQ-MB-01** The `Client`, from `Dial` or `NewClient`, sends Modbus function 03 only: one function builds every request frame with the fixed `FuncReadHolding` code, and no write function exists. → `internal/modbus/client.go`
- **REQ-MB-02** `ReadHolding` rejects a count of 0, above `MaxReadCount` (125), or one that runs past register 65535 with `ErrCount`, before sending anything. → `internal/modbus/client.go`
- **REQ-MB-03** Requests use MBAP framing with an incrementing transaction ID and the configured unit ID, and the address goes on the wire as given. → `internal/modbus/client.go`
- **REQ-MB-04** A Modbus exception response is returned as `*ExceptionError{Function, Code}`, matchable with `errors.As`, naming codes 1–4, exposing `ExceptionCode()`, and leaving the client usable. → `internal/modbus/errors.go`
- **REQ-MB-05** A response whose transaction ID, protocol ID, MBAP length, unit ID, function code or byte count does not match the request is an error wrapping `ErrProtocol`. → `internal/modbus/client.go`
- **REQ-MB-06** After a transport or protocol error, or cancellation mid-request, the client is unusable and every later call fails; there is no automatic retry or reconnect. → `internal/modbus/client.go`
- **REQ-MB-07** Calls are serialised with a channel semaphore so one request is in flight at a time and a queued call stays cancellable. → `internal/modbus/client.go`
- **REQ-MB-08** Each call is bounded by the earlier of its context deadline and the client timeout, and cancelling the context unblocks it; `Dial` is bounded by the timeout and its context. → `internal/modbus/client.go`
- **REQ-MB-09** Errors from `Dial`, reads, writes and `Close` never contain the device address: network errors are reduced to their operation and cause and the host is replaced with `REDACTED`. → `internal/modbus/client.go`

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
- **REQ-CP-19** The mock device `Server` (`New`, `Start`, `Addr`, `Close`) listens on 127.0.0.1 only and answers function 03 with the words when every address in the range is assigned and exception 02 otherwise; write-only registers are never served. → `internal/mockdevice/server.go`
- **REQ-CP-20** The mock device answers any other function code with exception 01 and counts it, never acting on it, and `FunctionCounts` reports the counts so tests can prove only function 03 was sent. → `internal/mockdevice/server.go`
- **REQ-CP-21** Each `Option` injects a test condition: `WithDelay`, `WithDropAfter`, `WithFailAddress` and `WithMaxConnections`; `Connections` counts accepted connections; and `FromFixture` serves a fixture's `WordMap`, so a fixture round-trips. → `internal/mockdevice/server.go`
- **REQ-CP-22** `Synthetic` returns the words of a made-up installation: one standalone AC 5000, master, with one pack of 5,024 Wh and no PV, made-up serials, every other readable register zero and every pack 2 and pack 3 register zero or empty. → `internal/mockdevice/synthetic.go`
