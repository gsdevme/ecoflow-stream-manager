# Scaffolding and Stream AC 5000 Register Map Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver the project skeleton (`go.mod`, Makefile, CI), the documented 94-register Stream AC 5000 map as a typed Go table, and a read-only `capture` command the owner runs to confirm the map against the real device.

**Architecture:** One cobra binary. `internal/modbus` is a stdlib Modbus TCP client that implements function 03 only. `internal/stream` owns the register table, decode, the capture procedure and the fixture format. `internal/mockdevice` is a loopback Modbus TCP server used by tests, e2e and `MODE=mock`. `internal/cmd` wires them; `cmd/main.go` only loads `.env` and calls it.

**Tech Stack:** Go 1.27, stdlib (`net`, `encoding/binary`, `log/slog`, `iter`, `testing/synctest`), `github.com/spf13/cobra`, `github.com/joho/godotenv`, golangci-lint v2, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-05-scaffolding-and-register-map-design.md` — read it before any task. Its "Register map" section is the source for every register's address, type, access and unit.

## Global Constraints

- Module `github.com/gsdevme/ecoflow-stream-manager`, `go 1.27.0`, no `toolchain` line.
- Only two dependencies: `github.com/spf13/cobra`, `github.com/joho/godotenv`. `go get` prompts the owner by design; do not work around it.
- No code path may send a Modbus function other than 03. No write helper, not even unexported.
- No test, Makefile target or CI step reads `.env`, sets `MODE=live`, passes `--live`, or opens a socket to anything but loopback. Agents never run the binary with `--live`.
- Never read `.env`. Never put a device host, serial number or system group ID in a tracked file.
- Tests: stdlib `testing`, hand-written fakes, `testing/synctest` for time, `t.Context()`. No testify, no godog.
- Doc blocks on every file (package comment), exported type and function; no narrating inline comments.
- `cmd/main.go` stays thin; logic lives in `internal/*`.
- Load the `go-1.27` and `effective-go` skills before writing or reviewing Go.
- Log with `log/slog` to stderr; the device host is always logged as `REDACTED`.
- Run `git` from the repo root without `-C`. Conventional Commits, one atomic commit per task, no `chore` type. Commits prompt the owner by design.
- Every task ends with `make vet test lint` and `gofmt -l .` clean (from Task 1 onward).

## Review Focus

Failure modes the spec implies but does not spell out; each has a test in the task named.

1. The device closes the connection or sends a short frame mid-response → `ReadHolding` returns an error promptly, never hangs or panics (Task 3).
2. One register times out or the device stops answering part-way → the capture records the error for that register, reconnects once, continues, and still writes a fixture; if every read fails the command exits non-zero and says so (Task 7, Task 8).
3. Ctrl-C during a capture → exits promptly, non-zero, and leaves no fixture or temp file at `--out` (Task 8).
4. `--out` points at a missing directory or an unwritable path → a clear error before any register is read; an existing file is replaced only by a complete fixture (Task 5, Task 8).
5. A register holds NaN/Inf, or a string register holds non-printable bytes → decode succeeds, the fixture stays valid JSON, and the stdout summary prints a sanitised value (Task 4, Task 7).

---

## File Structure

```
go.mod, go.sum
Makefile, .golangci.yml, .env.dist, README.md
.github/workflows/checks.yml, ci.yml
cmd/main.go                          load .env, signals, call cmd.Run, exit code
internal/cmd/root.go                 Run, root command, logger
internal/cmd/capture.go              capture subcommand, mode guard, wiring
internal/config/config.go            Load, Config, Mode, LogValue
internal/modbus/client.go            Client, Dial, NewClient, ReadHolding
internal/modbus/errors.go            ExceptionError, sentinel errors
internal/stream/register.go          Register, Type, Access, Status, Group
internal/stream/table.go             address constants and the 94-entry table
internal/stream/decode.go            Value, Decode, Encode, FirmwareVersion
internal/stream/fixture.go           Fixture types, Redact, WriteFile, ReadFile
internal/stream/capture.go           Reader, Capture, Blocks, GapReads
internal/stream/summary.go           WriteSummary
internal/mockdevice/server.go        Server, options, function counting
internal/mockdevice/synthetic.go     Synthetic register values
e2e/capture_test.go                  end-to-end tests through cmd.Run
docs/specs/00-overview.md, 01-register-map.md, 02-capture.md, REQUIREMENTS.md
```

---

### Task 1: Project skeleton, Makefile and CI

**Files:**
- Create: `go.mod`, `cmd/main.go`, `internal/cmd/root.go`, `internal/cmd/root_test.go`, `e2e/help_test.go`, `Makefile`, `.golangci.yml`, `.env.dist`, `README.md`, `.github/workflows/checks.yml`, `.github/workflows/ci.yml`

**Interfaces:**
- Produces: `cmd.Run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error` — the only entry point; `main` and every e2e test call it. It builds a fresh cobra root per call (no package-level command state), sets `SilenceUsage` and `SilenceErrors`, and routes all output to the given writers.

- [ ] **Step 1: `go mod init github.com/gsdevme/ecoflow-stream-manager`; set `go 1.27.0`; `go get github.com/spf13/cobra github.com/joho/godotenv`** (prompts the owner).

- [ ] **Step 2: Write the failing tests**

`internal/cmd/root_test.go`:

```go
func TestRunHelpListsRootCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"--help"}, func(string) string { return "" }, &out, &errOut)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "ecoflow-stream-manager") {
		t.Errorf("help missing binary name:\n%s", out.String())
	}
}

func TestRunUnknownCommandErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	err := cmd.Run(t.Context(), []string{"nope"}, func(string) string { return "" }, &out, &errOut)
	if err == nil {
		t.Fatal("want error for unknown command")
	}
}
```

`e2e/help_test.go`: the same help assertion through `cmd.Run`, package `e2e_test`, so `make test-e2e` has a package to run.

- [ ] **Step 3: Run `go test ./...`** — expected: FAIL, `cmd.Run` undefined.

- [ ] **Step 4: Implement `internal/cmd/root.go` and `cmd/main.go`**

`main`: `godotenv.Load()` ignoring only `fs.ErrNotExist`; `signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)`; `cmd.Run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)`; on error print `error: <err>` to stderr and exit 1. Nothing else.

- [ ] **Step 5: Write `Makefile`**

| Target | Command |
|---|---|
| `build` | `go build -o bin/ecoflow-stream-manager ./cmd` |
| `vet` | `go vet ./...` |
| `test` | `go test $(shell go list ./... \| grep -v /e2e)` |
| `test-e2e` | `go test ./e2e/...` |
| `lint` | `bin/golangci-lint run`; a file target installs `github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.2` with `GOBIN=$(CURDIR)/bin` on first use (prompts the owner) |
| `fmt-check` | `test -z "$$(gofmt -l .)"`, printing the offending files on failure |

All targets `.PHONY` except the lint binary. No target runs the built binary.

- [ ] **Step 6: Write `.golangci.yml`** — `version: "2"`, `run.go: "1.27"`, `linters.default: standard`, `formatters.enable: [gofmt]`.

- [ ] **Step 7: Write `.env.dist`** — every variable from the spec's "Modes and config" table with its default and a comment per variable, grouped (mode, device, logging); `MODE=mock`; `DEVICE_HOST=` empty with a comment that it is required for live and never committed; a comment that live also needs the `--live` flag.

- [ ] **Step 8: Write the workflows**

`checks.yml`: `on: workflow_call`, top-level `permissions: {}`. Jobs `lint` (`make fmt-check vet lint`), `test` (`make test`), `e2e` (`make test-e2e`), `build` (`make build`); each `permissions: contents: read`, `runs-on: ubuntu-latest`, `env: MODE: mock`, `actions/checkout`, `actions/setup-go` with `go-version-file: go.mod`. Comment each non-obvious key.

`ci.yml`: `on: pull_request: branches: [master]`, `permissions: {}`, `concurrency: {group: ci-${{ github.ref }}, cancel-in-progress: true}`, one job `checks` with `uses: ./.github/workflows/checks.yml` and `permissions: contents: read`.

- [ ] **Step 9: Write `README.md`** — what the project is (two sentences), the make targets, mock vs live, a placeholder line that `capture` is documented in `docs/specs/02-capture.md`.

- [ ] **Step 10: Verify** — `make build vet test test-e2e lint fmt-check`; expected: all exit 0, `gofmt -l .` prints nothing.

- [ ] **Step 11: Commit** — `build: add Go module, Makefile and CI checks`

---

### Task 2: Configuration

**Files:**
- Create: `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces:

```go
type Mode string
const (ModeMock Mode = "mock"; ModeLive Mode = "live")

type Config struct {
	Mode          Mode
	DeviceHost    string
	DevicePort    int           // default 502, 1–65535
	DeviceUnitID  uint8         // default 1
	DeviceTimeout time.Duration // default 5s, > 0
	LogLevel      slog.Level    // default info
	LogFormat     string        // "text" (default) or "json"
}

func Load(getenv func(string) string) (*Config, error)
func (c *Config) DeviceAddr() string        // net.JoinHostPort(host, port)
func (c *Config) LogValue() slog.Value      // device_host always "REDACTED"
func (c *Config) String() string            // same redaction
```

- [ ] **Step 1: Write the failing tests** (table-driven over a `map[string]string` env):

- `TestLoadDefaults`: empty env → `ModeMock`, port 502, unit 1, timeout 5s, level info, format `text`, nil error.
- `TestLoadLiveRequiresHost`: `MODE=live` alone → error mentioning `DEVICE_HOST`.
- `TestLoadMockIgnoresDevice`: `MODE=mock`, `DEVICE_PORT=notanumber` → nil error.
- `TestLoadRejectsUnknownMode`: `MODE=prod` → error mentioning `MODE`.
- `TestLoadJoinsAllErrors`: `MODE=live`, `DEVICE_PORT=0`, `DEVICE_UNIT_ID=300`, `DEVICE_TIMEOUT=-1s`, `LOG_FORMAT=xml` → one error whose text mentions all of `DEVICE_HOST`, `DEVICE_PORT`, `DEVICE_UNIT_ID`, `DEVICE_TIMEOUT`, `LOG_FORMAT`.
- `TestDeviceAddrIPv6`: host `fe80::1`, port 502 → `[fe80::1]:502`.
- `TestLoadRejectsHostWithPort`: `MODE=live`, `DEVICE_HOST=192.0.2.1:502` → error mentioning `DEVICE_PORT`.
- `TestConfigNeverLogsHost`: log the config through a `slog.NewTextHandler` into a buffer with host `192.0.2.7`; buffer contains `REDACTED` and not `192.0.2.7`; same for `fmt.Sprint(cfg)`.

- [ ] **Step 2: Run** `go test ./internal/config/` — expected: FAIL, undefined.
- [ ] **Step 3: Implement** — collect problems in a slice and return `errors.Join`.
- [ ] **Step 4: Run** `go test ./internal/config/` — expected: PASS.
- [ ] **Step 5: Wire the logger in `internal/cmd/root.go`**: `newLogger(cfg *config.Config, w io.Writer) *slog.Logger` (text or JSON handler on `w` at `cfg.LogLevel`); add `TestNewLoggerFormats` asserting JSON output parses and text output does not start with `{`.
- [ ] **Step 6: Commit** — `feat(config): load and validate environment configuration`

---

### Task 3: Modbus TCP client (function 03 only)

**Files:**
- Create: `internal/modbus/client.go`, `internal/modbus/errors.go`, `internal/modbus/client_test.go`

**Interfaces:**
- Produces:

```go
const FuncReadHolding uint8 = 0x03
const MaxReadCount uint16 = 125

var ErrCount = errors.New("modbus: count out of range")       // count 0 or > 125, or addr+count overflows
var ErrProtocol = errors.New("modbus: malformed response")    // wraps the specific mismatch

type ExceptionError struct{ Function, Code uint8 }            // always returned as *ExceptionError; Error() names the code: 1 illegal function, 2 illegal data address, 3 illegal data value, 4 device failure
func (e *ExceptionError) ExceptionCode() uint8                // lets internal/stream read the code without importing this package

func Dial(ctx context.Context, addr string, unitID uint8, timeout time.Duration) (*Client, error)
func NewClient(conn net.Conn, unitID uint8, timeout time.Duration) *Client
func (c *Client) ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
func (c *Client) Close() error
```

Frame: MBAP header (transaction ID u16, protocol ID 0, length u16, unit ID) then PDU `03 | addr u16 | count u16`, all big-endian. Response PDU `03 | byteCount | data…`; exception PDU `83 | code`. The effective deadline per call is the earlier of the context deadline and now + `timeout`; context cancellation must unblock a read in progress. After any transport or protocol error the client is unusable and every later call returns an error (the caller reconnects).

- [ ] **Step 1: Write the failing tests** using a test-local fake server on one end of `net.Pipe()` that reads a request and replies with scripted bytes:

- `TestReadHoldingRequestFrame`: `ReadHolding(ctx, 40519, 2)` with unit 1 writes exactly `00 01 00 00 00 06 01 03 9E 47 00 02`.
- `TestReadHoldingDecodesWords`: reply data `43 6A 80 00` → `[]uint16{0x436A, 0x8000}`.
- `TestTransactionIDIncrements`: two calls send IDs 1 then 2.
- `TestExceptionResponse`: reply PDU `83 02` → `errors.As` into `*ExceptionError` yields `Function: 3, Code: 2` and `ExceptionCode() == 2`; the client stays usable for the next call.
- `TestRejectsBadCount`: count 0 and count 126 → `errors.Is(err, ErrCount)` and nothing written to the connection; `addr=65535,count=2` likewise.
- `TestRejectsMismatchedResponse`: table of wrong transaction ID, wrong protocol ID, wrong unit ID, wrong function (`04`), byte count ≠ 2×count, MBAP length disagreeing with the payload → `errors.Is(err, ErrProtocol)`.
- `TestShortFrameThenClose` (Review Focus 1): server writes 5 bytes then closes → error returned, no panic, and the next call also errors without blocking.
- `TestTimeout`: server never replies, timeout 50ms inside `synctest.Test` → error satisfying `errors.Is(err, os.ErrDeadlineExceeded)` or `context.DeadlineExceeded`. If `net.Pipe` deadlines do not cooperate with `synctest`, use a real short timeout instead and say so in the test's doc comment.
- `TestContextCancelUnblocks`: cancel the context while the server is silent → returns promptly with `context.Canceled`.
- `TestConcurrentCallsAreSerialised`: two goroutines call at once; the server sees two whole, non-interleaved requests.
- `TestOnlyFunction03OnTheWire`: across every successful and failing call in a scripted session, byte 7 of every frame the server received is `0x03`.

- [ ] **Step 2: Run** `go test ./internal/modbus/` — expected: FAIL, undefined.
- [ ] **Step 3: Implement** `errors.go` and `client.go`. One unexported `roundTrip` builds the only frame the package can send; there is no generic "send PDU" function taking a function code.
- [ ] **Step 4: Run** `go test -race ./internal/modbus/` — expected: PASS.
- [ ] **Step 5: Commit** — `feat(modbus): add read-only Modbus TCP client`

---

### Task 4: Register table and decode

**Files:**
- Create: `internal/stream/register.go`, `internal/stream/table.go`, `internal/stream/decode.go`, `internal/stream/table_test.go`, `internal/stream/decode_test.go`

**Interfaces:**
- Produces:

```go
type Type uint8    // U16, S16, U32, S32, Float32, String
type Access uint8  // ReadOnly, ReadWrite, WriteOnly
type Status uint8  // Documented, Confirmed, Absent, NotFitted, Mismatch
type Group uint8   // GroupIdentity, GroupLive, GroupBattery, GroupEnergy, GroupFaults, GroupSettings, GroupControl
// each with String() returning the lower-case name

type Register struct {
	Name        string
	Address     uint16
	Type        Type
	Words       uint16
	Unit        string
	Access      Access
	Group       Group
	Sensitive   bool
	Status      Status
	Description string
}

func All() iter.Seq[Register]                 // address order
func ByName(name string) (Register, bool)
func ByAddress(addr uint16) (Register, bool)
func WireAddress(r Register) uint16           // returns r.Address unchanged; the only place the convention lives

type Value struct {
	Type  Type
	Int   int64   // U16, S16, U32, S32
	Float float64 // Float32
	Text  string  // String
}
func (v Value) String() string                // sanitised, for display

func Decode(r Register, words []uint16) (Value, error)
func Encode(r Register, v Value) ([]uint16, error) // inverse of Decode; used by the mock device and tests only
func FirmwareVersion(v uint32) string         // 0x0627490C → "6.39.73.12"
var ErrWordCount = errors.New("stream: wrong word count")
```

Register names (address → name). Type, access, unit and description come from the spec's "Register map"; `Words` is 1 for U16/S16, 2 for U32/S32/Float32, 8 for String. `Sensitive` is true for 40004, 44101, 48977, 48985, 48993 only. Every `Status` is `Documented`.

- Identity: 40002 `phase_type`, 40004 `serial_number`, 40012 `firmware_version`, 40015 `manufacturer`, 40514 `utc_time`, 40518 `time_zone`, 44097 `system_device_count`, 44098 `master_flag`, 44099 `online_device_count`, 44100 `host_election_priority`, 44101 `system_group_id`.
- Live: 40023 `inverter_active_power`, 40519 `system_consumption_power`, 40521 `grid_power`, 40523 `pv_power`, 40525 `battery_power`, 40527 `system_soc`, 40594 `inverter_frequency`, 44865/44867/44869 `phase_a_active_power`/`phase_b_active_power`/`phase_c_active_power`, 48453/48455/48457/48459 `pv1_power`…`pv4_power`, 49217 `grid_status`, 49218 `bypass_ac1_power`.
- Battery: 40552 `battery_full_capacity`, 42081 `online_pack_count`, 42082–42084 `pack1_soc`…`pack3_soc`, 45121 `charge_capability`, 45122 `discharge_capability`, 48707 `cell_temperature_min`, 48709 `cell_temperature_max`, 48711 `cell_voltage_max`, 48712 `cell_voltage_min`, 48961–48963 `pack1_soh`…`pack3_soh`, 48977/48985/48993 `pack1_serial_number`…`pack3_serial_number`.
- Energy: 42161 `energy_grid_import`, 42177 `energy_grid_export`, 42225 `energy_battery_charge`, 42241 `energy_battery_discharge`, 42257 `energy_solar`, 44609 `energy_home_consumption`.
- Faults: 42049 `system_fault_count`, 42050–42059 `system_fault_code_1`…`system_fault_code_10`, 48209 `device_error_count`, 48210–48219 `device_error_code_1`…`device_error_code_10`.
- Settings: 40536 `backup_reserve`, 40540 `breaker_capacity`, 40541 `led_brightness`, 40546 `max_active_output_power`, 40548 `max_active_input_power`, 45633 `battery_charge_limit`, 45635 `battery_discharge_limit`, 45637 `meter_import_limit`, 45639 `meter_export_limit`, 45641 `inverter_output_limit`, 45643 `inverter_input_limit`, 45645 `grid_port_output_limit`, 45647 `grid_port_input_limit`, 48705 `soc_lower_limit`, 48706 `soc_upper_limit`, 49220 `bypass_ac1_switch`.
- Control: 40608 `heartbeat` (the only `WriteOnly`), 45649 `control_point`, 45650 `battery_target_power`, 45651 `meter_target_power`, 45652 `inverter_target_power`, 45653 `grid_port_target_power`.

- [ ] **Step 1: Write the failing table tests** (`table_test.go`):

- `TestTableHas94Registers`; `TestExactlyOneWriteOnly` (and it is `heartbeat` at 40608).
- `TestNamesUniqueAndSnakeCase` (regexp `^[a-z][a-z0-9_]*$`).
- `TestNoOverlap`: expand each register to `[Address, Address+Words)`; no address claimed twice.
- `TestWordsMatchType`.
- `TestAllIsAddressOrdered`.
- `TestSensitiveSet`: exactly `{40004, 44101, 48977, 48985, 48993}`.
- `TestEveryStatusDocumented`.
- `TestSpotChecks`: `ByName("grid_power")` → 40521, `Float32`, `ReadOnly`, unit `W`; `ByAddress(45650)` → `battery_target_power`, `S16`, `ReadWrite`; `ByAddress(40520)` → not found.
- `TestWireAddressIsCatalogAddress`: for every register `WireAddress(r) == r.Address`.

- [ ] **Step 2: Write the failing decode tests** (`decode_test.go`), table-driven:

- U16 `{0xFFFF}` → 65535; S16 `{0xFFFF}` → −1, `{0x8000}` → −32768.
- U32 `{0x0627, 0x490C}` → 0x0627490C; U32 `{0xFFFF, 0xFFFF}` → 4294967295; S32 `{0xFFFF, 0xFFFE}` → −2.
- Float32 `{0x436A, 0x8000}` → 234.5; `{0xC2C8, 0x0000}` → −100.0; `{0x7FC0, 0x0000}` → NaN and `{0x7F80, 0x0000}` → +Inf, both with nil error (Review Focus 5).
- String: words for `"ES22ABCDEFGH\x00\x00\x00\x00"` → `"ES22ABCDEFGH"`; trailing spaces trimmed; high byte is the first character (`{0x4553}` starts `"ES"`).
- `TestValueStringSanitises` (Review Focus 5): a string value containing `\x01` and `\n` renders with those bytes replaced by `?`; NaN renders `NaN`.
- Wrong word count for each type → `errors.Is(err, ErrWordCount)`.
- `TestEncodeRoundTrips`: for one register of each type, `Decode(r, Encode(r, v)) == v`.
- `TestFirmwareVersion`: `0x0627490C` → `"6.39.73.12"`.

- [ ] **Step 3: Run** `go test ./internal/stream/` — expected: FAIL, undefined.
- [ ] **Step 4: Implement** `register.go`, `table.go` (named `Addr…` constants backing a single slice literal, sorted once), `decode.go`.
- [ ] **Step 5: Run** `go test ./internal/stream/` — expected: PASS.
- [ ] **Step 6: Commit** — `feat(stream): add documented register table and decode`

---

### Task 5: Fixture format and redaction

**Files:**
- Create: `internal/stream/fixture.go`, `internal/stream/fixture_test.go`

**Interfaces:**
- Consumes: `Register`, `All`, `ByName`, `Decode`, `Encode` from Task 4.
- Produces:

```go
const CatalogDate = "2026-11-16"

type Fixture struct {
	Synthetic   bool      `json:"synthetic"`
	Redacted    bool      `json:"redacted"`
	CapturedAt  time.Time `json:"captured_at"`
	CatalogDate string    `json:"catalog_date"`
	UnitID      uint8     `json:"unit_id"`
	PaceMS      int64     `json:"pace_ms"`
	Topology    Topology  `json:"topology"`
	Facts       Facts     `json:"facts"`
	Registers   []Read    `json:"registers"`
	Blocks      []Probe   `json:"blocks"`
	Gaps        []Probe   `json:"gaps"`
	SunSpec     []Probe   `json:"sunspec"`
	Connections []Probe   `json:"connections"`
}
type Topology struct {
	SystemDeviceCount, MasterFlag, OnlineDeviceCount, OnlinePackCount *uint16 // nil when the read failed
	Error string `json:"error,omitempty"`
}   // json keys: system_device_count, master_flag, online_device_count, online_pack_count
type Facts struct {
	FirmwareVersion string  `json:"firmware_version,omitempty"`
	PhaseType       *uint16 `json:"phase_type,omitempty"`
}
type Read struct {
	Name       string   `json:"name"`
	Address    uint16   `json:"address"`
	Words      []string `json:"words,omitempty"`     // "0x436A"
	Exception  uint8    `json:"exception,omitempty"` // Modbus exception code
	Error      string   `json:"error,omitempty"`     // transport or protocol error text
	DurationMS int64    `json:"duration_ms"`
}
type Probe struct {
	Label      string   `json:"label"`
	Start      uint16   `json:"start"`
	Count      uint16   `json:"count"`
	OK         bool     `json:"ok"`
	Words      []string `json:"words,omitempty"`     // populated for SunSpec probes only
	Exception  uint8    `json:"exception,omitempty"`
	Error      string   `json:"error,omitempty"`
	DurationMS int64    `json:"duration_ms"`
}

func (r Read) Raw() ([]uint16, bool)            // parsed words; false if the read failed
func (f *Fixture) Redact()                      // idempotent; sets Redacted
func (f *Fixture) WordMap() map[uint16]uint16   // address → word for every successful register read
func WriteFile(path string, f *Fixture) error   // redacts, then writes atomically
func ReadFile(path string) (*Fixture, error)
var ErrNotRedacted = errors.New("stream: fixture contains unredacted identifiers")
```

Redaction rule: for a `Sensitive` String register, keep the first four characters and the original length, replace the rest with `X` (`ES22ABCDEFGH` → `ES22XXXXXXXX`), re-encode to words; for `system_group_id` set both words to zero. Block and gap probes never carry words. `WriteFile` writes to a temp file in the destination directory, fsyncs, renames; on any error the temp file is removed and an existing file at `path` is untouched. `ReadFile` returns `ErrNotRedacted` if `Redacted` is false.

- [ ] **Step 1: Write the failing tests**

- `TestRedactMasksSerials`: fixture with `serial_number` = `ES22ABCDEFGH`, `pack1_serial_number` = `P101ZZZZ9999`, `system_group_id` words `{0x1234, 0x5678}` → after `Redact`, decoded values are `ES22XXXXXXXX`, `P101XXXXXXXX`, 0; `Redacted` true; a non-sensitive register (`manufacturer`) unchanged.
- `TestRedactIsIdempotent`.
- `TestRedactShortSerial`: a 3-character serial stays 3 characters, unmasked prefix only.
- `TestRedactLeavesFailedReads`: a sensitive register with `Exception: 2` is unchanged and does not panic.
- `TestWriteFileRedactsAndRoundTrips`: write an unredacted fixture to `t.TempDir()`, `ReadFile` it; the bytes on disk do not contain `ABCDEFGH`; the result equals the redacted original.
- `TestWriteFileMissingDir` (Review Focus 4): path in a non-existent directory → error, nothing created.
- `TestWriteFileKeepsExistingOnFailure` (Review Focus 4): existing file at `path`, destination directory made read-only → error, existing content unchanged, no `*.tmp` left behind. Skip when running as root.
- `TestReadFileRejectsUnredacted`: hand-written JSON with `"redacted": false` → `errors.Is(err, ErrNotRedacted)`.
- `TestFixtureJSONHasNoHostField`: marshal a full fixture; the JSON has none of the keys `host`, `addr`, `address_host`, `port`.
- `TestWordMap`: two-word register at 40521 → entries for 40521 and 40522.

- [ ] **Step 2: Run** `go test ./internal/stream/` — expected: FAIL.
- [ ] **Step 3: Implement** `fixture.go`.
- [ ] **Step 4: Run** — expected: PASS.
- [ ] **Step 5: Commit** — `feat(stream): add capture fixture format with redaction`

---

### Task 6: Mock device

**Files:**
- Create: `internal/mockdevice/server.go`, `internal/mockdevice/synthetic.go`, `internal/mockdevice/server_test.go`

**Interfaces:**
- Consumes: `modbus.Dial`, `modbus.ExceptionError` (Task 3); `stream.All`, `stream.Encode`, `stream.ByName`, `stream.Value` (Task 4); `stream.Fixture.WordMap` (Task 5).
- Produces:

```go
type Server struct{ /* unexported */ }
type Option func(*Server)

func New(words map[uint16]uint16, opts ...Option) *Server
func FromFixture(f *stream.Fixture, opts ...Option) *Server
func Synthetic() map[uint16]uint16            // one standalone AC 5000, master, one pack
func (s *Server) Start() (addr string, err error) // listens on 127.0.0.1:0, serves until Close
func (s *Server) Close() error                    // stops accepting, closes open connections, waits for goroutines
func (s *Server) FunctionCounts() map[uint8]int   // every function code received, by count
func (s *Server) Connections() int                // total accepted

func WithDelay(d time.Duration) Option             // before every response
func WithDropAfter(n int) Option                   // close the connection instead of answering request n+1 (once)
func WithFailAddress(addr uint16, code uint8) Option // exception for any read covering addr
func WithMaxConnections(n int) Option              // refuse (close immediately) beyond n concurrent
```

Behaviour: function 03 returns the words when every address in `[addr, addr+count)` is in the map, otherwise exception 02; `count` 0 or > 125 → exception 03; any other function → exception 01, and it is counted. The heartbeat address 40608 is never in the map. Echo the request's transaction and unit IDs.

`Synthetic()` values (encode with `stream.Encode`): `phase_type` 2, `serial_number` `ES22SYNTH0000001`, `firmware_version` 0x0101071C, `manufacturer` `EcoFlow`, `system_device_count` 1, `master_flag` 1, `online_device_count` 1, `online_pack_count` 1, `system_soc` 57, `pack1_soc` 57, `pack1_soh` 100, `pack1_serial_number` `P101SYNTH0000001`, `battery_full_capacity` 5024, `inverter_frequency` 50.01, `grid_status` 1, `grid_power` 312.5, `system_consumption_power` 312.5, `battery_power` 0, `cell_temperature_min` 21.5, `cell_temperature_max` 23.0, `cell_voltage_max` 3312, `cell_voltage_min` 3305, `backup_reserve` 10, `breaker_capacity` 32, `soc_lower_limit` 5, `soc_upper_limit` 100, `energy_grid_import` 123.4, `energy_battery_charge` 98.7, `energy_battery_discharge` 91.2; every other readable register zero (strings empty), including all PV, pack 2 and pack 3 registers.

- [ ] **Step 1: Write the failing tests**, each driving the server through a real `modbus.Client` on loopback:

- `TestServesWords`: map `{100: 0xAAAA, 101: 0xBBBB}`; read `(100, 2)` → those words.
- `TestGapIsException02`: read `(100, 3)` → `ExceptionError{3, 2}`.
- `TestSyntheticCoversEveryReadableRegister`: for every non-`WriteOnly` register, a read of its exact width succeeds and decodes; `system_soc` → 57; `battery_full_capacity` → 5024.
- `TestHeartbeatNotReadable`: read `(40608, 1)` → exception 02.
- `TestCountsOtherFunctions`: send a raw function-06 frame over a plain `net.Conn` from the test → response is exception 01 and `FunctionCounts()[6] == 1`.
- `TestWithFailAddress`, `TestWithDropAfter` (client gets an error on the dropped request; a fresh `Dial` works), `TestWithMaxConnections(1)` (second concurrent dial's first read fails).
- `TestFromFixtureRoundTrip`: build a fixture from `Synthetic()` words, `FromFixture`, read `grid_power` → 312.5.
- `TestCloseStopsEverything`: after `Close`, `Dial` fails and no goroutine is left (assert with a `sync.WaitGroup` exposed through `Close` returning only when handlers exit).

- [ ] **Step 2: Run** `go test ./internal/mockdevice/` — expected: FAIL.
- [ ] **Step 3: Implement** `server.go` and `synthetic.go`. The package comment states that the gap behaviour models community reports and is unconfirmed until the owner's capture.
- [ ] **Step 4: Run** `go test -race ./internal/mockdevice/` — expected: PASS.
- [ ] **Step 5: Commit** — `feat(mockdevice): add loopback Modbus TCP mock device`

---

### Task 7: Capture procedure and summary

**Files:**
- Create: `internal/stream/capture.go`, `internal/stream/summary.go`, `internal/stream/capture_test.go`, `internal/stream/summary_test.go`

**Interfaces:**
- Consumes: Task 4 and Task 5 types. Does not import `modbus` or `mockdevice`; an error is a Modbus exception when `errors.As` finds an `interface{ ExceptionCode() uint8 }`, which `*modbus.ExceptionError` (Task 3) satisfies.
- Produces:

```go
type Reader interface {
	ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
}

type Span struct{ Label string; Start, Count uint16 }

func Blocks() []Span    // maximal contiguous runs of non-WriteOnly registers, address order, label "block"
func GapReads() []Span  // {"identity", 40002, 22}, {"time_to_soc", 40514, 14}, {"faults_to_packs", 42049, 36}
func SunSpecReads() []Span // {"sunspec", 40000, 1}, {"sunspec", 40001, 1}, {"sunspec", 50000, 1}

type CaptureOptions struct {
	UnitID          uint8
	Pace            time.Duration
	Synthetic       bool
	Now             func() time.Time                         // defaults to time.Now
	Redial          func(ctx context.Context) (Reader, error) // called once after a transport error; nil disables reconnect
	ProbeConnection func(ctx context.Context) error           // nil unless --probe-connections; opens a second client and reads one register
}

func Capture(ctx context.Context, r Reader, opts CaptureOptions) (*Fixture, error)
func (f *Fixture) Successes() int                 // register reads that returned words
func WriteSummary(w io.Writer, f *Fixture) error  // works on a redacted fixture
```

Procedure, in this order: topology reads (44097, 44098, 44099, 42081) → per-register pass over `All()` skipping `WriteOnly` → `Blocks()` → `GapReads()` → `SunSpecReads()` → connection probe if set. `Pace` is slept between every read, honouring `ctx`. An error exposing `ExceptionCode()` is recorded as `Exception` and the pass continues on the same reader. Any other error is recorded as `Error`; on the first such error `Redial` is called once and the pass continues with the next register on the new reader; later transport errors are recorded without redialling. `Capture` returns an error only when `ctx` ends (returning `ctx.Err()` and no fixture). `Facts` are decoded from the per-register results when those reads succeeded. The returned fixture is not yet redacted.

`WriteSummary` prints: a header line (`SYNTHETIC` when so), the topology, one line per register (`address  name  value unit` or `exception N` / `error: …`, values via `Value.String()`), each probe's outcome, then an "Open questions" section with one line each for: address-as-is (did `grid_power` and `system_soc` read), PV registers present, phase type value, block reads accepted (n of m), gap reads accepted (n of m), string decoding (manufacturer text), SunSpec answered, slowest read in ms, second connection (if probed).

- [ ] **Step 1: Write the failing tests** with a map-backed fake `Reader` that records every call, and a fake exception error type implementing `ExceptionCode()`:

- `TestBlocksAreContiguousAndSkipHeartbeat`: no span contains 40608; the spans tile every readable register exactly once; `{40518, 10}` (40518–40527) is one of them; every `Count` ≤ 125.
- `TestCaptureNeverReadsHeartbeat`: across a whole capture no call's range covers 40608.
- `TestCaptureReadsTopologyFirst`: the first four calls are `(44097,1) (44098,1) (44099,1) (42081,1)`; `Topology` holds 1, 1, 1, 1.
- `TestCaptureRecordsEveryReadableRegister`: 93 entries in `Registers`, address order, each with words of the register's width; `Successes() == 93`.
- `TestCaptureRecordsException`: fake returns exception 2 for 48453 → that `Read` has `Exception: 2`, no words; the next register is still read on the same reader (no redial).
- `TestCaptureRedialsOnceOnTransportError` (Review Focus 2): fake returns `io.ErrUnexpectedEOF` for `grid_power` → that `Read.Error` is set, `Redial` called exactly once, the remaining registers come from the second reader; a second transport error later is recorded with no further redial.
- `TestCaptureAllFail` (Review Focus 2): reader that always errors and `Redial` that returns the same → fixture returned, `Successes() == 0`, no panic.
- `TestCaptureProbes`: `Blocks`, `Gaps` (3) and `SunSpec` (3) populated; block and gap probes have nil `Words`; a SunSpec probe that succeeds carries words.
- `TestCaptureConnectionProbeOptIn`: nil `ProbeConnection` → `Connections` empty; set and returning nil → one probe with `OK`.
- `TestCapturePaces`: inside `synctest.Test`, `Pace: 100ms`, fake reader that returns instantly → elapsed fake time equals 100ms × (total reads − 1).
- `TestCaptureStopsOnCancel`: cancel the context after the tenth read → returns `context.Canceled` and a nil fixture.
- `TestCaptureFacts`: synthetic-style values → `Facts.FirmwareVersion == "1.1.7.28"`, `*Facts.PhaseType == 2`.
- `TestSummary` (Review Focus 5): summary of a redacted fixture containing a NaN float and a string with control bytes contains `NaN`, contains no control byte other than `\n`, contains `ES22XXXX` and not the unmasked serial, and contains the line prefix `Open questions`.
- `TestSummarySynthetic`: `Synthetic: true` → first line contains `SYNTHETIC`.

- [ ] **Step 2: Run** `go test ./internal/stream/` — expected: FAIL.
- [ ] **Step 3: Implement** `capture.go` and `summary.go`.
- [ ] **Step 4: Run** `go test -race ./internal/stream/` — expected: PASS.
- [ ] **Step 5: Commit** — `feat(stream): add read-only capture procedure and summary`

---

### Task 8: `capture` command and end-to-end tests

**Files:**
- Create: `internal/cmd/capture.go`, `internal/cmd/capture_test.go`, `e2e/capture_test.go`
- Modify: `internal/cmd/root.go` (register the subcommand), `e2e/help_test.go` (help lists `capture`)

**Interfaces:**
- Consumes: `config.Load`, `modbus.Dial`, `mockdevice.New`/`Synthetic`/`FromFixture`, `stream.Capture`, `stream.WriteFile`, `stream.WriteSummary`, `cmd.Run`.
- Produces: `ecoflow-stream-manager capture --out <file> [--live] [--pace 100ms] [--probe-connections]`, plus a hidden test seam: `cmd.RunWith(ctx, args, getenv, stdout, stderr, Hooks{MockWords map[uint16]uint16; MockOptions []mockdevice.Option; OnMock func(*mockdevice.Server)}) error`. `Run` calls `RunWith` with zero `Hooks`. `MockWords` nil means `mockdevice.Synthetic()`.

Order inside the command, fixed: load config → mode guard → validate `--out` (required; parent directory must exist and be a directory) → connect → `stream.Capture` → `stream.WriteFile` → `WriteSummary` to stdout → if `Successes() == 0` return an error `capture: no register could be read` (the fixture is still written, as evidence).

Mode guard, exact messages:
- `MODE=live` without `--live`: `capture: MODE=live also requires the --live flag`
- `--live` with `MODE=mock`: `capture: --live requires MODE=live`
Both return before any listener or dial.

Mock mode: start a mock device on loopback, dial it with the real client, set `Synthetic: true`, close both on return. Live mode: dial `cfg.DeviceAddr()`. `Redial` dials the same target again. `--probe-connections` supplies a `ProbeConnection` that dials a second client and reads `system_soc`. On context cancellation return the context error and write nothing.

- [ ] **Step 1: Write the failing tests**

`internal/cmd/capture_test.go`:
- `TestCaptureLiveNeedsFlag`: env `MODE=live`, `DEVICE_HOST=192.0.2.1`, args `capture --out <tmp>` → error with the first message; the out file does not exist. (192.0.2.1 is TEST-NET; the guard must return before dialling, so the test completes instantly — fail it if it takes over 1s.)
- `TestCaptureFlagNeedsLiveMode`: env `MODE=mock`, args `capture --live --out <tmp>` → second message; file absent.
- `TestCaptureRequiresOut`: args `capture` → error mentioning `--out`.
- `TestCaptureOutDirMissing` (Review Focus 4): `--out <tmp>/nope/f.json` → error, and `OnMock` was never called (failed before connecting).

`e2e/capture_test.go` (all `MODE=mock` via the `getenv` func, `--pace 0`):
- `TestCaptureWritesFixture`: run; `stream.ReadFile` succeeds; `Synthetic` and `Redacted` true; 93 registers all with words; topology all 1; stdout contains `SYNTHETIC` and `Open questions`.
- `TestCaptureFixtureCarriesNoIdentifiers`: raw file bytes contain neither `SYNTH0000001` nor `127.0.0.1` nor the mock's port.
- `TestCaptureSendsOnlyFunction03`: through `OnMock`, after the run `FunctionCounts()` has exactly one key, 3.
- `TestCaptureFixtureRoundTrips`: capture to A; load A; run again with `Hooks{MockWords: A.WordMap()}` to B; every register's words in B equal A's.
- `TestCaptureDeviceStopsAnswering` (Review Focus 2): `MockOptions: WithDropAfter(20)` → exit nil, fixture written, exactly one register has `Error`, the rest have words.
- `TestCaptureNothingReadable` (Review Focus 2): `MockWords: map[uint16]uint16{}` → error `capture: no register could be read`; the fixture exists and every register has `Exception: 2`.
- `TestCaptureProbeConnections`: with `--probe-connections` → `Connections` has one OK probe and the mock's `Connections()` is 2; without the flag it is 1.
- `TestCaptureInterrupted` (Review Focus 3): `--pace 50ms`, cancel the context after 100ms → returns `context.Canceled` within 1s; the out path does not exist and its directory holds no other file.
- `TestHelpListsCapture`.

- [ ] **Step 2: Run** `go test ./internal/cmd/ ./e2e/` — expected: FAIL.
- [ ] **Step 3: Implement** `capture.go` and the `RunWith` seam.
- [ ] **Step 4: Run** `make vet test test-e2e lint fmt-check` — expected: all pass.
- [ ] **Step 5: Smoke-check the built binary in mock mode only** — `make build`, then `MODE=mock ./bin/ecoflow-stream-manager capture --out "$TMPDIR/mock.json"`; expected: summary headed `SYNTHETIC`. Never pass `--live`. `MODE=mock` on the command line overrides any `.env` value because godotenv does not overwrite set variables.
- [ ] **Step 6: Commit** — `feat(cmd): add read-only capture command`

---

### Task 9: Product specs and requirements

**Files:**
- Create: `docs/specs/00-overview.md`, `docs/specs/01-register-map.md`, `docs/specs/02-capture.md`, `docs/specs/REQUIREMENTS.md`
- Modify: `README.md`

**Interfaces:**
- Consumes: everything built in Tasks 1–8; the design spec's "What is known about the device" and "Register map" sections.

- [ ] **Step 1: Write `00-overview.md`** — what exists (skeleton, read-only client, register table, mock device, capture) and what does not yet (daemon, MQTT, discovery, control), in under a page.
- [ ] **Step 2: Write `01-register-map.md`** — sources with URLs and confidence; the protocol facts; the full 94-row table with columns address, name, type, access, unit, status, meaning (status `documented` throughout); the status definitions including `not fitted`; the eight open questions with an empty "Answer" line each; the known-trouble notes. State that the installation is one standalone AC 5000 with one pack.
- [ ] **Step 3: Write `02-capture.md`** — the procedure in order, the fixture format field by field, the redaction rule, the two-key live rule with both refusal messages, and the owner's run line from the design spec.
- [ ] **Step 4: Write `REQUIREMENTS.md`** — one line per requirement in the form ``- **REQ-XX-NN** <one-line requirement>. → `path` ``, prefixes `SC`, `CF`, `MB`, `RM`, `CP`. Cover at least: each make target; CI on pull requests; mode default and validation; host redaction; function-03-only; count limits; exception mapping; protocol mismatch errors; 94 registers; one write-only; wire address as-is; decode rules per type; status values; topology first; heartbeat never read; one redial; redaction rule; atomic write; no host in fixture; two-key live guard; connection probe opt-in; non-zero exit when nothing readable.
- [ ] **Step 5: Update `README.md`** — add the capture section: mock run, and the owner-only live line.
- [ ] **Step 6: Verify** — run `/spec-reconcile`; expected: every `REQ-*` pointer resolves to an existing file and no drift is reported. Fix pointers until clean.
- [ ] **Step 7: Commit** — `docs(specs): add overview, register map, capture and requirements`

---

### Task 10: Confirm the map from the owner's capture (gated on the owner)

Do not start until the owner has run the capture and the fixture exists. An agent never runs this line; hand it to the owner:

```
! make build && ./bin/ecoflow-stream-manager capture --live --out internal/stream/testdata/ac5000-capture.json
```

(`.env` must hold `MODE=live` and `DEVICE_HOST`; the owner sets those.)

**Files:**
- Create: `internal/stream/testdata/ac5000-capture.json` (the owner's file), `internal/stream/realfixture_test.go`
- Modify: `internal/stream/table.go` (statuses), `internal/stream/table_test.go` (replace `TestEveryStatusDocumented`), `docs/specs/01-register-map.md`, `docs/specs/REQUIREMENTS.md`; and, only if the capture contradicts an assumption, `internal/stream/register.go` (`WireAddress`), `internal/mockdevice/server.go` (gap behaviour), `internal/mockdevice/synthetic.go`

**Interfaces:**
- Consumes: `stream.ReadFile`, `Fixture`, `Decode`, `ByName`.

- [ ] **Step 1: Inspect the fixture before staging it** — `"redacted": true`, `"synthetic": false`; grep the file for the device's IP pattern (`[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+`) and expect no match; confirm serials read `ES22XXXX…`. If anything identifying is present, stop and tell the owner; do not commit.
- [ ] **Step 2: Write the failing test** `TestRealCaptureIsPlausible` in `realfixture_test.go`: `ReadFile` the fixture; assert `!Synthetic`; topology is 1 device, master, 1 pack; for each register that read successfully and is expected below, decode and assert: `system_soc` 0–100; `pack1_soc` 0–100; `inverter_frequency` 49–51 or exactly 0 when `grid_status` is 0; `battery_full_capacity` 4500–5500; `manufacturer` contains `EcoFlow` case-insensitively; `serial_number` starts `ES22`; `utc_time` within one day of `CapturedAt`; `cell_temperature_min` ≤ `cell_temperature_max`, both in −20–70. A register in this list that failed to read fails the test with its recorded exception, so the outcome is examined rather than skipped.
- [ ] **Step 3: Run it** — expected: PASS, or a specific failure that is a finding. Record each finding; do not loosen an assertion without writing the finding into the spec.
- [ ] **Step 4: Set statuses in `table.go`** — successful and plausible → `Confirmed`; exception on a pack 2 or pack 3 register (`pack2_*`, `pack3_*`) → `NotFitted`, also when it reads as zero or empty; exception elsewhere → `Absent`; reads but contradicts the catalog (for example `phase_type`) → `Mismatch`. `heartbeat` stays `Documented`. Replace `TestEveryStatusDocumented` with `TestStatusesMatchRealCapture`, which derives the expected status of every register from the fixture by the same rule and compares (with an explicit, commented list for `Mismatch`).
- [ ] **Step 5: Apply contradictions, if any** — if address-as-is failed, change `WireAddress` and its test; if gap reads succeeded on the device, change the mock's gap behaviour and `TestGapIsException02` to match what was seen; align `Synthetic()` with what the device returns for unfitted packs and PV.
- [ ] **Step 6: Update `01-register-map.md`** — the status column, an "Answer" under each open question with the evidence (probe label and outcome), every `Absent`, `NotFitted` and `Mismatch` with what was seen, the firmware version captured, and the capture date. Update any `REQ-RM-*` line the findings change.
- [ ] **Step 7: Verify** — `make vet test test-e2e lint fmt-check`; `/spec-reconcile` clean.
- [ ] **Step 8: Commit** — `feat(stream): confirm register map against device capture`
