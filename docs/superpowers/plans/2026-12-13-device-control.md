# Device Control Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `serve` with `CONTROL_ENABLED=true` takes a queued plan of timed charge and discharge windows from Home Assistant over MQTT, runs it on its own clock, and applies it to the Stream AC 5000 by writing three allowlisted registers over its one Modbus connection, holding control only inside a window and releasing it at the window's end, on failure and at shutdown; everything runs in `MODE=mock` against a behavioural simulator.

**Architecture:** A pure `internal/control` holds the plan (strict `encoding/json/v2` parsing, validation, an atomically swapped store, recovery state, the plan state document). The poller reconciles inside its poll loop: a control operation queue ahead of identity, a pure `decide` function, a heartbeat timer, floors, retries, a fault and a shutdown release, seen through two seams (`RegisterWriter`, `Controller`). `modbus` gains function 06 with an exact echo check, `stream` the one allowlist, `mockdevice` a `Sim` with watchdog and ramp, `mqtt` subscriptions with `Connected` deferred until the SUBACK, `homeassistant` eight control entities and their removal, and `internal/cmd` wires it all behind `CONTROL_ENABLED`, with a read-only Control section on the status page.

**Tech Stack:** Go 1.27 stdlib (`encoding/json/v2`, `encoding/json/jsontext`, `encoding/json`, `go/parser`, `log/slog`, `sync/atomic`, `testing/synctest`), existing `cobra` and `paho.golang` v0.24.0 (`autopaho`, `paho`). No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-13-device-control-design.md` — the authority, owner-approved. Read it before any task, at least the sections each task names; where this plan and the design disagree, the design wins and the implementer reports the conflict, except for the rulings below, which resolve points the design leaves open or cannot be built exactly as written.

## Global Constraints

Every task's requirements include all of these.

- **Never write to the real device.** Nothing a task adds or runs (test, Makefile target, workflow step, verification command) runs `serve` or `capture` live, reads `.env` or `.env.*` (except `.env.dist`), or dials anything beyond loopback. A unit test may build a `config.Config` value with `Mode: config.ModeLive` to test config rules; it never runs a command with it. The built binary loads `.env` from its working directory, so any manual run (browser QA) happens from a scratch directory with no `.env` and `MODE=mock` set explicitly.
- Writes are function 06 only, to exactly `heartbeat` (40608, value 1), `control_point` (45649, values 0 or 1 from the daemon) and `battery_target_power` (45650, `s16` within ±2500 W). No function 16. No settings, limits, reserve or SOC register.
- No new dependency (`go get` and `go install` are not needed; if one seems needed, stop and report). Stdlib first; `encoding/json/v2` is generally available in Go 1.27.1 with no `GOEXPERIMENT`.
- Log with `log/slog`; fixed messages from the design's Logging table; no device address, broker address or anything about the owner's network in a log line, error, page, tracked file or commit. Plans are logged as summaries, never in full.
- Tests: stdlib `testing`, hand-written fakes, `testing/synctest` for time, `t.Context()`; no testify. Test data uses the synthetic serial `ES22SYNTH0000001` (device ID `102c5e939dae`), the fake device ID `0123456789ab`, reserved example addresses only (`broker.example`, `192.0.2.0/24`, loopback), and `now = 2026-12-13T12:00:00Z` in control tests.
- Go: doc blocks on files (package comment), types and functions; lean bodies, no narrating inline comments, no commented-out code. Load the `go-1.27` and `effective-go` skills before writing Go, and `home-assistant-mqtt-discovery` before Tasks 9 and 10.
- Imports follow the table under [Package import rules](#shared-contracts); Task 1's architecture test enforces it from then on. Test files and `e2e` may import more (`mockdevice`, `telemetrytest`, `publisher`).
- Spec and requirement text lands in the same commit as the behaviour it describes. `REQUIREMENTS.md` lines keep the shape `- **REQ-XX-NN** <one line> → \`<one file>\``, sorted by number within their section; IDs are never renumbered. "Exactly as the design words it" means the line from the design's `## Requirement IDs proposed`, copied verbatim with its pointer.
- Public-repo hygiene, in code, comments, docs and commit messages: no absolute local paths, hostnames, IP addresses or broker addresses beyond the reserved examples, no deployment or homelab specifics. Paths are repo-relative; commands run from the repo root.
- Per-task verification before commit, from the repo root: `make build vet test test-e2e lint fmt-check` and `go test -race ./...`, all clean. Task 8 also runs `make test-mqtt` only if a throwaway loopback broker is already available (never start a Docker daemon without asking the owner); CI runs it either way.
- Commit: Conventional Commits (types `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `revert`; never `chore`; no `!`), subject ≤72 chars, one commit per task with exactly the subject given, `git` run from the repo root without `-C`, each message ending with exactly:

  ```
  Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
  ```

  These two trailers override any other attribution an implementer's session suggests.

## Review Focus

Inputs the design implies but no design test names; each has a test in the task named.

1. `power` sent as a JSON string (`"200"`), as `null`, or as a digits-only number too large for an `int` (`99999999999999999999`) → rule 5 (`field "/windows/0/power" has the wrong type`), rule 10 (`missing "power"`) and rule 13 (`charge power 99999999999999999999 W is over the 1000 W limit`) respectively; never a panic or v2's own error text (Task 5, `TestParseCommandPowerShapes`).
2. A quoted `mode` or time made of multi-byte characters longer than 40 characters → cut to 40 runes, so the reason, the plan document and the log stay valid UTF-8; a reason over 200 runes is cut to 200 (Task 5, `TestReasonTruncatesByRune`).
3. `until` without an offset (`2026-12-13T13:00:00`) → rule 15; `until` with a non-UTC offset (`2026-12-13T14:00:00+01:00`) → accepted and shown as `2026-12-13T13:00:00Z` in the document (Task 5, `TestParseCommandTimes`).
4. A command arriving on paho's routing goroutine while the poller calls `Want` and the publisher calls `View` → no data race and no torn plan (Task 5, `TestStoreConcurrentUse`, run under `go test -race`).
5. A rejection reason carrying HTML (`window 1: mode "<script>" is not charge or discharge`) on the status page → escaped text, no element (Task 11, `TestControlSectionEscapesText`).

---

## Pre-flight (controller, before Task 1)

- `git rev-parse --abbrev-ref HEAD` prints `feat/device-control`. After the independent review of this plan, commit it alone: `docs(plan): add the device control implementation plan` (with the two trailers). `git status --porcelain` is then empty. `git fetch origin master`; if `origin/master` has moved past this branch's base, ask the owner whether to rebase first.
- `make build vet test test-e2e lint fmt-check` and `go test -race ./...` are clean on the untouched branch, so any later failure belongs to a task.
- Run the browser QA **before** capture now (see [Whole-branch steps](#whole-branch-steps), step 4), so the baseline exists.
- The throwaway probe (an untracked binary and its scratch source, both outside version control) is deleted in Task 2 if present; the controller tells Task 2's implementer where the scratch source is. No location is written into a tracked file.

## File Structure

```
internal/archtest/imports_test.go        the package import rules                                   (Task 1)
docs/specs/08-device-control.md          created with the import table (1); mock device (3, 4); plan (5);
                                         reconcile (6, 7); serve wiring (10); status page (11); finished (12)
internal/modbus/client.go                WriteRegister, request{fn, addr, word}, one frame builder   (Task 2)
internal/stream/table.go                 ControlWritable                                             (Task 2)
internal/cmd/conn.go                     readOnlyConn                                                (Task 2)
internal/cmd/capture.go, serve.go        capture session and dialFunc behind readOnlyConn            (Task 2)
internal/mockdevice/sim.go               Sim, SimControl, WithClock, WithWatchdog, WithRamp          (Task 3)
internal/mockdevice/server.go            Server over Sim, function 06, exception(fn, code), Control,
                                         options struct (3); WithExclusiveClient, StartAt (4)       (Tasks 3–4)
internal/cmd/mockdevice.go               the mock-device subcommand                                  (Task 4)
internal/control/doc.go, plan.go,
store.go, document.go, testdata/         the plan, validation, store, recovery, document             (Task 5)
.claude/skills/go-1.27/SKILL.md          json/v2 note corrected                                      (Task 5)
internal/telemetry/snapshot.go           Control, Control* states, ReleaseReason(s)                  (Task 6)
internal/poller/control.go               seams, Want, decide, memory, control session methods        (Tasks 6–7)
internal/poller/poller.go, schedule.go   Options, control queue, timer, WithoutCancel, shutdown      (Tasks 6–7)
internal/mqtt/client.go, doc.go          Subscriptions, OnSubscribed, Connected after SUBACK, inbound (Task 8)
internal/homeassistant/control.go        ControlEntities, BuildControlRemoval                         (Task 9)
internal/homeassistant/entities.go,
discovery.go, topics.go                  Entity fields, Button, Config.Control, plan topics          (Task 9)
.claude/skills/home-assistant-mqtt-discovery/SKILL.md   buttons, enum, json attributes, removal      (Task 9)
internal/config/config.go, .env.dist     the three CONTROL_* variables                               (Task 10)
internal/publisher/service.go            Plan option, plan document, control removal                 (Task 10)
internal/cmd/control.go                  controlConn, controlDialFunc, storeController, planDocument (10);
                                         controlStatus (11)                                          (Tasks 10–11)
internal/cmd/mqtt.go, serve.go, root.go  subscriptions, handlers, recovery timer, OnInbound, wiring   (Task 10)
e2e/control_test.go                      mock-mode control end to end                                (Task 10)
internal/server/*                        ControlStatus, Options.Control, the Control section         (Task 11)
docs/specs/00, 03, 05, 06, 07, README.md, CLAUDE.md, root Short and serve Long                       (Task 12)
```

## Shared contracts

Every task uses exactly these names, signatures, topics, addresses and constants. A task's **Interfaces** block names the subset it consumes or produces. Values come from the design; names marked *(plan)* are fixed by this plan where the design leaves them open.

```go
// ---- internal/stream (Task 2) ----
// Existing: AddrHeartbeat = 40608, AddrControlPoint = 45649, AddrBatteryTargetPower = 45650,
//           AddrBatteryPower = 40525 (f32), AddrGridPower = 40521 (f32), AddrInverterActivePower = 40023 (s16)
func ControlWritable(addr uint16) bool // true for exactly the three control addresses

// ---- internal/modbus (Task 2) ----
const FuncWriteSingle uint8 = 0x06
func (c *Client) WriteRegister(ctx context.Context, addr, value uint16) error
// unexported (plan): type request struct{ fn uint8; addr, word uint16 } — word is the count for 03, the value for 06

// ---- internal/cmd (Task 2; plan) ----
// readOnlyConn wraps a connection so no type assertion reaches a write method.
type readOnlyConn struct{ r stream.Reader; c io.Closer }
func (r readOnlyConn) ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
func (r readOnlyConn) Close() error

// ---- internal/mockdevice (Tasks 3–4) ----
type Option func(*options) // (plan) options is an unexported struct holding every setting; New and NewSim both apply Options
type Sim struct{ /* mu; words; point uint16; target int16; lastHeartbeat time.Time; ramp state; clock; watchdog; ramp */ }
type SimControl struct {
	Point         uint16
	TargetW       int16
	LastHeartbeat time.Time
	Active        bool
}
func NewSim(words map[uint16]uint16, opts ...Option) *Sim // copies words, drops write-only addresses
func (s *Sim) Read(addr, count uint16) ([]uint16, uint8)  // exception code, 0 for none
func (s *Sim) Write(addr, value uint16) uint8              // exception code, 0 for accepted
func (s *Sim) Control() SimControl
func WithClock(now func() time.Time) Option // default time.Now
func WithWatchdog(d time.Duration) Option   // default 60 s
func WithRamp(d time.Duration) Option       // default 6 s
func (s *Server) Control() SimControl
func WithExclusiveClient() Option                     // Task 4
func (s *Server) StartAt(addr string) (string, error) // Task 4, loopback only

// ---- internal/control (Task 5) ----
type Mode string
const ( Charge Mode = "charge"; Discharge Mode = "discharge" )
type Window struct { Mode Mode; PowerW int; From, Until time.Time; ID uint64 }
func (w Window) TargetW() int16
type Source string
const ( SourceNone Source = "none"; SourceCommand Source = "command"; SourceRecovered Source = "recovered" )
type Plan struct { Revision uint64; AcceptedAt time.Time; Source Source; Windows []Window }
type Limits struct {
	MaxChargeW, MaxDischargeW int
	MaxWindows                int           // 48
	Horizon                   time.Duration // 48 h
	MinWindow                 time.Duration // 60 s
	StepW                     int           // 50
	MaxPayload                int           // 16384
}
func DefaultLimits(maxChargeW, maxDischargeW int) Limits
type Rejection struct { At time.Time; Reason string }
func (r *Rejection) Error() string // Reason
func ParseCommand(payload []byte, now time.Time, l Limits) ([]Window, error)   // error is *Rejection
func ParseRecovered(payload []byte, now time.Time, l Limits) ([]Window, error) // error is *Rejection
type Want struct { Hold bool; TargetW int16; Window uint64; Until, Next time.Time }
type Recovery string
const ( // (plan) constant names
	RecoveryPending     Recovery = "pending"
	RecoveryRecovered   Recovery = "recovered"
	RecoveryNone        Recovery = "none"
	RecoveryDiscarded   Recovery = "discarded"
	RecoveryUnavailable Recovery = "unavailable"
)
func NewStore(l Limits) *Store
func (s *Store) Command(payload []byte, now time.Time) (accepted, changed bool, err error)
func (s *Store) Recover(payload []byte, now time.Time) error
func (s *Store) Subscribed(now time.Time)
func (s *Store) Unavailable(now time.Time)
func (s *Store) CloseRecovery(now time.Time) bool
func (s *Store) RecoveryClosed() bool
func (s *Store) Want(now time.Time) Want
func (s *Store) Changed() <-chan struct{}
func (s *Store) View(now time.Time) View
type View struct { Plan Plan; Windows []Window; Active *Window; Rejected *Rejection; Recovery Recovery; Limits Limits }
type Runtime struct { State string; Since time.Time; LastReleaseReason string; LastReleaseAt time.Time }
func Document(v View, r Runtime) ([]byte, error)

// ---- internal/telemetry (Task 6) ----
const ( ControlOff = "off"; ControlIdle = "idle"; ControlHolding = "holding"; ControlReleasing = "releasing"; ControlFault = "fault" )
type Control struct {
	Enabled               bool
	State, Reason         string
	Since                 time.Time
	PointRead, TargetRead int64
	ReadAt                time.Time // zero: never read
	WantHold              bool
	WantTargetW           int64
	Until                 time.Time
	LastHeartbeat         time.Time
	Heartbeats            int
	Writes, WriteFailures int
	Streak                int
	LastError             string
	LastErrorAt           time.Time
	LastReleaseReason     ReleaseReason // "" until the first release
	LastReleaseAt         time.Time
}
// Snapshot gains: Control Control (after Link)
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
func ReleaseReasons() []ReleaseReason // in the order above, a new slice per call

// ---- internal/poller (Tasks 6–7) ----
const ( DefaultHeartbeat = 20 * time.Second; DefaultMinChange = 30 * time.Second; ShutdownRelease = 3 * time.Second )
type RegisterWriter interface { WriteRegister(ctx context.Context, addr, value uint16) error }
type Controller interface { Want(now time.Time) Want; Changed() <-chan struct{} }
type Want struct { Hold bool; TargetW int16; Window uint64; Until, Next time.Time }
// Options gains: Control Controller (nil: control off); Heartbeat time.Duration (Task 6); MinChange time.Duration (Task 7)

// ---- internal/mqtt (Task 8) ----
type Message struct { Topic string; Payload []byte; Retained bool }
type Subscription struct { Topic string; RetainHandling byte; Handle func(Message) }
// Options gains: Subscriptions []Subscription; OnSubscribed func(granted bool)
func (c *Client) Connected() bool // true only once the current connection's subscribe step has finished

// ---- internal/homeassistant (Task 9) ----
const Button = "button"
// Config gains: Control bool
func (c Config) PlanTopic() string        // <base>/plan
func (c Config) PlanCommandTopic() string // <base>/plan/set
func ControlEntities() []Entity           // 8 rows, a new slice per call
func (c Config) BuildControlRemoval() []Message // 8 empty discovery payloads, then the empty <base>/plan
// Entity gains: Options []string; StateTopic, ValueTemplate (plan), JSONAttributesTemplate, CommandTopic, PayloadPress string

// ---- internal/config (Task 10) ----
// Config gains: ControlEnabledVar bool; ControlMaxChargeW, ControlMaxDischargeW int
func (c *Config) ControlEnabled() bool

// ---- internal/publisher (Task 10) ----
// Options gains: Plan func(now time.Time) (payload []byte, ok bool)

// ---- internal/cmd (Task 10) ----
// Hooks gains (mock mode only): OnInbound func(deliver func(topic string, payload []byte, retained bool))

// ---- internal/server (Task 11) ----
type ControlWindow struct { Mode string; PowerW int; From, Until time.Time } // (plan)
type ControlStatus struct { // (plan) field names
	Recovery                  string // pending, recovered, none, discarded, unavailable
	Revision                  uint64
	Source                    string
	AcceptedAt                time.Time
	Windows                   []ControlWindow
	Active                    *ControlWindow
	LastRejection             string
	LastRejectionAt           time.Time
	MaxChargeW, MaxDischargeW int
}
// Options gains: Control func() ControlStatus (nil: control shown as off)
```

**Topics** (`<base>` is `<MQTT_TOPIC_PREFIX>/<device id>`): `<base>/plan/set` (Home Assistant → daemon, QoS 1, not retained, subscribed with retain handling 2); `<base>/plan` (daemon → broker, QoS 1, retained, subscribed with retain handling 0, `NoLocal` off). Discovery: `<HA_DISCOVERY_PREFIX>/sensor/<id>_control_{state,mode,power,until,plan,last_rejection,last_release}/config` and `<HA_DISCOVERY_PREFIX>/button/<id>_control_cancel/config`.

**Package import rules** (the design's Architecture test table; Task 1 enforces it):

| Package | May import (internal) |
|---|---|
| `cmd` | `internal/cmd` |
| `internal/cmd` | any internal package |
| `internal/buildinfo`, `internal/config`, `internal/stream`, `internal/modbus`, `internal/mqtt`, `internal/control` | none |
| `internal/telemetry` | `stream` |
| `internal/telemetry/telemetrytest` | `telemetry`, `stream`, `mockdevice` |
| `internal/mockdevice` | `stream` |
| `internal/poller` | `stream`, `telemetry` |
| `internal/homeassistant` | `telemetry`, `stream` |
| `internal/publisher` | `homeassistant`, `telemetry` |
| `internal/server` | `telemetry`, `stream` |

**Fixed strings.** Log messages and keys exactly as the design's Logging table. `mock-device listening` (Info, key `addr`) and `mock-device stopped` (Info) *(plan: key name)*. `telemetry.Control.Reason` *(plan)*: `connection cannot write` with state `off`; `target not held` with state `idle` after a give-up; the fault's error text with state `fault`; `""` otherwise.

## Rulings on design ambiguities

The design leaves these open or cannot be built exactly as written; the plan decides them. Reviewers hold tasks to these.

1. **`08-device-control.md` is created in Task 1**, holding only its intro and the package import table, because REQ-SC-19 names that file's table; Task 5 adds the plan sections, as the design's commit table says ("started"), and later tasks extend it.
2. **`readOnlyConn` lands in Task 2**, with `WriteRegister`: from the commit that adds a write method, `capture`'s session and `serve`'s `dialFunc` hold connections behind it, so no type assertion can reach the write before control exists. Task 10 adds `controlConn` and `controlDialFunc` beside it.
3. **REQ-CP-19 (amended) is in Task 4**, because its text names `StartAt`, which Task 4 adds (the design's commit table now agrees). Task 3 amends REQ-CP-20 only.
4. **REQ-LC-08 is split across Tasks 10 and 11.** Task 10 adds it without the words "and its status to the page" (no `server.Options.Control` exists yet); Task 11 replaces the line with the design's full text when it wires the page.
5. **Control removal goes out only in the republish pass** (forced), straight after the 38 discovery configs, while `Config.Control` is false; ticks never send it. Existing republish counts grow by 9 and tick-only counts do not; Task 10 lists each test to update.
6. **A command that closes recovery leaves `Recovery` as `none`** (nothing was recovered); the plan's `Source` is `command`.
7. **`Changed()` fires on every change that can change `Want`**: a plan swap (accepted different command, cancel, recovered plan) and recovery closing by any path. An identical re-send and a rejection do not fire it.
8. **Recovered-plan decoding is two-step**, because v2's `RejectUnknownMembers` applies to the whole value, not one level (the design's `#### Recovered plan` says the same): decode the top level into `map[string]jsontext.Value` with the strict options (duplicates and invalid UTF-8 still fail), take the exact key `windows`, then decode it into the strict window wire type with `RejectUnknownMembers(true)`; error pointers from the second step are prefixed with `/windows`. Recovery applies rules 1 to 19 (rule 3 only below the top level).
9. **`null` is missing.** A member set to `null` counts as absent (rules 6, 8, 10, 14; `from` null means now). `power` must be a JSON number token, else rule 5. An integer `power` that overflows `int` keeps its rule by sign: positive fails rule 13 and negative fails rule 12, each with the text as sent; a fraction or exponent fails rule 11.
10. **Rules apply rule-major.** "The first failing rule wins": rules 8 to 16 are checked rule by rule across all windows, so the lowest-numbered failing rule wins, ties broken by the lowest `N`; the same for 17 and 18 over kept windows, then 19. Rule 5's manual check that `power` is a number token runs before rule 8 across all windows, so a `"200"` in window 2 beats a missing `mode` in window 1.
11. **Truncation is by rune**: quoted user text is cut to 40 runes before `%q`; a reason is cut to 200 runes.
12. **Identical plan** means: the current plan's windows not yet ended at `now`, each with `From` clamped to `max(From, now)`, equal (mode, rounded power, from, until) to the new windows likewise clamped. Then the store keeps the current plan, revision and window IDs; `Command` returns `accepted=true, changed=false`. A recovered plan with no windows left is identical to the empty start plan: revision 0, source `none`, `Recovery` `recovered`.
13. **Window IDs** are `revision<<8 | (index+1)` over the sorted windows.
14. **Discovery key order** is `encoding/json`'s sorted map order (so `"~"` sorts last); the golden files hold the sorted form and tests compare bytes with `json.Compact` of the golden file, as the existing goldens do.
15. **`Entity` also gains `ValueTemplate`** (the design lists `StateTopic` but no template field, and control sensors need their own templates), and an unexported `control bool` set by the control-row constructors; `Bridge()` returns `e.bridge != nil || e.control`, so control entities use bridge availability only. A non-empty `JSONAttributesTemplate` also emits `json_attributes_topic: ~/plan`.
16. **`mockdevice.Option` becomes `func(*options)`** over one unexported struct shared by `New` and `NewSim`; every existing `With…` keeps its name and meaning. No caller constructs an `Option` literal today.
17. **The simulator's clock rules.** The override is active when the point is 1 and `now − lastHeartbeat < Watchdog` (so inactive at exactly 60 s). A ramp caused by a write starts at that write's clock time; a ramp caused by a watchdog expiry starts at `lastHeartbeat + Watchdog`, so lazy evaluation gives the same values whenever the next request comes.
18. **`decide` returns at most one write.** A target or control point write is returned followed by an `opRead` (its verify read); a heartbeat stands alone. The session runs `decide` again after every read.
19. **A reconnect resume heartbeat honours the 20 s spacing**: it is sent when at least `Heartbeat` has passed since the last heartbeat, else the wake is set for when it is due (REQ-PL-18 has no exception).
20. **`releaseOwed`** is true at process start and set by a fault. A lost write (transport or protocol error) sets `pointUnknown` instead, and the first read after the reconnect settles it by REQ-PL-19 and design decision 37 (resume only on a match with what the plan wants now, otherwise release with `stale_override` before any heartbeat). Any read showing control point 0 clears both `releaseOwed` and `pointUnknown`.
21. **Initial reconcile state** with control on and a writable connection expected: `releasing` (a release is owed), `Since` the poller's construction time. A control read that returns a Modbus exception is a read exception (table row error, `Link.Exceptions`), and the cycle is retried 5 s later.
22. **`window_ended` versus `plan_changed`**: when a release is due because no hold is wanted, the reason is `window_ended` if the window the last decision acted on has `Until ≤ now`, else `plan_changed`.
23. **Task 6 interim failure handling**: a failed write is counted (`Writes`, `WriteFailures`, `Streak`, `LastError`) and sets `retryAt = now + 5 s`; Task 7 replaces the fixed 5 s with the design's schedule and adds the fault. Task 6 sends nothing at shutdown; Task 7 adds the release.
24. **`Hooks.OnInbound` is called only with control on** (mock mode, once the mock bridge's service exists), mirroring "no subscription when control is off".
25. **Browser QA covers the `off` and `idle` states** in a real browser: a plan can reach a running mock-mode `serve` only through `Hooks.OnInbound`, which only tests can call, so `holding` and `fault` are proven by the page tests and not screenshotted.
26. **The architecture test walks the module root**, skipping directories whose name starts with `.` or `_` and those named `bin`, `dist`, `testdata` and `vendor`, so `.claude/worktrees` copies are never checked.
27. **The probe is deleted in Task 2**, as the design's commit table says; Task 12 re-checks that it is gone. Nothing of it is tracked: `bin/` is git-ignored (`/bin/` in `.gitignore`) and the scratch source lives outside the repository.
28. **Acknowledged writes and retries** (design `#### Failures and the fault`, decision 13, REQ-PL-20, REQ-PL-21). `lastTargetWrite`, `lastTake` and `lastWrittenTarget` are set by the session only after the device acknowledged the write, never by `decide`, and the floors count from them. A retry after a failed write waits for `retryAt` (5 s, then 10 s), not for a floor, and is bounded by the three-failure fault; `retryAt` holds back only the write that failed (same kind, same window), so a release wanted after a cancel goes at once. A retry is a wake that queues a read first. One write is at most one failure: the verify read after a failed write does not add a "will not stick" failure. Expected fault timing is about 15 s after the first failure both for a device that answers every write with an exception and for a control point that is acknowledged but will not stick (failure, retry 5 s later, retry 10 s after that), plus request round trips.

---

### Task 1: architecture test — the package import rules

**Goal:** a test that fails when any non-test package imports an internal package its row does not allow, or when a package has no row.

**Files:**
- Create: `internal/archtest/imports_test.go` (package `archtest_test`, stdlib only), `docs/specs/08-device-control.md`
- Docs: `docs/specs/REQUIREMENTS.md` — add REQ-SC-19.

**Design:** `## Architecture test`; `## Packages and import directions`. **Requirements:** REQ-SC-19.

**Interfaces:**
- Consumes: nothing.
- Produces: the import table (Shared contracts) as Go data in the test; later tasks add no row unless they add a package.

- [ ] **Step 1: Write the test**

```go
// rules maps each package directory (module-relative, "/" separated) to the
// internal packages (module-relative) it may import; "*" allows any.
var rules = map[string][]string{
	"cmd":                             {"internal/cmd"},
	"internal/cmd":                    {"*"},
	"internal/buildinfo":              nil,
	"internal/config":                 nil,
	"internal/stream":                 nil,
	"internal/modbus":                 nil,
	"internal/mqtt":                   nil,
	"internal/control":                nil,
	"internal/telemetry":              {"internal/stream"},
	"internal/telemetry/telemetrytest": {"internal/telemetry", "internal/stream", "internal/mockdevice"},
	"internal/mockdevice":             {"internal/stream"},
	"internal/poller":                 {"internal/stream", "internal/telemetry"},
	"internal/homeassistant":          {"internal/telemetry", "internal/stream"},
	"internal/publisher":              {"internal/homeassistant", "internal/telemetry"},
	"internal/server":                 {"internal/telemetry", "internal/stream"},
}
```

- `TestPackageImportRules`: find the module root by walking up from the working directory to `go.mod`, read the module path from its `module` line; `filepath.WalkDir` the root, skipping per ruling 26; for every directory holding a non-`_test.go` `.go` file, fail with `package <dir> has no import rule; add it to docs/specs/08-device-control.md and this table` if it has no row; parse each such file with `parser.ParseFile(fset, path, nil, parser.ImportsOnly)`; for every import under the module path, fail with `<file>: imports <pkg>, not allowed for <dir>` unless the row allows it. A row for a directory that does not exist yet (`internal/control`) is fine.
- `TestPackageImportRulesCatchViolation`: run the same checker function on an in-memory case (a `map[string][]string` of dir → imports, built by hand: `internal/poller` importing `<module>/internal/modbus`) and assert it reports exactly that violation. Factor the check into `func violations(module string, imports map[string][]string) []string` so both tests use it.

- [ ] **Step 2: Run** `go test ./internal/archtest/` — expected: PASS on today's tree (the table matches `go list` output; if it fails, the table or the code is wrong — report, do not loosen the table).

- [ ] **Step 3: Docs**
  - Create `docs/specs/08-device-control.md`: title `# 08 — Device control`; a two-sentence intro (Home Assistant queues timed charge and discharge windows that the daemon applies over local Modbus; this file grows with the feature and is completed at the end of the branch); `## Package import rules`: the table above with one sentence each on what it guarantees (only `internal/cmd` imports `modbus`, `mqtt` or `control`; the poller imports neither `control` nor `modbus`), that `internal/archtest` enforces it on every non-test file, that test files and `e2e` are exempt, and that a new package needs a row.
  - `REQUIREMENTS.md`: add REQ-SC-19 after REQ-SC-18, exactly as the design words it.

- [ ] **Step 4: Verify** — per-task verification. Once, by hand and not committed: add `_ "github.com/gsdevme/ecoflow-stream-manager/internal/modbus"` to `internal/poller/poller.go`, see `TestPackageImportRules` fail naming it, revert.

- [ ] **Step 5: Commit**

```sh
git add internal/archtest docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
test(arch): enforce package import rules

A stdlib test parses every non-test package's imports and fails on an
internal import its row does not allow or on a package with no row. The
table lives in the new device control spec, with internal/control listed
ahead of its creation.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 2: modbus — function 06 single-register write

**Goal:** `WriteRegister` with an exact echo check, the allowlist, and every existing connection holder kept read-only; the probe's findings recorded and the probe deleted.

**Files:**
- Modify: `internal/modbus/client.go`, `internal/modbus/client_test.go`, `internal/stream/table.go`, `internal/stream/table_test.go`, `internal/cmd/capture.go`, `internal/cmd/serve.go`, `internal/cmd/dial_test.go` (package `cmd`; `capture_test.go` is package `cmd_test` and cannot reach `session`)
- Create: `internal/cmd/conn.go`
- Docs: `docs/specs/01-register-map.md`; `docs/specs/REQUIREMENTS.md` — amend REQ-MB-01; add REQ-MB-10, REQ-RM-16.

**Design:** `### The write path and the allowlist`; `## What the probe established`. **Requirements:** REQ-MB-01 (amended), REQ-MB-10, REQ-RM-16.

**Interfaces:**
- Consumes: `Client.exchange`, `roundTrip`, `decode`, `malformed` (`internal/modbus/client.go`); `session` (`internal/cmd/capture.go:221`); `dialFunc` (`internal/cmd/serve.go:215`); test helpers `newFake`, `frame`, `txOf`, `ok`, `exception` (`internal/modbus/client_test.go`).
- Produces: `modbus.FuncWriteSingle`, `(*modbus.Client).WriteRegister`, `stream.ControlWritable`, `readOnlyConn` (Shared contracts).

- [ ] **Step 1: Write the failing tests**

`internal/modbus/client_test.go` (add a reply helper `echo` that answers with the request's own 12 bytes, and `excWrite(code)` answering `0x86, code`):

- `TestWriteRegisterRequestFrame` — `WriteRegister(ctx, 45650, 0xFF6A)` sends exactly `tx(2) 00 00 00 06 01 06 B2 52 FF 6A` (12 bytes) and returns nil on an echo.
- `TestWriteRegisterRejectsBadEcho` — table, each on a fresh client; each returns an error wrapping `modbus.ErrProtocol`, and the next `ReadHolding` on that client fails with the "unusable" error:

| name | reply PDU (after a well-formed MBAP header for its length) |
|---|---|
| address | `06 B2 53 FF 6A` |
| value | `06 B2 52 FF 6B` |
| function 03 | `03 02 FF 6A` |
| exception 0x83 | `83 02` |
| short | `06 B2 52 FF` |
| long | `06 B2 52 FF 6A 00` |

- `TestWriteRegisterException` — reply `86 02`: error is `*modbus.ExceptionError` with `Function == 0x06`, `Code == 2`, `stream.ExceptionCode(err)` is `(2, true)`; a following `ReadHolding` succeeds (client usable).
- `TestWriteRegisterTimeout` and `TestWriteRegisterContextCancelUnblocks` — mirror `TestTimeout` and `TestContextCancelUnblocks` for a write: bounded by the client timeout, unblocked by cancellation, client unusable afterwards.
- `TestOnlyFunctions03And06OnTheWire` — a session of reads and writes (including a refused one); every frame's byte 7 is `0x03` or `0x06`, and every `0x06` frame came from `WriteRegister`. Keep `TestOnlyFunction03OnTheWire` unchanged.
- `TestHostNeverInErrors` gains a `write` subtest: a write on a connection whose peer has closed names neither the host nor `:port`.

`internal/stream/table_test.go`:
- `TestControlWritable` — over every `uint16` address, exactly 40608, 45649 and 45650 are true.

`internal/cmd/dial_test.go` (package `cmd`), both tests:
- `TestDialFuncConnCannotWrite` — dial the mock; `_, ok := conn.(poller.RegisterWriter)` is false (define the interface locally in the test if `poller.RegisterWriter` does not exist yet: `interface{ WriteRegister(context.Context, uint16, uint16) error }`).
- `TestCaptureSessionCannotWrite` — `s := &session{…mock addr…}; s.connect(ctx)`: `s.current` asserted to the same write interface is false.

- [ ] **Step 2: Run** `go test ./internal/modbus/ ./internal/stream/ ./internal/cmd/` — expected: FAIL to build (`undefined: WriteRegister`, `undefined: stream.ControlWritable`), and the two `cmd` tests fail (the dialled value is a `*modbus.Client`).

- [ ] **Step 3: Implement**
  - `client.go`: `FuncWriteSingle uint8 = 0x06` beside `FuncReadHolding`. Unexported `request{fn, addr, word}`; one `roundTrip(req request)` builds the only frame (function code from `req.fn`, which is only ever one of the two constants). `ReadHolding` and `WriteRegister` share the semaphore, `broken`, deadline and cancellation path (one helper, e.g. `do(ctx, req) ([]uint16, error)`). `decode(req, pdu)` dispatches by `req.fn`: the read path as today; the write path accepts only PDU `06 aH aL vH vL` exactly echoing (MBAP length 6) or `86 code` (length 3) → `&ExceptionError{Function: FuncWriteSingle, Code}`; anything else is `malformed`, with error text `write register <addr> value <value>` (a register address, never a network address). Package doc: "function 03, and function 06 only through `WriteRegister`; there is no function 16 and no generic way to send another code". `WriteRegister`'s doc block states the echo rule, the exception rule and that the caller must hold the allowlist.
  - `table.go`: `ControlWritable(addr uint16) bool` with a doc block naming the three registers and that the daemon's control adapter and the mock both call it.
  - `conn.go`: file doc (why connection holders outside control are read-only); `readOnlyConn` with its two methods.
  - `capture.go`: `session.current` and `dial` use `interface{ stream.Reader; io.Closer }`, built as `readOnlyConn{r: c, c: c}`; `redial` returns it; `probe` keeps its own connection behind the same type.
  - `serve.go`: `dialFunc` returns `readOnlyConn{r: c, c: c}` (still a literal nil `poller.Conn` on error); doc block says it has no write method.

- [ ] **Step 4: Run** `go test -race ./internal/modbus/ ./internal/stream/ ./internal/cmd/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `01-register-map.md`: rewrite question 8's answer: a second client is not workable under sustained polling (the probe of 2026-12-13, read-only reads included, timed out for 20 s while the daemon read, then the reverse: connection contention); the 2026-12-07 single 319 ms read did not show it; the daemon holds one connection, and control shares it. Add a `### Control probe (2026-12-13)` subsection under `## The capture` with the design's two probe tables (registers used; question and measured answer), the consequences that apply to the register map (heartbeat is the dead-man's switch; registers are not cleared at timeout and a heartbeat revives them; sign positive charges), and the "Not tested" list. Replace the closing "Not answered by a capture" sentence so heartbeat timeout behaviour points at the new subsection. Keep the grid sign "unconfirmed" label (the design's open question is the owner's).
  - `REQUIREMENTS.md`: replace REQ-MB-01 and add REQ-MB-10 after REQ-MB-09 and REQ-RM-16 after REQ-RM-15, exactly as the design words them.

- [ ] **Step 6: Delete the probe (local, untracked)** — `git ls-files bin` prints nothing; if `bin/probe` exists, `git check-ignore bin/probe` prints it and it is removed with `rm bin/probe`; the probe's scratch source is removed if present, at the location the controller gives. Neither appears in `git status`. If the scratch source cannot be removed (permission), report it; it never blocks the commit.

- [ ] **Step 7: Verify** — per-task verification; `git grep -n 'bin/probe'` matches only the design and this plan (no code, Makefile, workflow or spec references the probe binary).

- [ ] **Step 8: Commit**

```sh
git add internal/modbus internal/stream internal/cmd docs/specs/01-register-map.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(modbus): add function 06 single-register write

WriteRegister sends function 06 through the one frame builder and
accepts only an exact echo or a 0x86 exception. stream.ControlWritable
is the allowlist of the three control registers. capture and serve keep
connections behind a read-only wrapper. The register map records the
control probe and corrects the second-connection answer.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 3: mockdevice — simulate control point, watchdog and power ramp

**Goal:** the mock becomes a behavioural simulator, unchanged for reads until something writes.

**Files:**
- Create: `internal/mockdevice/sim.go`, `internal/mockdevice/sim_test.go`
- Modify: `internal/mockdevice/server.go`, `internal/mockdevice/server_test.go`
- Docs: `docs/specs/08-device-control.md` — add `## The mock device`; `docs/specs/REQUIREMENTS.md` — add the `MD` prefix row to the header table, amend REQ-CP-20, add REQ-MD-01 to REQ-MD-06.

**Design:** `### The mock device (internal/mockdevice)` (everything except exclusive mode, `StartAt` and `mock-device`). **Requirements:** REQ-CP-20 (amended), REQ-MD-01 to REQ-MD-06.

**Interfaces:**
- Consumes: Task 2's `stream.ControlWritable`; `stream.Encode`, `stream.Decode`, `stream.ByName`, `stream.WireAddress`; `Server.respond`, `exception`, `record`, `dropWriteOnly` (`internal/mockdevice/server.go`); test helpers `rawExchange`, `start`, `dial`, `wantException` (`server_test.go`).
- Produces: `Sim`, `SimControl`, `NewSim`, `(*Sim).Read`, `(*Sim).Write`, `(*Sim).Control`, `WithClock`, `WithWatchdog`, `WithRamp`, `(*Server).Control`, `Option func(*options)` (Shared contracts).

- [ ] **Step 1: Write the failing tests**

`sim_test.go` (package `mockdevice`; a fake clock `type clock struct{ mu; t time.Time }` with `now()` and `advance(d)`; words from `Synthetic()` plus `45649: 0, 45650: 0`):

- `TestSimReadsUnchangedWithoutWrites` — for every assigned address, `Read(a, 1)` returns the word given; 40608 returns exception 2.
- `TestSimWriteExceptions` — table of `Write(addr, value)` → code: `(45649, 0..4) → 0`, `(45649, 5) → 3`, `(45650, 0xFF6A) → 0`, `(40608, 1) → 0`, `(40608, 2) → 3`, `(40536, 10) → 2` (backup reserve, off the allowlist), `(100, 1) → 2`.
- `TestSimWatchdog` — point 1, target 150, heartbeat at t0: `Control().Active` true at t0+59 s, false at t0+60 s.
- `TestSimTimeoutKeepsRegisters` — after the timeout, `Read(45649, 2)` still returns `1, 150`.
- `TestSimHeartbeatRevives` — 90 s after the timeout, one `Write(40608, 1)` makes `Active` true again with the stale target.
- `TestSimRamp` — `WithRamp(6 s)`: take to +150 W at t0 (target, point, heartbeat at the same instant): `battery_power` reads 0, 75, 150 W at t0, +3 s, +6 s; `grid_power` reads 312.5 plus the same delta; `inverter_active_power` reads the negative delta; `system_consumption_power` and `system_soc` unchanged. After expiry at t0+60 s (no further heartbeat): battery 150, 75, 0 at t0+60, +63, +66 s (ruling 17).
- `TestSimRampInterruptedStartsFromCurrent` — mid-ramp at +3 s (75 W) the target changes to −150: at +6 s the value is 75 + (−225 × 3/6) = −37.5.
- `TestSimNoGoroutines` — `runtime.NumGoroutine()` before and after `NewSim` and a hundred requests is equal.

`server_test.go`:
- `TestServerWriteEchoes` — `rawExchange(… 06 B2 51 00 01)` returns the same PDU; `Control().Point == 1`; `FunctionCounts()[6] == 1`.
- `TestServerRefusedWriteIs0x86` — `06 9E A0 00 0A` (40608 value 10) → `86 03`; `06 9E 98 00 0A` (40600, off the allowlist) → `86 02`.
- `TestServerReadExceptionKeeps0x83` — the existing gap read still answers `83 02`.
- `TestCountsOtherFunctions` — **updated**: function 16 (`10 00 64 00 01 02 00 01`) → `90 01`; function 06 to address 100 → `86 02`; `FunctionCounts() == {16: 1, 6: 1}`.
- `TestSimSeedsControlFromWords` — `NewSim` with `45649: 1, 45650: 0xFF6A` reports `Point 1`, `TargetW −150`, `Active` false; `Server.SetWords(map[uint16]uint16{45650: 100})` changes `Control().TargetW` to 100.
- `TestServerControl` — after point, target and heartbeat writes, `s.Control()` reports them with `Active` true; `WithClock` on the server advances the watchdog without sleeping.

- [ ] **Step 2: Run** `go test ./internal/mockdevice/` — expected: FAIL to build (`undefined: NewSim`, `undefined: WithClock`).

- [ ] **Step 3: Implement**
  - `server.go`: `Option func(*options)`; `options` holds the existing settings (`dropAfter`, `failAt`, `maxConns`, `delay`) and the simulator's (`clock`, `watchdog`, `ramp`); `New` builds the `Sim` from the same options and keeps the read-side failure options (`failAt`, delay, drops) in the server. `respond` handles function 03 (fail addresses first, then `sim.Read`) and function 06 (`len(pdu) == 5`, else `exception(0x06, 3)`; then `sim.Write`; echo on 0, `exception(0x06, code)` otherwise); anything else `exception(fn, 1)`. `exception(fn, code uint8) []byte` returns `{fn | exceptionBit, code}`. `SetWords` merges into the sim's baseline. `Control()` delegates. Package doc: replace "not a simulator" with the simulator's behaviour in two sentences (control point, watchdog, ramp; reads unchanged until a write).
  - Control registers are seeded from the words: `NewSim` (and so `New`) takes the initial control point from `words[45649]` and the initial battery target from `words[45650]` (as `int16`), so a test can preload a stale override; `SetWords` updates them the same way when it carries either address. The heartbeat starts never sent.
  - `sim.go`: file doc citing the probe as the source of the model; `Sim` with its own mutex (the server serves connections concurrently), evaluated lazily at `clock()` on each call; ramp state `{from, to float64; start time.Time}` per ruling 17; encode the three power registers with `stream.Encode` of their table registers. Doc blocks on `Sim` (no goroutines; safe for concurrent use), `NewSim`, `Read`, `Write`, `Control`, each `With…`.

- [ ] **Step 4: Run** `go test -race ./internal/mockdevice/ ./internal/poller/ ./internal/cmd/ ./e2e/` — expected: PASS; every existing read test unchanged.

- [ ] **Step 5: Docs**
  - `08-device-control.md`: `## The mock device` — the requests list and the behaviour list from the design (without exclusive mode and `mock-device`, which Task 4 adds), that exception 02 off the allowlist is mock policy possibly stricter than the device, and the injected clock.
  - `REQUIREMENTS.md`: header table gains `| \`MD\` | The behavioural mock device: simulation, watchdog, ramp, exclusive mode, \`mock-device\` |`; a new `## MD — Mock device` section after `## HA` with REQ-MD-01 to REQ-MD-06 exactly as the design words them; replace REQ-CP-20 with the design's amended text.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/mockdevice docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(mockdevice): simulate control point, watchdog and power ramp

A goroutine-free Sim behind the server answers function 06 on the three
allowlisted registers with an exact echo, refuses the rest with 0x86
exceptions, drops the override 60 s after the last heartbeat without
clearing the registers, and ramps battery, grid and inverter power over
6 s, all on an injectable clock. Reads are unchanged until a write.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 4: mockdevice — exclusive-client mode and the standalone `mock-device` command

**Goal:** an opt-in mode that reproduces the device's connection contention, a loopback-only `StartAt`, and a subcommand that serves the simulator on its own.

**Files:**
- Modify: `internal/mockdevice/server.go`, `internal/mockdevice/server_test.go`, `internal/cmd/root.go`, `internal/cmd/root_test.go`, `e2e/help_test.go`
- Create: `internal/cmd/mockdevice.go`, `internal/cmd/mockdevice_test.go` (package `cmd_test`)
- Docs: `docs/specs/08-device-control.md` `## The mock device` (exclusive mode, standalone); `docs/specs/REQUIREMENTS.md` — amend REQ-CP-19, REQ-SC-14; add REQ-MD-07 to REQ-MD-09.

**Design:** `### The mock device` (exclusive-client mode, **Standalone**). **Requirements:** REQ-MD-07, REQ-MD-08, REQ-MD-09, REQ-SC-14 (amended), REQ-CP-19 (amended, ruling 3).

**Interfaces:**
- Consumes: Task 3's `Server`, `options`, `Synthetic`; `newRootCommand` (`internal/cmd/root.go:66`).
- Produces: `WithExclusiveClient`, `(*Server).StartAt`; `newMockDeviceCommand() *cobra.Command` (unexported).

- [ ] **Step 1: Write the failing tests**

`server_test.go`:
- `TestWithExclusiveClient` — `New(Synthetic(), WithExclusiveClient())`, both clients as raw connections (`rawConn`) sending MBAP frames, because a `modbus.Client` that timed out is unusable: A's read of 40527 is answered; B connects and its read is answered; A sends a read (tx 2) and gets nothing within 200 ms (read deadline), yet `FunctionCounts()[3]` counts it; B closes; A, the newest open connection again, sends a read (tx 3) and is answered with tx 3 (the unanswered tx 2 is never answered later).
- `TestStartAtLoopbackOnly` — table: `127.0.0.1:0` OK (returns a `127.0.0.1:` address), `localhost:0` OK, `[::1]:0` OK (skip if `net.Listen("tcp", "[::1]:0")` fails), and refused with an error and no listener: `0.0.0.0:0`, `:0`, `192.0.2.1:5020`, `example.com:0`, `[::]:0`. A refused call leaves the server startable with `Start`.

`mockdevice_test.go` (package `cmd_test`; reuse the existing `lockedBuffer` from `internal/cmd/version_test.go`, same package, for stderr; do not redefine it):
- `TestMockDeviceServesAndStops` — `cmd.RunWith(ctx, []string{"mock-device", "--listen", "127.0.0.1:0"}, getenv, …)` in a goroutine; wait for `mock-device listening`; parse `addr=`; a `modbus.Dial` reads `system_soc` (40527) as 57; cancel; `RunWith` returns nil; stderr has `mock-device stopped`.
- `TestMockDeviceExclusiveFlag` — with `--exclusive`, a second client starves the first (as above, briefly).
- `TestMockDeviceRefusesNonLoopback` — `--listen 192.0.2.1:5020` returns an error containing `mock-device:` and naming loopback; nothing listens.
- `TestMockDeviceIgnoresEnvironment` — `getenv` returns `MODE=live`, `DEVICE_HOST=192.0.2.1`, `LOG_FORMAT=json`; the command still serves on loopback and logs text (`msg=` form).

`root_test.go`: `TestRunHelpListsRootCommand` also asserts `mock-device` appears. `e2e/help_test.go`: add `TestHelpListsMockDevice`.

- [ ] **Step 2: Run** `go test ./internal/mockdevice/ ./internal/cmd/ ./e2e/` — expected: FAIL (`undefined: WithExclusiveClient`, unknown command `mock-device`).

- [ ] **Step 3: Implement**
  - `server.go`: exclusive mode records each open connection's accept sequence; a request on a connection that is not the newest open one is counted and never answered (the connection keeps reading). `StartAt(addr)`: `net.SplitHostPort`; host `localhost`, or a literal IP whose `netip.Addr.IsLoopback()`; otherwise `mockdevice: listen address must be loopback` before any listen; shares `Start`'s once-only rules. `Start()` stays `127.0.0.1:0`. Doc blocks state both rules.
  - `mockdevice.go`: file doc; `newMockDeviceCommand()` — `Use: "mock-device"`, a `Short` and `Long` from the design (ignores `MODE` and every environment variable; pointing `serve` at it needs `MODE=live`, which only the owner runs), flags `--listen` (default `127.0.0.1:5020`) and `--exclusive`, `Args: cobra.NoArgs`; RunE builds a text `slog` logger on `c.ErrOrStderr()` at Info, starts `mockdevice.New(mockdevice.Synthetic(), opts…)` with `StartAt`, logs `mock-device listening` `addr`, waits for `c.Context().Done()`, closes, logs `mock-device stopped`, returns nil; a start error is `mock-device: %w`.
  - `root.go`: `root.AddCommand(newMockDeviceCommand())`.

- [ ] **Step 4: Run** `go test -race ./internal/mockdevice/ ./internal/cmd/ ./e2e/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `08-device-control.md` `## The mock device`: exclusive-client mode and `### Standalone` (the command line, flags, logs, loopback rule, the `MODE=live` note).
  - `REQUIREMENTS.md`: REQ-MD-07 to REQ-MD-09 exactly as the design words them; replace REQ-CP-19 with the design's amended text; replace REQ-SC-14 with: `- **REQ-SC-14** Run bare, the root command prints its help listing \`capture\`, \`mock-device\` and \`serve\`; \`--version\` (or \`-v\`) prints \`ecoflow-stream-manager version <version>\`; an unknown positional argument is an error; cobra prints no usage or error itself. → \`internal/cmd/root.go\``

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/mockdevice internal/cmd e2e/help_test.go docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(mockdevice): add exclusive-client mode and standalone mock-device command

WithExclusiveClient answers only the newest open connection, as the
device does under contention. StartAt listens on a loopback address
only. mock-device serves the synthetic installation on --listen until
interrupted, ignoring the environment.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 5: control — plan model, validation and atomic store

**Goal:** the pure `internal/control` package: strict command parsing with the design's 19 rules, recovery, the store with `Want`, and the plan state document.

**Files:**
- Create: `internal/control/doc.go`, `plan.go`, `store.go`, `document.go`, `plan_test.go`, `store_test.go`, `document_test.go`, `testdata/document/empty.json`, `testdata/document/holding.json`, `testdata/document/rejected.json`
- Modify: `.claude/skills/go-1.27/SKILL.md` (the `## JSON` note)
- Docs: `docs/specs/08-device-control.md` — add `## The plan`; `docs/specs/REQUIREMENTS.md` — add the `CT` prefix row and a `## CT — Control` section with REQ-CT-01 to REQ-CT-10.

**Design:** `### The plan (internal/control)` (all subsections), `#### Want`, the `internal/control` block of `## Go API sketch`, `### Logging` (for the reason texts). **Requirements:** REQ-CT-01 to REQ-CT-10.

**Interfaces:**
- Consumes: nothing internal (the package imports no internal package).
- Produces: everything under `internal/control` in Shared contracts. `Window.TargetW` is `+PowerW` for charge, `−PowerW` for discharge.

- [ ] **Step 1: Write the failing tests**

`plan_test.go` (`now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)`, `l := DefaultLimits(1000, 800)`, helper `win(mode, power, from, until string) string` building one window object; `t13 = "2026-12-13T13:00:00Z"`):

- `TestParseCommandRules` — table `{name, payload, reason}`; each `ParseCommand` returns a `*Rejection` with `Reason` exactly:

| rule | payload (abridged) | reason |
|---|---|---|
| 1 | `{"windows":[]}` padded with spaces to 16385 bytes | `plan larger than 16384 bytes` |
| 2 | `{"windows":[]}x` | prefix `not valid JSON at byte ` followed by an integer |
| 3 | `{"Windows":[]}` | `unknown field "Windows"` |
| 3 | one window with `"extra":1` | `unknown field "extra"` |
| 4 | `{"windows":[],"windows":[]}` | `duplicate field "windows"` |
| 4 | one window with `"mode"` twice | `duplicate field "mode"` |
| 5 | `{"windows":{}}` | `field "/windows" has the wrong type` |
| 5 | window `"mode":1` | `field "/windows/0/mode" has the wrong type` |
| 6 | `{}` and `{"windows":null}` | `missing "windows"` |
| 7 | 49 valid touching 1 h windows | `too many windows: 49, at most 48` |
| 8 | no `mode` | `window 1: missing "mode"` |
| 9 | `"mode":"idle"` | `window 1: mode "idle" is not charge or discharge` |
| 10 | no `power` | `window 1: missing "power"` |
| 11 | `200.5`, `2e2` | `window 1: power 200.5 is not a whole number of watts`, `window 1: power 2e2 is not a whole number of watts` |
| 12 | `-50` | `window 1: power -50 is negative; the mode gives the direction` |
| 13 | charge `1020`; discharge `801` | `window 1: charge power 1020 W is over the 1000 W limit`; `window 1: discharge power 801 W is over the 800 W limit` |
| 14 | no `until` | `window 1: missing "until"` |
| 15 | `"until":"13:00"`; `"from":"2026-12-13T13:00:00"` | `window 1: until "13:00" is not an RFC 3339 time with an offset`; `window 1: from "2026-12-13T13:00:00" is not an RFC 3339 time with an offset` |
| 16 | from 14:00, until 13:00 | `window 1: from is not before until` |
| 17 | until `2026-12-15T12:00:01Z` | `window 1: until is more than 48 h ahead` |
| 18 | from 12:30:00, until 12:30:59 | `window 1: lasts 59 s, at least 60 s` |
| 19 | window 1 12:30–14:00, window 2 12:00–13:00 | `windows 1 and 2 overlap` |
| order | window 1 power 1020 charge, window 2 mode `"idle"` | `window 2: mode "idle" is not charge or discharge` (rule 9 before 13, ruling 10) |

- `TestParseCommandPowerShapes` (Review Focus 1) — `"200"` → rule 5 `field "/windows/0/power" has the wrong type`; `null` → `window 1: missing "power"`; `99999999999999999999` charge → `window 1: charge power 99999999999999999999 W is over the 1000 W limit`; `-99999999999999999999` → `window 1: power -99999999999999999999 is negative; the mode gives the direction`; window 1 missing `mode` with window 2 `"power":"200"` → the rule 5 reason for `/windows/1/power` (ruling 10).
- `TestParseCommandRounding` — 175 → 150; 40 → 0; 1000 → 1000; 999 → 950.
- `TestParseCommandDropsEndedWindows` — a window ending 11:00 and one ending 12:00:59 are dropped and a 13:00 window kept; a plan of only ended windows returns an empty, non-nil slice and no error; an ended window with `"mode":"idle"` still fails rule 9.
- `TestParseCommandTimes` (Review Focus 3) — `until` `2026-12-13T14:00:00+01:00` → `Until` equals 13:00 UTC with location UTC; missing `from` and past `from` (11:00) → `From == now`; windows sorted by `from`; touching windows (13:00 until, 13:00 from) accepted.
- `TestReasonTruncatesByRune` (Review Focus 2) — mode of 50 `é` → reason contains `%q` of the first 40 runes and is valid UTF-8; a constructed reason over 200 runes is cut to 200 runes (test the unexported cut helper directly).
- `TestParseRecovered` — a full plan document (as `Document` writes it, with `revision`, `active`, `rejected`, `control`) yields its windows; an unknown member inside a window still fails rule 3 with `unknown field "extra"`; a duplicate top-level `windows` fails rule 4; an over-cap window (caps lowered since) fails rule 13; ended windows dropped and `from` clamped as for a command.

`store_test.go`:
- `TestStoreCommandAcceptsAndReplaces` — before recovery closes, `Want` holds nothing; an accepted command returns `(true, true, nil)`, closes recovery with `Recovery == none` and `Source == command` (ruling 6), revision 1, window IDs `1<<8|1`, `1<<8|2`; a different command → revision 2; a rejected command returns `(false, false, *Rejection)`, keeps revision 2 and records `View.Rejected` with `At == now`; a later accepted plan does not clear `Rejected`.
- `TestStoreIdenticalResendKeepsRevision` — accept at 12:00 a window 12:00–13:00 (from clamped); at 12:10 resend the same JSON (from omitted): `(true, false, nil)`, revision and IDs unchanged, no `Changed` signal (ruling 12).
- `TestStoreCancel` — `{"windows":[]}` → revision +1, no windows, `Want(now).Hold` false, `Changed` signalled.
- `TestStoreRecovery` — table of event sequences → final `Recovery`, `RecoveryClosed`, `Source`, revision:
  - `Recover(valid)` → `recovered`, closed, `recovered`, 1; a later `Recover` is a no-op returning nil.
  - `Command(valid)`, then `Recover(other)` → `none`, closed, `command`, 1 (recovery ignored).
  - `Subscribed`, `CloseRecovery` → `none`; `CloseRecovery` returns true once, then false.
  - `Unavailable`, `CloseRecovery` → `none` (closes from unavailable); `Unavailable`, `Subscribed` → `pending`.
  - `Unavailable`, `Command(valid)` → closed by the command.
  - `Unavailable`, `Recover(valid)` → `recovered`, closed (a retained plan that arrives while unavailable, e.g. after a partly refused SUBACK that granted `plan`, is taken).
  - `Recover(over-cap)` → `discarded`, closed, `Rejected` set, `Want` empty.
  - `Recover(only ended windows)` → `recovered`, revision 0, source `none` (ruling 12).
  - a rejected `Command` while pending → still `pending`.
- `TestStoreWant` — plan 12:00–13:00 charge 200, 13:00–14:00 discharge 400, 15:00–16:00 charge 0: at 12:30 `{Hold, 200, id1, 13:00, Next 13:00}`; at 13:00 `{Hold, −400, id2, 14:00, Next 14:00}`; at 14:30 `{Hold false, Window 0, Next 15:00}`; at 15:30 `{Hold, 0, id3, 16:00, Next 16:00}`; at 16:00 zero `Want`.
- `TestStoreChangedNonBlocking` — three changes with nobody receiving do not block; one receive drains the single buffered value.
- `TestStoreConcurrentUse` (Review Focus 4) — goroutines calling `Command` (alternating two plans), `Want`, `View` and `Changed` drains for 1000 iterations each; run under `-race`; every `View.Windows` seen is one of the two plans whole.

`document_test.go`:
- `TestDocumentGolden` — three cases compared byte-for-byte with `json.Compact` of `testdata/document/<name>.json`: `empty` (revision 0, `accepted_at` null, source `none`, `windows` `[]`, `active` null, `rejected` null, control `{"state":"idle","since":"…","last_release_reason":null,"last_release_at":null}`); `holding` (the design's example document, with `last_release_reason` `start_up`); `rejected` (a rejection set).
- `TestDocumentByteEqual` — two `Document` calls on equal views are byte-equal; field order is `revision, accepted_at, source, windows, active, rejected, control`.
- `TestDocumentWindowsDropEnded` — the view at 13:30 of the two-window plan lists only the second window and `active` null.
- `TestRecoveredIgnoresLastRelease` — `ParseRecovered` of a document with `last_release_reason` set yields only its windows (the release fields are not read).

- [ ] **Step 2: Run** `go test ./internal/control/` — expected: FAIL to build (package has no non-test files).

- [ ] **Step 3: Implement**
  - `doc.go`: the package doc from the design's API sketch (pure: no I/O, no goroutines, no clock, no internal imports).
  - `plan.go`: types, `DefaultLimits` (48, 48 h, 60 s, 50, 16384), `Rejection`, the wire types (window members `mode`, `from`, `until` as `*string` or `jsontext.Value`, `power` as `jsontext.Value`), `ParseCommand` and `ParseRecovered` per the design and rulings 8 to 13. Decode options exactly as the design's code block. Map decoder errors by type as the design's `#### Strict decoding` says (`errors.AsType[*jsontext.SyntacticError]` / `*json.SemanticError`, `ErrDuplicateName`, `ErrUnknownName`, `ByteOffset`, `JSONPointer.LastToken()`). `power` parsing: must start with `-` or a digit (else rule 5), checked for all windows before rule 8 (ruling 10); `strconv.Atoi`; a `strconv.ErrRange` is rule 12 for a negative token and rule 13 otherwise, with the token text; any other failure (fraction, exponent) is rule 11.
  - `store.go`: `Store` holding `atomic.Pointer[Plan]` and, under a mutex, the rejection, recovery state and next revision; `changed chan struct{}` 1-buffered with a non-blocking send (ruling 7); every method takes `now`. `View(now)` returns copies.
  - `document.go`: typed structs encoded with `encoding/json`, pointers for nullable fields; times as `Format(time.RFC3339)` in UTC; a zero `Runtime.Since` encodes `null`; a zero `LastReleaseAt` encodes both release fields `null`.

- [ ] **Step 4: Run** `go test -race ./internal/control/ ./internal/archtest/` — expected: PASS; the architecture test confirms `internal/control` imports nothing internal.

- [ ] **Step 5: Docs**
  - `08-device-control.md`: `## The plan` — the command topic and example, the field table, semantics, strict decoding (why v2, the options), the validation table with reasons (rule-major, ruling 10; null as missing, ruling 9), ended windows dropped, the recovered plan (two-step decode, ruling 8), recovery sequencing (with ruling 6), the plan state document with its fields and the release-reason table, and `Want`.
  - `.claude/skills/go-1.27/SKILL.md` `## JSON`: replace the `GOEXPERIMENT` sentence with: `encoding/json/v2` and `encoding/json/jsontext` are generally available in Go 1.27 with no `GOEXPERIMENT`; use them where strictness matters (`RejectUnknownMembers(true)`, `MatchCaseInsensitiveNames(false)`, duplicate names rejected by default, as `internal/control` does); v1 stays fine for encoding typed structs. Keep the frontmatter.
  - `REQUIREMENTS.md`: header row `| \`CT\` | Device control: the plan, its validation, the store, recovery and the plan document |`; a new `## CT — Control` section after `## HA` (before `## MD`) with REQ-CT-01 to REQ-CT-10 exactly as the design words them.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/control .claude/skills/go-1.27/SKILL.md docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(control): plan model, validation and atomic store

A pure package parses plan commands strictly with encoding/json/v2,
applies the 19 validation rules with fixed reasons, rounds power to
50 W, drops ended windows, recovers a retained plan, swaps an immutable
plan atomically, answers Want(now) and encodes the plan state document.
Corrects the go-1.27 skill: json/v2 needs no GOEXPERIMENT.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 6: poller — reconcile control registers in the poll loop

**Goal:** with a `Controller`, the poller reads `45649x2` before any write, takes (target confirmed first), holds with a 20 s heartbeat, releases at a window's end or a cancel, clears at start-up, resumes or releases after a reconnect, re-checks queued writes, and publishes the reconcile status. Floors, retries, the fault and the shutdown release are Task 7.

**Files:**
- Create: `internal/poller/control.go`, `internal/poller/control_test.go` (package `poller`, `decide` table), `internal/poller/reconcile_test.go` (package `poller`, session tests)
- Modify: `internal/poller/poller.go`, `internal/poller/schedule.go`, `internal/poller/fake_test.go`, `internal/telemetry/snapshot.go`, `internal/telemetry/snapshot_test.go`
- Docs: `docs/specs/08-device-control.md` — add `## Reconcile`; `docs/specs/04-telemetry.md` — a `Control` row in the Snapshot table and a `### Reconcile status` subsection; `docs/specs/REQUIREMENTS.md` — amend REQ-PL-04, REQ-PL-12, REQ-PL-13; add REQ-PL-16 to REQ-PL-19, REQ-PL-24 to REQ-PL-27, REQ-TM-11, REQ-TM-12.

**Design:** `### Reconcile in the poll loop` — `#### Seams`, `#### Where reconcile runs` (all but the `WithoutCancel` paragraph), `#### The decision` (rules 1 to 5 without floors), `#### Start-up and every reconnect`, `#### Reconcile states`, the transition table rows that do not involve floors, failures or shutdown; `### Logging`. **Requirements:** REQ-PL-04, REQ-PL-12, REQ-PL-13 (amended), REQ-PL-16 to REQ-PL-19, REQ-PL-24 to REQ-PL-27, REQ-TM-11, REQ-TM-12.

**Interfaces:**
- Consumes: Task 2's `stream.ControlWritable`, `stream.AddrControlPoint`, `AddrBatteryTargetPower`, `AddrHeartbeat`; Task 3's `mockdevice.NewSim`, `(*Sim).Read`, `Write`, `Control` (tests only); `session`, `next`, `drainTicks`, `waitTick`, `read`, `lose` (`internal/poller/schedule.go`); `Poller.publish` (`poller.go:205`); `fakeDevice`, `fakeConn`, `start`, `sleepTo`, `testOptions` (`fake_test.go`).
- Produces: `poller.RegisterWriter`, `Controller`, `Want`, `DefaultHeartbeat`, `Options.Control`, `Options.Heartbeat`; `telemetry.Control`, `Snapshot.Control`, the `Control*` state constants, `ReleaseReason`, `ReleaseReasons`. Unexported, for Task 7:

```go
var controlSpan = stream.Span{Start: stream.AddrControlPoint, Count: 2}
const maxControlWake = 5 * time.Minute
type readback struct{ point uint16; target int16 }
type opKind uint8
const ( opRead opKind = iota + 1; opTarget; opPoint; opHeartbeat )
type ctlOp struct {
	kind    opKind
	value   uint16                  // the word written; unused for opRead
	window  uint64                  // Want.Window the op was decided for
	targetW int16                   // Want.TargetW the op was decided for
	reason  telemetry.ReleaseReason // opPoint with value 0 only
}
type memory struct {
	releaseOwed       bool // true at process start; set by a fault (Task 7); any read showing point 0 clears it
	started           bool // the process's first cycle has been decided
	reconnected       bool // set at every session start after the first; cleared by that session's first decision
	pointUnknown      bool // a write's outcome is unknown (lost connection); any read showing point 0 clears it, else REQ-PL-19 settles it
	acted             Want // what the last decision acted on
	lastHeartbeat     time.Time
	lastWrittenTarget int16  // set by the session after an acknowledged target write, never by decide (ruling 28)
	targetWindow      uint64 // the window lastWrittenTarget was written for
	retryAt           time.Time // the failed write is not re-sent before this (ruling 28)
	failed            ctlOp     // the write that failed, for retryAt's scope
}
func decide(rb readback, w Want, m *memory, now time.Time) (ops []ctlOp, wake time.Time)
```

- [ ] **Step 1: Write the failing tests**

`fake_test.go` — extend, keeping every existing behaviour: `fakeDevice` gains `sim *mockdevice.Sim` (nil by default: today's word map), an op log `ops []opRec` with `opRec{kind string /* "read" or "write" */; addr, count, value uint16; words []uint16 /* what a read returned */; at time.Time; conn int}` appended for every read and write in order, `wscript map[uint16][]outcome` for writes, and helpers `withSim(words map[uint16]uint16) *fakeDevice`, `allOps()`, `writesTo(addr)`. With a sim, reads answer from `sim.Read` (a non-zero code → `excErr(code)`) and `fakeConn.WriteRegister` (latency, script, then `sim.Write`) records the op. Add a test controller:

```go
// planCtl is a Controller whose Want is computed by f from now; set swaps f
// and signals Changed.
type planCtl struct{ mu sync.Mutex; f func(time.Time) Want; ch chan struct{} }
func newPlanCtl(f func(time.Time) Want) *planCtl
func (c *planCtl) Want(now time.Time) Want
func (c *planCtl) Changed() <-chan struct{}
func (c *planCtl) set(f func(time.Time) Want)      // swaps f and signals Changed
func (c *planCtl) setQuiet(f func(time.Time) Want) // swaps f without signalling, to model a wall-clock step
// window returns a Want function holding target for [from, until) as window id.
func window(id uint64, target int16, from, until time.Time) func(time.Time) Want
```

and `assertControlInvariants(t, ops []opRec, wantTarget func(at time.Time) (int16, bool))`, checked per connection: every write to 45649 or 45650 is immediately preceded, among control operations, by a read of `45649x2` (no other write between them) and immediately followed by one (its verify read); every heartbeat (write 40608) is immediately preceded by a read of `45649x2` whose recorded words are point 1 and the target `wantTarget` gives for the heartbeat's time (the fake records the words each read returned); every write's address satisfies `stream.ControlWritable`.

`control_test.go` — `TestDecide` table (`now` fixed; `w1 = Want{Hold: true, TargetW: 200, Window: 0x101, Until: now+1h, Next: now+1h}`):

| name | rb | w | memory before | ops | memory after / wake |
|---|---|---|---|---|---|
| start-up clears | `{1, -150}` | `{}` | `releaseOwed` | `point 0 start_up`, `read` | — |
| start-up clears matching registers | `{1, 200}` | `w1` | `releaseOwed` | `point 0 start_up`, `read` | — |
| start-up point 0 | `{0, 0}` | `{}` | `releaseOwed` | none | `releaseOwed` false, `started` |
| start-up point 0, window open | `{0, 0}` | `w1` | `releaseOwed` | `target 200`, `read` | `releaseOwed` false |
| idle | `{0, 0}` | `{Next: now+10h}` | started | none | wake `now+5m` (cap) |
| take: target first | `{0, 0}` | `w1` | started | `target 200`, `read` | — (`lastWrittenTarget` is the session's, ruling 28) |
| retry not due | `{0, 0}` | `w1` | `retryAt now+5s`, `failed` = target 200 for 0x101 | none | wake `now+5s` |
| retry scope | `{1, 0}` | `{}` | `acted = w1`, `retryAt now+5s`, `failed` = target 200 for 0x101 | `point 0 plan_changed`, `read` | — (a release is not held back) |
| take: point once target read | `{0, 200}` | `w1` | started | `point 1`, `read` | — |
| hold: heartbeat due | `{1, 200}` | `w1` | `lastHeartbeat now-20s` | `heartbeat` | wake `now+20s` |
| hold: heartbeat not due | `{1, 200}` | `w1` | `lastHeartbeat now-5s` | none | wake `now+15s` |
| hold: plan changed target | `{1, 200}` | `w1` with target −400, window 0x102 | `lastWrittenTarget 200, targetWindow 0x101` | `target 0xFE70`, `read` | — |
| touching handover | `{1, 200}` | window 0x102 target 400 | as above | `target 400`, `read` (no point write) | — |
| window ended | `{1, 200}` | `{}` | `acted = w1 with Until now-1s` | `point 0 window_ended`, `read` | — |
| cancel | `{1, 200}` | `{}` | `acted = w1` | `point 0 plan_changed`, `read` | — |
| reconnect resume | `{1, 200}` | `w1` | `reconnected, lastHeartbeat now-25s` | `heartbeat` | `reconnected` false |
| reconnect resume, not due | `{1, 200}` | `w1` | `reconnected, lastHeartbeat now-5s` | none | wake `now+15s` (ruling 19) |
| reconnect mismatch | `{1, -150}` | `w1` | `reconnected` | `point 0 stale_override`, `read` | — |
| reconnect, no plan | `{1, 200}` | `{}` | `reconnected` | `point 0 stale_override`, `read` | — |
| verify shows 0 | `{0, 200}` | `{}` | `releaseOwed` | none | `releaseOwed` false |
| point 0 settles unknown | `{0, 200}` | `{}` | `reconnected, pointUnknown` | none | `pointUnknown` false |

`snapshot_test.go`: `TestReleaseReasons` — exactly the seven values in the design's order; a fresh slice each call.

`reconcile_test.go` (all under `synctest.Test`; poller from `testOptions(d)` with `Control` set and `d := withSim(words)`; `words` = `mockdevice.Synthetic()`; logs captured with the `logged` helper from `observe_test.go`):

- `TestControlWindowTakeHoldRelease` — window 0x101 target 200 from t0+10s to t0+5m: within one cycle of t0+10 s the op log shows read, target write 200, read, point write 1, read, heartbeat; the sim's `Active` is true; heartbeats every 20 s (±pace) until the end; within one cycle of t0+5m a point write 0; then no control request for the next 10 minutes (only fast and slow reads); `assertControlInvariants` holds; logs `control take` (`target_w` 200, `until`) and `control release` (`reason` `window_ended`).
- `TestControlStartUpClearsStaleOverride` — sim preloaded `45649: 1, 45650: 0xFF6A` and an empty plan: the first request of the first session is `45649x2`, the second is the point write 0 with reason `start_up`; no heartbeat ever; `Snapshot().Control.LastReleaseReason == start_up` with `LastReleaseAt` set.
- `TestControlStartUpClearsMatchingRegisters` — sim preloaded `45649: 1, 45650: 200` and a plan whose open window wants 200: the point write 0 (`start_up`) still comes before any heartbeat, then a full take (point write 1 after a read showing 200, then the heartbeat).
- `TestControlSimDropsOverrideWhenHeartbeatsStop` — holding, then the fake drops the connection and refuses every redial (`refuse` large, `perConn` 1): the sim's `Active` turns false 60 s after the last heartbeat (`d.sim.Control()` read at +59 s and +60 s).
- `TestControlTouchingWindowsHandOver` — 0x101 (200, t0+10s–t0+2m) then 0x102 (400, t0+2m–t0+4m): at the boundary one target write 400 and its verify, no point write 0 between the windows.
- `TestControlCancelDropsQueuedWrites` (REQ-PL-25) — two subtests with `d.latency` 1 s so writes are slow: (a) cancel while the target write of a take is in flight: no point write 1 and no heartbeat start after the cancel instant; (b) cancel between a hold read and its heartbeat (cancel while the read is in flight): no heartbeat after the cancel; in both, the next control request after the cancel is a read.
- `TestControlQuietChangeDropsQueuedHeartbeat` (REQ-PL-25 in isolation) — `Pace` 1 s; holding at 200; between the read that confirms point 1 and target 200 and the heartbeat it queues (inside the pace gap), `setQuiet` to an empty plan (no `Changed` signal, so only the pre-write re-check can catch it): no heartbeat is sent, and the next control request is a read of `45649x2`.
- `TestControlReconnectResumesOrReleases` — (a) holding; the fake drops the connection once; on reconnect the first request is `45649x2` and, the registers matching, the next control write is the heartbeat when due (no point write); (b) holding; while disconnected the sim's target is changed to −150 by the test (`d.sim.Write`); on reconnect the point write 0 with `stale_override` comes before any heartbeat, then a full take.
- `TestControlIdleSendsNothing` — empty plan for 2 h after start-up: after the first cycle, zero control requests (no `45649x2` reads, no writes); the 5-minute wakes happen (a `planCtl` counting `Want` calls sees at least 20) but send nothing.
- `TestControlWallClockStep` — a `planCtl` whose window starts at t0+1h, then at t0+2m `setQuiet` to a window already open (no `Changed`): the take starts by t0+2m+5m (the wake cap).
- `TestControlPreemptsAtBlockBoundary` (REQ-PL-04) — the slow pass slowed (`latency` 1 s); a `Changed` during it: the very next request after the block in flight is `45649x2`.
- `TestControlOffNoControlReads` — `Control` nil: in 2 h, no read with start 45649, no write; the slow tier reads 45633x21 as today.
- `TestControlConnectionCannotWrite` (REQ-PL-24) — dial returns a `struct{ Conn }` wrapper hiding `WriteRegister`: `Snapshot().Control` is `{Enabled: true, State: "off", Reason: "connection cannot write"}`; `control connection cannot write` logged at Error once across two reconnects; reads continue; no `45649x2` read.
- `TestControlSnapshotStatus` (REQ-PL-12, REQ-TM-11) — before Run: `Enabled`, `State` `releasing`, `Since` the construction time (ruling 21); after a take: `holding`, `PointRead 1`, `TargetRead 200`, `ReadAt` set, `WantHold`, `WantTargetW 200`, `Until`, `Heartbeats ≥ 1`, `Writes ≥ 2`; after the release: `idle`, `LastReleaseReason window_ended`.
- `TestControlReleaseReasonsRecorded` — subtests for `window_ended`, `plan_changed` (cancel), `start_up`, `stale_override`: each records the reason and time in `Snapshot().Control` and logs `control release` with the same `reason`; a run with no release leaves the reason `""`.

- [ ] **Step 2: Run** `go test ./internal/poller/ ./internal/telemetry/` — expected: FAIL to build (`undefined: Controller`, `unknown field Control`, `undefined: telemetry.ReleaseReasons`).

- [ ] **Step 3: Implement**
  - `snapshot.go`: the `Control*` constants, `Control` (doc block per field group), `Snapshot.Control` after `Link`, `ReleaseReason`, the seven constants, `ReleaseReasons()`. Doc: the zero `Control` means control off; not part of the typed core.
  - `poller.go`: `Options.Control`, `Options.Heartbeat` (negative is an error; zero is `DefaultHeartbeat`); `Poller` gains `ctl Controller`, `heartbeat`, `mem memory` (with `releaseOwed: true`), `control telemetry.Control` (initial per ruling 21 when `ctl != nil`); `publish` copies `control`. Package doc: control in one paragraph (one connection, reconcile in the loop, the two seams; still imports neither `control` nor `modbus`).
  - `control.go`: file doc (reconcile overview); the seams and `Want` with the design's doc comments; `decide` (pure; rules 1 to 5 of the design without floors; reasons per rulings 20 and 22; wake = earliest of heartbeat due, `w.Next`, retry, capped at `now + maxControlWake`); session methods: `startControl()` (asserts `RegisterWriter` on the connection; off with the Error log once per process if absent; else queues `opRead` before identity and marks `reconnected` unless first session), `runControl(ctx, op) bool` (re-checks `Want(time.Now())` before any write per REQ-PL-25, dropping the whole queue and queuing a read; sends; on a read, decodes `controlSpan`, `table.Update`, records read-back, runs `decide`, queues its ops; on a write, updates counters, `lastHeartbeat`, `lastWrittenTarget`, logs `control take` / `control target` / `control release` / `control heartbeat`; publishes after every request), `onControlWake(now)` (queues a read only if `Want(now)`'s hold, window or target differs from `m.acted` or a heartbeat or retry is due — REQ-PL-26), the state derivation after each decision, and the interim failure rule (ruling 23). After an acknowledged write the session sets `lastWrittenTarget`/`targetWindow` (target) and `lastHeartbeat` (heartbeat); `decide` never does (ruling 28). Error attribution for a control request: a Modbus exception (`stream.ExceptionCode`) on a write is a failed write (counted in `telemetry.Control`, connection kept) and on the control read is a read exception (`table.Fail(controlSpan, …)`, `Link.Exceptions`, `noteException` with a `stream.PollBlock{Span: controlSpan, Tier: stream.TierSlow}`); any other error, or an undecodable read, goes through the existing loss path with a block naming the request (`controlSpan` for the read, `{Start: addr, Count: 1}` with `TierSlow` for a write): `noteLoss(block, start, end, err)` then `lose(block, err)`, setting `pointUnknown` when the request was a write. `lose` already clears every queue; tiers with a pass in progress count a partial pass as for any loss, and the control queue is cleared too (`lose`'s doc block gains that sentence; it must not assume the block heads a tier queue).
  - `schedule.go`: `session` gains `ctl []ctlOp` and `ctlT *time.Timer`; `next()` returns control ops first (keep its block return type by having the loop check `s.ctl` before `next()`); every control op goes through the same pace gate; `drainTicks` and `waitTick` gain `ctlT.C` and `Controller.Changed()` (a nil channel when control is off or the connection cannot write, so control off is untouched). Update `session`'s doc block for the control queue.

- [ ] **Step 4: Run** `go test -race ./internal/poller/ ./internal/telemetry/ ./internal/archtest/` — expected: PASS, including every existing poller test (control off unchanged).

- [ ] **Step 5: Docs**
  - `08-device-control.md` `## Reconcile`: seams; where reconcile runs (the control queue, cycles, pace); the decision rules 1–5 as built in this task (Task 7 adds the floors and failure rules to the same section); start-up and reconnect (with the design's "stale override" definition and ruling 19); the five states; the wake and its 5-minute cap; queued-write re-check; release reasons.
  - `04-telemetry.md`: Snapshot table row `| \`Control\` | The poller's reconcile status: state, reason, since, read-back, wanted hold and target, heartbeat, write counts, last error, last release; zero when control is off. |`; `### Reconcile status`: the states and the release reasons, one definition in `telemetry`.
  - `REQUIREMENTS.md`: replace REQ-PL-04, REQ-PL-12 and REQ-PL-13 with the design's amended text (REQ-PL-13's pointer becomes `internal/poller/poller.go`); add REQ-PL-16 to REQ-PL-19 and REQ-PL-24 to REQ-PL-27 in numeric order after REQ-PL-15, and REQ-TM-11 and REQ-TM-12 after REQ-TM-10, exactly as the design words them.

- [ ] **Step 6: Verify** — per-task verification; `go list -f '{{join .Imports " "}}' ./internal/poller` names no `modbus` or `control`.

- [ ] **Step 7: Commit**

```sh
git add internal/poller internal/telemetry docs/specs/08-device-control.md docs/specs/04-telemetry.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(poller): reconcile control registers in the poll loop

With a Controller, each control cycle reads the control point and
battery target before any write, takes only after a read confirms the
target, heartbeats every 20 s while holding, releases at a window's end
or a cancel, clears any stale override at start-up and after a
mismatched reconnect, and re-checks queued writes against Want(now).
Snapshots carry the reconcile status and the last release reason.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 7: poller — bound control writes and release on failure and shutdown

**Goal:** the write floors, the retry schedule and fault, the device-changed target rule, cancellation-proof requests with control on, and the shutdown release.

**Files:**
- Modify: `internal/poller/control.go`, `internal/poller/schedule.go`, `internal/poller/poller.go`, `internal/poller/fake_test.go`, `internal/poller/control_test.go`
- Create: `internal/poller/bounds_test.go` (package `poller`)
- Docs: `docs/specs/08-device-control.md` `## Reconcile` (floors, failures and the fault, shutdown, watchdog margin); `docs/specs/03-polling.md` `## Failures` (one paragraph: with control on, requests run under `context.WithoutCancel` and the context check moves after the outcome; link 08); `docs/specs/REQUIREMENTS.md` — amend REQ-PL-05, REQ-PL-08; add REQ-PL-20 to REQ-PL-23.

**Design:** `#### The decision` (floors, the wake), `#### Failures and the fault`, `#### Shutdown`, `**Requests while control is on**` under `#### Where reconcile runs`, `**Watchdog margin**`, the remaining transition table rows. **Requirements:** REQ-PL-05, REQ-PL-08 (amended), REQ-PL-20 to REQ-PL-23.

**Interfaces:**
- Consumes: Task 6's `decide`, `memory`, `ctlOp`, `readback`, `controlSpan`, `planCtl`, `withSim`, `assertControlInvariants`, the session control methods.
- Produces: `poller.DefaultMinChange`, `poller.ShutdownRelease`, `Options.MinChange`; `memory` gains:

```go
lastTargetWrite, lastTake time.Time // set by the session after an acknowledged write only (ruling 28)
streak                    int
faultWindow               uint64 // the window a fault belongs to; fault while Want.Window equals it
inFault                   bool
rewrites                  map[uint64]int // device-changed rewrites per window
gaveUp                    uint64 // window given up on (target_not_held)
retries                   int    // retries of the owed write, for the 5 s, 10 s (and release 5, 10, 20, 30…) schedule; retryAt is Task 6's field
firstTakeDone             bool   // the take floor does not apply to the first take of the process
```

- [ ] **Step 1: Write the failing tests**

`fake_test.go` — add one device behaviour under `set`: `pointSticks bool` (default true; false acknowledges point writes but does not apply them to the sim). A device that changes the target is modelled by the test writing to `d.sim` directly at chosen bubble times.

`control_test.go` — `TestDecideFloors` rows: target write held back when `lastTargetWrite` is 10 s ago → no ops, wake at `lastTargetWrite+30s`; take held back when `lastTake` is 10 s ago and the target is confirmed → no ops, wake at `lastTake+30s`; the first take of the process is not held back; a release with `lastTake` 1 s ago → `point 0` at once; a retry of a failed target write with `retryAt` due and `lastTargetWrite` 10 s ago (from an earlier acknowledged write) → `target`, `read` (the retry waits for `retryAt`, not the floor, ruling 28); while `inFault` for window 0x101 and `Want.Window == 0x101` with point 0 → none, state `fault`; `Want.Window` 0x102 → fault cleared (`control fault cleared`), take proceeds.

`bounds_test.go` (synctest):
- `TestControlSpamBounded24h` — `FastInterval` 1 m and `SlowInterval` 1 h in this test only (to keep the op log small); a `planCtl` changed every second for 24 h of bubble time, alternating target +200, target −400 and a cancel: over the op log, target writes are ≥ 30 s apart, takes (point writes 1) ≥ 30 s apart, point writes 0 ≤ takes + 1, heartbeats ≥ 20 s apart; `assertControlInvariants` holds.
- `TestControlTakeWaitsForConfirmedTarget` — (a) the target write held back by the floor (a target write 10 s earlier in the same window via a plan change): no point write 1 until a read shows the target; (b) the target write answered with exception 4: no point write 1 at all until a later read shows the target.
- `TestControlExceptionsFault` — first take and hold normally (point 1, target 200, heartbeats); then from time t script exception 4 on every write (`wscript` for 40608, 45649 and 45650): the next heartbeat fails at t (first failure), its retry after a read at about t+5 s fails (second), the retry at about t+15 s fails (third, within the round trips): `control fault` at Error, `Snapshot().Control.State == fault`, `Streak 3`; no heartbeat is acknowledged after t and no take while the window is unchanged; release attempts (point 0) follow at 5, 10, 20, then every 30 s, each preceded by a read and each logged `control write failed`, and none raises a second fault; the sim's override lapses by its watchdog 60 s after the last acknowledged heartbeat; `assertControlInvariants` holds over the whole log.
- `TestControlCancelClearsFault` — after the fault, the controller's window changes to none (cancel) → `control fault cleared`; a new window takes normally. An identical plan (same window ID, no `Changed` from the store, but a `planCtl.set` to an equal function) keeps the fault.
- `TestControlPointWillNotStick` — `pointSticks` false: the take's point write is acknowledged, its verify read shows 0 (first failure at t); a retry at about t+5 s (read, point write, verify) fails again; a retry at about t+15 s fails a third time → `fault` (REQ-PL-21), about 15 s after the first failure; exactly three point writes 1 were sent (one write, one failure: no extra failure counted for a verify read), and none was held back by the take floor (ruling 28).
- `TestControlDeviceChangedTarget` (REQ-PL-22) — holding at 200; the test calls `d.sim.Write(45650, 100)` 31 s after each daemon target write: `control target changed by device` at Warn with `want_w`, `got_w`, `rewrites`; two rewrites (≥ 30 s apart), then a point write 0 with `target_not_held`, state `idle`, `Reason` `target not held`, no fault; the next window takes normally.
- `TestControlShutdownReleases` — holding; cancel `Run` while a fast read is in flight (`latency` 2 s): the read completes, then `45649x2` and point write 0 are sent within 3 s of the read's end; `Run` returns; `Snapshot().Control.LastReleaseReason == shutdown`; `control release` logged with `reason` `shutdown`.
- `TestControlShutdownReleaseFailed` — the point write at shutdown answers with a stall past 3 s: `control shutdown release failed; device reverts within about 65 s` at Warn; `Run` returns within `latency + 3 s`; no redial.
- `TestControlShutdownNothingToRelease` — idle with point 0 read last: cancel sends no request; during backoff (no connection): cancel sends nothing.
- `TestControlLateResponseRecorded` (REQ-PL-23) — control on; a slow read in flight when the context ends: its words are decoded into the table and counted in `Link.Reads` before the shutdown release.
- `TestControlHeartbeatGapUnder60s` — every request delayed 10 s (`latency`), steady hold for 30 minutes: the longest gap between heartbeats is < 60 s (the design's 52 s bound).
- `TestControlLostConnectionMidWindow` — a write fails with `io.EOF`: the existing loss path runs; on reconnect the first request is `45649x2` and the decision resumes or releases by REQ-PL-19.
- `TestCancelCountsNothing` (existing, control off) still passes unchanged.

- [ ] **Step 2: Run** `go test ./internal/poller/` — expected: FAIL to build (`unknown field MinChange`) and the new tests fail.

- [ ] **Step 3: Implement**
  - `poller.go`: `DefaultMinChange`, `ShutdownRelease`, `Options.MinChange` (negative an error; zero the default).
  - `control.go`: floors in `decide` (target and take, `firstTakeDone`, counted from acknowledged writes only; a release never waits; a retry waits for `retryAt`, not a floor — ruling 28); failures per the design (a retry is a wake that queues a read; one write is at most one failure): exception → retry 5 s then 10 s (`retryAt`), no heartbeat while owed; third consecutive failure → `fault` for the window, `releaseOwed`, `control fault` at Error; release retries 5, 10, 20, then every 30 s; "will not stick" counted on the verify read or a hold read when the daemon did not release; a verified successful write resets `streak`; device-changed target: `lastWrittenTarget == w.TargetW` for this window and the read differs → Warn, at most 2 rewrites per window, then release `target_not_held` and `gaveUp`. Replace ruling 23's interim rule.
  - `schedule.go`: with control on, every request (reads included) runs under `context.WithoutCancel(ctx)`; `read` records the outcome first, then checks `ctx` (control off keeps today's order exactly); the loop and `waitTick` call `shutdownRelease()` when `ctx` ends with control on: if the point is non-zero or unknown, read `45649x2` and write 0 if non-zero under `context.WithTimeout(context.WithoutCancel(ctx), ShutdownRelease)`, no pace wait, reason `shutdown`, the Warn on failure, no redial.

- [ ] **Step 4: Run** `go test -race ./internal/poller/` — expected: PASS (all Task 6 and existing tests too).

- [ ] **Step 5: Docs**
  - `08-device-control.md` `## Reconcile`: floors; failures and the fault (with the retry schedules); device-changed target; requests while control is on; shutdown; the watchdog margin arithmetic (52 s steady, 73 s worst case for a held-back change, why `DEVICE_TIMEOUT` is capped at 10 s); the full transition table.
  - `03-polling.md` `## Failures`: the paragraph above.
  - `REQUIREMENTS.md`: replace REQ-PL-05 with the design's amended text; replace REQ-PL-08 with: `- **REQ-PL-08** A lost connection (a timeout, transport or protocol error, or an undecodable response) sets the block's error, abandons the pass (partial for every tier in progress) and clears every queue and the identity retry list; with control off a context that ended is not a failure and counts nothing; with control on a cancellation cannot surface as a request error (requests run under \`context.WithoutCancel\`), so the context check comes after the outcome is recorded. → \`internal/poller/schedule.go\``; add REQ-PL-20 to REQ-PL-23 exactly as the design words them.

- [ ] **Step 6: Verify** — per-task verification; note the run time of `TestControlSpamBounded24h` under `-race` in the report (if it exceeds 60 s, report it; do not shorten the 24 h without the owner).

- [ ] **Step 7: Commit**

```sh
git add internal/poller docs/specs/08-device-control.md docs/specs/03-polling.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(poller): bound control writes and release on failure and shutdown

Target writes and takes happen at most once per 30 s and a release
never waits. Failed writes retry after 5 s then 10 s with no heartbeat
while owed; the third enters a fault that releases and takes nothing
until the window changes. A target the device keeps changing is
rewritten twice, then released. With control on, requests survive
cancellation and the poller releases the control point within 3 s of
shutdown.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 8: mqtt — subscribe on every connection and deliver inbound messages

**Goal:** the client subscribes before the connection-up hook, checks every SUBACK code, retries a refused subscribe, reports `Connected` only after the subscribe step, and dispatches inbound messages by exact topic. Still knows nothing of Home Assistant or the plan.

**Files:**
- Modify: `internal/mqtt/client.go`, `internal/mqtt/doc.go`, `internal/mqtt/client_test.go`, `internal/mqtt/integration_test.go`
- Create: `internal/mqtt/subscribe_test.go` (package `mqtt`)
- Docs: `docs/specs/07-mqtt-home-assistant.md` `## Broker client` (subscriptions, `Connected`, inbound) and `## Testing against a broker` (the new real-broker cases); `docs/specs/REQUIREMENTS.md` — amend REQ-MQ-04; add REQ-MQ-17, REQ-MQ-20.

**Design:** `### MQTT (internal/mqtt, internal/cmd/mqtt.go)` — **Client changes** and **`NoLocal` stays off**. **Requirements:** REQ-MQ-04 (amended), REQ-MQ-17, REQ-MQ-20.

**Interfaces:**
- Consumes: `New`, `onConnectionUp`, `onConnectionDown`, `StopHooks`, `scrub`, `hooks`, `closing` (`internal/mqtt/client.go`); `newHooked` (`hooks_test.go`); `connect`, `watch`, `clearRetained`, `expect`, `expectNone`, `testID` (`integration_test.go`); paho: `paho.Subscribe{Subscriptions []paho.SubscribeOptions}`, `paho.SubscribeOptions{Topic, QoS, RetainHandling, NoLocal}`, `(*autopaho.ConnectionManager).Subscribe(ctx, *paho.Subscribe) (*paho.Suback, error)` — note paho returns a non-nil `*Suback` **and** an error when a code is ≥ 0x80, so read `Reasons` whenever the Suback is non-nil; `paho.ClientConfig.OnPublishReceived []func(paho.PublishReceived) (bool, error)`.
- Produces: `mqtt.Message`, `mqtt.Subscription`, `Options.Subscriptions`, `Options.OnSubscribed`, the new `Connected` semantics. Unexported (plan): `subscribeTimeout = 5 * time.Second`, `resubscribeEvery = 5 * time.Minute`, `gen atomic.Uint64` (connection generation), and a test seam `subscribe func(ctx context.Context, s *paho.Subscribe) (*paho.Suback, error)` that defaults to the current connection manager's `Subscribe`.

- [ ] **Step 1: Write the failing tests**

`subscribe_test.go` (synctest; a client from `New` with two subscriptions, `a/plan/set` retain handling 2 and `a/plan` retain handling 0; `c.subscribe` replaced by a fake that records the `*paho.Subscribe` and blocks on a channel until the test sends a `*paho.Suback`):

- `TestSubscribeBeforeConnected` (REQ-MQ-20) — fire `c.cfg.OnConnectionUp(nil, nil)`; while the fake blocks: `Connected()` is false; a `publisher.Service` built with `Connected: c.Connected` and a `publisher.Recording` ticks and records nothing (in particular no bridge `online`); the hook has not run. Send `Reasons {1, 1}`: `OnSubscribed(true)` was called, then `Connected()` is true, then the hook (a `svc.Republish`) ran and the recording holds bridge `online`. The recorded SUBSCRIBE has both topics at QoS 1, `NoLocal` false, retain handling 2 and 0.
- `TestConnectionLostMidSubscribe` — `OnConnectionUp`, then `c.cfg.OnConnectionDown()` while the fake blocks, then the SUBACK arrives granted: `Connected()` stays false; the hook does not run.
- `TestPartlyRefusedSuback` — `Reasons {1, 0x87}` with an error: `OnSubscribed(false)`; `mqtt subscribe refused` logged at Warn with `topic` `a/plan` and `reason_code` 135; `Connected()` true (readings keep publishing); the hook runs; after 5 minutes of bubble time a second SUBSCRIBE is sent; granting it calls `OnSubscribed(true)`.
- `TestSubscribeTimesOut` — the fake never answers: after 5 s, `OnSubscribed(false)`, `Connected()` true, hook runs.
- `TestNoSubscriptionsConnectedAsBefore` — a client with no subscriptions: `Connected()` true immediately on `OnConnectionUp`, no SUBSCRIBE, `OnPublishReceived` not installed (`len(c.cfg.ClientConfig.OnPublishReceived) == 0`).
- `TestInboundDispatch` (REQ-MQ-17) — call the installed `OnPublishReceived[0]` with `paho.PublishReceived{Packet: &paho.Publish{Topic: "a/plan", Payload: p, Retain: true}}`: the `a/plan` handler gets `Message{"a/plan", p, true}` with a payload that does not alias `p` (mutate `p` after; the handler's copy is unchanged); a message on `a/other` reaches no handler; the callback returns promptly.
- `TestStopHooksStopsResubscribe` — after a refused SUBACK, `StopHooks` cancels the 5-minute retry (no SUBSCRIBE after it).

`client_test.go`: `TestClientConfig` gains: with subscriptions, exactly one `OnPublishReceived` handler is installed.

`integration_test.go` (gated as today; names start with `TestBroker`):
- `TestBrokerSubscribeReceives` — a client subscribed to a test topic receives a message another connection publishes (not retained), with `Retained` false.
- `TestBrokerRetainedDeliveredOnSubscribe` — retain a message on `<id>/plan` first; a new client subscribing with retain handling 0 and `NoLocal` false receives it with `Retained` true.
- `TestBrokerRetainHandling2SkipsRetained` — retain a message on `<id>/plan/set`; a client subscribing with retain handling 2 receives nothing within 2 s, then receives a live publish.
- `TestBrokerResubscribesAfterReconnect` — after `TerminateConnectionForTest`, a live message published after the reconnect's `OnSubscribed(true)` is received.
- `TestBrokerSubscribedBeforeConnected` — inside `OnSubscribed`, `Connected()` reads false; shortly after, true.
Each cleans its retained topics with `clearRetained`.

- [ ] **Step 2: Run** `go test ./internal/mqtt/` — expected: FAIL to build (`unknown field Subscriptions`, `undefined: Message`).

- [ ] **Step 3: Implement** in `client.go`:
  - `New`: store the subscriptions and `OnSubscribed`; when there are subscriptions, set `c.cfg.ClientConfig.OnPublishReceived` to one handler that copies topic, payload (`bytes.Clone`) and `Retain`, looks up the handler by exact topic, calls it, and returns `(true, nil)`.
  - `onConnectionUp`: store `cm`; `g := c.gen.Add(1)`; with no subscriptions, as today (connected, then the hook). With subscriptions: leave `connected` false and, unless closing, start one `hooks.Go` goroutine that runs the subscribe step (one SUBSCRIBE, QoS 1, `NoLocal` false, bounded by 5 s under `hookCtx`; any code ≥ 0x80 on any topic is `mqtt subscribe refused` at Warn with `topic` and `reason_code`, scrubbed), calls `OnSubscribed(allGranted)`, sets `connected` true only if `c.gen.Load() == g`, runs `onUp` if still current and not closing, and after a failure retries every 5 minutes while the generation is unchanged and `hookCtx` lives.
  - `onConnectionDown`: `gen.Add(1)` and clear `connected`; `Disconnect` as today.
  - Doc blocks: `Options.Subscriptions` (handlers must not block or publish; they run on paho's routing goroutine), `OnSubscribed`, `Connected` (the new rule, verbatim intent from the design), `Message`, `Subscription`. `doc.go`: the package now subscribes as well as publishes; still imports nothing internal.

- [ ] **Step 4: Run** `go test -race ./internal/mqtt/` — expected: PASS, including `hooks_test.go` and `TestShutdownNeverLeavesOnline`. If a loopback broker is available: `MQTT_TEST_BROKER_URL=mqtt://127.0.0.1:1883 make test-mqtt` — PASS.

- [ ] **Step 5: Docs**
  - `07-mqtt-home-assistant.md` `## Broker client`: subscriptions on every connection (one SUBSCRIBE before the hook, 5 s bound, SUBACK check, retry every 5 minutes), why `NoLocal` stays off, `Connected` only after the subscribe step and why (bridge `online` must not precede the subscriptions), inbound dispatch; `## Testing against a broker`: the five new cases.
  - `REQUIREMENTS.md`: replace REQ-MQ-04 with the design's amended text; add REQ-MQ-17 after REQ-MQ-16, then REQ-MQ-20 (REQ-MQ-18 and REQ-MQ-19 arrive in Task 10; leave the gap), exactly as the design words them.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/mqtt docs/specs/07-mqtt-home-assistant.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(mqtt): subscribe on every connection and deliver inbound messages

With subscriptions, each connection subscribes in one SUBSCRIBE before
its connection-up hook, checks every SUBACK code, reports OnSubscribed,
retries a refused subscribe every 5 minutes, and only then reports
Connected, so bridge online never precedes the subscriptions. Inbound
messages are copied and dispatched by exact topic.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 9: homeassistant — control entities, button and JSON attributes

**Goal:** eight control entities reading `~/plan`, a `button` component, JSON attributes, the plan topics, and removal configs; the 38 existing entities unchanged.

**Files:**
- Create: `internal/homeassistant/control.go`, `internal/homeassistant/control_test.go`, `internal/homeassistant/testdata/discovery/control_state.json`, `control_plan.json`, `control_last_release.json`, `control_cancel.json`
- Modify: `internal/homeassistant/entities.go`, `discovery.go`, `topics.go`, `topics_test.go`, `doc.go`
- Modify: `.claude/skills/home-assistant-mqtt-discovery/SKILL.md`
- Docs: `docs/specs/07-mqtt-home-assistant.md` — add `## Control entities`; `docs/specs/REQUIREMENTS.md` — amend REQ-HA-02, REQ-HA-03; add REQ-HA-11 to REQ-HA-15.

**Design:** `### Home Assistant entities (internal/homeassistant)`. **Requirements:** REQ-HA-02, REQ-HA-03 (amended), REQ-HA-11 to REQ-HA-15.

**Interfaces:**
- Consumes: Task 6's `telemetry.ReleaseReasons`; `Entity`, `entities`, `Entities`, `Bridge` (`entities.go`); `discovery`, `device`, `BuildDiscovery` (`discovery.go`); `Config`, `BaseTopic`, `DiscoveryTopic` (`topics.go`); `testConfig` and the golden pattern of `TestDiscoveryGolden`.
- Produces: `homeassistant.Button`, `Config.Control`, `PlanTopic`, `PlanCommandTopic`, `ControlEntities`, `BuildControlRemoval`, the new `Entity` fields (ruling 15).

- [ ] **Step 1: Write the failing tests**

`control_test.go`:
- `TestControlEntities` — 8 rows, in the design's order, with the design's key, component, name, class, category and options; all enabled; every row `Bridge()`; `Precision` is `noPrecision` on every row but `control_power` (0), so only that payload carries `suggested_display_precision`; a new slice per call.
- `TestControlDiscoveryGolden` — `testConfig` with `Control: true`, firmware `1.1.7.34`: the payloads for `control_state`, `control_plan`, `control_last_release` and `control_cancel` equal the compacted golden files. Goldens: the design's two examples in sorted key order (ruling 14) for `control_state` and `control_cancel`; `control_plan` with `state_topic` `~/plan`, `value_template` `{{ value_json.windows | count }}`, `json_attributes_topic` `~/plan` and the design's attributes template; `control_last_release` with `device_class` `enum`, `entity_category` `diagnostic`, `options` equal to the seven reasons, its value template and `{{ {'at': value_json.control.last_release_at} | tojson }}`.
- `TestLastReleaseOptionsMatchTelemetry` — the `options` of `control_last_release` equal `telemetry.ReleaseReasons()` as strings.
- `TestControlPowerTemplate` — `control_power` has `device_class` `power`, `state_class` `measurement`, `unit_of_measurement` `W`, `suggested_display_precision` 0 and the design's signed template ending in `None` when no window is active.
- `TestBuildDiscoveryWithControl` — with `Control: true`, 46 messages: the 38 in table order, then the 8 control configs on the design's discovery topics; with `Control: false`, 38 (unchanged).
- `TestBuildControlRemoval` — 9 messages: the 8 control discovery topics with empty payloads, then `<base>/plan` with an empty payload.
- `TestControlButtonHasNoStateTopic` — the `control_cancel` payload has no `state_topic` or `value_template`; has `command_topic` `~/plan/set`, `payload_press` `{"windows":[]}`, `qos` 1, `retain` false.

`topics_test.go`: `TestTopics` asserts `PlanTopic()` `ecoflow-stream/0123456789ab/plan` and `PlanCommandTopic()` `ecoflow-stream/0123456789ab/plan/set`. Existing goldens and `TestDiscoveryTopicsInTableOrder` stay unchanged.

- [ ] **Step 2: Run** `go test ./internal/homeassistant/` — expected: FAIL to build (`undefined: ControlEntities`, `unknown field Control`).

- [ ] **Step 3: Implement**
  - `topics.go`: `Button`; `Config.Control bool` (doc: adds the control configs to `BuildDiscovery`); `PlanTopic`, `PlanCommandTopic`.
  - `entities.go`: the new `Entity` fields with doc comments; `control bool`; `Bridge()` per ruling 15.
  - `discovery.go`: `BuildDiscovery` appends the control configs when `c.Control`; `discovery()` branches by component and row kind: table rows as today; control sensors set `state_topic` from `StateTopic` and `value_template` from `ValueTemplate`, `options` when set, `json_attributes_topic` `~/plan` and `json_attributes_template` when set; the button sets `command_topic`, `payload_press`, `qos` 1, `retain` false and neither state key. Update the doc block.
  - `control.go`: file doc; `ControlEntities()` building the 8 rows (options for `control_last_release` from `telemetry.ReleaseReasons()`; `Precision: noPrecision` on every row except `control_power`, which has 0, since the zero value would emit `suggested_display_precision: 0`; `Enabled: on`); `BuildControlRemoval()`.
  - `doc.go`: the package also describes the control entities; it never sees the plan, only its topic.

- [ ] **Step 4: Run** `go test -race ./internal/homeassistant/ ./internal/publisher/ ./internal/archtest/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `07-mqtt-home-assistant.md` `## Control entities`: the 8-row table, bridge availability, the two example payloads, `control_power` unknown with no active window, removal when control is off (Task 10 publishes it; describe the payloads here), the plan topics. Topics section gains `<base>/plan` and `<base>/plan/set`.
  - Skill `SKILL.md`: add, keeping the frontmatter: the `button` component (command topic, `payload_press`, no state topic); `enum` sensors with `options`; `json_attributes_topic` and `json_attributes_template`; entity removal by an empty retained config; a second state topic for daemon-side entities. Keep it a cheatsheet; cite nothing local.
  - `REQUIREMENTS.md`: replace REQ-HA-02 with `- **REQ-HA-02** Topics are \`<MQTT_TOPIC_PREFIX>/<id>/state\`, \`/availability\`, \`/device\`, \`/plan\` and \`/plan/set\`, and \`<HA_DISCOVERY_PREFIX>/<component>/<id>_<key>/config\`, where \`<id>\` is the snapshot's device ID. → \`internal/homeassistant/topics.go\``; replace REQ-HA-03 with `- **REQ-HA-03** Each discovery config carries \`~\`, \`name\`, \`unique_id\` \`<id>_<key>\`, \`object_id\` \`<HA_OBJECT_ID_PREFIX>_<key>\`, \`default_entity_id\` \`<component>.<object_id>\`, the row's non-empty \`device_class\`, \`state_class\`, \`unit_of_measurement\` and \`entity_category\`, \`suggested_display_precision\` when set, \`enabled_by_default: false\` for a disabled row, and one shared device block (identifiers \`[<id>]\`, manufacturer \`EcoFlow\`, model \`STREAM AC 5000\`, name \`EcoFlow STREAM\`, and \`sw_version\` from the firmware when known); the rows of \`Entities\` carry \`state_topic\` \`~/state\` and a \`value_template\` reading \`value_json.<key>\`, control sensors carry \`state_topic\` \`~/plan\` with their own templates, and the control button carries neither. → \`internal/homeassistant/discovery.go\``; add REQ-HA-11 to REQ-HA-15 exactly as the design words them.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/homeassistant .claude/skills/home-assistant-mqtt-discovery/SKILL.md docs/specs/07-mqtt-home-assistant.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(homeassistant): control entities, button and json attributes

With control on, discovery adds eight bridge-availability entities that
read the plan document: state, mode, signed power, until, the plan with
its windows as attributes, the last rejection, the last release and a
Cancel plan button. BuildControlRemoval empties their configs and the
retained plan when control is off.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 10: serve — wire device control behind `CONTROL_ENABLED`

**Goal:** the three variables, the publisher's plan document and removal, the control dial adapter, the controller adapter, the inbound handlers and recovery timer, `Hooks.OnInbound`, and mock-mode control end to end.

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`, `.env.dist`, `internal/publisher/service.go`, `internal/publisher/service_test.go`, `internal/cmd/mqtt.go`, `internal/cmd/mqtt_internal_test.go`, `internal/cmd/serve.go`, `internal/cmd/serve_test.go`, `internal/cmd/root.go`, `e2e/mqtt_test.go`
- Create: `internal/cmd/control.go`, `internal/cmd/control_internal_test.go` (package `cmd`), `e2e/control_test.go`
- Docs: `docs/specs/05-serve.md` `## Configuration`, `## Lifecycle`; `docs/specs/07-mqtt-home-assistant.md` `## Publishing` (plan document, removal), `## Mock mode` (`OnInbound`); `docs/specs/08-device-control.md` — add `## Configuration` and `## Serve wiring`; `docs/specs/REQUIREMENTS.md` — add REQ-CF-19 to REQ-CF-22, REQ-MQ-18, REQ-MQ-19, REQ-LC-07, REQ-LC-08 (ruling 4); amend REQ-CF-10, REQ-CF-15, REQ-MQ-08, REQ-LC-03, REQ-SC-13.

**Design:** `### Configuration`, `### Start-up and teardown (serve)`, the **bridge with control on**, **Publishing**, **Mock mode** parts of `### MQTT`, the daemon's adapters under `### The write path and the allowlist`, `### Logging`. **Requirements:** REQ-CF-19 to REQ-CF-22, REQ-CF-10, REQ-CF-15 (amended), REQ-MQ-08 (amended), REQ-MQ-18, REQ-MQ-19, REQ-LC-07, REQ-LC-08 (without the page clause), REQ-LC-03 (amended), REQ-SC-13 (amended).

**Interfaces:**
- Consumes: Task 2's `readOnlyConn`, `dialFunc`; Task 5's `control.NewStore`, `DefaultLimits`, `Store` methods, `Document`, `Runtime`, `View`; Tasks 6–7's `poller.Options.Control`, `Controller`, `Want`, `telemetry.Control`; Task 8's `mqtt.Options.Subscriptions`, `OnSubscribed`, `Message`, `Subscription`; Task 9's `homeassistant.Config.Control`, `PlanTopic`, `PlanCommandTopic`, `BuildControlRemoval`; `newMQTTBridge`, `run`, `teardown`, `status` (`internal/cmd/mqtt.go`); `runServe` (`serve.go:93`); `Service.pass`, `publishDiscovery`, `publish` (`publisher/service.go`).
- Produces (unexported, `internal/cmd/control.go` unless noted):

```go
var errNotWritable = errors.New("control: write refused by the control adapter")
const maxTargetW = 2500
// controlConn adds WriteRegister to readOnlyConn and refuses, before sending, any address
// outside stream.ControlWritable, a control point other than 0 or 1, a heartbeat other
// than 1 and a target beyond ±2500 W.
type controlConn struct{ readOnlyConn; w poller.RegisterWriter }
func (c controlConn) WriteRegister(ctx context.Context, addr, value uint16) error
func controlDialFunc(addr string, unitID uint8, timeout time.Duration) poller.DialFunc
// storeController adapts *control.Store to poller.Controller.
type storeController struct{ s *control.Store }
func (c storeController) Want(now time.Time) poller.Want
func (c storeController) Changed() <-chan struct{}
func runtimeOf(c telemetry.Control) control.Runtime
func planDocument(s *control.Store, src publisher.SnapshotSource) func(time.Time) ([]byte, bool)
// in internal/cmd/mqtt.go:
const recoveryGrace = 5 * time.Second
func newMQTTBridge(cfg *config.Config, mode string, log *slog.Logger, src publisher.SnapshotSource, hooks Hooks, store *control.Store) *mqttBridge // store nil: control off
func (b *mqttBridge) onPlanCommand(m mqtt.Message)
func (b *mqttBridge) onPlanRetained(m mqtt.Message)
func (b *mqttBridge) onSubscribed(granted bool)
func (b *mqttBridge) deliver(topic string, payload []byte, retained bool) // OnInbound's dispatcher
```

- [ ] **Step 0: Plan the HTTP-side change** — run the `go-http-pattern-planner` agent (read-only) on `internal/cmd/serve.go` and `internal/server` with this task's change described (the store built beside the poller, a recovery timer and inbound handlers in the bridge, no new route, no page change yet), as `CLAUDE.md` requires before `cmd` HTTP server code. Apply what fits this plan; report any conflict instead of resolving it silently.

- [ ] **Step 1: Write the failing tests**

`config_test.go`:
- `TestLoadServeControlDefaults` — mock and live (with a broker URL): `ControlEnabledVar` false, caps 1000 and 800.
- `TestLoadServeControlInvalid` — table with exact errors: `CONTROL_ENABLED=yes` → `CONTROL_ENABLED "yes": want true or false`; `CONTROL_MAX_CHARGE_POWER=1020` → `CONTROL_MAX_CHARGE_POWER "1020": want whole watts from 50 to 2500 in steps of 50`; same message shape for `0`, `2550`, `abc`, and for `CONTROL_MAX_DISCHARGE_POWER`.
- `TestLoadServeControlNeedsBrokerInLive` — live, `CONTROL_ENABLED=true`, no broker URL → `CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode`; mock with the same → OK.
- `TestLoadServeControlDeviceTimeoutCap` — live with broker, `CONTROL_ENABLED=true`, `DEVICE_TIMEOUT=11s` → `DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true`; `10s` OK; `11s` with control off OK.
- `TestControlEnabled` — table: var false → false; true + mock → true; true + live + broker → true.
- `TestLoadIgnoresControlVariables` — `config.Load` with invalid control values succeeds and keeps defaults.
- `TestLogValueIncludesControl` — `control_enabled`, `control_max_charge_power`, `control_max_discharge_power` logged.

`service_test.go` (helper extended with `Plan` and `Config.Control`):
- `TestRepublishPublishesPlanAfterState` — `Plan` returning `([]byte("P"), true)`: the plan record is on `PlanTopic`, retained, right after the state document.
- `TestTickPublishesPlanOnChange` — a tick republishes the plan only when its bytes change; a failed plan publish is retried on the next tick.
- `TestNoPlanBeforeRecovery` — `Plan` returning `(nil, false)`: no record on `PlanTopic` from the pass or ticks.
- `TestRepublishRemovesControlWhenOff` — `Config.Control` false: after the 38 configs, 9 empty retained records (the 8 control discovery topics, then `<base>/plan`), then bridge `online` (50 records in all); a tick never repeats them (ruling 5).
- `TestRepublishControlDiscoveryWhenOn` — `Config.Control` true: 46 configs, no empty records.
- Update every existing count the removal changes, without changing what those tests prove: `TestRepublishOrder` 41 → 50 (`service_test.go:232`) and the `wantFullPass` helper (give it a flag for whether the 9 removal records follow the configs, since a tick's first full pass sends none); the 40-topic failure test's topic list (`:284`); `TestNoSerialInPayloadsOrLogs` 43 → 52 `mqtt discard` logs (`:891`: republish 50, the tick adds nothing, offline 2). `TestTickSkipsWhileDisconnected` (`:363`) stays at 41: its records come from a `Tick`, which never sends the removal (ruling 5).

`control_internal_test.go`:
- `TestControlConnRefuses` — a recording fake writer behind `controlConn`: refused with `errNotWritable` and never forwarded: `(40536, 10)`, `(45651, 0)`, `(45649, 2)`, `(40608, 0)`, target words of 2550 and −2550; forwarded: `(45649, 0)`, `(45649, 1)`, `(40608, 1)`, a target word of −2500. Build the target words from `int16` variables (`v := int16(-2550); uint16(v)`), since `uint16(int16(-2550))` is a constant overflow that does not compile.
- `TestControlDialFuncWrites` — `controlDialFunc` against a mock server: the conn implements `poller.RegisterWriter`; a point write reaches `mock.Control()`. `TestDialFuncConnCannotWrite` (Task 2) still passes.
- `TestStoreControllerAdapts` — `Want` fields copied one to one; `Changed` is the store's channel.
- `TestPlanDocumentWaitsForRecovery` — `planDocument` returns `false` while pending and while unavailable; after `CloseRecovery`, `true` with a document whose `control.state` is the snapshot's `Control.State` and whose release fields come from `Control.LastReleaseReason`/`LastReleaseAt`.

`mqtt_internal_test.go` (store from `control.NewStore(control.DefaultLimits(1000, 800))`; bridge from `newMQTTBridge(…, store)`; logs as JSON):
- `TestPlanHandlers` — through `b.deliver(base+"/plan/set", payload, false)`: valid → accepted (`control plan accepted` Info with `revision`, `windows`, `active`); overlapping → `control plan rejected` Warn with the rule 19 reason and `bytes`; over-cap → the rule 13 reason; misspelt (`{"window":[]}`) → `unknown field "window"`; empty `{"windows":[]}` → accepted (cancel); a retained `plan/set` → `control plan command retained; ignored` Warn and the store unchanged; an identical re-send → `control plan unchanged` at Debug.
- `TestRecoveryFromRetainedPlan` — `deliver(base+"/plan", doc, true)` → `control plan recovered` with `revision` and `windows`; a later retained or live `plan` message is ignored; an invalid retained plan → `control plan recovery discarded` Warn.
- `TestRecoveryTimerClosesAndLogs` (synctest) — `onSubscribed(true)`; after 5 s, recovery is closed and `control plan recovery: none` logged once; a second `onSubscribed(true)` after closing starts no timer.
- `TestRecoveryUnavailable` — `onSubscribed(false)` → `control plan recovery unavailable` at Error with `topic`, once for two consecutive failures; `planDocument` stays false; a later `onSubscribed(true)` starts the 5 s grace.
- `TestMQTTBridgeSubscriptions` — with a store, the broker client's options carry two subscriptions (`<base>/plan/set` retain handling 2, `<base>/plan` retain handling 0) and `OnSubscribed`; without a store, none.
- `TestMQTTBridgeMockOnInbound` — mock mode with control on: `Hooks.OnInbound` is called once with a dispatcher after the service exists; with control off it is not called (ruling 24).
- `TestMQTTTeardownStopsRecoveryTimer` — teardown before the timer fires: no `control plan recovery: none` afterwards.
- `TestPlanDocumentNotPublishedBeforeRecovery` (synctest, fake client, control on) — fire the fake's connection-up hook (a republish pass) before the 5 s recovery timer: no publish on `<base>/plan`; with `onSubscribed(false)` (recovery `unavailable`), another pass publishes nothing on `<base>/plan`; after a granted subscribe and 5 s of bubble time, the next tick publishes the plan document on `<base>/plan`, retained.
- Update the counts the removal changes: `TestMQTTBridgeBrokerOrder` 42 → 51 calls (`mqtt_internal_test.go:205,215`); `TestMQTTTeardownDrainsHookBeforeOffline` 39 → 48 (`:241` and the slice at `:250`; connect, 38 configs, 9 removals before the blocked bridge `online`); `TestMQTTBridgeMockRepublishesOnceAndGoesOffline` 41/43 → 50/52 (`:299,306,310`); `TestMQTTBridgeNothingBeforeDeviceID` 41 → 50 (`:360`).

`serve_test.go`:
- `TestServeControlMockReconciles` — `CONTROL_ENABLED=true` in `serveEnv`; `Hooks{OnInbound: capture deliver, OnMock: keep the mock}`; deliver a plan with a charge 200 W window ending in 3 minutes: `mock.Control()` reaches point 1, target 200, `Active`; deliver `{"windows":[]}`: point 0 within one cycle; `serve starting` followed by `control on` with `max_charge_w` 1000, `max_discharge_w` 800.
- `TestServeControlOffLogsNothing` — no `control on` record; `mock.FunctionCounts()[6] == 0`.

`e2e/control_test.go`:
- `TestServeControlPlanThroughOnInbound` — `CONTROL_ENABLED=true`, `Hooks{MQTTPublisher: rec, OnInbound: …}`: deliver a plan; wait (polling every 50 ms, up to 10 s) until `mock.Control()` shows point 1 and the target; about 2 s later `FunctionCounts()[6]` is from 3 to 5 (target, point, heartbeat, at most a retry or two; no real-time wait for later heartbeats); `rec` holds the 8 control discovery configs (non-empty) and a plan document on `<base>/plan` showing the window and `"state":"holding"`; deliver the cancel payload from the `control_cancel` config's `payload_press`: point 0.
- `TestServeControlOffRemovesEntities` — control off: `rec` holds the 9 empty retained removal records; `FunctionCounts()` has no key 6.
- `e2e/mqtt_test.go` `TestServePublishesToHookedPublisher`: count only non-empty discovery payloads (38), and assert the 8 empty control ones.

- [ ] **Step 2: Run** `go test ./internal/config/ ./internal/publisher/ ./internal/cmd/ ./e2e/` — expected: FAIL to build (`unknown field ControlEnabledVar`, `unknown field Plan`, `undefined: controlConn`, `unknown field OnInbound`).

- [ ] **Step 3: Implement**
  - `config.go`: the three fields and `loadControl(getenv)` called from `LoadServe` in every mode; the cross-checks (live without broker; `DEVICE_TIMEOUT > 10s`) after `loadMQTT`; `ControlEnabled()`; `LogValue` keys above. Update `Config`, `Load` and `LoadServe` doc blocks.
  - `.env.dist`: a `# --- Device control (used by serve) ---` section before Logging: `CONTROL_ENABLED=false` (what it does; needs MQTT in live mode; nothing writes while false), `CONTROL_MAX_CHARGE_POWER=1000`, `CONTROL_MAX_DISCHARGE_POWER=800` (whole watts, 50–2500, steps of 50; a window above is rejected, never reduced); note `DEVICE_TIMEOUT` is capped at 10s with control on.
  - `service.go`: `Options.Plan`; `pass` publishes the plan after the state when `ok` and (forced or bytes differ), remembering the last published bytes; `Republish` (force) publishes `BuildControlRemoval()` after the discovery configs when `!cfg.Control`. Update the `Republish`, `Tick` and `Options` doc blocks.
  - `control.go` (cmd): file doc; the produced types and functions above. `planDocument` reads `store.RecoveryClosed()`, `store.View(now)` and `runtimeOf(src.Snapshot().Control)`.
  - `mqtt.go`: `newMQTTBridge` takes the store; `run` sets `ha.Control = store != nil`, passes `Plan: planDocument(store, b.src)` when on; broker mode adds the two subscriptions (handlers `onPlanCommand`, `onPlanRetained`) and `OnSubscribed: b.onSubscribed`; mock mode calls `hooks.OnInbound(b.deliver)` after storing the service, when control is on. `onSubscribed(true)` while recovery is not closed calls `store.Subscribed(now)` and, if no timer is pending, `time.AfterFunc(recoveryGrace, …)` that calls `store.CloseRecovery(time.Now())` and logs `control plan recovery: none` when it returns true; `onSubscribed(false)` while not closed calls `store.Unavailable(now)` and logs once per failure streak. The timer is held under `mu` and stopped in `teardown`. Handlers only parse, validate, swap and log; they never block or publish.
  - `serve.go`: after config, when `cfg.ControlEnabled()` log `control on` with the caps; build `store := control.NewStore(control.DefaultLimits(cfg.ControlMaxChargeW, cfg.ControlMaxDischargeW))`; in mock mode `store.CloseRecovery(time.Now())` and log `control plan recovery: none`; the poller gets `Dial: controlDialFunc(…)` and `Control: storeController{store}` when on (else `dialFunc` and nil); pass the store to `newMQTTBridge`. Update the file comment and `runServe`'s doc block (start-up steps 1–5 and the shutdown release running at once, concurrently with the MQTT teardown).
  - `root.go`: `Hooks.OnInbound` with a doc comment (mock mode only; called once the mock bridge's service exists, only with control on; `deliver` dispatches to the two plan handlers); the `Hooks` doc lists it.

- [ ] **Step 4: Run** `go test -race ./internal/config/ ./internal/publisher/ ./internal/cmd/ ./e2e/ ./internal/archtest/` — expected: PASS; `TestServeSendsOnlyFunction03` and `TestLoopbackOnlyFunction03` still pass (control off).

- [ ] **Step 5: Docs**
  - `05-serve.md`: `## Configuration` gains the three variables and the two cross-checks; `## Lifecycle` gains the control steps and the shutdown release (13 s at the 10 s cap; total bounded at 20 s by the MQTT side). Link 08.
  - `07-mqtt-home-assistant.md`: `## Publishing` — the plan document (retained, only after recovery, on every tick when changed, after the state in the republish pass) and the removal when control is off; `## Mock mode` — `Hooks.OnInbound`.
  - `08-device-control.md`: `## Configuration` (the table and rules) and `## Serve wiring` (the dial adapters, the controller adapter, the bridge with control on: topics, handlers, the recovery timer, unavailable; mock mode).
  - `REQUIREMENTS.md`: add REQ-CF-19 to REQ-CF-22 after REQ-CF-18; REQ-MQ-18 and REQ-MQ-19 between REQ-MQ-17 and REQ-MQ-20; REQ-LC-07 after REQ-LC-06; all exactly as the design words them; REQ-LC-08 as the design words it **minus** `and its status to the page` (ruling 4). Replace:
    - REQ-CF-10: `- **REQ-CF-10** \`.env.dist\` lists every variable with its default and ships \`MODE=mock\`, an empty \`DEVICE_HOST\`, an empty \`MQTT_BROKER_URL\` and \`CONTROL_ENABLED=false\` with the two power caps. → \`.env.dist\``
    - REQ-CF-15: the current line with \`CONTROL_ENABLED\`, \`CONTROL_MAX_CHARGE_POWER\` and \`CONTROL_MAX_DISCHARGE_POWER\` added to the variables `config.LoadServe` validates in every mode.
    - REQ-MQ-08: `- **REQ-MQ-08** The republish pass publishes, in order, every discovery config (with the control configs when control is on, or their removals when it is off), bridge \`online\`, device availability, the state document and, when available, the plan document for the current snapshot, retained, regardless of what was published before; it publishes nothing without a snapshot, checks its context before each message and stops when the context has ended; a failing publish is counted and logged as in REQ-MQ-11 and does not stop the rest. → \`internal/publisher/service.go\``
    - REQ-LC-03: the current line with, before `; a signal exits 0`, the clause `; with control on, the poller's shutdown release (REQ-PL-23) runs as soon as the context ends, concurrently with the MQTT teardown`.
    - REQ-SC-13: `- **REQ-SC-13** Nothing below \`main\` reads the process arguments, environment, standard streams or \`.env\`: \`Run\` and \`RunWith\` take args, a getenv function and stdout/stderr writers, and \`Hooks\` lets tests replace the mock device's words and options and the MQTT publisher and deliver inbound plan messages (\`MockWords\`, \`MockOptions\`, \`OnMock\`, \`MQTTPublisher\`, \`OnInbound\`, mock mode only) and learn \`serve\`'s bound HTTP address (\`OnServe\`, fired in both modes). → \`internal/cmd/root.go\``

- [ ] **Step 6: Verify** — per-task verification; `grep -n CONTROL_ .env.dist` shows the three variables; `TestServeLeaksNoDeviceIdentifiers` still passes.

- [ ] **Step 7: Commit**

```sh
git add internal/config .env.dist internal/publisher internal/cmd e2e docs/specs/05-serve.md docs/specs/07-mqtt-home-assistant.md docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(serve): wire device control behind CONTROL_ENABLED

With CONTROL_ENABLED=true serve builds the plan store with the two
power caps, dials through a control adapter that refuses anything
outside the three registers and their values, feeds the store to the
poller, subscribes to the plan topics, recovers the retained plan and
publishes the plan document and control entities. With control off it
removes them. Mock mode closes recovery at start and takes plans
through Hooks.OnInbound.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 11: server — control section on the status page

**Goal:** a read-only Control section after MQTT, fed by a plain `ControlStatus` and `Snapshot.Control`.

**Files:**
- Modify: `internal/server/server.go`, `internal/server/page.go`, `internal/server/status.html.tmpl`, `internal/server/page_test.go`, `internal/server/server_test.go`, `internal/cmd/control.go`, `internal/cmd/serve.go`, `internal/cmd/control_internal_test.go`
- Docs: `docs/specs/05-serve.md` `## The status page`; `docs/specs/08-device-control.md` — add `## Status page`; `docs/specs/REQUIREMENTS.md` — add REQ-HS-10; replace REQ-LC-08 with the design's full text.

**Design:** `### Status page (internal/server)`. **Requirements:** REQ-HS-10 (and REQ-LC-08 completed, ruling 4).

**Interfaces:**
- Consumes: `statusView`, `buildStatusView`, `fieldView`, `mqttFields`, `formatTimeAge`, `orDash` (`internal/server/page.go`); Task 6's `telemetry.Control`; Task 10's store and `runServe` wiring.
- Produces: `server.ControlStatus`, `server.ControlWindow`, `server.Options.Control`; `statusView.Control []fieldView` and `statusView.ControlWindows []controlWindowView` *(plan)*; `func controlFields(f func() ControlStatus, c telemetry.Control, now time.Time) []fieldView`; in `cmd`: `func controlStatus(s *control.Store) func() server.ControlStatus`.

Rows of the Control section, in order: `State` (`off` when `f` is nil or `!c.Enabled`; else `<state>`, plus `: <reason>` when set, and ` since <time and age>`), `Plan` (`<recovery>` with `unavailable` shown as `unavailable: subscription refused`; then `, revision <n>, <source>, accepted <time>` when the revision is non-zero), `Active window` (`charge 200 W until <time>` or `—`), `Last rejection` (`<reason> at <time>` or `—`), `Last release` (`<reason> at <time and age>` or `—`), `Read-back` (`point <p>, target <t> W, <age>` or `—` when never read), `Heartbeat` (`<time and age>, <count>` or `—`), `Writes` (`<writes>, <failures> failed, streak <n>`), `Last error` (`<text> at <time>` or `—`), `Limits` (`charge <n> W, discharge <n> W`). Below, a **Queued windows** table (mode, power, from, until), or `None queued.`

- [ ] **Step 0: Plan** — run the `go-http-pattern-planner` agent (read-only) on `internal/server` with this change described (an `Options` function called once per render, a new template section and table, no new route, no form), as `CLAUDE.md` requires. Apply what fits; report conflicts.

- [ ] **Step 1: Write the failing tests**

`page_test.go`:
- `TestControlFields` — table: nil `f` → `State` `off` and every other row `—`; idle (recovery `none`, revision 0) → `State` `idle since …`, `Plan` `none`; holding with two queued windows → `Active window` `charge 200 W until …`, two table rows; fault with reason → `State` `fault: modbus: function 0x06 exception 4 (device failure) since …`; `Last release` `—` with no release and `window_ended at …` with one; unavailable → `Plan` `unavailable: subscription refused`.
- `TestControlSectionEscapesText` (Review Focus 5) — a rejection `window 1: mode "<script>" is not charge or discharge`: the rendered page contains `&lt;script&gt;` and no `<script>` element.

`server_test.go`:
- `TestStatusShowsControlSection` — `<h2>Control</h2>` after `<h2>MQTT</h2>`; the section has no `<form` and no `<script`.
- `TestReadyzIgnoresControl` — `/readyz` is 200 with a `ControlStatus` in fault and `Snapshot.Control.State == fault`.

`control_internal_test.go`:
- `TestControlStatusAdapter` — from a store with an accepted plan and a rejection: recovery, revision, source, accepted at, windows (mode, power, from, until), active, rejection reason and time, and the caps are copied.

- [ ] **Step 2: Run** `go test ./internal/server/ ./internal/cmd/` — expected: FAIL to build (`undefined: ControlStatus`, `undefined: controlFields`).

- [ ] **Step 3: Implement** — `server.go`: the types and `Options.Control` with doc comments (plain values so `server` imports neither `control` nor `cmd`); package doc mentions the Control section and that `/readyz` ignores it. `page.go`: `controlFields`, the windows view, wired in `buildStatusView`. `status.html.tmpl`: the section after MQTT in the same markup style (a `<table>` of rows, then the windows table), escaped template text only. `cmd/control.go`: `controlStatus`. `serve.go`: `server.Options{…, Control: controlStatus(store)}` when control is on.

- [ ] **Step 4: Run** `go test -race ./internal/server/ ./internal/cmd/ ./e2e/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `05-serve.md` `## The status page`: the Control section's rows and the queued windows table; still no forms, no JavaScript, no new route.
  - `08-device-control.md` `## Status page`: the same, from the control side.
  - `REQUIREMENTS.md`: add REQ-HS-10 after REQ-HS-09 exactly as the design words it; replace REQ-LC-08 with the design's full text.

- [ ] **Step 6: Verify** — per-task verification.

- [ ] **Step 7: Commit**

```sh
git add internal/server internal/cmd docs/specs/05-serve.md docs/specs/08-device-control.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(server): control section on the status page

The page shows the reconcile state, the plan and its recovery, the
active and queued windows, the last rejection and release, the control
read-back, heartbeats, write counts and the power caps, as escaped text
with no form. /readyz ignores control.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 12: docs — device control and the owner's live checklist

**Goal:** every document says control exists, `08-device-control.md` is complete with the Home Assistant examples and the owner's live checklist, and the probe is confirmed gone. Documentation only, apart from two help strings.

**Files:**
- Modify: `docs/specs/00-overview.md`, `docs/specs/03-polling.md`, `docs/specs/05-serve.md`, `docs/specs/06-container.md`, `docs/specs/07-mqtt-home-assistant.md`, `docs/specs/08-device-control.md`, `README.md`, `CLAUDE.md`, `internal/cmd/root.go` (root `Short`), `internal/cmd/serve.go` (serve `Long`)

**Design:** `## Commits` row 12; `### Sending a plan from Home Assistant`, **The re-send automation**; `## Failure modes`; `## Security`; `## Notes for the owner`; `## Open questions and untested items`; `## The owner's live checklist`; `## Dependencies outside the daemon`. **Requirements:** none (run `/spec-reconcile` to confirm no drift).

**Interfaces:** consumes the finished behaviour of Tasks 1–11; produces no code.

- [ ] **Step 1: Edit**
  - `00-overview.md`: the intro says the daemon also applies timed control windows from Home Assistant; "What exists" gains a **Device control** bullet (`internal/control`, reconcile in the poller, three writable registers, `CONTROL_ENABLED` default false, the mock simulator and `mock-device`, link 08); the Modbus bullet's "no code path can send a write" becomes: function 03, and function 06 only through `WriteRegister`, reachable only through the control adapter when `CONTROL_ENABLED=true`; the mock bullet says it answers function 06 on the allowlist and counts everything; "What does not exist yet" drops control; "What comes next": the owner's live checklist (link 08).
  - `03-polling.md`: the opening "function 03 only" becomes "function 03 for polling; with control on, the reconcile cycle also writes the three control registers (see 08)".
  - `05-serve.md`: read once against the code; fix any drift left by Tasks 10–11.
  - `06-container.md`: `## Configuration` gains the control variables; broker permissions recommended before enabling control (only Home Assistant's user may publish to `<base>/plan/set`, only the daemon's to `<base>/plan`); stop grace at least 20 s (30 s recommended, as the file already says): the release is done by 13 s and the whole shutdown by 20 s at the 10 s `DEVICE_TIMEOUT` cap; deploy with `Recreate` (one Modbus client, one broker session per client ID).
  - `07-mqtt-home-assistant.md`: no longer publish-only (intro and Broker client): the daemon subscribes to the two plan topics when control is on.
  - `08-device-control.md`: complete it: an intro (what control does and does not do, the non-goals), `## Home Assistant` (the `mqtt.publish` example and the re-send automation from the design, with `<device id>` placeholders), `## Failure modes`, `## Security`, `## Notes for the owner`, `## Untested on the device`, `## Dependencies outside the daemon`, and `## The owner's live checklist` (next step).
  - `README.md`: the intro mentions control; a `## Device control` section after `## MQTT and Home Assistant`: `CONTROL_ENABLED` (default false), the caps, that plans come only over MQTT, the Cancel plan button, the status page section, `mock-device`, link 08; the specs list gains `08-device-control.md`; the commands list gains `mock-device` if the README lists subcommands.
  - `CLAUDE.md`, only these edits: "What this is": `serve` also applies timed control windows from Home Assistant when `CONTROL_ENABLED=true` (`docs/specs/08-device-control.md`), and remove "Control is not built yet (`docs/specs/00-overview.md`)."; nothing else changes (the guardrails already cover device writes).
  - `root.go` `Short`: `Tooling, status page and MQTT bridge for the EcoFlow Stream AC 5000 over local Modbus TCP, with Home Assistant discovery and optional timed control`. `serve.go` `Long`: the first paragraph says it polls with function 03; a new last paragraph: with `CONTROL_ENABLED=true` it also takes timed charge and discharge windows from the MQTT plan topic and writes only the control point, battery target and heartbeat, releasing at each window's end and on shutdown.

- [ ] **Step 2: The owner's live checklist** — in `08-device-control.md`, the design's checklist verbatim in substance, as a numbered list for the owner. Each command is shown as a line the owner runs in the Claude Code prompt with the `!` prefix, with placeholders only (`<broker>`, `<id>`, `<now + 3 min, RFC 3339>`), never a real address:

  ```
  ! mosquitto_pub -h <broker> -q 1 -t 'ecoflow-stream/<id>/plan/set' -m '{"windows":[{"mode":"charge","power":150,"until":"<now + 3 min, RFC 3339>"}]}'
  ! mosquitto_sub -h <broker> -v -C 1 -t 'ecoflow-stream/<id>/plan'
  ```

  State at the top: run by the owner only, after the release that contains this work; agents never run these commands or anything with `MODE=live`; the prerequisites (`Recreate`, stop grace at least 20 s (30 s recommended, as `06-container.md` already says), broker permissions, `CONTROL_ENABLED=true`); then steps 1–7 (start; one 150 W window; release at the end; release on shutdown; fallback when killed; cancel; rejection) with what to check at each, and the "Later, also owner-run" list.

- [ ] **Step 3: Probe check (local)** — `test ! -e bin/probe`; `git ls-files bin` prints nothing; the controller confirms the probe's scratch directory is gone (Task 2 Step 6); if either remains, delete it now and say so in the report. Nothing to commit.

- [ ] **Step 4: Verify** — per-task verification, then:

```sh
grep -o '→ `[^`]*`' docs/specs/REQUIREMENTS.md | sed 's/→ `\(.*\)`/\1/' | sort -u | while read -r f; do test -e "$f" || echo "missing: $f"; done
grep -o '^- \*\*REQ-[A-Z]*-[0-9]*' docs/specs/REQUIREMENTS.md | sort | uniq -d
grep -c '^- \*\*REQ-CT-' docs/specs/REQUIREMENTS.md
grep -c '^- \*\*REQ-MD-' docs/specs/REQUIREMENTS.md
git grep -nIiE 'home[l]ab|/[U]sers/|/[p]rivate/' -- docs/specs README.md CLAUDE.md .claude internal e2e .github Makefile .env.dist
grep -rn 'not built yet\|no code path can send a write' docs/specs README.md CLAUDE.md
```

(`git grep` searches tracked content, so it also skips `bin/`, `.env` and agent scratch; every file this task touches is already tracked.)

Expected: the first two print nothing; the counts are 10 and 9; the last two print nothing. Run `/spec-reconcile` and resolve any drift it reports.

- [ ] **Step 5: Commit**

```sh
git add docs/specs README.md CLAUDE.md internal/cmd/root.go internal/cmd/serve.go
git commit -F - <<'EOF'
docs: document device control and the owner's live checklist

The overview, polling, serve, container and MQTT specs, the README and
CLAUDE.md now describe control. The device control spec is complete
with the Home Assistant plan and re-send examples, failure modes,
security, untested items and the checklist the owner runs on the real
device after release.

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

## Whole-branch steps

After Task 12, by the controller, in order. Merging, the release and the rollout stay with the owner.

1. **Whole-branch review** — an independent reviewer (fresh context, most capable model) reads `git diff origin/master...HEAD` against the design and this plan: every requirement ID implemented where its pointer says, the anti-goals (no write outside the allowlist, no heartbeat without a matching read, no write with control off, no second connection, no `online` before subscriptions, no plan document before recovery), the import table, and the Review Focus tests. Fixes are squashed into the commit they belong to (interactive rebase is not available; use `git commit --fixup=<sha>` then `git rebase --autosquash "$(git merge-base HEAD origin/master)"`, which git 2.44+ runs non-interactively), keeping 12 atomic commits plus the plan commit.
2. **`/spec-reconcile`** — read-only; resolve every drift it reports in the owning commit as above.
3. **`/code-review`** — on the branch diff, at the level the owner asks for (default high); apply accepted findings the same way.
4. **Browser QA of the status page** (rules in the global browser-QA instructions; ruling 25). *Before* (captured at pre-flight): build `origin/master` in a temporary worktree outside the repository, copy the binary into the session scratchpad, and run it **from the scratchpad directory** (no `.env` there) with `MODE=mock HTTP_ADDR=127.0.0.1:18080`. *After*: the branch build, same directory, same viewport, run twice: `MODE=mock` (Control section `off`) and `MODE=mock CONTROL_ENABLED=true` (Control `idle`, recovery `none`, limits 1000 and 800). Capture `status-before.png`, `status-control-off-after.png`, `status-control-idle-after.png` at desktop and 390 px widths, in the scratchpad. Use the cmux browser if available, else claude-in-chrome. State in the PR that `holding` and `fault` are covered by `TestControlFields` because a plan cannot reach a running mock `serve` without a test hook.
5. **Pull request** — `git push -u origin feat/device-control`; `gh pr create --base master --body-file <scratch file>`: summary, the 12 commits, the test plan (per-task verification, `make test-mqtt` in CI, the owner's live checklist still to run), a "Before / After" table with the screenshots uploaded as PR attachments via claude-in-chrome (never committed), the design's Notes for the owner, and the PR attribution line. The body names no local path, host or plan file outside the repo.

---

## Requirement IDs by task

Every ID the design proposes is assigned to exactly one task (rulings 3 and 4 move REQ-CP-19 and complete REQ-LC-08).

| ID | Change | Task |
|---|---|---|
| REQ-SC-19 | new | 1 |
| REQ-MB-01 | amended | 2 |
| REQ-MB-10 | new | 2 |
| REQ-RM-16 | new | 2 |
| REQ-CP-20 | amended | 3 |
| REQ-MD-01 to REQ-MD-06 | new | 3 |
| REQ-CP-19 | amended | 4 |
| REQ-MD-07 to REQ-MD-09 | new | 4 |
| REQ-SC-14 | amended | 4 |
| REQ-CT-01 to REQ-CT-10 | new | 5 |
| REQ-PL-04, REQ-PL-12, REQ-PL-13 | amended | 6 |
| REQ-PL-16 to REQ-PL-19, REQ-PL-24 to REQ-PL-27 | new | 6 |
| REQ-TM-11, REQ-TM-12 | new | 6 |
| REQ-PL-05, REQ-PL-08 | amended | 7 |
| REQ-PL-20 to REQ-PL-23 | new | 7 |
| REQ-MQ-04 | amended | 8 |
| REQ-MQ-17, REQ-MQ-20 | new | 8 |
| REQ-HA-02, REQ-HA-03 | amended | 9 |
| REQ-HA-11 to REQ-HA-15 | new | 9 |
| REQ-CF-19 to REQ-CF-22 | new | 10 |
| REQ-CF-10, REQ-CF-15 | amended | 10 |
| REQ-MQ-08 | amended | 10 |
| REQ-MQ-18, REQ-MQ-19 | new | 10 |
| REQ-LC-07 | new | 10 |
| REQ-LC-08 | new (without the page clause) | 10, completed in 11 |
| REQ-LC-03, REQ-SC-13 | amended | 10 |
| REQ-HS-10 | new | 11 |

## Design verification items by task

| Design verification item | Task, tests |
|---|---|
| Control off sends no writes, no subscription, no `45649x2` read, no `WriteRegister` on the dialled conn | existing `TestLoopbackOnlyFunction03`, `TestServeSendsOnlyFunction03`; 2 `TestDialFuncConnCannotWrite`; 6 `TestControlOffNoControlReads`; 10 `TestMQTTBridgeSubscriptions`, `TestServeControlOffLogsNothing` |
| `control` rules, reasons, rounding, dropping, times, limits, identical re-send, `Want`, recovery, document | 5, `TestParseCommandRules`, `TestParseCommandRounding`, `TestParseCommandDropsEndedWindows`, `TestParseCommandTimes`, `TestStore*`, `TestDocument*`, `TestRecoveredIgnoresLastRelease` |
| Poller: window start, hold, release within one cycle | 6, `TestControlWindowTakeHoldRelease` |
| Stale override cleared before the first heartbeat | 6, `TestControlStartUpClearsStaleOverride` |
| Heartbeats stop, Sim drops after 60 s | 6, `TestControlSimDropsOverrideWhenHeartbeatsStop` |
| Shutdown mid-window releases within 3 s with a request in flight | 7, `TestControlShutdownReleases` |
| 24 h of plan spam stays within the bounds | 7, `TestControlSpamBounded24h` |
| Every write follows a read; every heartbeat a matching read; only allowlisted writes | 6–7, `assertControlInvariants` in every session test |
| Three exceptions → fault; device-changed target; point will not stick; lost connection | 7, `TestControlExceptionsFault`, `TestControlDeviceChangedTarget`, `TestControlPointWillNotStick`, `TestControlLostConnectionMidWindow` |
| Touching windows hand over | 6, `TestControlTouchingWindowsHandOver` |
| Heartbeat gap under 60 s at 10 s per request | 7, `TestControlHeartbeatGapUnder60s` |
| Take waits for a confirmed target | 6 `TestDecide` (take rows); 7 `TestControlTakeWaitsForConfirmedTarget` |
| Cancel drops queued writes | 6, `TestControlCancelDropsQueuedWrites` |
| Reconnect resumes or releases | 6, `TestControlReconnectResumesOrReleases` |
| Late response recorded, then shutdown release | 7, `TestControlLateResponseRecorded` |
| Release reasons recorded and logged | 6 `TestControlReleaseReasonsRecorded`; 7 (`fault`, `target_not_held`, `shutdown` in their tests) |
| Wall-clock step within the 5-minute cap; idle wakes send nothing | 6, `TestControlWallClockStep`, `TestControlIdleSendsNothing` |
| `modbus` frame, echo mismatches, 0x86, 0x83, timeout, cancellation, no address | 2, `TestWriteRegister*`, `TestHostNeverInErrors/write` |
| `mqtt` Connected after SUBACK, lost mid-subscribe, partly refused, no subscriptions | 8, `TestSubscribeBeforeConnected`, `TestConnectionLostMidSubscribe`, `TestPartlyRefusedSuback`, `TestNoSubscriptionsConnectedAsBefore` |
| `config` `DEVICE_TIMEOUT=11s` with control | 10, `TestLoadServeControlDeviceTimeoutCap` |
| `mockdevice` exceptions, watchdog, no clear, revive, ramp, exclusive, `StartAt`, reads unchanged | 3 `TestSim*`, `TestServer*`, `TestCountsOtherFunctions`; 4 `TestWithExclusiveClient`, `TestStartAtLoopbackOnly` |
| Plan handling end to end in `cmd`; no plan document before recovery or while unavailable; 5 s timer | 10, `TestPlanHandlers`, `TestRecovery*`, `TestPlanDocumentWaitsForRecovery` |
| `homeassistant` goldens, removal, 38 goldens unchanged | 9, `TestControlDiscoveryGolden`, `TestBuildControlRemoval`, existing `TestDiscoveryGolden` |
| Real broker: receive, retained on subscribe, retain handling 2, resubscribe, SUBACK before Connected | 8, `TestBroker…` (five) |
| Mock-mode end to end | 10, `TestServeControlPlanThroughOnInbound`, `TestServeControlOffRemovesEntities` |
| Architecture test passes, fails on a deliberate import | 1, `TestPackageImportRules`, `TestPackageImportRulesCatchViolation`, the manual check |
| Status page off, idle, holding with windows, fault, last release; browser QA | 11 `TestControlFields`, `TestStatusShowsControlSection`; whole-branch step 4 |
