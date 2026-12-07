# Polling, Typed Telemetry and `serve` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `serve` command that polls every readable register of the Stream AC 5000 over one Modbus TCP connection on two cadences, survives stalls, drops and refused dials, and shows the latest reading on a read-only HTML status page with `/healthz` and `/readyz`.

**Architecture:** `internal/stream` gains block decode, value masking and the tier plan. A new pure `internal/telemetry` holds the reading model (raw view, typed core, snapshot, readiness, oddities). A new `internal/poller` runs one goroutine that owns the one connection, schedules tiers per block, classifies failures, reconnects with backoff and publishes an immutable snapshot through an atomic pointer. A new `internal/server` renders the snapshot (Mat Ryer pattern). `internal/cmd` composes them in `serve`.

**Tech Stack:** Go 1.27 stdlib only (`net`, `net/http`, `html/template`, `embed`, `log/slog`, `sync/atomic`, `testing/synctest`, `net/http/httptest`), existing `cobra`. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-07-polling-telemetry-serve-design.md` — the authority. Read it before any task; where this plan and the spec disagree, the spec wins and the implementer reports the conflict.

## Global Constraints

Every task's requirements include all of these.

- Function 03 only; register 40608 (heartbeat) is never read; no writes, no cloud, no MQTT.
- Never read `.env` or `.env.*` (except `.env.dist`); never run anything with `MODE=live` or `--live`; no test or Makefile target reads `.env` or reaches a real device; everything works in `MODE=mock`. Sockets in tests go to loopback only.
- No device address, full serial number or system group ID in any tracked file, snapshot, page, log line or error.
- Stdlib first; no new dependencies; `go get` and `go install` are not to be run. Log with `log/slog`. Tests use stdlib `testing`, hand-written fakes and `testing/synctest` for time, `t.Context()`; no testify.
- Doc blocks on files (package comment), types and functions; lean bodies, no narrating inline comments.
- Import directions: `cmd` → everything; `poller` → `stream`, `telemetry` (never `modbus`; it sees `Conn` and recognises an exception through `interface{ ExceptionCode() uint8 }`); `server` → `telemetry`, `stream` (never `poller` or `modbus`); `telemetry` → `stream` only, and is pure (no I/O, no goroutines). Test files (`_test.go`) may import `modbus` and `mockdevice`. Check with `go list -f '{{.ImportPath}}: {{join .Imports " "}}' ./internal/poller ./internal/telemetry ./internal/server` — no line names `internal/modbus`, and `telemetry` names no internal package but `stream`.
- Load the `go-1.27` and `effective-go` skills before writing Go.
- Per-task verification before commit: `make build vet test test-e2e lint fmt-check` and `go test -race ./...` all clean.
- Commit: Conventional Commits (types `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `revert`; never `chore`; no `!`), subject ≤72 chars, one commit per task, `git` run from the repo root without `-C`, each message ending with:

  ```
  Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
  ```

  These two trailers override any other attribution an implementer's session suggests: use them exactly as written.

## Review Focus

Failure modes the spec implies but does not spell out; each has a test in the task named.

1. The device accepts TCP but never answers → the poller keeps backing off (gaps grow) instead of hammering redials, and never holds two connections (Task 6, `TestDialOKReadsTimeOutBackoffGrows`, `TestNeverTwoConnections`).
2. A device string holds markup or control bytes (`manufacturer`, a pack serial) → the page shows it escaped and sanitised, never as markup (Task 9, `TestStatusEscapesDeviceText`).
3. Shutdown while a read is stalled or the poller is in backoff → `serve` returns promptly with exit 0 and the connection closed (Task 6 `TestShutdownDuringStalledRead`, Task 10 `TestServeCancelDuringStall`).
4. `HTTP_ADDR` already in use → `serve` exits 1 with `serve: listen` before any dial, `OnServe` is never called, the mock is closed (Task 10, `TestServeBindErrorBeforePolling`).
5. The page and `/readyz` are read while the poller publishes → no data race and a consistent snapshot per request (Task 6 `TestSnapshotConcurrentReaders` under `-race`; Task 9 handlers call `Snapshot()` once per request).

---

## File Structure

```
internal/stream/span.go          Field, ErrSpan, RegistersIn, DecodeSpan, Span.String     (Task 1)
internal/stream/mask.go          Masked; fixture.go's mask rewritten onto it               (Task 2)
internal/stream/plan.go          Tier, PollBlock, PollPlan                                 (Task 2)
internal/config/config.go        POLL_FAST_INTERVAL, POLL_SLOW_INTERVAL, POLL_PACE, HTTP_ADDR (Task 3)
.env.dist                        the four variables                                        (Task 3)
internal/telemetry/doc.go        package doc: purity, sign convention, grid-sign hypothesis (Task 4)
internal/telemetry/raw.go        Raw, Table                                                (Task 4)
internal/telemetry/reading.go    Reading and subsystem structs, Build, Sources             (Task 4)
internal/telemetry/snapshot.go   Snapshot, TierStatus, Link, LinkState, SlowRead,
                                 MinuteBucket, Ready, Stale, constants                     (Task 5)
internal/telemetry/oddity.go     OddityKind, Oddity, OddityLog                             (Task 5)
internal/poller/poller.go        Conn, DialFunc, Options, New, Poller, Run, Snapshot       (Task 6)
internal/poller/schedule.go      queues, ticks, pacing, pass accounting                    (Task 6)
internal/poller/link.go          connect, backoff, loss handling                           (Task 6)
internal/poller/observe.go       failure counters, minute buckets, logging, summary        (Task 7)
internal/mockdevice/server.go    SetWords, SetDelay, DropNext, SetRefuse                   (Task 8)
internal/server/server.go        SnapshotSource, Options, NewServer                        (Task 9)
internal/server/routes.go        addRoutes                                                 (Task 9)
internal/server/handlers.go      handleStatus, handleHealthz, handleReadyz                 (Task 9)
internal/server/middleware.go    securityHeaders                                           (Task 9)
internal/server/page.go          statusView, buildStatusView                               (Task 9)
internal/server/status.html.tmpl the page template, embedded                               (Task 9)
internal/cmd/serve.go            serve command, runServe, dialFunc, HTTP lifecycle         (Task 10)
internal/cmd/capture.go          checkMode/startMock take the command name                 (Task 10)
internal/cmd/root.go             Hooks.OnServe, serve registered                           (Task 10)
e2e/serve_test.go, e2e/help_test.go                                                        (Task 11)
docs/specs/03-polling.md, 04-telemetry.md, 05-serve.md, REQUIREMENTS.md,
00-overview.md, 01-register-map.md, README.md, CLAUDE.md                                   (Task 12)
```

## Interfaces fixed by this plan

Every task uses exactly these names and signatures. A task's **Interfaces** block names the subset it consumes or produces.

```go
// ---- internal/stream (Tasks 1–2) ----
var ErrSpan = errors.New("stream: span does not tile readable registers")
type Field struct { Register Register; Value Value }
func RegistersIn(s Span) ([]Register, error)          // errors wrap ErrSpan
func DecodeSpan(s Span, words []uint16) ([]Field, error) // ErrSpan, or ErrWordCount when len(words) != s.Count
func (s Span) String() string                          // "40594x2"
func Masked(reg Register, v Value) Value
type Tier uint8
const ( TierIdentity Tier = iota + 1; TierFast; TierSlow ) // String(): "identity", "fast", "slow"
type PollBlock struct { Span Span; Tier Tier; Registers []Register }
func PollPlan() ([]PollBlock, error)

// ---- internal/config (Task 3) ----
// Config gains: PollFastInterval, PollSlowInterval, PollPace time.Duration; HTTPAddr string

// ---- internal/telemetry (Tasks 4–5) ----
type Raw struct {
	Register stream.Register
	Tier     stream.Tier
	Value    stream.Value // already passed through stream.Masked
	ReadAt   time.Time    // last successful read of its block; zero = never read
	Err      string       // last error of its block; "" when the last read succeeded
}
type Table struct{ /* unexported: rows []Raw, index map[uint16]int */ }
func NewTable(plan []stream.PollBlock) *Table                   // one never-read row per register, address order
func (t *Table) Update(fields []stream.Field, at time.Time)     // masks, sets ReadAt, clears Err
func (t *Table) Fail(span stream.Span, err string)              // sets Err on every row in span; values and ReadAt kept
func (t *Table) Rows() []Raw                                    // a copy
type Reading struct { Identity Identity; System System; Battery Battery; Grid Grid; Inverter Inverter; Home Home; Energy Energy; Faults Faults; Settings Settings }
func Build(rows []Raw) Reading
func Sources() []string                                         // the 55 typed register names, table order
const ( StaleFactor = 3; SlowReadThreshold = time.Second; MaxOddities = 32 )
type LinkState uint8
const ( LinkConnecting LinkState = iota + 1; LinkConnected; LinkBackoff ) // "connecting", "connected", "backoff"
type SlowRead struct { Span stream.Span; Duration time.Duration; At time.Time }
type Link struct {
	State                      LinkState
	Since, NextRetry           time.Time // NextRetry set only in LinkBackoff
	Connections, DialFailures  int       // reconnects = Connections - 1
	Reads, Exceptions          int       // Reads counts successful reads
	Timeouts, TransportErrors  int
	SlowReads                  int
	Slowest                    SlowRead
	LastError                  string
	LastErrorAt                time.Time
}
type TierStatus struct {
	Tier                                   stream.Tier
	Interval                               time.Duration // 0 for identity
	LastComplete                           time.Time
	LastDuration                           time.Duration
	Passes, Partial, Exceptions, Overruns  int
}
type MinuteBucket struct { Slow, Failures int }
type OddityKind string
const (
	OddNotFinite      OddityKind = "not_finite"
	OddSOCRange       OddityKind = "soc_out_of_range"
	OddGridStatus     OddityKind = "grid_status_unknown"
	OddFrequencyRange OddityKind = "frequency_out_of_range"
	OddEnergyDecrease OddityKind = "energy_decreased"
)
type Oddity struct { Register string; Kind OddityKind; Value string; FirstSeen, LastSeen time.Time; Count int }
type OddityLog struct{ /* unexported */ }
func NewOddityLog() *OddityLog
func (l *OddityLog) Check(fields []stream.Field, at time.Time) []Oddity // returns only first occurrences per (register, kind)
func (l *OddityLog) Recent() []Oddity                                   // a copy, oldest FirstSeen first, at most MaxOddities
type Snapshot struct {
	At           time.Time
	Rows         []Raw
	Reading      Reading
	Tiers        []TierStatus // always three: identity, fast, slow
	IdentityRead bool         // every identity block read OK at least once since process start
	Link         Link
	Minutes      [60]MinuteBucket // index = UTC minute past the hour of the request start
	Oddities     []Oddity
}
func (s *Snapshot) Tier(t stream.Tier) TierStatus
func (s *Snapshot) Ready(now time.Time) (bool, string)
func (s *Snapshot) Stale(r Raw, now time.Time) bool

// ---- internal/poller (Tasks 6–7) ----
type Conn interface {
	ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
	Close() error
}
type DialFunc func(ctx context.Context) (Conn, error)
type Options struct {
	Dial                       DialFunc
	FastInterval, SlowInterval time.Duration
	Pace                       time.Duration
	Log                        *slog.Logger // nil → slog.New(slog.DiscardHandler)
}
func New(opts Options) (*Poller, error)
func (p *Poller) Run(ctx context.Context)            // blocks until ctx ends; call once
func (p *Poller) Snapshot() *telemetry.Snapshot      // never nil; immutable

// ---- internal/mockdevice (Task 8) ----
func (s *Server) SetWords(words map[uint16]uint16)
func (s *Server) SetDelay(d time.Duration)
func (s *Server) DropNext()
func (s *Server) SetRefuse(on bool)

// ---- internal/server (Task 9) ----
type SnapshotSource interface{ Snapshot() *telemetry.Snapshot }
type Options struct { Mode string; Started time.Time; Now func() time.Time }
func NewServer(log *slog.Logger, src SnapshotSource, opts Options) http.Handler

// ---- internal/cmd (Task 10) ----
// Hooks gains: OnServe func(httpAddr string)
func runServe(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer, fl serveFlags, hooks Hooks) error
func dialFunc(addr string, unitID uint8, timeout time.Duration) poller.DialFunc
```

## Rulings on design ambiguities

The spec leaves these open; the plan decides them. Reviewers hold tasks to these.

1. Span error sentinel is `stream.ErrSpan`; `DecodeSpan` checks the span first, then the word count.
2. `Masked` on a sensitive string masks every byte from index 4 of `v.Text` (the trimmed text), so `Encode(reg, Masked(reg, Decode(...)))` reproduces today's `mask` byte for byte.
3. `Tier` and `PollBlock` live in `stream` because `PollPlan` returns them.
4. Typed integers are `*int64`, floats `*float64`, strings `*string`, the on-grid flag `*bool`, device time `*time.Time` (UTC). Fault and error codes are `[]int64` of the non-zero codes in code order; nil when none.
5. `Table` (mutable, pure) lives in `telemetry` so the poller and every test build raw rows the same way; the poller owns the only live `Table` and publishes `Rows()` copies.
6. Oddities are checked on decoded, unmasked fields at read time (the poller calls `OddityLog.Check`); the cap is `MaxOddities = 32`, evicting the entry with the oldest `LastSeen` when a new (register, kind) arrives at the cap.
7. `Ready` reasons, verbatim: `identity not read`, `fast tier never completed`, `fast tier stale <age>` where `<age>` is `now.Sub(LastComplete).Truncate(time.Second).String()` (e.g. `42s`); ready gives `true, "ready"`. Stale means age **strictly greater** than 3 × interval.
8. `Poller.Run` returns nothing; it returns when `ctx` ends, after closing the connection.
9. Backoff: `attempts` counts dials since the last reset; before each dial the poller waits `[0, 1s, 2s, 4s, 8s, 16s, 30s][min(attempts, 6)]`; `attempts` is incremented by every dial (success or failure) and reset to 0 once a connection has completed its full first sweep: an identity pass, a fast pass and a slow pass (each complete when its queue drains, exceptions included). So: dials at start are immediate, a refused device gets 0, 1, 2, 4, 8, 16, 30, 30 s gaps, a healthy connection lost after its full sweep is redialled at once, and a device that answers one read then drops, or whose slow pass always loses the connection, keeps backing off. (Tightened twice in review: resetting on a connection's first good read allowed a redial loop; resetting after the identity and first fast passes still redialled at once, forever, a link that always died in its first slow pass.) The end of the last response is kept on the `Poller`, so `POLL_PACE` also applies to the first request after a reconnect.
10. On connection loss, every tier with a pass in progress (its queue non-empty, or the failing block's tier) gets `Partial++`; the identity retry list is cleared along with the queues.
11. An identity block that fails with an exception leaves the queue and joins a retry list; each fast tick (while connected) re-queues the retry list. The identity pass counts as complete when its queue drains.
12. Tickers are created per connection (`time.NewTicker` in the session, stopped on exit), which is the per-connect reset. The hourly summary ticker is created once in `Run`.
13. Task 6 builds the whole loop, including loss handling and backoff; Task 7 adds observability (timeout/transport counters, slow reads, buckets, last error, logging, summary, oddities). The caller's titles for 6 and 7 are kept but the split is by this line.
14. Log messages are fixed strings: `connected`, `connection lost`, `dial failed`, `slow read`, `block exception`, `block recovered`, `tier overrun`, `odd value`, `hourly summary`, `serve starting` (key `config`), `serve listening` (key `http_addr`), `serve stopping` (no keys), `status page render failed` (key `err`, Error level), `http shutdown failed` (key `err`, Warn level). Poller keys are given in Task 7; the `serve` and server messages in Tasks 9 and 10.
15. `/readyz` bodies: `ready\n` (200) and `not ready: <reason>\n` (503); `/healthz` body `ok\n`; all `text/plain; charset=utf-8`. `GET` routes also answer `HEAD`; other methods get 405.
16. HTTP shutdown timeout is 5 s; `serve` has `ReadHeaderTimeout` 5 s, `ReadTimeout` 10 s, `WriteTimeout` 10 s, `IdleTimeout` 60 s, `MaxHeaderBytes` 16 KiB.
17. Product docs and REQUIREMENTS land in Task 12 as the task order requires, not per task; Task 12 reconciles every earlier task.

---

### Task 1: stream — `RegistersIn`, `DecodeSpan`

**Files:**
- Create: `internal/stream/span.go`, `internal/stream/span_test.go` (package `stream_test`)

**Interfaces:**
- Consumes: existing `Span`, `Register`, `Value`, `ByAddress`, `Decode`, `ErrWordCount`, `WriteOnly`.
- Produces: `ErrSpan`, `Field`, `RegistersIn(Span) ([]Register, error)`, `DecodeSpan(Span, []uint16) ([]Field, error)`, `(Span) String() string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestRegistersInTilesSpan(t *testing.T) {
	regs, err := stream.RegistersIn(stream.Span{Start: 40015, Count: 9})
	if err != nil {
		t.Fatalf("RegistersIn: %v", err)
	}
	var names []string
	for _, r := range regs {
		names = append(names, r.Name)
	}
	if want := []string{"manufacturer", "inverter_active_power"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestRegistersInRejects(t *testing.T) {
	for name, s := range map[string]stream.Span{
		"splits serial":      {Start: 40004, Count: 4},
		"starts mid-register": {Start: 40005, Count: 1},
		"covers gap 40003":   {Start: 40002, Count: 2},
		"write-only":         {Start: 40608, Count: 1},
		"runs past end":      {Start: 40594, Count: 3},
		"empty":              {Start: 40002, Count: 0},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := stream.RegistersIn(s); !errors.Is(err, stream.ErrSpan) {
				t.Errorf("err = %v, want ErrSpan", err)
			}
		})
	}
}

func TestDecodeSpanBypassBlock(t *testing.T) {
	// 49217x4: grid_status u16, bypass_ac1_power float32, bypass_ac1_switch u16.
	fields, err := stream.DecodeSpan(stream.Span{Start: 49217, Count: 4}, []uint16{1, 0xC30B, 0x7422, 1})
	// want 3 fields: grid_status Int 1; bypass_ac1_power Float ≈ -139.45 (tolerance 0.01); bypass_ac1_switch Int 1
}

func TestDecodeSpanWordCount(t *testing.T) {
	_, err := stream.DecodeSpan(stream.Span{Start: 40594, Count: 2}, []uint16{1, 2, 3})
	// errors.Is(err, stream.ErrWordCount)
}

func TestDecodeSpanBadSpan(t *testing.T) {
	_, err := stream.DecodeSpan(stream.Span{Start: 40004, Count: 4}, make([]uint16, 4))
	// errors.Is(err, stream.ErrSpan)
}

func TestSpanString(t *testing.T) {
	// stream.Span{Start: 40594, Count: 2}.String() == "40594x2"
}
```

- [ ] **Step 2: Run** `go test ./internal/stream/ -run 'RegistersIn|DecodeSpan|SpanString'` — expected: FAIL, undefined `stream.RegistersIn`.

- [ ] **Step 3: Implement in `internal/stream/span.go`**

`RegistersIn` walks from `s.Start`: each address must be the start of a register (`ByAddress`) that is not `WriteOnly`; advance by `reg.Words`; the walk must land exactly on `s.Start+s.Count` (compare as `int`). `Count == 0` is an error. Every error wraps `ErrSpan` and names the span and the offending address. `DecodeSpan` calls `RegistersIn`, then checks `len(words) == int(s.Count)` (wrapping `ErrWordCount`), then `Decode`s each register's sub-slice. `Field` gets a doc block ("one register of a block read and its decoded value"). Update the package doc in `register.go` with one sentence naming `RegistersIn` and `DecodeSpan`.

- [ ] **Step 4: Run** `go test ./internal/stream/` — expected: PASS.

- [ ] **Step 5: Verify** — Global Constraints per-task verification.

- [ ] **Step 6: Commit** — `feat(stream): decode a block read into fields with RegistersIn and DecodeSpan`

---

### Task 2: stream — `Masked` and `PollPlan`

**Files:**
- Create: `internal/stream/mask.go`, `internal/stream/mask_test.go`, `internal/stream/plan.go`, `internal/stream/plan_test.go` (tests in `stream_test`)
- Modify: `internal/stream/fixture.go` (`mask` only)

**Interfaces:**
- Consumes: `RegistersIn`, `Span` (Task 1); `Blocks`, `All`, `Encode`, `Decode`, `serialPrefix`.
- Produces: `Masked(Register, Value) Value`; `Tier`, `TierIdentity`, `TierFast`, `TierSlow`, `(Tier) String()`; `PollBlock{Span, Tier, Registers}`; `PollPlan() ([]PollBlock, error)`.

- [ ] **Step 1: Write the failing `Masked` tests**

```go
func TestMaskedSerial(t *testing.T) {
	reg, _ := stream.ByName("serial_number")
	got := stream.Masked(reg, stream.Value{Type: stream.String, Text: "ES22SYNTH0000001"})
	// got.Text == "ES22XXXXXXXXXXXX", got.Type == stream.String
}
func TestMaskedShortSerial(t *testing.T)     // "ES2" stays "ES2"; "ES22\x07ab" → "ES22XXX"
func TestMaskedGroupIDIsZeroOfType(t *testing.T) {
	reg, _ := stream.ByName("system_group_id")
	got := stream.Masked(reg, stream.Value{Type: stream.U32, Int: 123456})
	// got == stream.Value{Type: stream.U32}; stream.Encode(reg, got) succeeds and returns [0 0]
}
func TestMaskedLeavesNonSensitive(t *testing.T) // manufacturer "EcoFlow" unchanged
func TestMaskedMatchesRedact(t *testing.T)
// For every sensitive register in All(): build words with Encode (strings "ES22SYNTH0000001",
// ints 0xDEADBEEF clipped to type), redact a one-Read Fixture, and assert the redacted words
// equal Encode(reg, Masked(reg, Decode(reg, words))).
```

- [ ] **Step 2: Write the failing plan tests**

```go
func TestPollPlanGolden(t *testing.T) {
	type triple struct {
		start, count uint16
		tier         stream.Tier
	}
	I, F, S := stream.TierIdentity, stream.TierFast, stream.TierSlow
	want := []triple{
		{40002, 1, I}, {40004, 10, I}, {40015, 9, F}, {40514, 2, S}, {40518, 10, F},
		{40536, 1, S}, {40540, 2, S}, {40546, 4, S}, {40552, 2, S}, {40594, 2, F},
		{42049, 11, S}, {42081, 4, S}, {42161, 2, S}, {42177, 2, S}, {42225, 2, S},
		{42241, 2, S}, {42257, 2, S}, {44097, 6, S}, {44609, 2, S}, {44865, 6, F},
		{45121, 2, S}, {45633, 21, S}, {48209, 11, S}, {48453, 8, F}, {48705, 8, S},
		{48961, 3, S}, {48977, 24, S}, {49217, 4, F},
	}
	plan, err := stream.PollPlan()
	// err == nil; len(plan) == 28; plan[i] matches want[i] field by field
}

func TestPollPlanInvariants(t *testing.T)
// - spans (with Label) equal stream.Blocks() exactly
// - every non-write-only register of All() appears in exactly one block's Registers (93 total)
// - each block's Registers equal RegistersIn(block.Span)
// - no span covers 40608
// - word totals per tier: identity 11, fast 39, slow 113

func TestTierString(t *testing.T) // "identity", "fast", "slow", and Tier(9).String() == "tier(9)"
```

- [ ] **Step 3: Run** `go test ./internal/stream/ -run 'Masked|PollPlan|TierString'` — expected: FAIL, undefined `stream.Masked`.

- [ ] **Step 4: Implement**

`mask.go`: `Masked` — non-sensitive: return `v`; sensitive `String`: bytes of `v.Text`, every byte from index `serialPrefix` replaced with `'X'`; any other sensitive register: `Value{Type: reg.Type}`. Doc block states the rule and that `Fixture.Redact` and the telemetry snapshot share it.

`fixture.go`: `mask(reg, words)` becomes decode, then `return Encode(reg, Masked(reg, v))`. Every existing redaction test stays unchanged and green.

`plan.go`: `Tier` with doc block and `String` (fallback `tier(%d)`). `PollPlan` iterates `Blocks()`, calls `RegistersIn` (returning its error wrapped `stream: poll plan: %w`), then assigns the tier: **fast** if any register has `Group == GroupLive`; else **identity** if every register's name is in the once-set `phase_type`, `serial_number`, `firmware_version`; else **slow**. The doc block explains why `utc_time` and topology (44097) are slow and that three fast blocks carry one non-live register each (`manufacturer`, `time_zone`, `bypass_ac1_switch`).

- [ ] **Step 5: Run** `go test ./internal/stream/` — expected: PASS, including every pre-existing fixture test.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit** — `feat(stream): add the tiered poll plan and value-level masking`

---

### Task 3: config — poll intervals, pace and HTTP address

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`, `.env.dist`

**Interfaces:**
- Produces: `Config.PollFastInterval`, `Config.PollSlowInterval`, `Config.PollPace` (`time.Duration`), `Config.HTTPAddr` (`string`), read in every mode.

| Variable | Default | Rule | Error text (exact) |
|---|---|---|---|
| `POLL_FAST_INTERVAL` | `5s` | Go duration, 2 s ≤ d ≤ 1 min (owner's floor, 2026-12-07) | `POLL_FAST_INTERVAL %q: want a Go duration from 2s to 1m0s` |
| `POLL_SLOW_INTERVAL` | `60s` | Go duration, effective fast ≤ d ≤ 1 h | `POLL_SLOW_INTERVAL %q: want a Go duration from POLL_FAST_INTERVAL to 1h0m0s` |
| `POLL_PACE` | `100ms` | Go duration, 0 ≤ d ≤ 1 s | `POLL_PACE %q: want a Go duration from 0s to 1s` |
| `HTTP_ADDR` | `:8080` | `net.SplitHostPort` succeeds; port is decimal 0–65535; empty host = all interfaces | `HTTP_ADDR %q: want host:port, such as :8080 or 127.0.0.1:8080` |

"Effective fast" is the parsed fast value, or the default when fast is unset or invalid. Errors join with the rest (`errors.Join`), as today.

- [ ] **Step 1: Write the failing tests**

Extend the `want` of both full-struct comparisons in `internal/config/config_test.go` — `TestLoadDefaults` and `TestLoadParsesLiveValues` — with `PollFastInterval: 5 * time.Second, PollSlowInterval: time.Minute, PollPace: 100 * time.Millisecond, HTTPAddr: ":8080"` (both break otherwise, since the new defaults are non-zero). Add:

```go
func TestLoadPollAndHTTP(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"POLL_FAST_INTERVAL": "2s", "POLL_SLOW_INTERVAL": "1h", "POLL_PACE": "0", "HTTP_ADDR": "127.0.0.1:0",
	}))
	// err == nil; fields 2s, 1h, 0, "127.0.0.1:0"
}

func TestLoadPollAndHTTPInvalid(t *testing.T) {
	for _, tc := range []struct{ key, val, mention string }{
		{"POLL_FAST_INTERVAL", "1s", "POLL_FAST_INTERVAL"},
		{"POLL_FAST_INTERVAL", "1999ms", "POLL_FAST_INTERVAL"},
		{"POLL_FAST_INTERVAL", "61s", "POLL_FAST_INTERVAL"},
		{"POLL_FAST_INTERVAL", "fast", "POLL_FAST_INTERVAL"},
		{"POLL_SLOW_INTERVAL", "4s", "POLL_SLOW_INTERVAL"},   // below default fast 5s
		{"POLL_SLOW_INTERVAL", "61m", "POLL_SLOW_INTERVAL"},
		{"POLL_PACE", "-1ms", "POLL_PACE"},
		{"POLL_PACE", "1001ms", "POLL_PACE"},
		{"HTTP_ADDR", "8080", "HTTP_ADDR"},
		{"HTTP_ADDR", ":http", "HTTP_ADDR"},
		{"HTTP_ADDR", ":65536", "HTTP_ADDR"},
	} {
		// t.Run(tc.key+"="+tc.val): Load returns nil config and wantErrMentions(err, tc.mention)
	}
}

func TestLoadSlowBelowFast(t *testing.T)     // FAST=30s SLOW=20s → error mentions POLL_SLOW_INTERVAL
func TestLoadPollValidatedInMockMode(t *testing.T) // MODE=mock, POLL_PACE=2s → error
func TestLogValueIncludesPollAndHTTP(t *testing.T)
// text-handler output of slog.Info("x", "config", cfg) contains poll_fast_interval=5s,
// poll_slow_interval=1m0s, poll_pace=100ms, http_addr=:8080 and still device_host=REDACTED
```

- [ ] **Step 2: Run** `go test ./internal/config/` — expected: FAIL (unknown fields).

- [ ] **Step 3: Implement** — defaults as constants beside the existing ones; a `loadPolling(getenv) []error` method reading the four variables in every mode; `LogValue` appends `poll_fast_interval`, `poll_slow_interval`, `poll_pace` (`slog.Duration`) and `http_addr` (`slog.String`, not redacted: it is the daemon's own address). Update the `Config` doc block. Error texts exactly as the table.

- [ ] **Step 4: `.env.dist`** — a new `# --- Polling and HTTP ---` section after Device with the four variables at their defaults, each with a one-line comment giving its range; `HTTP_ADDR`'s comment says an empty host listens on all interfaces and the status page is unauthenticated.

- [ ] **Step 5: Run** `go test ./internal/config/` — expected: PASS.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit** — `feat(config): add poll intervals, pace and HTTP address`

---

### Task 4: telemetry — raw table and typed core

**Files:**
- Create: `internal/telemetry/doc.go`, `raw.go`, `reading.go`, `raw_test.go`, `reading_test.go` (tests in `telemetry_test`)

**Interfaces:**
- Consumes: `stream.PollPlan`, `stream.PollBlock`, `stream.Field`, `stream.DecodeSpan`, `stream.Masked`, `stream.FirmwareVersion`, `stream.ReadFile`, `(*stream.Fixture).WordMap` (Tasks 1–2).
- Produces: `Raw`, `Table`, `NewTable`, `(*Table).Update`, `(*Table).Fail`, `(*Table).Rows`, `Reading` and its structs, `Build`, `Sources` — exactly as in "Interfaces fixed by this plan".

Typed core (`reading.go`), each pointer nil when never read or (floats) NaN/±Inf:

```go
type Identity struct{ Manufacturer, FirmwareVersion *string; PhaseType *int64 }
type System struct{ DeviceTime *time.Time; DeviceCount, MasterFlag, OnlineDeviceCount, OnlinePackCount *int64 }
type Battery struct {
	SOC *int64; PowerW *float64; FullCapacityWh *int64; Pack1SOC, Pack1SOH *int64
	CellTempMinC, CellTempMaxC *float64; CellVoltageMinMV, CellVoltageMaxMV *int64
}
type Grid struct{ PowerW *float64; OnGrid *bool }
type Inverter struct{ ActivePowerW *int64; FrequencyHz *float64 }
type Home struct{ ConsumptionW *float64 }
type Energy struct{ GridImportKWh, GridExportKWh, BatteryChargeKWh, BatteryDischargeKWh, SolarKWh, HomeConsumptionKWh *float64 }
type Faults struct{ SystemFaultCount *int64; SystemFaultCodes []int64; DeviceErrorCount *int64; DeviceErrorCodes []int64 }
type Settings struct{ BackupReservePct, SOCLowerLimitPct, SOCUpperLimitPct, BreakerCapacityA, LEDBrightnessPct *int64 }
```

Sources, in this order (55): `manufacturer`, `firmware_version`, `phase_type`, `utc_time`, `system_device_count`, `master_flag`, `online_device_count`, `online_pack_count`, `system_soc`, `battery_power`, `battery_full_capacity`, `pack1_soc`, `pack1_soh`, `cell_temperature_min`, `cell_temperature_max`, `cell_voltage_min`, `cell_voltage_max`, `grid_power`, `grid_status`, `inverter_active_power`, `inverter_frequency`, `system_consumption_power`, the six `energy_*`, `system_fault_count`, `system_fault_code_1`…`_10`, `device_error_count`, `device_error_code_1`…`_10`, `backup_reserve`, `soc_lower_limit`, `soc_upper_limit`, `breaker_capacity`, `led_brightness`.

Mappings that are not a plain copy: `manufacturer` → `Value.String()` (sanitised, never `Text`); `firmware_version` → `stream.FirmwareVersion(uint32(v.Int))`; `utc_time` → `time.Unix(v.Int, 0).UTC()`; `grid_status` 0 → `false`, 1 → `true`, anything else nil; fault/error codes append only when non-zero.

- [ ] **Step 1: Write the failing tests**

`raw_test.go`:
```go
func TestNewTableNeverRead(t *testing.T)
// NewTable(plan).Rows(): 93 rows, strictly ascending addresses, every ReadAt zero and Err "",
// row tiers match their blocks (manufacturer → TierFast, utc_time → TierSlow, phase_type → TierIdentity)

func TestTableUpdateMasksAndFail(t *testing.T)
// Update with DecodeSpan(40004x10) of Encode("ES22SYNTH0000001") + firmware words at time T:
//   serial row Value.Text == "ES22XXXXXXXXXXXX", ReadAt == T, Err == "".
// Fail(40004x10 span, "exception 2"): Err set on both rows; Value and ReadAt unchanged.
// A later Update clears Err.
// Rows() returns a copy: mutating it does not change the next Rows().
```

`reading_test.go`:
```go
// fixtureRows decodes the committed capture through the plan, as the poller would.
func fixtureRows(t *testing.T, at time.Time) []telemetry.Raw {
	t.Helper()
	f, err := stream.ReadFile("../stream/testdata/ac5000-capture.json")
	if err != nil {
		t.Fatal(err)
	}
	words := f.WordMap()
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatal(err)
	}
	tbl := telemetry.NewTable(plan)
	for _, b := range plan {
		ws := make([]uint16, b.Span.Count)
		for i := range ws {
			ws[i] = words[b.Span.Start+uint16(i)]
		}
		fields, err := stream.DecodeSpan(b.Span, ws)
		if err != nil {
			t.Fatal(err)
		}
		tbl.Update(fields, at)
	}
	return tbl.Rows()
}

func TestBuildFromRealCapture(t *testing.T)
// r := telemetry.Build(fixtureRows(t, at)). Expect (floats within 1e-3):
// Identity: Manufacturer "EcoFlow", FirmwareVersion "1.1.7.34", PhaseType 2
// System: DeviceTime 2026-12-06T13:27:29Z (Unix 1796563649), DeviceCount 1, MasterFlag 1,
//         OnlineDeviceCount 1, OnlinePackCount 1
// Battery: SOC 56, PowerW -139, FullCapacityWh 5008, Pack1SOC 56, Pack1SOH 100,
//          CellTempMinC 18, CellTempMaxC 21, CellVoltageMinMV 3273, CellVoltageMaxMV 3276
// Grid: PowerW 8, OnGrid true; Inverter: ActivePowerW 147, FrequencyHz 50.07
// Home: ConsumptionW 142
// Energy: 7.443, 0.204, 4.651, 6.489, 0, 9.077
// Faults: both counts 0, both code slices empty
// Settings: BackupReservePct 40, SOCLowerLimitPct 0, SOCUpperLimitPct 100, BreakerCapacityA 63, LEDBrightnessPct 100

func TestSourcesAreConfirmedAndNotRawOnly(t *testing.T)
// len(Sources()) == 55, no duplicates; every name exists, has Status Confirmed, is not Sensitive,
// and is not in this raw-only list: bypass_ac1_power, bypass_ac1_switch, phase_a_active_power,
// phase_b_active_power, phase_c_active_power, pv_power, pv1_power..pv4_power, the eight limits
// battery_charge_limit..grid_port_input_limit, max_active_output_power, max_active_input_power,
// charge_capability, discharge_capability, time_zone, host_election_priority, control_point,
// battery_target_power, meter_target_power, inverter_target_power, grid_port_target_power,
// every pack2_*/pack3_* register, serial_number, pack1_serial_number, system_group_id.
// 55 + that list's 38 == 93.

func TestBuildNeverReadIsNil(t *testing.T)    // Build(NewTable(plan).Rows()): every pointer nil, slices nil
func TestBuildNonFiniteIsNil(t *testing.T)    // battery_power NaN and grid_power +Inf rows → PowerW nil both; 0 W → non-nil 0
func TestBuildGridStatusUnknownIsNil(t *testing.T) // grid_status 2 → OnGrid nil
func TestBuildSanitisesStrings(t *testing.T)  // manufacturer Text "Eco\x07<b>" → "Eco?<b>"
func TestBuildFaultCodes(t *testing.T)        // codes 3 and 7 = 12, 99 → SystemFaultCodes [12 99]
```

- [ ] **Step 2: Run** `go test ./internal/telemetry/` — expected: FAIL, package has no Go files.

- [ ] **Step 3: Implement**

`doc.go`: package doc — what the package holds (raw view, typed core, snapshot), that it is pure (no I/O, no goroutines; imports only `stream`), the sign convention stated once (battery + charge / − discharge; grid + import / − export; inverter + generation / − charge; nothing re-signed), and the recorded hypothesis: in two samples `inverter_active_power` ≈ `system_consumption_power` + `grid_power` (134 = 140 + (−6); 147 ≈ 142 + 8), which would make `grid_power` positive when exporting; nothing relies on it.

`raw.go`: `Table` keeps `rows []Raw` and `index map[uint16]int`. `Update` looks each field up by `Register.Address` and sets `Value: stream.Masked(f.Register, f.Value)`, `ReadAt: at`, `Err: ""`. `Fail` sets `Err` on rows with `Start ≤ Address < Start+Count`.

`reading.go`: a package-level table `var sources = []source{{name: "manufacturer", set: func(r *Reading, v stream.Value) {...}}, ...}` in the order above; `Sources()` returns its names; `Build` indexes rows by name, skips never-read rows (`ReadAt.IsZero()`), and calls `set`. Float setters skip `math.IsNaN`/`math.IsInf`.

- [ ] **Step 4: Run** `go test ./internal/telemetry/` — expected: PASS.

- [ ] **Step 5: Verify** — per-task verification plus the import check (telemetry imports only `stream`).

- [ ] **Step 6: Commit** — `feat(telemetry): add the raw table and the typed reading core`

---

### Task 5: telemetry — snapshot, tier status, readiness, oddities

**Files:**
- Create: `internal/telemetry/snapshot.go`, `oddity.go`, `snapshot_test.go`, `oddity_test.go`

**Interfaces:**
- Consumes: Task 4's `Raw`, `Reading`; `stream.Tier`, `stream.Span`, `stream.Field`.
- Produces: `StaleFactor`, `SlowReadThreshold`, `MaxOddities`, `LinkState` (+ `String`), `Link`, `SlowRead`, `TierStatus`, `MinuteBucket`, `Snapshot`, `(*Snapshot).Tier/Ready/Stale`, `OddityKind` constants, `Oddity`, `OddityLog`, `NewOddityLog`, `(*OddityLog).Check/Recent` — exactly as in "Interfaces fixed by this plan". Server tests (Task 9) build `Snapshot` literals directly, so every field stays exported.

- [ ] **Step 1: Write the failing tests**

```go
func TestReady(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	snap := func(identity bool, lastFast time.Time) *telemetry.Snapshot {
		return &telemetry.Snapshot{
			IdentityRead: identity,
			Tiers: []telemetry.TierStatus{
				{Tier: stream.TierIdentity},
				{Tier: stream.TierFast, Interval: 5 * time.Second, LastComplete: lastFast},
				{Tier: stream.TierSlow, Interval: time.Minute},
			},
			Link: telemetry.Link{State: telemetry.LinkBackoff},
		}
	}
	for _, tc := range []struct {
		name   string
		s      *telemetry.Snapshot
		now    time.Time
		ok     bool
		reason string
	}{
		{"identity not read", snap(false, t0), t0, false, "identity not read"},
		{"fast never completed", snap(true, time.Time{}), t0, false, "fast tier never completed"},
		{"fresh, link in backoff", snap(true, t0), t0.Add(15 * time.Second), true, "ready"},
		{"stale", snap(true, t0), t0.Add(42*time.Second + 300*time.Millisecond), false, "fast tier stale 42s"},
	} {
		// t.Run: ok, reason := tc.s.Ready(tc.now) match
	}
}
// Identity read on an earlier connection: Link.Connections 3, IdentityRead true → ready (covered by the
// backoff case: readiness ignores link state).

func TestStale(t *testing.T)
// rows: never read (ReadAt zero) → false; identity row read a day ago → false;
// fast row age 15s → false (exactly 3×5s is not stale); 15s+1ns → true; slow row age 3m1s → true.

func TestSnapshotTier(t *testing.T) // returns the matching TierStatus; unknown tier → zero TierStatus

func TestLinkStateString(t *testing.T) // connecting, connected, backoff; LinkState(9) → "link_state(9)"

func TestOddityChecks(t *testing.T)
// fields built with stream.ByName + Value; Check at t0 returns one Oddity each, Kind as named:
// battery_power NaN → OddNotFinite; system_soc 101 → OddSOCRange; pack1_soc 101 → OddSOCRange;
// grid_status 2 → OddGridStatus; inverter_frequency 44.9 and 65.1 → OddFrequencyRange;
// inverter_frequency 45 and 65 → none; system_soc 100 → none; time_zone (not checked) → none.

func TestOddityEnergyDecrease(t *testing.T)
// Check(energy_grid_import 10.0, t0) → none; Check(9.5, t1) → OddEnergyDecrease;
// Check(9.6, t2) → none (compared with the previous successful reading, 9.5).

func TestOddityFirstOccurrenceOnly(t *testing.T)
// same (register, kind) at t0, t1, t2: Check returns it only at t0; Recent() has one entry,
// Count 3, FirstSeen t0, LastSeen t2, Value the latest Value.String().

func TestOddityCap(t *testing.T)
// MaxOddities+1 distinct (register, kind) pairs → Recent() has MaxOddities entries and the one
// with the oldest LastSeen is gone; Recent() returns a copy.
```

- [ ] **Step 2: Run** `go test ./internal/telemetry/` — expected: FAIL, undefined `telemetry.Snapshot`.

- [ ] **Step 3: Implement** per Rulings 6 and 7. Range rules: SoC (`system_soc`, `pack1_soc`) outside 0–100; `grid_status` not 0 or 1; `inverter_frequency` outside 45–65 Hz inclusive bounds OK; NaN/±Inf on any `Float32` register; any `energy_*` lower than the previous value `Check` saw for it (the log keeps `last map[string]float64`, never reset, so the comparison holds across reconnects). Doc blocks state: a snapshot is immutable once published; `Minutes` counts slow successful reads (≥ `SlowReadThreshold`) and failures (timeouts, transport and protocol errors) by the request's UTC start minute, never exceptions or dial failures.

- [ ] **Step 4: Run** `go test ./internal/telemetry/` — expected: PASS.

- [ ] **Step 5: Verify** — per-task verification plus the import check.

- [ ] **Step 6: Commit** — `feat(telemetry): add the snapshot, readiness, staleness and oddities`

---

### Task 6: poller — scheduling, loss handling and backoff

**Files:**
- Create: `internal/poller/poller.go`, `schedule.go`, `link.go`, `fake_test.go`, `schedule_test.go`, `link_test.go` (internal tests in package `poller`; assert through `Snapshot()` and the fake's records, not private fields)

**Interfaces:**
- Consumes: `stream.PollPlan`, `stream.PollBlock`, `stream.DecodeSpan`, `stream.Tier*` (Tasks 1–2); `telemetry.Table`, `telemetry.Build`, `telemetry.Snapshot`, `TierStatus`, `Link`, `LinkState*` (Tasks 4–5).
- Produces: `Conn`, `DialFunc`, `Options`, `New`, `(*Poller).Run`, `(*Poller).Snapshot` as fixed above. Task 7 adds observability inside the same loop; Task 10 calls `New` and `Run`.

`New` validates: `Dial` non-nil; `FastInterval > 0`; `SlowInterval >= FastInterval`; `Pace >= 0`; else an error naming the field. It calls `stream.PollPlan()` (error returned wrapped `poller: %w`), builds the `Table`, and publishes an initial snapshot: all rows never read, three `TierStatus` (identity interval 0), `Link{State: LinkConnecting, Since: time.Now()}`. `Snapshot()` loads an `atomic.Pointer[telemetry.Snapshot]`.

The loop (algorithm the tests do not fully determine; follow it):

```
Run(ctx):
  for {
    conn := p.connect(ctx)          // nil only when ctx ended
    if conn == nil { return }
    p.session(ctx, conn)           // returns after closing conn: on loss or ctx end
    if ctx.Err() != nil { return }
  }

connect(ctx):
  for {
    if d := backoff(p.attempts); d > 0 { link = Backoff{Since: now, NextRetry: now+d}; publish; wait d or ctx }
    link = Connecting; publish
    p.attempts++
    c, err := p.dial(ctx)
    if ctx.Err() != nil { if c != nil { c.Close() }; return nil }
    if err != nil || c == nil { DialFailures++; continue }
    Connections++; link = Connected{Since: now}; publish; return c
  }

session(ctx, conn):
  defer conn.Close()
  fastT, slowT := time.NewTicker(fast), time.NewTicker(slow); defer Stop both   // Ruling 12
  queue[identity], queue[fast], queue[slow] = plan blocks of each tier; passStart[all] = now
  var lastEnd time.Time                                                        // zero: first read waits no pace
  for {
    drain ticks without blocking (select ... default): onTick(fast|slow)
    b, ok := head of first non-empty queue in identity, fast, slow order
    if !ok { block on ctx.Done / fastT.C / slowT.C; handle; continue }
    if !lastEnd.IsZero() && time.Until(lastEnd.Add(pace)) > 0 {
      block on ctx.Done / pace timer / fastT.C / slowT.C; handle; continue     // re-pick after any tick
    }
    start := time.Now(); words, err := conn.ReadHolding(ctx, b.Span.Start, b.Span.Count); lastEnd = time.Now()
    switch {
    case ctx.Err() != nil: return                                              // nothing counted
    case err is a Modbus exception (errors.As to interface{ ExceptionCode() uint8 }, code != 0):
      table.Fail(b.Span, err.Error()); tier.Exceptions++; link.Exceptions++
      pop b; if identity: move b to identityRetry
    case err != nil:
      table.Fail(b.Span, err.Error())                                          // Raw.Err is "" only after a successful read
      for each tier with a pass in progress (queue non-empty or b's tier): Partial++      // Ruling 10
      clear queues and identityRetry; publish; return                         // deferred Close runs before redial
    default:
      fields := DecodeSpan(b.Span, words) (a decode error is handled exactly like the err != nil branch, table.Fail included)
      table.Update(fields, lastEnd); link.Reads++; pop b
      if identity: identityOK[b.Span.Start] = true
      // Ruling 9: when a tier's queue drains, mark it passed for this session; once identity, fast and slow have all passed, p.attempts = 0
    }
    if queue[b.Tier] is now empty: tier.Passes++, LastComplete = lastEnd, LastDuration = lastEnd - passStart
    publish
  }

onTick(tier):
  if queue[tier] non-empty { Overruns++; return }                              // counted and dropped
  queue[tier] = plan blocks of tier; passStart[tier] = now
  if tier == fast && len(identityRetry) > 0 { queue[identity] = identityRetry; identityRetry = nil; passStart[identity] = now }
```

Task 7 adds the hourly ticker to this loop: to the non-blocking drain at the top **and** to every blocking `select` (idle wait, pace wait, backoff wait in `connect`).

`publish` builds a new `Snapshot` (`At: now`, `Rows: table.Rows()`, `Reading: telemetry.Build(rows)`, copied `Tiers`, `IdentityRead` = every identity block in `identityOK`, `Link`, and the Task 7 fields) and stores it. Nothing in the snapshot is shared with poller state.

`backoff(n int) time.Duration` returns `[]time.Duration{0, 1s, 2s, 4s, 8s, 16s, 30s}[min(n, 6)]`.

Fake (`fake_test.go`) — hand-written, in-bubble, no sockets:

```go
// outcome scripts one read of a block start. Zero outcome = success after the default latency.
type outcome struct {
	delay time.Duration // extra latency before answering (still a success)
	exc   uint8         // non-zero: answer with this Modbus exception
	stall time.Duration // sleep this long, then fail wrapping os.ErrDeadlineExceeded
	eof   bool          // fail with io.EOF
}
type fakeDevice struct {
	mu        sync.Mutex
	words     map[uint16]uint16  // mockdevice.Synthetic() by default
	latency   time.Duration      // default 30ms
	script    map[uint16][]outcome // popped per read of that start address
	stallAll  time.Duration      // >0: every read stalls this long then times out
	refuse    int                // refuse this many upcoming dials
	dials     []time.Time
	reads     []readRec          // {start uint16; begin, end time.Time; conn int}
	open      int                // conns currently open; dial fails the test if open > 0
}
func (d *fakeDevice) dial(ctx context.Context) (Conn, error)
type excErr uint8 // Error() "fake: exception N"; ExceptionCode() uint8
```

Every wait in the fake selects on `ctx.Done()` and then returns `fmt.Errorf("fake: %w", os.ErrDeadlineExceeded)` (as the real client turns cancellation into a past deadline); a scripted `stall` or `stallAll` fails with the same error. Its text is `fake: i/o timeout` (`os.ErrDeadlineExceeded.Error()` is `i/o timeout`), so tests match on `errors.Is(err, os.ErrDeadlineExceeded)` or the text `i/o timeout`, never `deadline exceeded`. The fake also records `maxOpen`, the highest `open` ever seen. Helper `start(t, d, opts) (p *Poller, stop func())` runs `p.Run(ctx)` in a goroutine with a cancellable `t.Context()`, and `stop` cancels, `synctest.Wait()`s and asserts `Run` returned. Helper `row(s, name) telemetry.Raw`. Defaults for tests: fast 5 s, slow 60 s, pace 100 ms, latency 30 ms. Every test runs inside `synctest.Test(t, func(t *testing.T) {...})` and advances time with `time.Sleep` + `synctest.Wait()`.

- [ ] **Step 1: Write the failing scheduling tests** (`schedule_test.go`)

- `TestPostConnectOrder` — reads after connect follow plan order identity (40002, 40004), fast (40015, 40518, 40594, 44865, 48453, 49217), slow (20 blocks ascending); after 4.9 s every tier has `Passes == 1`, every `Overruns == 0`, `IdentityRead` true, `Ready(now)` true.
- `TestTierTiming` — reads of 40015 begin at 0.26 s, then 5 s, 10 s, 15 s after start (exact under synctest: block *i* of the post-connect pass begins at `i × 130ms`); reads of 40514 begin at 1.04 s and again within [60 s, 61 s) (the fast pass due at the same 60 s instant goes first); 40002 is read once in 70 s.
- `TestFastPreemptsSlowAtBlockBoundary` — fast 2 s: the first read beginning at or after 2 s is 40015, it begins within latency + pace (≤ 130 ms) of the tick, the six fast blocks run back to back, then the slow pass resumes with the next slow block it had not read; slow `Passes` reaches 1 with `Partial == 0`.
- `TestPacing` — for consecutive reads on one connection, `next.begin − prev.end ≥ 100 ms`; with `Pace: 0` the gaps are 0.
- `TestSlowOverrun` — script `delay: 4s` on every slow block once: the slow pass takes > 60 s, slow `Overruns == 1`, 40514 is read exactly once before 120 s and again within [120 s, 121 s); fast `Overruns == 0`.
- `TestExceptionKeepsConnection` — first pass clean; script `exc: 2` for 44097 on its second read (about 62.3 s): after 65 s the 44097 rows keep their values and `ReadAt`, `Err` non-empty; slow `Exceptions == 1`, `Passes == 2`, `Partial == 0`; `Link.Connections == 1`; `Ready` true. At 125 s the rows' `Err` is "" again.
- `TestIdentityExceptionRetriedOnFastTicks` — script `exc: 2` three times for 40004: 40004 is read at connect, 5 s, 10 s, 15 s and not at 20 s; `IdentityRead` false at 14 s and true at 16 s; identity `Exceptions == 3`.
- `TestSnapshotConcurrentReaders` — two goroutines call `Snapshot()` in a loop (reading `Rows` and `Reading`) while 30 s elapse; each iteration ends with `time.Sleep(10 * time.Millisecond)` (a spinning goroutine never blocks, so the bubble's clock would never advance and the test would hang), and the readers exit when a done channel closes; run under `go test -race`. `Snapshot()` is never nil, including before `Run` starts.

- [ ] **Step 2: Write the failing link tests** (`link_test.go`)

- `TestStallClosesThenRedials` — script `stall: 5s` on 40594's second read: the conn is closed before the next dial (fake's `open` is 0 at dial), the redial is immediate, 40002 is read again on the new connection, the 40015 rows keep their earlier values until re-read, fast `Partial == 1`, `Connections == 2`.
- `TestDropMidPassAbandonsRest` — script `eof` on 42161's first read: slow blocks after 42161 are not read on connection 1; slow `Partial == 1`; rows before it keep values; all slow rows are read on connection 2.
- `TestNoOverrunsWhileDisconnected` — connect and finish the post-connect pass first; then script `eof` on the next 40015 read (the loss at time L) and set `refuse: 5`: redials fall at L, L+1, L+3, L+7, L+15 (all refused) and the next succeeds at L+31, an outage of about 31 s spanning six 5 s fast ticks. Assert no reads during the outage, every `Overruns == 0`, and a clean post-connect pass (identity, fast, slow) after it.
- `TestBackoffSchedule` — `refuse: 8`: dial times are 0, 1, 3, 7, 15, 31, 61, 91 s; the 9th at 121 s succeeds and reads; then script `eof` on the next 40015 read: the redial happens at the same instant (backoff reset), and if that redial is refused (`refuse: 1` set just before) the one after waits 1 s. `Link.State` is `LinkBackoff` with `NextRetry` = `Since` + gap while waiting; `DialFailures == 8` before 121 s.
- `TestDialOKReadsTimeOutBackoffGrows` — `stallAll: 5s`: dial times 0, 6, 13, 22 s (gap after each failed connection 1, 2, 4 s).
- `TestNeverTwoConnections` — one synctest run that scripts a `stall: 5s`, then an `eof` on the next connection, then `refuse: 2`, and runs until a connection is healthy again; assert the fake's `maxOpen == 1` and that every recorded dial saw `open == 0`. The in-fake check (`fakeDevice.dial` fails the test on a dial while `open > 0`) stays as well, so every other test also enforces it.
- `TestShutdownDuringStalledRead` — `stallAll: 5s`, cancel at 2 s: `Run` returns at 2 s, the conn is closed, no tier `Partial` changed, no further dial.
- `TestShutdownDuringBackoff` — `refuse: 100`, cancel at 20 s (waiting for the 31 s dial): `Run` returns at 20 s, dial count 5.
- `TestNewValidates` — nil `Dial`, `FastInterval` 0, `SlowInterval < FastInterval`, negative `Pace` each return an error.

- [ ] **Step 3: Run** `go test ./internal/poller/` — expected: FAIL, undefined `New`.

- [ ] **Step 4: Implement** `poller.go` (types, `New`, `Run`, `Snapshot`, `publish`), `schedule.go` (`session`, queues, `onTick`, pass accounting), `link.go` (`connect`, `backoff`, exception detection). Package doc: one goroutine owns the one connection; the poller never imports `modbus`; it never holds two connections; time comes from `time` (faked by `synctest` in tests).

- [ ] **Step 5: Run** `go test -race ./internal/poller/` — expected: PASS.

- [ ] **Step 6: Verify** — per-task verification plus the import check (no `internal/modbus`).

- [ ] **Step 7: Commit** — `feat(poller): add the tiered poll loop with reconnect and backoff`

---

### Task 7: poller — failure accounting, minute buckets, logging, summary and oddities

**Files:**
- Create: `internal/poller/observe.go`, `internal/poller/observe_test.go`
- Modify: `internal/poller/poller.go`, `schedule.go`, `link.go` (call the observe hooks)

**Interfaces:**
- Consumes: Task 6's loop and fake; `telemetry.Link`, `SlowRead`, `MinuteBucket`, `SlowReadThreshold`, `OddityLog`, `NewOddityLog`, `Oddity` (Task 5).
- Produces: snapshot fields `Link.Timeouts`, `TransportErrors`, `SlowReads`, `Slowest`, `LastError`, `LastErrorAt`, `Minutes`, `Oddities` filled; the log lines below. No new exported API.

Classification of a failed read, in order (extends Task 6's switch): (1) `ctx.Err() != nil` → stop, count nothing; (2) Modbus exception → as Task 6, plus logging; (3) `errors.Is(err, os.ErrDeadlineExceeded)` → `Timeouts++`; (4) anything else → `TransportErrors++`. Cases 3–4 also set `LastError` (`err.Error()`), `LastErrorAt`, `Minutes[start.UTC().Minute()].Failures++`. A successful read with `lastEnd − start ≥ SlowReadThreshold` → `SlowReads++`, `Minutes[...].Slow++`, and `Slowest` updated when longer. Dial failures set `LastError` but are not bucketed.

Logging (exact messages, keys, levels):

| Message | Level | Keys | When |
|---|---|---|---|
| `connected` | Info | `connection`, `attempts`, `outage` | each successful dial; `outage` = time since the loss (or since `Run` began) |
| `connection lost` | Warn | `kind` (`timeout`\|`transport`), `block` (`Span.String()`), `tier`, `duration`, `minute`, `err` | cases 3–4 |
| `dial failed` | Warn first of an outage, then Warn again when ≥ 5 min since the last Warn; Debug otherwise | `attempts`, `err` | each dial failure |
| `slow read` | Warn | `block`, `duration`, `minute` | each slow successful read |
| `block exception` | Warn | `block`, `tier`, `code` | a block's ok → failing transition (first failure included) |
| `block recovered` | Info | `block`, `tier` | failing → ok |
| `tier overrun` | Warn | `tier` | the first overrun of each tier in the process |
| `odd value` | Warn | `register`, `kind`, `value` | each oddity `Check` returns |
| `hourly summary` | Info | `reads`, `slow_reads`, `slowest`, `timeouts`, `transport_errors`, `exceptions`, `reconnects`, `overruns` | every hour from `Run` start (a `time.NewTicker(time.Hour)` made in `Run`, included in the session loop's non-blocking drain at the top **and** in every blocking `select` — idle, pace and the `connect` backoff wait — so a summary due at the same instant as a fast tick is logged before the next read); counts are deltas over the hour, `slowest` the hour's slowest duration |

No line includes an address: error text comes from the `Conn`/`DialFunc` (the real one is `modbus`, which scrubs it).

Oddities: on each successful read, `p.odd.Check(fields, lastEnd)` on the unmasked fields; log each returned oddity; `publish` copies `p.odd.Recent()`.

Test logging with a goroutine-safe buffer (`type syncBuffer struct{ mu sync.Mutex; b bytes.Buffer }`) behind `slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})`; assert on lines containing `msg="<message>"` and `level=WARN` etc.

- [ ] **Step 1: Write the failing tests** (`observe_test.go`, all inside `synctest.Test`; the bubble clock starts at 2000-01-01 00:00:00 UTC)

Scripts that target one particular read are set under the fake's mutex just before it (here at 299 s and 304 s), since outcomes pop per read of a start address.

- `TestSlowReadBucketedByStartMinute` — script `delay: 1.5s` on 40015's read at the 300 s fast tick (00:05:00): `SlowReads == 1`, `Minutes[5].Slow == 1`, `Slowest.Span` 40015x9 with `Duration ≥ 1.5s`; one `slow read` line with `minute=5`.
- `TestTimeoutBucketedByStartMinute` — script `stall: 5s` on 40518's read starting 00:05:05: `Timeouts == 1`, `Minutes[5].Failures == 1`, `LastError` contains `i/o timeout`; a `connection lost` line with `kind=timeout`, `block=40518x10`, `tier=fast`, `minute=5`.
- `TestTransportErrorCounted` — `eof`: `TransportErrors == 1`, `kind=transport`.
- `TestExceptionsAndDialFailuresNotBucketed` — one exception and `refuse: 2`: every `Minutes` entry zero; `block exception` logged once for the ok→failing transition even when the block fails twice running, then `block recovered` once.
- `TestCancelCountsNothing` — `stallAll: 5s`, cancel at 2 s: `Timeouts`, `TransportErrors`, every bucket zero; no `connection lost` line.
- `TestDialFailedReminder` — refuse every dial for 620 s: exactly three Warn `dial failed` lines (at 0 s, 301 s, 601 s), the rest Debug; then allow dials: one `connected` line with `attempts=` the dial count and `outage=`.
- `TestHourlySummary` — clean run: no `hourly summary` before 3600 s; exactly one at 3600 s with `reads=` equal to the snapshot's `Link.Reads` at that instant and `reconnects=0`; a second at 7200 s whose `reads=` is the hour's delta.
- `TestFirstOverrunLogged` — Task 6's slow-overrun script twice: one `tier overrun` line with `tier=slow`; `Overruns == 2`.
- `TestOdditiesWired` — words with `system_soc` 150, `grid_status` 2, `battery_power` NaN (`0x7FC0, 0x0000`): `Oddities` has the three kinds; `Reading.Grid.OnGrid` and `Reading.Battery.PowerW` nil; one `odd value` line per (register, kind) after three passes.
- `TestEnergyDecreaseAcrossReconnect` — `energy_grid_import` 10.0 on connection 1; set it to 9.0 and script `eof` to force connection 2: `Oddities` holds `energy_decreased` for `energy_grid_import`.

- [ ] **Step 2: Run** `go test ./internal/poller/ -run 'Bucket|Transport|NotBucketed|Cancel|Dial|Hourly|Overrun|Odd|Energy'` — expected: FAIL.

- [ ] **Step 3: Implement** `observe.go` (counters, bucket update, transition state per block, hourly deltas, log helpers) and call it from the loop. Keep every Task 6 test green.

- [ ] **Step 4: Run** `go test -race ./internal/poller/` — expected: PASS.

- [ ] **Step 5: Verify** — per-task verification plus the import check.

- [ ] **Step 6: Commit** — `feat(poller): count failures by minute and log state transitions`

---

### Task 8: mockdevice — runtime controls and poller loopback tests

**Files:**
- Modify: `internal/mockdevice/server.go`, `internal/mockdevice/server_test.go`
- Create: `internal/poller/loopback_test.go` (package `poller_test`; may import `modbus` and `mockdevice`)

**Interfaces:**
- Consumes: existing `mockdevice.Server`; Task 6–7 poller; `modbus.Dial`.
- Produces: `SetWords`, `SetDelay`, `DropNext`, `SetRefuse` (signatures above), all safe for concurrent use.

Semantics: every control and `respond` take `s.mu`; `wait` reads `delay` under the lock. `SetWords` merges into the served map, skipping write-only register addresses (as `New` does). `SetDelay(0)` recovers; a delay in progress keeps its duration. `DropNext` closes, unanswered, the connection that sends the next request (once; independent of `WithDropAfter`). `SetRefuse(true)`: each newly accepted connection is counted in `Connections` and closed at once without reading; `false` restores.

- [ ] **Step 1: Write the failing mock tests** (`server_test.go`, real client on loopback)

- `TestSetWordsMerges` — read `system_soc` (57), `SetWords({40527: 80})`, read 80; other addresses unchanged; `SetWords({40608: 1})` leaves 40608 unserved (exception 02).
- `TestSetDelay` — `SetDelay(300ms)` with client timeout 100 ms → read times out (`os.ErrDeadlineExceeded`); new connection after `SetDelay(0)` reads promptly.
- `TestDropNext` — `DropNext()`; the next read fails (EOF or reset); a new connection reads fine; the drop happens once.
- `TestSetRefuse` — `SetRefuse(true)`: `modbus.Dial` succeeds, the first read fails; `Connections` counts it; `SetRefuse(false)`: a new connection reads.
- `TestControlsConcurrent` — controls called from goroutines while a client reads, under `-race`.

- [ ] **Step 2: Write the failing loopback poller tests** (`loopback_test.go`, real time, millisecond settings: fast 50 ms, slow 200 ms, pace 0, client timeout 100 ms; each assertion polls `Snapshot()` every 10 ms up to a 5 s deadline)

```go
// dialer returns a DialFunc for the address addr() currently returns, with a literal nil Conn on error.
func dialer(addr func() string, timeout time.Duration) poller.DialFunc {
	return func(ctx context.Context) (poller.Conn, error) {
		c, err := modbus.Dial(ctx, addr(), 1, timeout)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
}
```

- `TestLoopbackChangedWordsSeen` — ready, then `SetWords` `system_soc` 80 → `Reading.Battery.SOC` becomes 80.
- `TestLoopbackDelayTimeoutReconnect` — `SetDelay(300ms)` → `Link.Timeouts ≥ 1`; `SetDelay(0)` → `Connections ≥ 2` and `Ready` true again.
- `TestLoopbackDrop` — `DropNext()` → `TransportErrors ≥ 1`, then reconnects and is ready.
- `TestLoopbackRefuseThenRecover` — `SetRefuse(true)` + `DropNext()` (to break the current connection) → `TransportErrors` grows while refused; `SetRefuse(false)` → ready. (Backoff reaches 1–2 s; allow 8 s.)
- `TestLoopbackClosedListenerThenRecover` — close mock A (refused dial → `DialFailures ≥ 1`), switch `addr()` to a new mock B → ready on B.
- `TestLoopbackOnlyFunction03` — its own mock and poller (tests do not share mocks): run until ready and the slow pass has completed once, then the mock's `FunctionCounts()` has only key `0x03`.

- [ ] **Step 3: Run** `go test ./internal/mockdevice/ ./internal/poller/ -run 'Set|Drop|Controls|Loopback'` — expected: FAIL, undefined `SetWords`.

- [ ] **Step 4: Implement** the four controls; update the package doc's options paragraph to name them and say the mock stays a static map, not a simulator.

- [ ] **Step 5: Run** `go test -race ./internal/mockdevice/ ./internal/poller/` — expected: PASS.

- [ ] **Step 6: Verify** — per-task verification; the import check still shows no `internal/modbus` in `internal/poller`'s non-test imports.

- [ ] **Step 7: Commit** — `feat(mockdevice): add runtime controls and poller loopback tests`

---

### Task 9: server — status page, `/healthz`, `/readyz`

Before dispatch, the controller has run the `go-http-pattern-planner` agent and attaches its output; this task already embeds it. Where the attachment and this task differ, this task and the spec win; report the difference.

**Mat Ryer pattern requirements (binding):** `NewServer(deps...) http.Handler` with every dependency passed in, no globals but the embedded template files (`embed.FS`) and the parsed template; exactly one route table, `addRoutes` in `routes.go`; handlers are functions returning `http.Handler` (`handleX(deps) http.Handler`), closing over their deps; middleware is `func(http.Handler) http.Handler`; no encode/decode/validator helpers (no bodies, no JSON); tests go through the handler with `httptest`.

**Files:**
- Create: `internal/server/server.go`, `routes.go`, `handlers.go`, `middleware.go`, `page.go`, `status.html.tmpl`, `server_test.go` (package `server_test`), `page_test.go` (package `server`)

**Interfaces:**
- Consumes: `telemetry.Snapshot`, `Raw`, `Reading`, `TierStatus`, `Link`, `Oddity`, `(*Snapshot).Ready/Stale/Tier`, `telemetry.NewTable`, `stream.PollPlan`, `stream.DecodeSpan`, `stream.Tier*`, `Value.String()`.
- Produces: `SnapshotSource`, `Options{Mode string; Started time.Time; Now func() time.Time}`, `NewServer(log *slog.Logger, src SnapshotSource, opts Options) http.Handler`. Task 10 passes the `*poller.Poller` as the source.

Shape:

```go
func NewServer(log *slog.Logger, src SnapshotSource, opts Options) http.Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	mux := http.NewServeMux()
	addRoutes(mux, log, src, opts)
	return securityHeaders(mux)
}

func addRoutes(mux *http.ServeMux, log *slog.Logger, src SnapshotSource, opts Options) {
	mux.Handle("GET /{$}", handleStatus(log, src, opts))
	mux.Handle("GET /healthz", handleHealthz())
	mux.Handle("GET /readyz", handleReadyz(src, opts.Now))
}
```

- `securityHeaders` sets `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'`, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, then calls the mux — so 404 and 405 carry them too.
- `handleHealthz`: 200 `ok\n`. `handleReadyz`: one `src.Snapshot()`, `ok, reason := snap.Ready(now())`; 200 `ready\n` or 503 `not ready: <reason>\n`. Never re-implement the rule. Both set `Content-Type: text/plain; charset=utf-8`.
- `handleStatus`: one `src.Snapshot()` per request; `v := buildStatusView(snap, opts, opts.Now())`; execute `statusTmpl` into a `bytes.Buffer`; on error log `status page render failed` (Error, key `err`) and return 500 with no partial page; else `Content-Type: text/html; charset=utf-8`, 200, write the buffer.
- `page.go`: `statusView` with every field pre-formatted as a string (uptime, ages, `—` for nil, `never read`, stale and masked marks, tier rows, the 60 minute rows — show only minutes with a non-zero count plus a total line, oddity rows); `RefreshSeconds int` = fast tier interval in whole seconds (≥ 1), rendered as `<meta http-equiv="refresh" content="N">` only when > 0. Typed core grouped by subsystem; raw table columns: address, name, group, tier, value (`Value.String()`), unit, catalog status, age or `never read`, stale, error, masked mark (`Register.Sensitive`). Link: state, since, next retry, every counter, slowest read, last error and time. Mode and uptime (`now − Started`, truncated to seconds) at the top.
- `status.html.tmpl`: embedded (`//go:embed status.html.tmpl`), parsed once: `var statusTmpl = template.Must(template.ParseFS(files, "status.html.tmpl"))`. No JavaScript, no external resources, inline `<style>` only; the template uses only `range` and `if`, no custom funcs. Device text goes only into text nodes — never `template.HTML`, never an attribute, `href`, `style` or `<meta>`.

Test snapshot builder (`server_test.go`): decode `mockdevice.Synthetic()` through `stream.PollPlan` + `DecodeSpan` into a `telemetry.NewTable`, `Update` at a fixed `t0`, but skip one slow block (e.g. 45633x21) so its rows stay never read; then a `telemetry.Snapshot` literal with `Rows`, `Reading: telemetry.Build(rows)`, three `Tiers` (fast `Interval: 5s, LastComplete: t0`), `IdentityRead: true`, `Link{State: LinkConnected, Connections: 1}`. `fakeSource{snap}` returns it; `Options{Mode: "mock", Started: t0.Add(-time.Hour), Now: func() time.Time { return t0.Add(2 * time.Second) }}`.

- [ ] **Step 1: Write the failing tests**

- `TestRoutes` (table, via `httptest.NewServer(server.NewServer(slog.New(slog.DiscardHandler), src, opts))`): `GET /` 200 `text/html; charset=utf-8`; `GET /healthz` 200 `ok\n`; `GET /readyz` 200 `ready\n`; `GET /nope` and `GET /index.html` 404; `POST /healthz` 405; every case carries the three security headers with exact values.
- `TestReadyzReasons` — `IdentityRead: false` → 503 `not ready: identity not read\n`; fast `LastComplete` 42 s before `Now` → 503 `not ready: fast tier stale 42s\n`.
- `TestStatusRefreshTag` — body contains `<meta http-equiv="refresh" content="5">`.
- `TestStatusEscapesDeviceText` — manufacturer encoded as `"<script>alert(1"` (15 bytes; strings hold at most 16): body has no `<script`, and contains `&lt;script&gt;alert(1` (in both the typed and the raw table).
- `TestStatusMasksSerial` — body contains `ES22XXXXXXXXXXXX` and not `SYNTH0000001`.
- `TestStatusShowsNeverReadAndDash` — body contains `never read` (the skipped block) and `—` (a nil typed field, e.g. with `Reading.Grid.OnGrid` nil).
- `TestStatusShowsTypedAndRaw` — body contains `57` within the battery section's SoC row label `State of charge`, `battery_power`, `EcoFlow`, `mock`, and the link state `connected`.
- `TestBuildStatusView` (`page_test.go`) — uptime `1h0m2s`; a fast row read 16 s before now is marked stale, one read 15 s before is not; identity rows never stale; a never-read row shows `never read` and no stale mark; `RefreshSeconds` 5; a zero-interval fast tier gives `RefreshSeconds` 0 and no meta tag.

- [ ] **Step 2: Run** `go test ./internal/server/` — expected: FAIL, package has no Go files.

- [ ] **Step 3: Implement** the six files as above. Package doc: read-only surface, one route table, no JSON, sensitive values are masked upstream in the snapshot, the server never imports `poller` or `modbus`.

- [ ] **Step 4: Run** `go test -race ./internal/server/` — expected: PASS.

- [ ] **Step 5: Verify** — per-task verification plus the import check (`server` imports only `telemetry` and `stream` from `internal/`).

- [ ] **Step 6: Commit** — `feat(server): add the status page, healthz and readyz`

---

### Task 10: cmd — the `serve` command and lifecycle

Before dispatch, the controller has run the `go-http-pattern-planner` agent and attaches its output; this task already embeds it. Where they differ, this task and the spec win; report the difference.

**Mat Ryer pattern requirements (binding):** `cmd/main.go` stays as is (already `signal.NotifyContext` → `cmd.Run`); `runServe(ctx, ...)` is the run function — everything it needs is passed in, it returns an error, and the context's cancellation is the only stop signal; bind synchronously with `net.Listen` (never `ListenAndServe`), then `srv.Serve(ln)` in a goroutine reporting on a buffered error channel; graceful shutdown with `srv.Shutdown` on a fresh timeout context; tests drive the real `runServe` through `cmd.RunWith` and poll readiness, never sleep for a fixed time.

**Files:**
- Create: `internal/cmd/serve.go`, `internal/cmd/serve_test.go` (package `cmd_test`), `internal/cmd/dial_test.go` (package `cmd`)
- Modify: `internal/cmd/capture.go` (`checkMode`, `startMock` take the command name), `internal/cmd/root.go` (`Hooks.OnServe`, doc block, register `serve`, root `Short`)

**Interfaces:**
- Consumes: `config.Load` and Task 3 fields; `poller.New`, `Options`, `(*Poller).Run`, `Snapshot`, `DialFunc`, `Conn` (Task 6); `server.NewServer`, `Options` (Task 9); `mockdevice.Server` with its controls (Task 8); `modbus.Dial`.
- Produces: `serve [--live]`; `Hooks.OnServe func(httpAddr string)`; `checkMode(cmd string, mode config.Mode, live bool) error`; `startMock(cmd string, hooks Hooks) (*mockdevice.Server, error)`; `dialFunc(addr string, unitID uint8, timeout time.Duration) poller.DialFunc`; `newHTTPServer(ctx context.Context, h http.Handler, log *slog.Logger) *http.Server`; `const httpShutdownTimeout = 5 * time.Second`.

`checkMode("serve", ...)` errors: `serve: MODE=live also requires the --live flag`, `serve: --live requires MODE=live`; the capture messages stay byte-identical with `"capture"`. `startMock` error prefix `<cmd>: start mock device: %w`.

`Hooks` doc: `MockWords`, `MockOptions` and `OnMock` apply to `MODE=mock` only; `OnServe` is called in both modes with the bound HTTP address, after the bind and before serving.

`runServe`, in order:
1. `config.Load` (error → `serve: %w`); `checkMode("serve", cfg.Mode, fl.live)` — both before any listener or dial.
2. `log := newLogger(cfg, stderr)`; `log.InfoContext(ctx, "serve starting", "config", cfg)`.
3. Mock mode: `mock, err := startMock("serve", hooks)`; `defer mock.Close()`; device address = `mock.Addr()`. Live: `cfg.DeviceAddr()`. Neither address is ever logged or rendered.
4. `p, err := poller.New(poller.Options{Dial: dialFunc(addr, cfg.DeviceUnitID, cfg.DeviceTimeout), FastInterval: cfg.PollFastInterval, SlowInterval: cfg.PollSlowInterval, Pace: cfg.PollPace, Log: log})` → `serve: %w`.
5. `ln, err := net.Listen("tcp", cfg.HTTPAddr)` → `serve: listen: %w` (before the poller starts).
6. `log.InfoContext(ctx, "serve listening", "http_addr", ln.Addr().String())`; `if hooks.OnServe != nil { hooks.OnServe(ln.Addr().String()) }`.
7. `srv := newHTTPServer(ctx, server.NewServer(log, p, server.Options{Mode: string(cfg.Mode), Started: time.Now()}), log)`; `serveErr := make(chan error, 1)`; goroutine: `if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) { serveErr <- err }`.
8. `defer shutdownHTTP(ctx, srv, log)`.
9. `pollCtx, stopPoll := context.WithCancel(ctx)`; `var wg sync.WaitGroup`; `wg.Go(func() { p.Run(pollCtx) })`; `defer func() { stopPoll(); wg.Wait() }()`.
10. `select { case <-ctx.Done(): log "serve stopping"; return nil; case err := <-serveErr: return fmt.Errorf("serve: http: %w", err) }`.

Deferred LIFO gives the one teardown order on every exit: stop the poller and wait (it closes the connection), shut down HTTP, close the mock. `shutdownHTTP` uses `context.WithTimeout(context.WithoutCancel(ctx), httpShutdownTimeout)` (the root context is already cancelled), on error calls `srv.Close()` and logs `http shutdown failed` (Warn, key `err`); it never changes the result. `newHTTPServer` sets `ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 10s`, `IdleTimeout: 60s`, `MaxHeaderBytes: 16 << 10`, `BaseContext: func(net.Listener) context.Context { return ctx }`, `ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)`. `dialFunc` returns a literal `nil` `poller.Conn` on error, never a typed-nil `*modbus.Client`. Pitfall: `:8080` binds as `[::]:8080`; tests use `127.0.0.1:0`.

Cobra: `serveFlags{live bool}`, `serveCommand{getenv, hooks, flags}` with `runE`, `newServeCommand(getenv, hooks)`; `Use: "serve"`, `Short: "Poll the device and serve a read-only status page"`, a `Long` mirroring capture's (mock vs live keys, endpoints), flag `--live` ("poll the real device; also requires MODE=live"). Root `Short` becomes "Read-only tooling and status page for the EcoFlow Stream AC 5000 over local Modbus TCP (MQTT bridge planned)".

- [ ] **Step 1: Write the failing tests**

`dial_test.go`:
- `TestDialFuncReturnsNilConnOnError` — listen on `127.0.0.1:0`, close it, `dialFunc(thatAddr, 1, time.Second)(t.Context())` → `err != nil` and `conn == nil` (interface comparison).

`serve_test.go` (env helper as in `capture_test.go`; base env `MODE=mock`, `HTTP_ADDR=127.0.0.1:0`, `POLL_FAST_INTERVAL=2s`, `POLL_PACE=0`):
- `TestServeLiveNeedsFlag` / `TestServeFlagNeedsLiveMode` — exact error texts above; neither `OnMock` nor `OnServe` called.
- `TestServeInvalidConfig` — `POLL_PACE=2s` → error starting `serve: ` mentioning `POLL_PACE`; no hook called.
- `TestServeBindErrorBeforePolling` — hold a `net.Listen("tcp", "127.0.0.1:0")` and set `HTTP_ADDR` to it: error contains `serve: listen`; `OnServe` not called; `OnMock` saw a server whose `FunctionCounts()` is empty and which is closed afterwards (`Start` on it errors or `Addr` dial is refused).
- `TestServeRunsUntilCancel` — run in a goroutine; `OnServe` sends the address; poll `GET /readyz` every 50 ms until 200 (5 s deadline); cancel; `RunWith` returns `nil` within 5 s.
- `TestServeCancelDuringStall` — `OnMock: func(s) { s.SetDelay(10 * time.Second) }`; wait for `OnServe`, sleep until the first read is in flight (poll `/` once), cancel: returns `nil` within 2 s.
- The existing capture guard tests in `capture_test.go` must keep passing with their expected texts unedited; that is the check that the `checkMode`/`startMock` refactor kept `capture:` messages byte-identical.

- [ ] **Step 2: Run** `go test ./internal/cmd/` — expected: FAIL, unknown command `serve` / undefined `dialFunc`.

- [ ] **Step 3: Implement** `serve.go`, the `capture.go` signature changes (callers pass `"capture"`), and `root.go` (`OnServe`, doc, `root.AddCommand(newServeCommand(getenv, hooks))`, `Short`). `serve.go` file doc block: composition and lifecycle of the daemon, one teardown path, the device address never logged.

- [ ] **Step 4: Run** `go test -race ./internal/cmd/` — expected: PASS.

- [ ] **Step 5: Verify** — per-task verification, then the manual smoke in mock mode. `main` always calls `godotenv.Load()`, which reads `./.env` from the working directory (a command-line `MODE=mock` only wins over its values; the file is still read), so run the binary by its absolute path from a directory that has no `.env` — the session scratchpad — never from the repo root:

```sh
make build
cd "$SCRATCHPAD"   # the session scratchpad directory; it has no .env
MODE=mock HTTP_ADDR=127.0.0.1:18080 /absolute/path/to/repo/bin/ecoflow-stream-manager serve &
sleep 3; curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18080/readyz   # 200
curl -s http://127.0.0.1:18080/ | grep -c 'ES22XXXXXXXXXXXX'                       # ≥ 1
kill %1
```

- [ ] **Step 6: Commit** — `feat(cmd): add the serve command with status page and poller`

---

### Task 11: e2e — `serve` through `cmd.RunWith`

**Files:**
- Create: `e2e/serve_test.go`
- Modify: `e2e/help_test.go`

**Interfaces:**
- Consumes: `cmd.RunWith`, `cmd.Hooks{OnMock, OnServe}`, `mockdevice.Server.Addr/FunctionCounts` (Task 10); `mockEnv` from `e2e/capture_test.go`.

- [ ] **Step 1: Write the tests**

```go
// serveEnv is mockEnv plus loopback HTTP, the fastest legal fast interval and no pace.
func serveEnv(k string) string {
	switch k {
	case "HTTP_ADDR":
		return "127.0.0.1:0"
	case "POLL_FAST_INTERVAL":
		return "2s"
	case "POLL_PACE":
		return "0"
	}
	return mockEnv(k)
}
```

A helper `startServe(t) (httpAddr string, mock *mockdevice.Server, stop func() (stdout, stderr string, err error))` runs `cmd.RunWith(ctx, []string{"serve"}, serveEnv, &stdout, &stderr, hooks)` in a goroutine with a cancellable `t.Context()`; `OnServe` and `OnMock` hand their values over channels (no shared variables without synchronisation); `stop` cancels and waits up to 5 s for the result.

- `TestServeBecomesReadyAndShowsValues` — poll `GET /readyz` every 50 ms until 200 (10 s deadline); `GET /` contains typed values (`EcoFlow`, `State of charge`, `57`) and raw rows (`battery_power`, `40525`), and `ES22XXXXXXXXXXXX`.
- `TestServeLeaksNoDeviceIdentifiers` — after ready and one `GET /`, then `stop`: neither stdout, stderr nor the page contains `mock.Addr()`, `":"+port` or `SYNTH0000001`; stdout and stderr also do not contain the mock's port as a whole word (`regexp.MustCompile(`\b` + port + `\b`)`); the page is checked for the bare whole-word port only when `stream.ByAddress(uint16(port))` finds no register (the page renders register addresses 40002–49220 as whole words, and an ephemeral port can equal one). The HTTP listen address may appear.
- `TestServeSendsOnlyFunction03` — after ready, poll every 50 ms (5 s deadline) until `mock.FunctionCounts()[0x03] ≥ 28` (readiness needs only the 8 identity and fast reads, so the 20 slow reads may still be in flight), then assert `0x03` is the only key.
- `TestServeLiveKeysAloneRefused` — `MODE=live` without `--live`, and `serve --live` with `MODE=mock`: `RunWith` errors; neither `OnMock` nor `OnServe` is called.
- `TestServeCancelReturnsCleanly` — `stop()` returns `err == nil`.
- `e2e/help_test.go`: add `TestHelpListsServe` (help output contains `serve`).

- [ ] **Step 2: Run** `make test-e2e` — expected: PASS (behaviour landed in Task 10; these tests pin it end to end). If any fails, fix the behaviour in `internal/`, not the test.

- [ ] **Step 3: Verify** — per-task verification.

- [ ] **Step 4: Commit** — `test(e2e): cover serve readiness, redaction and shutdown`

---

### Task 12: product docs and requirements

**Files:**
- Create: `docs/specs/03-polling.md`, `docs/specs/04-telemetry.md`, `docs/specs/05-serve.md`
- Modify: `docs/specs/REQUIREMENTS.md`, `docs/specs/00-overview.md`, `docs/specs/01-register-map.md`, `README.md`, `CLAUDE.md`

**Interfaces:**
- Consumes: the code as built by Tasks 1–11. Every `→ file` pointer must name a file that exists and implements the line; check each with `grep`.

- [ ] **Step 1: Write the three product specs** in the house style of `02-capture.md` (present tense, what the code does, no design history):
  - `03-polling.md` — the tier plan with the 28-block table from the design; scheduling (per-block priority, pacing, overruns, post-connect sequence, ticks while disconnected); failure classification; backoff (Ruling 9); last-good values and staleness; minute buckets; log lines (Ruling 14, Task 7 table); what the owner looks at during a multi-day `serve --live` run.
  - `04-telemetry.md` — raw view; typed core table (55 sources, field → register); the raw-only list with reasons; the sign convention and the inverter ≈ consumption + grid hypothesis as unconfirmed; snapshot contents; `Ready` and `Stale` (Ruling 7); oddities and the cap.
  - `05-serve.md` — command and live keys; config table (four variables); lifecycle and teardown; endpoints with exact bodies and headers (Ruling 15); the status page's contents; security notes (unauthenticated page bound to all interfaces by default; masking happens in the snapshot).

- [ ] **Step 2: Update `REQUIREMENTS.md`** — add prefixes `PL` (polling), `TM` (telemetry), `HS` (HTTP status surface), `LC` (`serve` lifecycle) to the table, and these lines (use exactly the IDs given, listed in ascending order within each prefix; wording may be tightened; every line `- **REQ-XX-NN** <one-line requirement>. → \`<file>\``):
  - **RM-14** `RegistersIn`/`DecodeSpan` tile a span exactly, rejecting splits, gaps and write-only registers with `ErrSpan` and a wrong word count with `ErrWordCount` → `internal/stream/span.go`. **RM-15** `Masked` (sensitive string keeps 4 bytes + length, rest `X`; other sensitive → zero of its type; else unchanged), shared by `Fixture.Redact` → `internal/stream/mask.go`.
  - **CF-11** `POLL_FAST_INTERVAL` 5s, 2s–1m → **CF-12** `POLL_SLOW_INTERVAL` 60s, ≥ fast, ≤ 1h → **CF-13** `POLL_PACE` 100ms, 0–1s → **CF-14** `HTTP_ADDR` `:8080`, host:port, empty host = all interfaces, port 0 allowed → **CF-15** the four are validated in every mode and logged by `LogValue` (all → `internal/config/config.go`).
  - **CP-23** mock runtime controls `SetWords`, `SetDelay`, `DropNext`, `SetRefuse` → `internal/mockdevice/server.go`.
  - **PL-01** `PollPlan` tiers (fast if any live register; identity if all of `phase_type`, `serial_number`, `firmware_version`; else slow), 28 blocks, none covers 40608 → `internal/stream/plan.go`. **PL-02** one goroutine, one connection, never two; closed before redial (the session's deferred `Close`) → `internal/poller/schedule.go`. **PL-03** post-connect identity → fast → slow, tickers per connection → `internal/poller/schedule.go`. **PL-04** per-block priority identity → fast → slow → `schedule.go`. **PL-05** `POLL_PACE` gap across tiers → `schedule.go`. **PL-06** overrun counted and dropped; nothing queued or counted while disconnected → `schedule.go`. **PL-07** exception keeps connection and values, sets block error, tier count, pass complete; identity retried each fast tick → `schedule.go`. **PL-08** a lost connection (timeout, transport or protocol error) abandons the pass (partial), sets the block's error and clears queues; context end is not a failure → `schedule.go`. **PL-14** timeouts and other transport or protocol errors are counted separately, after the context and exception checks → `observe.go`. **PL-09** backoff 0,1,2,4,8,16,30 s capped, no jitter, reset once a connection completes its full first sweep (identity, fast and slow passes) → `schedule.go`. **PL-10** slow reads ≥ 1 s and failures bucketed by UTC start minute; exceptions and dial failures not → `observe.go`. **PL-11** state-transition logging and hourly summary from process start, dial-failure reminders every 5 min → `observe.go`. **PL-12** snapshot via atomic pointer, never nil, republished after every read and link change → `poller.go`. **PL-13** poller does not import `modbus` → `poller.go`.
  - **TM-01** raw view rows (register, tier, masked value, last read, last error) in address order → `raw.go`. **TM-02** typed core of 55 confirmed sources, table-driven, nil for never read or non-finite, sanitised strings, signs as reported → `reading.go`. **TM-03** raw-only registers never typed → `reading.go`. **TM-04** values carry over across connections; never zeroed by a failure → `raw.go`. **TM-05** `Ready` rule and reasons → `snapshot.go`. **TM-06** `Stale` rule; never read is not stale → `snapshot.go`. **TM-07** oddities and cap → `oddity.go`. **TM-08** package is pure and imports only `stream` → `doc.go` (all under `internal/telemetry/`).
  - **HS-01** `NewServer(log, src, opts) http.Handler` → `internal/server/server.go`. **HS-07** one route table, `addRoutes` → `internal/server/routes.go`. **HS-02** `GET /` page contents, meta refresh at fast interval, no JavaScript → `page.go`. **HS-03** `/healthz` 200 `ok` → `handlers.go`. **HS-04** `/readyz` 200 `ready` / 503 `not ready: <reason>` → `handlers.go`. **HS-05** CSP, nosniff, no-store on every response, 404 and 405 included → `middleware.go`. **HS-08** unknown path 404; wrong method 405; GET routes also answer HEAD → `routes.go`. **HS-06** device text escaped, never trusted HTML → `status.html.tmpl`.
  - **LC-01** `serve` two-key live guard before any listener or dial → `internal/cmd/serve.go`. **LC-02** startup order, synchronous bind (bind error exits 1 before polling), `OnServe` with the bound address, failed first dial not fatal → `serve.go`. **LC-03** one teardown: poller stopped and awaited, HTTP shut down within 5 s, mock closed; a signal exits 0 → `serve.go`. **LC-04** dial adapter returns a literal nil `Conn` on error → `serve.go`. **LC-05** the device address is never logged or rendered; the HTTP listen address may be → `serve.go`.
  - Amend **SC-13** (Hooks lists `OnServe`, fired in both modes) and **SC-14** (help lists `capture` and `serve`). IDs unchanged.

- [ ] **Step 3: Update `00-overview.md`** — move the daemon's polling, `serve`, health endpoints and typed telemetry from "does not exist" to "exists" (link 03–05); "What comes next": MQTT with Home Assistant discovery, then control.

- [ ] **Step 4: Update `01-register-map.md`** — question 8's answer: yes, a second TCP client is accepted: a probe run on 2026-12-07, with the main connection open, read `system_soc` over a second connection in 319 ms; the daemon still holds one connection by choice. Add a "Second sample (2026-12-07)" paragraph under Observations, in prose, from the design's evidence section: energy counters rose plausibly over about 30 hours (grid import 7.443 → 13.22 kWh, battery charge 4.651 → 9.021, battery discharge 6.489 → 11.325, home consumption 9.077 → 15.114, solar 0 → 0), so the unit (kWh) and direction (rising) are now taken as established; inverter ≈ consumption + grid in both samples (134 = 140 + (−6); 147 ≈ 142 + 8), a hypothesis that would invert the grid sign, untested under charge; `bypass_ac1_power` again ≈ `battery_power` (−140.15 against −140 W) with the switch at 1; per-phase powers again 0 W; every limit and control register again 0; block reads 20–206 ms (slowest 40594x2), all 28 accepted, all three gap probes exception 02; no stall, outside :05–:07. Do not name or link the probe file. Update the 7th answer only if it now reads wrong.

- [ ] **Step 5: Update `README.md`** — a `## Serve` section: what it does, the mock command (`MODE=mock ./bin/ecoflow-stream-manager serve`, then open `http://localhost:8080/`), the owner's live line in the same `!` form as capture's (`! make build && ./bin/ecoflow-stream-manager serve --live`), the endpoints, a note that the page is unauthenticated on all interfaces by default; list 03–05 under Specs; fix the line that says question 8 remains open.

- [ ] **Step 6: Update `CLAUDE.md` "What this is"** — it is no longer only a capture tool: `capture` and a read-only `serve` (polling, typed telemetry, status page, health endpoints) exist; MQTT and control are not built yet (`docs/specs/00-overview.md`). Change nothing else.

- [ ] **Step 7: Verify** — per-task verification; every `→` pointer resolves (`grep -o '→ `[^`]*`' docs/specs/REQUIREMENTS.md` and check each file exists); run `/spec-reconcile` if available and resolve any drift it reports.

- [ ] **Step 8: Commit** — `docs(specs): document polling, telemetry and serve`
