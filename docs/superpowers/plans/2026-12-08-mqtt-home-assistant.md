# MQTT Publishing with Home Assistant Discovery Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `serve` publishes the typed core of the Stream AC 5000 to an MQTT broker with per-entity Home Assistant discovery, retained state, a bridge availability topic with a Last Will and a device availability topic, read-only, and does all of it into a discarding or recording publisher in `MODE=mock`.

**Architecture:** `internal/telemetry` derives a device ID (12 hex of `sha256(serial)`) where the table masks the serial, and the poller copies it into each snapshot. A new pure `internal/homeassistant` builds topics, discovery configs, the state document and availability payloads from a snapshot. A new `internal/publisher` holds the `Publisher` seam, the `Service` (republish pass, change-only tick, offline) serialised by a one-slot channel semaphore, the loop, and the `Discard` and `Recording` publishers. A new `internal/mqtt` wraps `autopaho` with a Last Will, gated connection-up hooks and address scrubbing. `internal/cmd` wires it into `serve` with a fixed start-up and teardown order, and `internal/server` shows an MQTT section.

**Tech Stack:** Go 1.27 stdlib (`crypto/sha256`, `encoding/json`, `log/slog`, `net/url`, `sync`, `testing/synctest`), existing `cobra`; one new direct dependency, `github.com/eclipse/paho.golang` v0.24.0 (`autopaho`, `paho`); Mosquitto (`eclipse-mosquitto:2`, pinned by digest) in one CI job only.

**Spec:** `docs/superpowers/specs/2026-12-08-mqtt-home-assistant-design.md` — the authority. Read it before any task; where this plan and the spec disagree, the spec wins and the implementer reports the conflict, except for the rulings below, which resolve points the spec leaves open or cannot be built as written.

## Global Constraints

Every task's requirements include all of these.

- Never read `.env` or `.env.*` (except `.env.dist`), with any tool. Never run anything with `MODE=live` or `--live`. No test, Makefile target, workflow step or verification command reads `.env`, uses `MODE=live`, or opens a socket to anything but loopback. A unit test may build a `config.Config` value with `Mode: config.ModeLive`; it never runs `serve` in live mode.
- Read-only: the daemon publishes and subscribes to nothing else; no command topic, no subscription, no device write. No cloud.
- The serial number, full or masked (`ES22XXXXXXXXXXXX`), never appears in a topic, payload, unique ID, status or log line. The MQTT password and the broker's host never appear in a log line, error or page. Test data uses the synthetic serial `ES22SYNTH0000001` (device ID `102c5e939dae`), the fake device ID `0123456789ab`, and reserved example addresses only (`broker.example`, `192.0.2.0/24`, loopback).
- Stdlib first. The only new dependency is `github.com/eclipse/paho.golang` v0.24.0, added in Task 5 with `go get`, which prompts the owner by design: run it and wait for the prompt; never work around it (no hand-edited `go.mod`, no `GOFLAGS`, no `go mod download` first). No `go install`.
- Log with `log/slog`. Tests use stdlib `testing`, hand-written fakes, `testing/synctest` for time and `t.Context()`; no testify.
- Go: doc blocks on files (package comment), types and functions; lean bodies, no narrating inline comments. Load the `go-1.27` and `effective-go` skills before writing Go, and `home-assistant-mqtt-discovery` before Tasks 3 and 4.
- Imports: `cmd` → everything; `publisher` → `homeassistant`, `telemetry` (never `mqtt`); `homeassistant` → `telemetry`, `stream`; `mqtt` → `autopaho`, `paho` and stdlib only; `server` → `telemetry`, `stream` (never `publisher` or `mqtt`); `telemetry` → `stream`. Test files may import more (`mockdevice`, `telemetrytest`, `publisher` from `mqtt` tests). Check with `go list -f '{{.ImportPath}}: {{join .Imports " "}}' ./internal/...`.
- YAML and the Makefile are commented generously (why each non-obvious key or value is set). Actions stay pinned by full commit SHA with a `# vX.Y.Z` comment.
- Spec and requirement text lands in the same commit as the behaviour it describes. `REQUIREMENTS.md` lines keep the shape `- **REQ-XX-NN** <one line> → \`<one file>\``; IDs are never renumbered.
- Public-repo hygiene, in code, comments, docs and commit messages: no absolute local paths, no hostnames, IP addresses or broker addresses beyond the reserved examples above, no deployment specifics. Paths are repo-relative; commands run from the repo root.
- Per-task verification before commit, from the repo root: `make build vet test test-e2e lint fmt-check` and `go test -race ./...`, all clean.
- Commit: Conventional Commits (types `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `revert`; never `chore`; no `!`), subject ≤72 chars, one commit per task, `git` run from the repo root without `-C`, each message ending with exactly:

  ```
  Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
  ```

  These two trailers override any other attribution an implementer's session suggests.

## Review Focus

Failure modes the spec implies but does not spell out; each has a test in the task named.

1. `MQTT_BROKER_URL` with no port (`mqtt://broker.example`) → `autopaho` would dial `broker.example` with no port and fail forever; `mqtt.New` adds the scheme's default port (Task 5, `TestNewAddsDefaultPort`).
2. The bridge `online` publish of a republish pass fails while the connection stays up → every entity stays unavailable until the next reconnect; the next tick retries it (Task 4, `TestTickRetriesBridgeOnline`).
3. Shutdown cancels a publish in flight → it is neither counted as a failure nor logged as `mqtt publish failed` (Task 4, `TestCancelledPublishNotCounted`).
4. The status page renders while a republish pass is stuck on a dead broker → `Status` never waits on the semaphore (Task 4, `TestStatusDoesNotWaitForPublish`).
5. The broker's host name resolves to an IP that a dial error prints → the client scrubs the `*net.OpError` address as well as the configured host and `host:port` (Task 5, `TestScrubBrokerAddress`).

---

## Pre-flight (controller, before Task 1)

- `git rev-parse --abbrev-ref HEAD` prints `feat/mqtt-home-assistant`. Commit this plan alone first: `docs(plan): add the MQTT and Home Assistant implementation plan` (with the two trailers). `git status --porcelain` is then empty. `git fetch origin master`; if `origin/master` has moved past this branch's base, ask the owner whether to rebase first.
- `make build vet test test-e2e lint fmt-check` and `go test -race ./...` are clean on the untouched branch, so any later failure belongs to a task.
- `docker info` either works or does not; note which. Task 8 runs the real-broker tests locally only if it works; never start a Docker daemon without asking the owner. CI runs them either way.

## File Structure

```
internal/telemetry/raw.go               DeviceID, Table.DeviceID, Update sets it                  (Task 1)
internal/telemetry/snapshot.go          Snapshot.DeviceID                                         (Task 1)
internal/poller/poller.go               publish copies the table's device ID                      (Task 1)
internal/config/config.go               seven variables, MQTTEnabled, redaction                   (Task 2)
.env.dist                               MQTT and Home Assistant section                           (Task 2)
internal/telemetry/telemetrytest/       Snapshot, NeverRead, Serial: test snapshots               (Task 3)
internal/homeassistant/doc.go           package doc: purity                                       (Task 3)
internal/homeassistant/topics.go        Config, topics, Message, constants                        (Task 3)
internal/homeassistant/entities.go      Entity, Entities, the 38-row table                        (Task 3)
internal/homeassistant/discovery.go     BuildDiscovery                                            (Task 3)
internal/homeassistant/state.go         BuildState, DeviceAvailable, Availability, Firmware       (Task 3)
internal/homeassistant/testdata/discovery/*.json  six golden payloads                             (Task 3)
internal/publisher/doc.go, publisher.go Publisher, SnapshotSource, Discard, Recording             (Task 4)
internal/publisher/service.go           Service, Options, Status, AwaitDeviceID, ErrNoSerial      (Task 4)
go.mod, go.sum                          github.com/eclipse/paho.golang v0.24.0                    (Task 5)
internal/mqtt/doc.go, client.go         Client: New, Connect, Publish, Connected, StopHooks,
                                        Disconnect, scrubbing                                     (Task 5)
internal/cmd/mqtt.go                    mqttBridge: run, teardown (Task 6), status (Task 7)       (Tasks 6–7)
internal/cmd/serve.go, root.go          wiring, Hooks.MQTTPublisher                               (Tasks 6–7)
internal/server/server.go, page.go,
status.html.tmpl                        MQTTStatus, Options.MQTT, MQTT section, AC output labels  (Task 7)
internal/mqtt/integration_test.go       real-broker tests, gated on MQTT_TEST_BROKER_URL          (Task 8)
e2e/mqtt_test.go, e2e/serve_test.go     mock e2e with the recording publisher                     (Task 8)
Makefile, .github/workflows/checks.yml  test-mqtt target, mqtt job with Mosquitto                 (Task 8)
docs/specs/07-mqtt-home-assistant.md    created in Task 3, extended in Tasks 4, 5, 6 and 8
docs/specs/REQUIREMENTS.md, 04-telemetry.md, 05-serve.md, 06-container.md, 00-overview.md,
README.md, CLAUDE.md, .claude/skills/home-assistant-mqtt-discovery/SKILL.md   (as each task says)
```

## Interfaces fixed by this plan

Every task uses exactly these names and signatures. A task's **Interfaces** block names the subset it consumes or produces.

```go
// ---- internal/telemetry (Task 1) ----
func DeviceID(serial string) string // first 12 lower-case hex of sha256(serial); "" for ""
func (t *Table) DeviceID() string
// Snapshot gains: DeviceID string

// ---- internal/config (Task 2) ----
// Config gains: MQTTBrokerURL, MQTTUsername, MQTTPassword, MQTTClientID,
//               MQTTTopicPrefix, HADiscoveryPrefix, HAObjectIDPrefix string
func (c *Config) MQTTEnabled() bool // Mode == ModeLive && MQTTBrokerURL != ""

// ---- internal/telemetry/telemetrytest (Task 3) ----
const Serial = "ES22SYNTH0000001"
func Snapshot(t testing.TB, at time.Time, overrides map[string]stream.Value) *telemetry.Snapshot
func NeverRead(t testing.TB) *telemetry.Snapshot

// ---- internal/homeassistant (Task 3) ----
const ( Sensor = "sensor"; BinarySensor = "binary_sensor" )
const (
	Manufacturer = "EcoFlow"; Model = "STREAM AC 5000"; DeviceName = "EcoFlow STREAM"
	DefaultTopicPrefix = "ecoflow-stream"; DefaultDiscoveryPrefix = "homeassistant"
	DefaultObjectIDPrefix = "ecoflow_stream"; Online = "online"; Offline = "offline"
)
type Config struct{ DiscoveryPrefix, TopicPrefix, DeviceID, ObjectIDPrefix string }
func (c Config) BaseTopic() string               // <TopicPrefix>/<DeviceID>
func (c Config) StateTopic() string              // <base>/state
func (c Config) AvailabilityTopic() string       // <base>/availability
func (c Config) DeviceAvailabilityTopic() string // <base>/device
func (c Config) DiscoveryTopic(component, key string) string // <DiscoveryPrefix>/<component>/<DeviceID>_<key>/config
type Message struct{ Topic string; Payload []byte }
type Entity struct {
	Component, Key, Name, DeviceClass, StateClass, Unit, Category string
	Precision int  // suggested_display_precision; -1 omits the key
	Enabled   bool // false adds "enabled_by_default": false
	// unexported: field func(*telemetry.Reading) any; count func(*telemetry.Reading) **int64;
	//             bridge func(*telemetry.Snapshot, time.Time) any
}
func (e Entity) Bridge() bool
func Entities() []Entity // 38 rows, a new slice per call
func (c Config) BuildDiscovery(firmware string) ([]Message, error)
func (c Config) BuildState(snap *telemetry.Snapshot, now time.Time) (Message, error)
func (c Config) Availability(online bool) Message       // bridge topic
func (c Config) DeviceAvailability(online bool) Message // device topic
func DeviceAvailable(snap *telemetry.Snapshot, now time.Time) bool
func Firmware(snap *telemetry.Snapshot) string // typed firmware version, "" while nil

// ---- internal/publisher (Task 4) ----
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte, retain bool) error
}
type SnapshotSource interface{ Snapshot() *telemetry.Snapshot }
type Discard struct{ Log *slog.Logger } // nil Log drops silently
func (d Discard) Publish(ctx context.Context, topic string, payload []byte, retain bool) error // value receiver
type Record struct{ Topic string; Payload []byte; Retain bool }
type Recording struct{ /* mu sync.Mutex; records []Record */ }
func NewRecording() *Recording
func (r *Recording) Publish(ctx context.Context, topic string, payload []byte, retain bool) error // copies payload
func (r *Recording) Records() []Record                // a copy, in publish order
func (r *Recording) Last(topic string) (Record, bool) // the latest record for topic
const ( ModeMock = "mock"; ModeBroker = "broker" )
const PublishTimeout = 5 * time.Second
var ErrNoSerial = errors.New("device reported no serial number")
type Options struct {
	Publisher Publisher
	Config    homeassistant.Config // DeviceID set
	Source    SnapshotSource
	Log       *slog.Logger // nil discards
	Mode      string       // ModeMock or ModeBroker, reported by Status
	Connected func() bool  // nil: always connected (mock)
}
type Status struct {
	Mode        string
	Connected   bool
	DeviceID    string
	LastPublish time.Time
	Failures    int
	LastError   string
	LastErrorAt time.Time
}
func NewService(opts Options) *Service
func (s *Service) Republish(ctx context.Context)
func (s *Service) Tick(ctx context.Context, now time.Time)
func (s *Service) Run(ctx context.Context, interval time.Duration)
func (s *Service) Offline(ctx context.Context) error
func (s *Service) Status() Status
func AwaitDeviceID(ctx context.Context, src SnapshotSource, interval time.Duration) (string, error)

// ---- internal/mqtt (Task 5) ----
type Options struct {
	BrokerURL, Username, Password, ClientID string
	WillTopic      string // receives the retained "offline" Last Will
	Log            *slog.Logger
	OnConnectionUp func(ctx context.Context) // run in a goroutine on every (re)connect
}
func New(opts Options) (*Client, error)        // parses and validates, no I/O
func (c *Client) Connect(ctx context.Context) error // starts autopaho under context.WithoutCancel(ctx); call once; does not wait
func (c *Client) Publish(ctx context.Context, topic string, payload []byte, retain bool) error
func (c *Client) Connected() bool
func (c *Client) StopHooks(ctx context.Context)     // idempotent
func (c *Client) Disconnect(ctx context.Context) error

// ---- internal/server (Task 7) ----
type MQTTStatus struct {
	State, DeviceID, LastError string
	LastPublish, LastErrorAt   time.Time
	Failures                   int
}
// Options gains: MQTT func() MQTTStatus // nil shows MQTT as off

// ---- internal/cmd (Tasks 6–7) ----
// Hooks gains: MQTTPublisher publisher.Publisher // mock mode only
```

Fixed strings:

- Log messages: `device id` (Info, key `id`), `mqtt off` (Info), `mqtt off: device reported no serial number` (Warn), `mqtt client failed` (Warn, `err`), `mqtt offline failed` (Warn, `err`), `mqtt disconnect failed` (Warn, `err`) — in `cmd`; `mqtt publish failed` (Warn, `topic`, `err`), `mqtt publish recovered` (Info, `failures`), `device id changed; restart to rediscover` (Error, `id`, `new_id`), `mqtt build failed` (Error, `err`), `mqtt discard` (Debug, `topic`, `retained`, `payload`) — in `publisher`; `mqtt connected` (Info), `mqtt connection lost` (Warn), `mqtt connection attempt failed` (Warn on the first of an outage and every 5 minutes after, Debug otherwise, `err`) — in `mqtt`.
- Status page MQTT states: `off`, `off: device reported no serial number`, `mock (discarding)`, `waiting for device identity`, `connected`, `disconnected`.

## Rulings on design ambiguities

The spec leaves these open or cannot be built exactly as written; the plan decides them. Reviewers hold tasks to these.

1. **`mqtt.New` plus `Client.Connect`, not `Connect(ctx, opts)`.** The connection-up hook is the service's `Republish`, the service's publisher is the client, and `autopaho` may fire `OnConnectionUp` before a one-call `Connect` returns. `serve` therefore builds the client with `New` (no I/O), builds the service on it, assigns the service, then calls `Connect`, so no hook can run before the service exists. `Connect` keeps every property the spec gives (`context.WithoutCancel`, no wait).
2. **Default port.** A broker URL with no port gets the scheme's default in `mqtt.New`: 1883 for `mqtt`/`tcp`, 8883 for `mqtts`/`ssl`/`tls`, 80 for `ws`, 443 for `wss`. Without it `autopaho` dials a bare host and fails forever.
3. **Scrubbing** replaces the configured `host:port`, then the bare host, with `REDACTED`, and reduces `*net.OpError` and `*net.DNSError` text as `internal/modbus` does, so no local address, remote address (a resolved IP) or resolver address survives. The scrubbed error keeps the original chain for `errors.Is`/`errors.As`.
4. **Bridge `online` retry.** The service remembers whether its last bridge `online` publish succeeded; `Tick` publishes it again when it did not. Teardown stops the loop before `Offline`, so this cannot follow `offline`.
5. **Cancellation is not failure.** A publish that fails while the caller's context has ended is not counted, logged or recorded as the last error; one that hits its own 5 s timeout is.
6. **`AwaitDeviceID` keeps the spec's three parameters**; `cmd` logs `device id` and the no-serial warning.
7. **`Status` uses its own mutex**, never the semaphore, so the page never waits on a stalled publish.
8. **Discovery key order** is `encoding/json`'s sorted map order. The spec's examples carry the same keys and values in another order; the golden files hold the sorted form, and tests compare payload bytes with `json.Compact` of the golden file.
9. **`07-mqtt-home-assistant.md` is written in step with the code**: Task 3 creates it (topics, entities, payloads, state, availability payloads), Tasks 4, 5 and 6 add their sections, Task 8 adds testing and finishes it, so each commit's spec matches its behaviour.
10. **"After the broker restarts"** in the real-broker test is simulated by dropping the client's connection with `ConnectionManager.TerminateConnectionForTest` (the test cannot restart the CI container); the reconnect and `OnConnectionUp` path is the same one a restart takes. The same call proves the Will is sent when the connection drops without a DISCONNECT.
11. **Plan-added requirements**: REQ-SC-10 is amended for the new CI job and REQ-SC-18 is added for `make test-mqtt` (Task 8).
12. **`internal/telemetry/telemetrytest`** is a test-support package (imports `testing`, `mockdevice`) shared by the `homeassistant`, `publisher`, `mqtt` and `cmd` tests; no production package imports it.
13. **The page says `mock (discarding)`** in mock mode even when a test hook publisher is set.
14. **`mqtt off` in live mode without a broker URL** is not exercised by running `serve` live (an anti-goal); `mqttModeOf` is unit-tested instead, and the one log line is reviewed.
15. **The real-broker test refuses** an `MQTT_TEST_BROKER_URL` whose host is not loopback.

---

### Task 1: telemetry — device ID; the poller copies it

**Files:**
- Modify: `internal/telemetry/raw.go`, `internal/telemetry/snapshot.go`, `internal/telemetry/doc.go`, `internal/telemetry/raw_test.go`, `internal/poller/poller.go`
- Create: `internal/poller/deviceid_test.go` (package `poller`)
- Docs: `docs/specs/04-telemetry.md` — a `DeviceID` row in the Snapshot table and a new `### Device ID` subsection under `## Snapshot`; `docs/specs/REQUIREMENTS.md` — add REQ-TM-10, amend REQ-PL-12.

**Interfaces:**
- Consumes: `Table`, `NewTable`, `Update`, `Fail` (`internal/telemetry/raw.go`); `Poller.publish` (`internal/poller/poller.go:205`); the fake device and `start`, `sleepTo`, `testOptions` (`internal/poller/fake_test.go`).
- Produces: `telemetry.DeviceID`, `(*Table).DeviceID`, `Snapshot.DeviceID`.

- [ ] **Step 1: Write the failing tests**

`internal/telemetry/raw_test.go` — extract the serial-block construction of `TestTableUpdateMasksAndFail` into a helper and use it there too:

```go
// identityFields decodes the 40004x10 identity block holding serial and
// firmware 1.1.7.34, as the poller would after a read.
func identityFields(t *testing.T, serial string) []stream.Field {
	t.Helper()
	reg, ok := stream.ByName("serial_number")
	if !ok {
		t.Fatal("no register serial_number")
	}
	words, err := stream.Encode(reg, stream.Value{Type: stream.String, Text: serial})
	if err != nil {
		t.Fatal(err)
	}
	fields, err := stream.DecodeSpan(stream.Span{Start: 40004, Count: 10}, append(words, 0x0101, 0x0722))
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestDeviceID(t *testing.T) {
	if got := telemetry.DeviceID("ES22SYNTH0000001"); got != "102c5e939dae" {
		t.Errorf("DeviceID(synthetic) = %q, want 102c5e939dae", got)
	}
	if got := telemetry.DeviceID(""); got != "" {
		t.Errorf("DeviceID(\"\") = %q, want empty", got)
	}
}

func TestTableUpdateSetsDeviceID(t *testing.T) {
	tbl := telemetry.NewTable(mustPlan(t))
	if got := tbl.DeviceID(); got != "" {
		t.Fatalf("DeviceID before any read = %q, want empty", got)
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	tbl.Update(identityFields(t, "ES22SYNTH0000001"), at)
	if got := tbl.DeviceID(); got != "102c5e939dae" {
		t.Fatalf("DeviceID = %q, want 102c5e939dae", got)
	}
	if got := rowNamed(t, tbl.Rows(), "serial_number").Value.Text; got != "ES22XXXXXXXXXXXX" {
		t.Errorf("serial row = %q, want still masked", got)
	}
	tbl.Fail(stream.Span{Start: 40004, Count: 10}, "exception 2")
	phase, err := stream.DecodeSpan(stream.Span{Start: 40002, Count: 1}, []uint16{2})
	if err != nil {
		t.Fatal(err)
	}
	tbl.Update(phase, at.Add(time.Minute))
	if got := tbl.DeviceID(); got != "102c5e939dae" {
		t.Errorf("DeviceID after a failure and another block = %q, want kept", got)
	}
}

func TestTableEmptySerialHasNoDeviceID(t *testing.T) {
	tbl := telemetry.NewTable(mustPlan(t))
	tbl.Update(identityFields(t, ""), time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	if got := tbl.DeviceID(); got != "" {
		t.Errorf("DeviceID = %q, want empty for an empty serial", got)
	}
}
```

`internal/poller/deviceid_test.go`:

```go
func TestSnapshotCarriesDeviceID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		want := telemetry.DeviceID("ES22SYNTH0000001")
		d := newFake(t)
		p0, err := New(testOptions(d))
		if err != nil {
			t.Fatal(err)
		}
		if got := p0.Snapshot().DeviceID; got != "" {
			t.Fatalf("initial DeviceID = %q, want empty", got)
		}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 2*time.Second)
		if got := p.Snapshot().DeviceID; got != want {
			t.Fatalf("DeviceID after the identity pass = %q, want %q", got, want)
		}
		d.set(func(d *fakeDevice) { d.perConn = 1 })
		sleepTo(t0, 90*time.Second)
		s := p.Snapshot()
		if s.Link.Connections < 2 || s.DeviceID != want {
			t.Errorf("after reconnects: connections %d, DeviceID %q; want ≥2 and %q", s.Link.Connections, s.DeviceID, want)
		}
		stop()
	})
}
```

- [ ] **Step 2: Run** `go test ./internal/telemetry/ ./internal/poller/` — expected: FAIL to build (`undefined: telemetry.DeviceID`, `tbl.DeviceID undefined`, `unknown field DeviceID`).

- [ ] **Step 3: Implement**
  - `raw.go`: `DeviceID(serial string) string` — `""` for `""`, else `hex.EncodeToString(sha256.Sum256(…))[:12]`; doc block states the rule, that the hash is unkeyed and so not a secret, and that it is the only form of the serial that leaves the poller besides the masked raw row. `Table` gains an unexported `deviceID string`; in `Update`, for a field whose `Register.Name == "serial_number"` (a named constant), set `t.deviceID = DeviceID(f.Value.Text)` **before** masking (`Value.Text` is the decoded text, already trimmed; never `String()`). `(*Table).DeviceID()` returns it. Extend `Update`'s doc block with one sentence.
  - `snapshot.go`: `Snapshot` gains, after `IdentityRead`:

    ```go
	// DeviceID is the first 12 hex characters of sha256 of the serial
	// number, "" until it has been read or when it reads empty. It is the
	// only form of the serial a snapshot carries besides the masked raw row.
	DeviceID string
    ```
  - `poller.go`: `publish` sets `DeviceID: p.table.DeviceID()`; the package doc's snapshot sentence mentions it.
  - `doc.go`: one sentence: the table also derives the device ID (`DeviceID`), the only identifier other packages use.

- [ ] **Step 4: Run** `go test -race ./internal/telemetry/ ./internal/poller/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `04-telemetry.md`: Snapshot table row `| \`DeviceID\` | The first 12 lower-case hex characters of \`sha256\` of the serial number, \`""\` until the identity block has read or when the serial reads empty; carried over across reconnects. |`; `### Device ID` subsection: where it is computed (in `Table.Update`, from the decoded text, before masking), that the masking rule is unchanged, that it is unkeyed and could be brute-forced from a known serial prefix (accepted for a private broker), and that MQTT uses it in topics, unique IDs and logs (see `07-mqtt-home-assistant.md`, written in Task 3; link it then).
  - `REQUIREMENTS.md`, in `## TM` after REQ-TM-09:
    - `- **REQ-TM-10** \`Table.Update\` sets the device ID, the first 12 hex characters of \`sha256\` of the decoded serial text, when it stores \`serial_number\`, then masks the value as before; \`Snapshot.DeviceID\` carries it, \`""\` until read or when the serial is empty, and it is the only form of the serial a snapshot holds besides the masked raw row. → \`internal/telemetry/raw.go\``
  - Replace REQ-PL-12 with:
    - `- **REQ-PL-12** \`Snapshot\` loads an atomic pointer and never returns nil; a snapshot is published at construction and after every read and every link change, and carries the raw table's device ID. → \`internal/poller/poller.go\``

- [ ] **Step 6: Verify** — Global Constraints per-task verification; `go list -f '{{join .Imports " "}}' ./internal/telemetry` names no internal package but `internal/stream`.

- [ ] **Step 7: Commit**

```sh
git add internal/telemetry internal/poller docs/specs/04-telemetry.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(telemetry): derive a device ID from the serial number

The table hashes the decoded serial where it masks it, and the poller
copies the 12-hex ID into every snapshot. It is the only form of the
serial that leaves the poller.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 2: config — the MQTT and Home Assistant variables

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`, `.env.dist`
- Docs: `docs/specs/05-serve.md` `## Configuration` (the seven variables); `docs/specs/REQUIREMENTS.md` — amend REQ-CF-10, REQ-CF-15; add REQ-CF-16, REQ-CF-17, REQ-CF-18.

**Interfaces:**
- Consumes: `load`, `loadPolling`, `LoadServe`, `LogValue` (`internal/config/config.go`).
- Produces: the seven `Config` fields and `(*Config).MQTTEnabled()`.

| Variable | Default | Read in | Rule | Error text (exact) |
|---|---|---|---|---|
| `MQTT_BROKER_URL` | `""` | live | parses; no user info; scheme `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws`, `wss`; a host | `MQTT_BROKER_URL: not a valid URL`, `MQTT_BROKER_URL: must not contain a user name or password; use MQTT_USERNAME and MQTT_PASSWORD`, `MQTT_BROKER_URL: scheme must be one of mqtt, tcp, mqtts, ssl, tls, ws, wss`, `MQTT_BROKER_URL: missing host` (checked in that order) |
| `MQTT_USERNAME` | `""` | live | any | — |
| `MQTT_PASSWORD` | `""` | live | any | — |
| `MQTT_CLIENT_ID` | `ecoflow-stream-manager` | live | 1–23 of `[0-9A-Za-z_-]` | `MQTT_CLIENT_ID %q: want 1 to 23 characters of 0-9, A-Z, a-z, _ and -` |
| `MQTT_TOPIC_PREFIX` | `ecoflow-stream` | every mode | no `+`, `#`, NUL, leading or trailing `/` | `MQTT_TOPIC_PREFIX %q: want a topic without +, #, NUL or a leading or trailing /` |
| `HA_DISCOVERY_PREFIX` | `homeassistant` | every mode | as above | `HA_DISCOVERY_PREFIX %q: want a topic without +, #, NUL or a leading or trailing /` |
| `HA_OBJECT_ID_PREFIX` | `ecoflow_stream` | every mode | `^[a-z0-9_]+$` | `HA_OBJECT_ID_PREFIX %q: want lower-case letters, digits and underscores only` |

An unset or empty variable takes its default, as everywhere else. `load` sets all seven defaults so `config.Load` (capture) holds them; only `LoadServe` reads and validates the variables.

- [ ] **Step 1: Write the failing tests** in `internal/config/config_test.go`

Extend both full-struct `want`s (`TestLoadDefaults`, `TestLoadParsesLiveValues`) with `MQTTClientID: "ecoflow-stream-manager", MQTTTopicPrefix: "ecoflow-stream", HADiscoveryPrefix: "homeassistant", HAObjectIDPrefix: "ecoflow_stream"`. Add:

```go
// liveMQTT is a valid live environment with MQTT on, extra applied over it.
func liveMQTT(extra map[string]string) map[string]string {
	vars := map[string]string{
		"MODE":            "live",
		"DEVICE_HOST":     "192.0.2.7",
		"MQTT_BROKER_URL": "mqtts://broker.example:8883",
		"MQTT_USERNAME":   "esm",
		"MQTT_PASSWORD":   "hunter2secret",
		"MQTT_CLIENT_ID":  "esm_1",
	}
	maps.Copy(vars, extra)
	return vars
}

func TestLoadServeMQTTLive(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(nil)))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.MQTTBrokerURL != "mqtts://broker.example:8883" || cfg.MQTTUsername != "esm" ||
		cfg.MQTTPassword != "hunter2secret" || cfg.MQTTClientID != "esm_1" || !cfg.MQTTEnabled() {
		t.Errorf("LoadServe = %v, want the MQTT values and MQTTEnabled", cfg)
	}
}

func TestLoadServeMQTTIgnoredInMock(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{
		"MQTT_BROKER_URL": "mqtt://user:pw@[::1",
		"MQTT_CLIENT_ID":  "this client id is far too long",
	}))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.MQTTBrokerURL != "" || cfg.MQTTClientID != "ecoflow-stream-manager" || cfg.MQTTEnabled() {
		t.Errorf("mock LoadServe = %v, want broker variables ignored", cfg)
	}
}

func TestLoadServeBrokerURLRefused(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"mqtt://user:hunter2secret@[::1", "MQTT_BROKER_URL: not a valid URL"},
		{"mqtt://user:hunter2secret@broker.example:1883", "MQTT_BROKER_URL: must not contain a user name or password; use MQTT_USERNAME and MQTT_PASSWORD"},
		{"http://broker.example:1883", "MQTT_BROKER_URL: scheme must be one of mqtt, tcp, mqtts, ssl, tls, ws, wss"},
		{"mqtt://:1883", "MQTT_BROKER_URL: missing host"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			_, err := config.LoadServe(env(liveMQTT(map[string]string{"MQTT_BROKER_URL": tc.url})))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want exactly %q", err, tc.want)
			}
			for _, secret := range []string{"hunter2secret", "broker.example", tc.url} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q quotes %q", err, secret)
				}
			}
		})
	}
}
```

Also:

- `TestLoadServeBrokerURLSchemes` — each of `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws`, `wss` with `://broker.example:1883` loads.
- `TestLoadServeMQTTInvalid` — table, each `LoadServe` returns a nil config and `wantErrMentions(err, key)`: live `MQTT_CLIENT_ID` `"abcdefghijklmnopqrstuvwx"` (24) and `"bad id!"`; every mode `MQTT_TOPIC_PREFIX` `"a/+/b"`, `"a/#"`, `"/lead"`, `"trail/"`, `"a\x00b"`; the same five for `HA_DISCOVERY_PREFIX`; `HA_OBJECT_ID_PREFIX` `"Ecoflow"`, `"eco-flow"`. Valid: `MQTT_TOPIC_PREFIX=home/ecoflow`, `HA_OBJECT_ID_PREFIX=eco_flow_2`, a 23-character client ID.
- `TestLoadIgnoresMQTTVariables` — `config.Load` with `MQTT_TOPIC_PREFIX="a/#"` and `HA_OBJECT_ID_PREFIX="Bad"` returns no error and the defaults.
- `TestConfigNeverLogsMQTTSecrets` — `cfg` from `LoadServe(env(liveMQTT(nil)))`; for the nine renderings of `TestConfigNeverLogsHost` (slog text and JSON, pointer and value; `fmt.Sprint`; `%+v`; `%#v` pointer and value): none contains `hunter2secret` or `broker.example`. The text-handler rendering contains `mqtt_broker_url=mqtts://REDACTED:8883`, `mqtt_password=REDACTED`, `mqtt_username=esm`, `mqtt_client_id=esm_1`, `mqtt_topic_prefix=ecoflow-stream`, `ha_discovery_prefix=homeassistant`, `ha_object_id_prefix=ecoflow_stream`. With `MQTT_PASSWORD` unset and `MQTT_BROKER_URL=mqtt://broker.example` it contains `mqtt_password=""` and `mqtt_broker_url=mqtt://REDACTED`.

- [ ] **Step 2: Run** `go test ./internal/config/` — expected: FAIL (unknown fields `MQTTBrokerURL`…).

- [ ] **Step 3: Implement**
  - Defaults as constants beside the existing ones; the seven fields on `Config` with the doc block extended (broker variables live only; prefixes every mode; serve-only).
  - `LoadServe` appends `cfg.loadMQTT(getenv)` errors after `loadPolling`. `loadMQTT` reads the three prefixes in every mode, and, only in `ModeLive`, the broker URL, user name, password and client ID.
  - `checkBrokerURL(raw string) error` returns the fixed errors in the table's order; it never wraps or quotes `url.Parse`'s error (which quotes the whole input).
  - `validTopicPrefix(s string) bool`, `validClientID(s string) bool` (a `for`/`range` byte check, no regexp needed), `validObjectIDPrefix(s string) bool`.
  - `(c *Config) MQTTEnabled() bool` with a doc block.
  - `LogValue` appends, in this order: `mqtt_broker_url` (`redactBrokerURL`: `""` for empty, else `<scheme>://REDACTED` plus `:<port>` when the URL has one; path and query dropped), `mqtt_username` (as is), `mqtt_password` (`REDACTED` when set, `""` when not), `mqtt_client_id`, `mqtt_topic_prefix`, `ha_discovery_prefix`, `ha_object_id_prefix`. Update `LogValue`'s doc block and the package doc's redaction paragraph (the broker host and the password join the device host).

- [ ] **Step 4: `.env.dist`** — a new `# --- MQTT and Home Assistant (used by serve) ---` section after Polling and HTTP, listing the seven variables at their defaults (`MQTT_BROKER_URL=` empty). Comments: the first four are read only with `MODE=live`; MQTT is on only when `MQTT_BROKER_URL` is set in live mode; the URL form is `mqtt://<broker-host>:1883` (or `mqtts://…:8883`, `ws`, `wss`, `tcp`, `ssl`, `tls`), with no credentials in it; `MQTT_PASSWORD` is logged as `REDACTED`; the client ID rule; the topic rule for both prefixes; `HA_OBJECT_ID_PREFIX` sets entity IDs such as `sensor.ecoflow_stream_battery_soc`.

- [ ] **Step 5: Run** `go test -race ./internal/config/` — expected: PASS.

- [ ] **Step 6: Docs**
  - `05-serve.md` `## Configuration`: "four variables" becomes the polling and HTTP variables plus seven MQTT variables; add the seven rows (default and rule, the "Read in" column folded into the rule text) and one sentence each: MQTT is on only in live mode with `MQTT_BROKER_URL` set; the broker variables are ignored in mock mode as `DEVICE_*` are; the password and the broker host are logged as `REDACTED`.
  - `REQUIREMENTS.md`, replace and add (in `## CF`, in ID order):
    - `- **REQ-CF-10** \`.env.dist\` lists every variable with its default and ships \`MODE=mock\`, an empty \`DEVICE_HOST\` and an empty \`MQTT_BROKER_URL\`. → \`.env.dist\``
    - `- **REQ-CF-15** The polling, HTTP and MQTT variables are serve-only: \`config.LoadServe\` validates \`POLL_FAST_INTERVAL\`, \`POLL_SLOW_INTERVAL\`, \`POLL_PACE\`, \`HTTP_ADDR\`, \`MQTT_TOPIC_PREFIX\`, \`HA_DISCOVERY_PREFIX\` and \`HA_OBJECT_ID_PREFIX\` in every mode and the other MQTT variables in live mode, their errors joined with the rest; \`config.Load\` (used by \`capture\`) neither reads nor validates any of them and keeps their defaults; \`LogValue\` logs them. → \`internal/config/config.go\``
    - `- **REQ-CF-16** \`config.LoadServe\` reads \`MQTT_BROKER_URL\`, \`MQTT_USERNAME\`, \`MQTT_PASSWORD\` and \`MQTT_CLIENT_ID\` (default \`ecoflow-stream-manager\`) only when \`MODE=live\`; a set broker URL must have one of the schemes \`mqtt\`, \`tcp\`, \`mqtts\`, \`ssl\`, \`tls\`, \`ws\`, \`wss\`, a host and no user information, each failure reported with a fixed message that neither wraps the \`url.Parse\` error nor quotes the URL; the client ID must be 1–23 characters of \`[0-9A-Za-z_-]\`. → \`internal/config/config.go\``
    - `- **REQ-CF-17** \`MQTT_TOPIC_PREFIX\` (default \`ecoflow-stream\`) and \`HA_DISCOVERY_PREFIX\` (default \`homeassistant\`) are read in every mode and must be non-empty, without \`+\`, \`#\`, NUL or a leading or trailing \`/\`; \`HA_OBJECT_ID_PREFIX\` (default \`ecoflow_stream\`) must match \`^[a-z0-9_]+$\`. → \`internal/config/config.go\``
    - `- **REQ-CF-18** Neither the MQTT password nor the broker host is ever printed: \`LogValue\`, \`String\` and \`GoString\` show the password as \`REDACTED\` when set and the broker URL with its host replaced by \`REDACTED\`, and no validation error quotes either. → \`internal/config/config.go\``

- [ ] **Step 7: Verify** — per-task verification.

- [ ] **Step 8: Commit**

```sh
git add internal/config .env.dist docs/specs/05-serve.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(config): add the MQTT and Home Assistant variables

Seven serve-only variables: the broker URL, credentials and client ID,
read in live mode only, and the topic, discovery and entity ID prefixes,
read in every mode. The password and the broker host are always logged
as REDACTED, and URL errors never quote the URL.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 3: `internal/homeassistant` — entities, topics, discovery, state, availability

Load the `home-assistant-mqtt-discovery` skill first; where this task goes beyond it (hashed ID, two availability topics, null-safe binary template, no device class for state of health, `total_increasing` lifetime counters), the spec wins and Task 8 updates the skill.

**Files:**
- Create: `internal/telemetry/telemetrytest/snapshot.go`
- Create: `internal/homeassistant/doc.go`, `topics.go`, `entities.go`, `discovery.go`, `state.go`
- Create (package `homeassistant`, internal so tests can reach each row's source field): `topics_test.go`, `entities_test.go`, `discovery_test.go`, `state_test.go`
- Create: `internal/homeassistant/testdata/discovery/{battery_power,pack1_soh,on_grid,grid_port_import_energy,device_connected,last_update}.json`
- Docs: create `docs/specs/07-mqtt-home-assistant.md`; `docs/specs/04-telemetry.md` (link `### Device ID` to it); `docs/specs/REQUIREMENTS.md` — the `HA` prefix row and REQ-HA-01 to REQ-HA-10.

**Interfaces:**
- Consumes: Task 1's `Snapshot.DeviceID` and `Table.DeviceID`; `telemetry.Sources`, `SourcesOf`, `Snapshot.SourceRows`, `Snapshot.Stale`, `Snapshot.Ready`, `Snapshot.Tier`; `stream.TierFast`; `mockdevice.Synthetic` (telemetrytest only).
- Produces: everything under `internal/homeassistant` and `internal/telemetry/telemetrytest` in "Interfaces fixed by this plan".

- [ ] **Step 1: Write `internal/telemetry/telemetrytest/snapshot.go`** (no test of its own; the tests below exercise it)

Package doc: builds `telemetry.Snapshot` values for tests from the mock device's synthetic installation; imported by tests only. `Snapshot(t, at, overrides)`: encode each override into `mockdevice.Synthetic()` words (`v.Type = reg.Type`, `stream.Encode`, written at `stream.WireAddress(reg)`), decode every block of `stream.PollPlan()` with `stream.DecodeSpan` into a `telemetry.NewTable`, `Update` each at `at`, and return `&telemetry.Snapshot{At: at, Rows: rows, Reading: telemetry.Build(rows), DeviceID: tbl.DeviceID(), Tiers: identity {LastComplete: at, Passes: 1}, fast {Interval: 5s, LastComplete: at, Passes: 1}, slow {Interval: time.Minute, LastComplete: at, Passes: 1}, IdentityRead: true, Link: telemetry.Link{State: telemetry.LinkConnected, Since: at, Connections: 1}}`; any error is `t.Fatalf`. `NeverRead(t)`: every row never read, `Reading` all nil, the same three tiers with zero `LastComplete`, `IdentityRead` false, `Link{State: telemetry.LinkConnecting}`, `DeviceID` `""`. `Serial = "ES22SYNTH0000001"`.

- [ ] **Step 2: Write the golden files** — each is the compact JSON below formatted with `json.Indent` (two spaces) and a trailing newline; key order is exactly as given (sorted).

```text
battery_power.json
{"availability":[{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/availability"},{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/device"}],"availability_mode":"all","default_entity_id":"sensor.ecoflow_stream_battery_power","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"device_class":"power","name":"Battery power","object_id":"ecoflow_stream_battery_power","state_class":"measurement","state_topic":"~/state","suggested_display_precision":0,"unique_id":"0123456789ab_battery_power","unit_of_measurement":"W","value_template":"{{ value_json.battery_power }}","~":"ecoflow-stream/0123456789ab"}

pack1_soh.json
{"availability":[{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/availability"},{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/device"}],"availability_mode":"all","default_entity_id":"sensor.ecoflow_stream_pack1_soh","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"enabled_by_default":false,"entity_category":"diagnostic","name":"Pack 1 state of health","object_id":"ecoflow_stream_pack1_soh","state_class":"measurement","state_topic":"~/state","unique_id":"0123456789ab_pack1_soh","unit_of_measurement":"%","value_template":"{{ value_json.pack1_soh }}","~":"ecoflow-stream/0123456789ab"}

on_grid.json
{"availability":[{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/availability"},{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/device"}],"availability_mode":"all","default_entity_id":"binary_sensor.ecoflow_stream_on_grid","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"device_class":"power","name":"On grid","object_id":"ecoflow_stream_on_grid","payload_off":"OFF","payload_on":"ON","state_topic":"~/state","unique_id":"0123456789ab_on_grid","value_template":"{% if value_json.on_grid is none %}None{% elif value_json.on_grid %}ON{% else %}OFF{% endif %}","~":"ecoflow-stream/0123456789ab"}

grid_port_import_energy.json
{"availability":[{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/availability"},{"payload_available":"online","payload_not_available":"offline","topic":"ecoflow-stream/0123456789ab/device"}],"availability_mode":"all","default_entity_id":"sensor.ecoflow_stream_grid_port_import_energy","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"device_class":"energy","name":"Grid port import energy","object_id":"ecoflow_stream_grid_port_import_energy","state_class":"total_increasing","state_topic":"~/state","suggested_display_precision":2,"unique_id":"0123456789ab_grid_port_import_energy","unit_of_measurement":"kWh","value_template":"{{ value_json.grid_port_import_energy }}","~":"ecoflow-stream/0123456789ab"}

device_connected.json
{"availability_topic":"~/availability","default_entity_id":"binary_sensor.ecoflow_stream_device_connected","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"device_class":"connectivity","entity_category":"diagnostic","name":"Device connected","object_id":"ecoflow_stream_device_connected","payload_available":"online","payload_not_available":"offline","payload_off":"OFF","payload_on":"ON","state_topic":"~/state","unique_id":"0123456789ab_device_connected","value_template":"{% if value_json.device_connected is none %}None{% elif value_json.device_connected %}ON{% else %}OFF{% endif %}","~":"ecoflow-stream/0123456789ab"}

last_update.json
{"availability_topic":"~/availability","default_entity_id":"sensor.ecoflow_stream_last_update","device":{"identifiers":["0123456789ab"],"manufacturer":"EcoFlow","model":"STREAM AC 5000","name":"EcoFlow STREAM","sw_version":"1.1.7.34"},"device_class":"timestamp","entity_category":"diagnostic","name":"Last update","object_id":"ecoflow_stream_last_update","payload_available":"online","payload_not_available":"offline","state_topic":"~/state","unique_id":"0123456789ab_last_update","value_template":"{{ value_json.last_update }}","~":"ecoflow-stream/0123456789ab"}
```

- [ ] **Step 3: Write the failing tests**

Shared in `topics_test.go`:

```go
// testConfig is the default prefixes with the fake device ID of the design's examples.
var testConfig = Config{
	DiscoveryPrefix: DefaultDiscoveryPrefix,
	TopicPrefix:     DefaultTopicPrefix,
	DeviceID:        "0123456789ab",
	ObjectIDPrefix:  DefaultObjectIDPrefix,
}

// t0 is the moment every test snapshot is read at.
var t0 = time.Date(2026, 12, 8, 21, 4, 5, 0, time.UTC)

func TestTopics(t *testing.T) {
	c := Config{DiscoveryPrefix: "ha", TopicPrefix: "home/ecoflow", DeviceID: "0123456789ab", ObjectIDPrefix: "stream"}
	for _, tc := range []struct{ got, want string }{
		{c.BaseTopic(), "home/ecoflow/0123456789ab"},
		{c.StateTopic(), "home/ecoflow/0123456789ab/state"},
		{c.AvailabilityTopic(), "home/ecoflow/0123456789ab/availability"},
		{c.DeviceAvailabilityTopic(), "home/ecoflow/0123456789ab/device"},
		{c.DiscoveryTopic(Sensor, "battery_power"), "ha/sensor/0123456789ab_battery_power/config"},
	} {
		if tc.got != tc.want {
			t.Errorf("topic %q, want %q", tc.got, tc.want)
		}
	}
}
```

Also in `topics_test.go`: `TestDiscoveryUsesConfiguredPrefixes` — `c.BuildDiscovery("")` with the config above: the first message's topic is `ha/sensor/0123456789ab_battery_soc/config` and its payload has `"~":"home/ecoflow/0123456789ab"`, `"object_id":"stream_battery_soc"`, `"default_entity_id":"sensor.stream_battery_soc"`. `TestAvailabilityMessages` — `testConfig.Availability(true)` is `{ecoflow-stream/0123456789ab/availability, "online"}`, `Availability(false)` `"offline"`; `DeviceAvailability(true/false)` on `ecoflow-stream/0123456789ab/device`.

`entities_test.go`:

```go
// enabledKeys are the 14 entities enabled by default, in table order.
var enabledKeys = []string{
	"battery_soc", "battery_power", "grid_port_power", "ac_output_power", "inverter_power", "on_grid",
	"grid_port_import_energy", "grid_port_export_energy", "battery_charge_energy",
	"battery_discharge_energy", "solar_energy", "ac_output_energy", "device_connected", "last_update",
}

func TestEntityTable(t *testing.T) {
	es := Entities()
	if len(es) != 38 {
		t.Fatalf("entities = %d, want 38", len(es))
	}
	var enabled []string
	keys := map[string]bool{}
	fed := map[string]int{}
	var r telemetry.Reading
	for _, e := range es {
		if keys[e.Key] {
			t.Errorf("duplicate key %q", e.Key)
		}
		keys[e.Key] = true
		if e.Enabled {
			enabled = append(enabled, e.Key)
		}
		if e.Bridge() {
			continue
		}
		for _, name := range telemetry.SourcesOf(&r, e.field(&r)) {
			fed[name]++
		}
	}
	if !slices.Equal(enabled, enabledKeys) {
		t.Errorf("enabled = %v, want %v", enabled, enabledKeys)
	}
	for _, name := range telemetry.Sources() {
		want := 1
		if name == "manufacturer" {
			want = 0
		}
		if fed[name] != want {
			t.Errorf("register %s feeds %d rows, want %d", name, fed[name], want)
		}
	}
}
```

Also `TestEnergyCounters` — for the six energy keys, the row is `Sensor`, `energy`, `total_increasing`, `kWh`, precision 2, and the built payload has no `last_reset` or `last_reset_value_template` key. `TestEntityRowsMatchDesign` — for the 38 rows, `Component`, `Name`, `DeviceClass`, `StateClass`, `Unit`, `Category`, `Precision` (-1 for a dash) and `Enabled` equal the spec's two entity tables, written as a table literal in the test (the spec's tables, column for column).

`discovery_test.go`:

```go
func TestDiscoveryGolden(t *testing.T) {
	msgs, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	byTopic := map[string][]byte{}
	for _, m := range msgs {
		byTopic[m.Topic] = m.Payload
	}
	for key, component := range map[string]string{
		"battery_power": Sensor, "pack1_soh": Sensor, "on_grid": BinarySensor,
		"grid_port_import_energy": Sensor, "device_connected": BinarySensor, "last_update": Sensor,
	} {
		t.Run(key, func(t *testing.T) {
			golden, err := os.ReadFile(filepath.Join("testdata", "discovery", key+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			if err := json.Compact(&want, golden); err != nil {
				t.Fatal(err)
			}
			got := byTopic[testConfig.DiscoveryTopic(component, key)]
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("payload\n got %s\nwant %s", got, want.Bytes())
			}
		})
	}
}
```

Also: `TestDiscoveryTopicsInTableOrder` — 38 messages, the i-th topic is `testConfig.DiscoveryTopic(es[i].Component, es[i].Key)`. `TestDiscoveryOmitsSwVersionWithoutFirmware` — `BuildDiscovery("")`: no payload's `device` has `sw_version`, and every device block is otherwise identical. `TestDiscoveryAvailabilityByRow` — every non-bridge payload has `availability_mode: all` and the two full availability topics and no `availability_topic`; the two bridge payloads have `availability_topic: ~/availability` and no `availability` list. `TestBinarySensorsNullSafe` — every `binary_sensor` payload has the `{% if … is none %}None…` template for its key and `payload_on: ON`, `payload_off: OFF`.

`state_test.go`:

```go
// fullState is the state document of the synthetic installation read at t0
// and built at t0+2s.
const fullState = `{"ac_output_energy":0,"ac_output_power":312.5,"backup_reserve":10,"battery_charge_energy":98.7,"battery_discharge_energy":91.2,"battery_full_capacity":5024,"battery_power":0,"battery_soc":57,"breaker_capacity":32,"cell_temperature_max":23,"cell_temperature_min":21.5,"cell_voltage_max":3312,"cell_voltage_min":3305,"device_connected":true,"device_count":1,"device_error_codes":"none","device_error_count":0,"device_time":"1970-01-01T00:00:00Z","firmware_version":"1.1.7.28","grid_port_export_energy":0,"grid_port_import_energy":123.4,"grid_port_power":312.5,"inverter_frequency":50.01,"inverter_power":0,"last_update":"2026-12-08T21:04:05Z","led_brightness":0,"master_flag":1,"on_grid":true,"online_device_count":1,"online_pack_count":1,"pack1_soc":57,"pack1_soh":100,"phase_type":2,"soc_lower_limit":5,"soc_upper_limit":100,"solar_energy":0,"system_fault_codes":"none","system_fault_count":0}`

func TestStateFull(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, nil)
	msg, err := testConfig.BuildState(snap, t0.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Topic != "ecoflow-stream/0123456789ab/state" || string(msg.Payload) != fullState {
		t.Errorf("state %s\n%s\nwant\n%s", msg.Topic, msg.Payload, fullState)
	}
	again, _ := testConfig.BuildState(snap, t0.Add(2*time.Second))
	if !bytes.Equal(again.Payload, msg.Payload) {
		t.Error("two builds of one snapshot differ")
	}
}

func TestStateNeverRead(t *testing.T) {
	msg, err := testConfig.BuildState(telemetrytest.NeverRead(t), t0)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(msg.Payload, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc) != 38 {
		t.Errorf("keys = %d, want 38", len(doc))
	}
	for k, v := range doc {
		if k == "device_connected" {
			if v != false {
				t.Errorf("device_connected = %v, want false", v)
			}
			continue
		}
		if v != nil {
			t.Errorf("%s = %v, want null", k, v)
		}
	}
}
```

Also:

- `TestStateStaleSlowTier` — `snap := telemetrytest.Snapshot(t, t0, nil)`; `now := t0.Add(4 * time.Minute)`; set `ReadAt = now` on every row whose `Tier != stream.TierSlow` and the fast tier's `LastComplete = now`. In the built document, for each non-bridge entity: the value is `null` exactly when one of `snap.SourceRows(e.field(&snap.Reading))` is in `stream.TierSlow`, otherwise non-null; explicitly `battery_soc` is `57`, `grid_port_import_energy` and `device_time` are `null`, `last_update` is `now` in RFC 3339.
- `TestStateNonFiniteAndSign` — overrides `battery_power` `Float: math.NaN()`, `grid_power` `Float: -6`, `system_consumption_power` `Float: 140.15`: payload contains `"battery_power":null`, `"grid_port_power":-6`, `"ac_output_power":140.15`, and never `"battery_power":0`.
- `TestStateCodes` — overrides `system_fault_count` `Int: 2`, `system_fault_code_3` `Int: 12`, `system_fault_code_7` `Int: 99`: `"system_fault_codes":"12, 99"`; on `NeverRead`, `system_fault_codes` is `null`.
- `TestDeviceAvailable` — on `telemetrytest.Snapshot(t, t0, nil)`: at `t0+15s` true; at `t0+16s` false; with `IdentityRead = false` at `t0` false; `NeverRead` false.
- `TestNoSerialInPayloads` — `snap := telemetrytest.Snapshot(t, t0, nil)`; `c := testConfig; c.DeviceID = snap.DeviceID`; `snap.DeviceID == "102c5e939dae"`; no topic or payload of `c.BuildDiscovery(Firmware(snap))`, `c.BuildState(snap, t0)`, `c.Availability`, `c.DeviceAvailability` contains `SYNTH0000001` or `ES22X`.
- `TestFirmware` — `"1.1.7.28"` on the synthetic snapshot, `""` on `NeverRead`.

- [ ] **Step 4: Run** `go test ./internal/homeassistant/` — expected: FAIL to build (no non-test Go files).

- [ ] **Step 5: Implement**
  - `doc.go`: package doc as the spec's Go API sketch gives it, plus: the device ID is the only identifier; nothing here sees the serial.
  - `topics.go`: constants, `Config` and its topic methods, `Message`.
  - `entities.go`: `Entity` as fixed; unexported fields `field func(*telemetry.Reading) any` (a pointer into the reading, as `telemetry.SourcesOf` takes it), `count func(*telemetry.Reading) **int64` (only on the two code rows: `Faults.SystemFaultCount`, `Faults.DeviceErrorCount`), `bridge func(*telemetry.Snapshot, time.Time) any` (only on `device_connected` and `last_update`). `Bridge()` reports `bridge != nil`. The table is the spec's two entity tables, in their order (enabled 14, then disabled 24), every column copied exactly; Source column → `field`, e.g. `func(r *telemetry.Reading) any { return &r.Battery.SOC }`; a dash in Prec → `-1`. Small constructors (`sensor`, `binary`, `codes`, `bridge`) keep each row to one line. `Entities()` returns `slices.Clone`. The doc block says keys are permanent once published.
  - `discovery.go`: `BuildDiscovery` marshals one `map[string]any` per row with: `~` (base), `name`, `unique_id` (`<id>_<key>`), `object_id` (`<ObjectIDPrefix>_<key>`), `default_entity_id` (`<component>.<object_id>`), `state_topic` `~/state`, `value_template` (sensor: `{{ value_json.<key> }}`; binary sensor: the null-safe form plus `payload_on`/`payload_off`), availability (reading rows: `availability` with both full topics, each entry `topic`, `payload_available`, `payload_not_available`, and `availability_mode: all`; bridge rows: `availability_topic: ~/availability`, `payload_available`, `payload_not_available`), the non-empty class keys (`device_class`, `state_class`, `unit_of_measurement`, `entity_category`), `suggested_display_precision` when `Precision >= 0`, `enabled_by_default: false` when not enabled, and the shared `device` block (`identifiers: [<id>]`, `manufacturer`, `model`, `name`, `sw_version` only when `firmware != ""`). Doc block: why both id keys, why full topics in the list.
  - `state.go`: `BuildState` puts every row's value in a `map[string]any` and marshals it. A row's value at `now`: a bridge row calls `bridge` (`device_connected`: `snap.Link.State == telemetry.LinkConnected`; `last_update`: the fast tier's `LastComplete` in RFC 3339 UTC, or nil when zero, never nulled for staleness); otherwise nil if any of `snap.SourceRows(field)` — and of the count's source rows for a code row — is `snap.Stale` at `now`; then by the field's type: `**int64` → the integer; `**float64` → `json.Number(strconv.FormatFloat(v, 'f', -1, 32))`; `**bool` → the bool; `**string` → the string; `**time.Time` → `v.UTC().Format(time.RFC3339)`; `*[]int64` with its count → nil when the count is nil and the list empty, `"none"` when the list is empty, else the codes joined with `, `; a nil pointer → nil. `DeviceAvailable` is `snap.Ready(now)`'s first result. `Availability`/`DeviceAvailability` return `Online`/`Offline` payloads. `Firmware` dereferences `Reading.Identity.FirmwareVersion` or returns `""`.

- [ ] **Step 6: Run** `go test -race ./internal/homeassistant/` — expected: PASS.

- [ ] **Step 7: Docs**
  - Create `docs/specs/07-mqtt-home-assistant.md`, house style of `05-serve.md` (present tense, what exists, no design history), title `# 07 — MQTT and Home Assistant`. This task writes: an intro (read-only, publishes and subscribes to nothing else; the device ID from `04-telemetry.md`); `## Topics` (the spec's topic table; QoS 1, retained); `## Entities` (the two tables, the manufacturer and `master_flag` placements, the class choices list, and a **Grid port and Energy dashboard** paragraph: the grid port counters measure the unit's own AC connection to the house circuit, not the house meter, and belong in the Energy dashboard as grid consumption and return only if nothing else in the house draws from or feeds the grid; `grid_port_power`'s sign is unconfirmed, as `04-telemetry.md` records); `## Discovery payloads` (the key rules, availability by row, device block, value templates, the battery power and device-connected examples in sorted key order); `## State document` (the value table, the example, slow-tier nulls); `## Availability payloads` (the payload table; when they are published comes in Task 4's section — write the table's "When" column now, as the spec gives it).
  - `04-telemetry.md`: the `### Device ID` subsection links `07-mqtt-home-assistant.md`.
  - `REQUIREMENTS.md`: add `| \`HA\` | Home Assistant payloads: entities, topics, discovery, state and availability |` to the prefix table after `DP`, and a `## HA — Home Assistant payloads` section after `## DP` holding REQ-HA-01 to REQ-HA-10 exactly as the spec's "HA — Home Assistant payloads" list words them, each with its `→` pointer (`entities.go`, `topics.go`, `discovery.go`, `state.go`, `doc.go` under `internal/homeassistant/`).

- [ ] **Step 8: Verify** — per-task verification, plus purity: `go list -f '{{join .Imports " "}}' ./internal/homeassistant` prints only standard-library packages, `…/internal/stream` and `…/internal/telemetry`; `grep -nE '"(os|net|net/http|io)"|time\.Now|go func' internal/homeassistant/*.go | grep -v _test.go` prints nothing.

- [ ] **Step 9: Commit**

```sh
git add internal/homeassistant internal/telemetry/telemetrytest docs/specs/07-mqtt-home-assistant.md docs/specs/04-telemetry.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(homeassistant): build discovery, state and availability payloads

A pure package: the 38-entity table, per-entity discovery configs keyed
by the device ID, one sorted state document that publishes null for a
value never read, not finite or stale, and the bridge and device
availability payloads.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 4: `internal/publisher` — the seam, the service and the loop

**Files:**
- Create: `internal/publisher/doc.go`, `publisher.go`, `service.go`
- Create (package `publisher_test`): `publisher_test.go`, `service_test.go`
- Docs: `docs/specs/07-mqtt-home-assistant.md` — add `## Publishing`; `docs/specs/REQUIREMENTS.md` — the `MQ` prefix row and REQ-MQ-06 to REQ-MQ-13.

**Interfaces:**
- Consumes: Task 3's `homeassistant.Config`, `Message`, `BuildDiscovery`, `BuildState`, `Availability`, `DeviceAvailability`, `DeviceAvailable`, `Firmware`; `telemetrytest.Snapshot`, `NeverRead`, `Serial` (tests).
- Produces: everything under `internal/publisher` in "Interfaces fixed by this plan".

Behaviour fixed here (the spec's Publishing section plus rulings 4–7):

- One-slot channel semaphore (`sem chan struct{}`, cap 1) acquired with `select` on the caller's context by `Republish`, `Tick` and `Offline`; it guards the remembered state: whether discovery was published and with which firmware, whether bridge `online` succeeded, the last published device availability, the last published state bytes, the consecutive-failure count and whether the changed-ID error was logged. `Status` fields live under a separate `sync.Mutex`.
- Every publish is retained, through `context.WithTimeout(ctx, PublishTimeout)`. On error: if the caller's `ctx.Err() != nil`, nothing is counted or logged; otherwise `Failures++`, `LastError` (the error text), `LastErrorAt`, and `mqtt publish failed` at Warn only for the first failure since the last success. On success: `LastPublish = time.Now()`, and after failures `mqtt publish recovered` at Info with `failures` (the consecutive count), which then resets.
- `Republish`: acquire; `ctx.Err()` checked before every message; every discovery config (firmware from `homeassistant.Firmware`), then bridge `online`, then device availability, then the state document, each published regardless of what was remembered; a failed step is logged and the rest continue; what succeeded is remembered.
- `Tick`: returns at once if `Connected` reports false (nothing counted); else acquire; discovery again if never fully published or the firmware differs from the remembered one; bridge `online` if the last attempt failed or none was made; device availability if unknown or changed; state if its bytes differ from the last published.
- Both check the ID: a snapshot `DeviceID` that is non-empty and differs from `Config.DeviceID` logs `device id changed; restart to rediscover` at Error once, and publishing continues under the configured ID.
- `Offline`: acquire (or return `ctx.Err()`), publish device `offline` then bridge `offline`, forget the remembered availability, and return the joined publish errors.
- `Run`: a `time.NewTicker(interval)` calling `Tick(ctx, time.Now())` until `ctx` ends.
- `AwaitDeviceID`: check at once, then on each tick of `interval`: a non-empty `DeviceID` is returned; `IdentityRead` with an empty ID returns `ErrNoSerial`; an ended context returns `ctx.Err()`.

- [ ] **Step 1: Write the failing tests**

`publisher_test.go`:

- `TestRecordingKeepsOrderAndCopies` — publish `a`/`1`, `b`/`2` (retain false), `a`/`3`; `Records()` topics `[a b a]` with retain flags `[true false true]`; mutating the byte slice passed in after `Publish` does not change the record; `Last("a")` payload `3`; `Last("z")` reports false.
- `TestDiscardLogsAtDebug` — `Discard{Log: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}.Publish(ctx, "t/state", []byte(`{"x":1}`), true)` returns nil; the one record has `msg` `mqtt discard`, `level` `DEBUG`, `topic` `t/state`, `retained` true, `payload` `{"x":1}`. `Discard{}` (nil Log) returns nil.

`service_test.go` — helpers, every test body inside `synctest.Test`:

```go
// source is a snapshot source a test can change.
type source struct{ p atomic.Pointer[telemetry.Snapshot] }

func (s *source) Snapshot() *telemetry.Snapshot { return s.p.Load() }

// flaky records through a Recording, failing the next fails[topic]
// publishes to topic with errBroker.
type flaky struct {
	*publisher.Recording
	mu    sync.Mutex
	fails map[string]int
}

var errBroker = errors.New("broker said no")

func (f *flaky) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	f.mu.Lock()
	n := f.fails[topic]
	if n > 0 {
		f.fails[topic] = n - 1
	}
	f.mu.Unlock()
	if n > 0 {
		return errBroker
	}
	return f.Recording.Publish(ctx, topic, payload, retain)
}

// harness is one service under test with its source, publisher and log.
type harness struct {
	svc  *publisher.Service
	src  *source
	pub  *flaky
	logs *bytes.Buffer
	cfg  homeassistant.Config
}

// newHarness builds a broker-mode service on a ready synthetic snapshot
// taken now, connected unless connected says otherwise.
func newHarness(t *testing.T, connected func() bool) *harness
```

`newHarness` uses `cfg := homeassistant.Config{DiscoveryPrefix: "homeassistant", TopicPrefix: "ecoflow-stream", DeviceID: telemetry.DeviceID(telemetrytest.Serial), ObjectIDPrefix: "ecoflow_stream"}`, a JSON debug logger into `logs`, `Mode: publisher.ModeBroker`. A helper `topicsOf(recs []publisher.Record) []string` and `count(logs, msg string) int` (JSON lines with that `msg`).

Tests (expected values exact):

- `TestRepublishOrder` — `Republish`: 41 records; records 0–37 are the discovery topics in `homeassistant.Entities()` order; 38 is `…/availability` `online`; 39 `…/device` `online`; 40 `…/state`; all retained.
- `TestRepublishStopsWhenContextEnds` — a pre-cancelled context publishes nothing; a publisher that records each publish and cancels the pass's context right after recording its 3rd leaves exactly 3 records and no `online` on either availability topic.
- `TestRepublishContinuesPastFailure` — `fails[discovery topic of battery_power] = 1`: 40 records, all but that topic; `count(logs, "mqtt publish failed") == 1`; `Status().Failures == 1`, `LastError == "broker said no"`.
- `TestTickPublishesStateOnlyOnChange` — after `Republish`, three `Tick(ctx, now)` add no record; replace the snapshot with `telemetrytest.Snapshot(t, now, {"system_soc": {Int: 80}})`; `Tick` adds exactly one record, on `…/state`, containing `"battery_soc":80`.
- `TestTickDeviceAvailabilityTransitions` — after `Republish` (device `online`), `time.Sleep(16 * time.Second)`, `Tick` → device `offline`; two more ticks add no device record; a fresh snapshot at `time.Now()` → `Tick` → device `online`. Device-topic payloads in order: `online`, `offline`, `online`.
- `TestTickSkipsWhileDisconnected` — `connected` false: `Tick` ×3 publishes nothing and `Status().Failures == 0`, `Status().Connected == false`; set it true: `Tick` publishes the 38 discovery configs, bridge `online`, device, state (41 records).
- `TestTickRetriesFailedPublishAndCountsOnce` — `fails[state topic] = 1`: `Republish` leaves no state record, `Failures == 1`; `Tick` publishes the state; `count(logs, "mqtt publish failed") == 1`, `count(logs, "mqtt publish recovered") == 1` with `failures` 1; `Failures` stays 1; `LastPublish` is `time.Now()`.
- `TestFailureLoggedByTransition` — `fails[state topic] = 3`, `Republish` then two `Tick`s fail, the third succeeds: one `mqtt publish failed`, one `mqtt publish recovered` with `failures` 3, `Status().Failures == 3`.
- `TestTickRetriesBridgeOnline` — `fails[availability topic] = 1`: after `Republish` no bridge record; `Tick` publishes bridge `online`; a second `Tick` does not.
- `TestCancelledPublishNotCounted` — a publisher that records every publish except those to the state topic, which block until their context ends; `ctx, cancel := context.WithCancel`; `go Republish(ctx)`; `synctest.Wait()`; `cancel()`; `synctest.Wait()`: `Failures == 0`, no `mqtt publish failed`. A second pass with its context left open hits `PublishTimeout` on the state topic after 5 s of bubble time: `Failures == 1`, one `mqtt publish failed`.
- `TestTickRepublishesDiscoveryOnFirmwareChange` — after `Republish`, `Tick` with the same snapshot publishes no discovery; a snapshot with `firmware_version` `{Int: 0x01010723}` → `Tick` publishes 38 discovery configs (each with `"sw_version":"1.1.7.35"`) then the state; the next `Tick` publishes nothing.
- `TestChangedDeviceIDIgnored` — snapshot `DeviceID` replaced with `telemetry.DeviceID("ES22SYNTH0000002")`: two `Tick`s log `device id changed; restart to rediscover` once at `ERROR`, and every record's topic still holds the configured ID.
- `TestOfflineOrder` — `Offline` returns nil; the last two records are `…/device` `offline` then `…/availability` `offline`, both retained.
- `TestOfflineGivesUpWhileAPassHoldsTheSemaphore` — a publisher that ignores its context and blocks every publish until a `release` channel is closed; `go Republish(context.Background())`; `synctest.Wait()`; `ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)`; `Offline(ctx)` returns `context.DeadlineExceeded` after exactly 5 s of bubble time and nothing is recorded; close `release`, `synctest.Wait()`.
- `TestOfflineAfterCancelledPass` — a publisher that holds a bridge `online` publish until its context ends and records everything else; `go Republish(hookCtx)`; `synctest.Wait()`; `cancelHook()`; `Offline(ctx5s)` returns nil; the last two records are the two `offline` messages and no `online` was recorded on either availability topic.
- `TestStatusDoesNotWaitForPublish` — while `Republish` is blocked inside a publish (blocking publisher), `Status()` returns at once with `Mode "broker"`, `DeviceID "102c5e939dae"`.
- `TestStatus` — mock mode (`Connected` nil): `Status()` has `Mode "mock"`, `Connected true`, `DeviceID`; after a failed then successful publish, `Failures`, `LastError`, `LastErrorAt`, `LastPublish` as set.
- `TestRunTicksAtInterval` — `go Run(ctx, 5*time.Second)` after `Republish`; change the snapshot; `time.Sleep(5*time.Second)`; `synctest.Wait()`: one new state record; `cancel()`; `synctest.Wait()`; `Run` has returned.
- `TestAwaitDeviceID` — source on `NeverRead`: `go AwaitDeviceID(ctx, src, 5*time.Second)`; after `time.Sleep(15*time.Second)` it has not returned; set `telemetrytest.Snapshot`; after the next interval it returns `"102c5e939dae"`, nil.
- `TestAwaitDeviceIDNoSerial` — a snapshot with `IdentityRead` true and `DeviceID` `""` returns `"", publisher.ErrNoSerial` at once.
- `TestAwaitDeviceIDContextEnds` — on `NeverRead`, cancelling returns `context.Canceled`.
- `TestNoSerialInPayloadsOrLogs` — a mock-mode service publishing into `publisher.Discard{Log: debug logger}`: after `Republish`, `Tick`, `Offline`, neither the log text nor `fmt.Sprint(svc.Status())` contains `SYNTH0000001` or `ES22X`.

- [ ] **Step 2: Run** `go test ./internal/publisher/` — expected: FAIL to build.

- [ ] **Step 3: Implement** `doc.go` (package doc as the spec's sketch, plus: the service never imports a transport; mock and tests use `Discard` and `Recording`), `publisher.go` (`Publisher`, `SnapshotSource`, `Discard` — one Debug record per message, payload as a string — `Record`, `Recording` with a mutex and payload copies), `service.go` (everything else), following the behaviour list above. Doc blocks name the ordering guarantees (discovery before state, `ctx` checked before each step) and why the semaphore is a channel.

- [ ] **Step 4: Run** `go test -race ./internal/publisher/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `07-mqtt-home-assistant.md`: add `## Publishing` — the republish pass and its order, the tick, the loop at `POLL_FAST_INTERVAL`, change-only publishing, device availability on transitions, firmware-triggered rediscovery, the bridge `online` retry, the 5 s publish timeout, failure counting and transition logging, `Offline`, waiting for the device ID and a changed ID, serialisation by the semaphore, and the `Status` fields.
  - `REQUIREMENTS.md`: add `| \`MQ\` | MQTT: the broker client, the publisher service, the publish loop and its status |` to the prefix table between `DP` and `HA`; add `## MQ — MQTT` between `## DP` and `## HA` with REQ-MQ-06 to REQ-MQ-13 exactly as the spec's "MQ — MQTT" list words them, with their pointers (`internal/publisher/publisher.go` for MQ-06, `internal/publisher/service.go` for the rest).

- [ ] **Step 6: Verify** — per-task verification; `go list -f '{{join .Imports " "}}' ./internal/publisher` names no `internal/mqtt`, `internal/server` or `internal/poller`.

- [ ] **Step 7: Commit**

```sh
git add internal/publisher docs/specs/07-mqtt-home-assistant.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(publisher): publish discovery, availability and state

A Service on a one-method Publisher seam: a republish pass for every
connect, a change-only tick each fast interval, device availability on
transitions and an offline pair on stop, serialised by a semaphore that
gives up with the caller's context. Discard and Recording publishers
serve mock mode and tests.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 5: `internal/mqtt` — the autopaho broker client and the new dependency

**Files:**
- Modify: `go.mod`, `go.sum`
- Create: `internal/mqtt/doc.go`, `internal/mqtt/client.go`
- Create (package `mqtt`, internal): `internal/mqtt/client_test.go`, `internal/mqtt/hooks_test.go`, `internal/mqtt/shutdown_test.go`
- Docs: `docs/specs/07-mqtt-home-assistant.md` — add `## Broker client`; `docs/specs/00-overview.md` — the dependency count in the project-skeleton bullet; `docs/specs/REQUIREMENTS.md` — REQ-MQ-01 to REQ-MQ-05, amend REQ-SC-01.

**Interfaces:**
- Consumes: `github.com/eclipse/paho.golang` v0.24.0: `autopaho.ClientConfig` (`ServerUrls`, `KeepAlive`, `CleanStartOnInitialConnection`, `SessionExpiryInterval`, `ConnectUsername`, `ConnectPassword`, `WillMessage`, `WillProperties`, `OnConnectionUp func(*autopaho.ConnectionManager, *paho.Connack)`, `OnConnectionDown func() bool`, `OnConnectError func(error)`, embedded `paho.ClientConfig{ClientID, OnPublishReceived}`), `autopaho.NewConnection`, `(*ConnectionManager).Publish`, `.Disconnect`, `.TerminateConnectionForTest`; `paho.WillMessage{Topic, Payload, QoS, Retain}`, `paho.Publish`. Task 4's `publisher.NewService`, `Options`, `Recording`, `ModeBroker` and Task 3's `homeassistant.Config`, `telemetrytest.Snapshot` (shutdown test only).
- Produces: everything under `internal/mqtt` in "Interfaces fixed by this plan".

Client shape:

- `New(opts)`: `url.Parse(opts.BrokerURL)`; on failure `errors.New("mqtt: invalid broker URL")` (never wrapping or quoting); default port by scheme when `u.Port() == ""` (ruling 2); records the scrub targets (`u.Host`, `u.Hostname()`); creates the hook context (`context.WithCancel(context.Background())`); builds and stores `c.cfg autopaho.ClientConfig`: `ServerUrls: []*url.URL{u}`, `KeepAlive: 20`, `CleanStartOnInitialConnection: true`, `SessionExpiryInterval: 0`, `ConnectUsername`, `ConnectPassword: []byte(opts.Password)`, `WillMessage: &paho.WillMessage{Topic: opts.WillTopic, Payload: []byte("offline"), QoS: 1, Retain: true}`, no `WillProperties`, `ClientConfig: paho.ClientConfig{ClientID: opts.ClientID}` with no `OnPublishReceived`, and the three callbacks below. A nil `Log` discards.
- The manager is held in `cm atomic.Pointer[autopaho.ConnectionManager]`: `autopaho` can fire `OnConnectionUp` from its own goroutine before `NewConnection` returns, so a plain field would race with the hook's first `Publish`. `Connect` stores the manager `NewConnection` returns; `OnConnectionUp(cm, _)` stores `cm` when it is non-nil, before it starts the hook; `Publish`, `Disconnect` and tests `Load()` it.
- `OnConnectionUp`: set the connected flag (`atomic.Bool`), reset the connect-error outage, log `mqtt connected`, then the gated hook: under the mutex, if `onUp != nil` and not closing, `hooks.Add(1)` and start `onUp(hookCtx)` in a goroutine that calls `hooks.Done()`.
- `OnConnectionDown`: clear the flag, log `mqtt connection lost` at Warn, return true.
- `OnConnectError(err)`: under the mutex: the first error of an outage, and the first at least 5 minutes (`>=`) after the last Warn, log `mqtt connection attempt failed` at Warn with the scrubbed error; others at Debug.
- `Connect(ctx)`: `autopaho.NewConnection(context.WithoutCancel(ctx), c.cfg)`; errors scrubbed; stores the manager; never waits.
- `Publish`: `c.cm.Load() == nil` → `errors.New("mqtt: not connected")`; else `cm.Publish(ctx, &paho.Publish{QoS: 1, Topic, Payload, Retain})`, an error returned as `fmt.Errorf("mqtt: publish %s: %w", topic, c.scrub(err))`.
- `StopHooks(ctx)`: set closing under the mutex, cancel the hook context, wait for `hooks` in a goroutine, bounded by `ctx`. Idempotent.
- `Disconnect(ctx)`: `StopHooks(ctx)`, then `cm.Disconnect(ctx)` (nil manager → nil), error scrubbed.
- `scrub(err) error`: nil stays nil; otherwise an unexported error type, like `scrubbedError` in `internal/modbus/client.go`, whose `Unwrap()` returns `err` and whose text is `err.Error()` with these substitutions, in order: (1) if the chain holds a `*net.DNSError`, its `Error()` text becomes `lookup REDACTED: ` plus a fixed reason taken from `IsNotFound`/`IsTimeout`, as `dnsReason` in `internal/modbus` does (this drops the resolver's address); (2) if the chain holds a `*net.OpError` with a non-nil `Err`, its `Error()` text becomes `op.Op + ": " + <the cause, scrubbed by step 1>`, which drops `Source` and `Addr` (never call `Addr.String()`: `Addr` is nil on a DNS failure); (3) `c.hostPort`, then `c.host`, are replaced by `REDACTED`.

- [ ] **Step 1: Write the failing tests**

`client_test.go`:

```go
func TestClientConfig(t *testing.T) {
	c, err := New(Options{
		BrokerURL: "mqtt://broker.example:1883", Username: "esm", Password: "hunter2secret",
		ClientID: "esm_1", WillTopic: "ecoflow-stream/0123456789ab/availability",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.cfg
	if len(cfg.ServerUrls) != 1 || cfg.ServerUrls[0].String() != "mqtt://broker.example:1883" {
		t.Errorf("ServerUrls = %v", cfg.ServerUrls)
	}
	if cfg.KeepAlive != 20 || !cfg.CleanStartOnInitialConnection || cfg.SessionExpiryInterval != 0 {
		t.Errorf("KeepAlive %d, CleanStart %v, SessionExpiry %d; want 20, true, 0",
			cfg.KeepAlive, cfg.CleanStartOnInitialConnection, cfg.SessionExpiryInterval)
	}
	if cfg.ConnectUsername != "esm" || string(cfg.ConnectPassword) != "hunter2secret" || cfg.ClientID != "esm_1" {
		t.Errorf("credentials or client ID not passed through")
	}
	w := cfg.WillMessage
	if w == nil || w.Topic != "ecoflow-stream/0123456789ab/availability" || string(w.Payload) != "offline" || w.QoS != 1 || !w.Retain {
		t.Errorf("WillMessage = %+v, want retained QoS 1 offline on the bridge topic", w)
	}
	if cfg.WillProperties != nil {
		t.Errorf("WillProperties = %+v, want none (no Will delay)", cfg.WillProperties)
	}
	if len(cfg.OnPublishReceived) != 0 {
		t.Error("an inbound message handler is set; the client subscribes to nothing")
	}
}

func TestOnConnectionDownKeepsReconnecting(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.OnConnectionUp(nil, nil)
	if !c.Connected() {
		t.Fatal("Connected false after OnConnectionUp")
	}
	if !c.cfg.OnConnectionDown() {
		t.Error("OnConnectionDown returned false; autopaho would stop reconnecting")
	}
	if c.Connected() {
		t.Error("Connected true after OnConnectionDown")
	}
}

func TestScrubBrokerAddress(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	op := &net.OpError{Op: "dial", Net: "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 1883},
		Err:  errors.New("connect: connection refused")}
	err = c.scrub(fmt.Errorf("failed to connect to %s: %w", "mqtt://broker.example:1883", op))
	for _, leak := range []string{"broker.example", "192.0.2.9", "1883"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("scrubbed error %q contains %q", err, leak)
		}
	}
	var got *net.OpError
	if !errors.As(err, &got) {
		t.Error("scrubbed error lost the *net.OpError in its chain")
	}
}
```

Also:

- `TestScrubDNSFailure` — `c.scrub` of `fmt.Errorf("failed to connect to %s: %w", "mqtt://broker.example:1883", &net.OpError{Op: "dial", Net: "tcp", Addr: nil, Err: &net.DNSError{Err: "no such host", Name: "broker.example", Server: "192.0.2.53:53", IsNotFound: true}})` does not panic; the text contains neither `broker.example` nor `192.0.2.53`; `errors.As` still finds the `*net.DNSError`.
- `TestScrubDropsLocalAddress` — `c.scrub` of an `*net.OpError{Op: "write", Net: "tcp", Source: &net.TCPAddr{IP: net.ParseIP("192.0.2.5"), Port: 50000}, Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 1883}, Err: errors.New("broken pipe")}`: the text contains none of `192.0.2.5`, `50000`, `192.0.2.9`.
- `TestNewAddsDefaultPort` — table: `mqtt://broker.example` → `broker.example:1883`; `tcp` 1883; `mqtts`, `ssl`, `tls` 8883; `ws` 80; `wss` 443; `mqtt://broker.example:1884` keeps 1884 (checks `c.cfg.ServerUrls[0].Host`).
- `TestNewRejectsBadURL` — `New(Options{BrokerURL: "mqtt://user:hunter2secret@[::1"})` errors with exactly `mqtt: invalid broker URL`.
- `TestPublishBeforeConnect` — `Publish` on a client from `New` returns `mqtt: not connected`.
- `TestConnectErrorLoggedByTransition` (`synctest.Test`) — a JSON debug logger; `c.cfg.OnConnectError(err)` ×3 → one `mqtt connection attempt failed` at `WARN`, two at `DEBUG`, none containing `broker.example`; `time.Sleep(5 * time.Minute)`; one more → `WARN`; `c.cfg.OnConnectionUp(nil, nil)` logs `mqtt connected` at `INFO`; `c.cfg.OnConnectionDown()` logs `mqtt connection lost` at `WARN`; the next `OnConnectError` → `WARN` (a new outage).

`hooks_test.go` (each in `synctest.Test`; `up := func() { c.cfg.OnConnectionUp(nil, nil) }`):

- `TestHookRunsOnEveryConnectionUp` — a hook counting calls; `up()` twice; `synctest.Wait()`; count 2.
- `TestStopHooksCancelsAndDrains` — a hook that blocks on `<-ctx.Done()` then records it saw cancellation; `up()`; `synctest.Wait()`; `StopHooks(t.Context())` returns only after the hook returned, and the hook saw `ctx.Err() != nil`.
- `TestStopHooksBoundedByContext` — a hook that ignores its context and blocks on a channel; `StopHooks(ctx5s)` returns after exactly 5 s of bubble time; release the hook.
- `TestHooksRefusedAfterStopHooks` — `StopHooks`; `up()`; `synctest.Wait()`; the hook never ran; a second `StopHooks` returns at once.
- `TestDisconnectWithoutConnectStopsHooks` — `Disconnect(ctx)` on a client never connected returns nil and refuses later hooks.

`shutdown_test.go`:

```go
// gate is a publisher that records what it completes and holds an "online"
// publish to hold until release is closed or the publish's context ends, as
// a broker that stops acknowledging would; "offline" passes straight
// through.
type gate struct {
	rec     *publisher.Recording
	hold    string
	release chan struct{}
}

func (g *gate) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	if topic == g.hold && string(payload) == homeassistant.Online {
		select {
		case <-g.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return g.rec.Publish(ctx, topic, payload, retain)
}

// fixed serves one snapshot.
type fixed struct{ snap *telemetry.Snapshot }

func (f fixed) Snapshot() *telemetry.Snapshot { return f.snap }

func TestShutdownNeverLeavesOnline(t *testing.T) {
	for _, when := range []string{"before StopHooks", "during StopHooks", "after StopHooks"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				snap := telemetrytest.Snapshot(t, time.Now(), nil)
				ha := homeassistant.Config{DiscoveryPrefix: "homeassistant", TopicPrefix: "ecoflow-stream",
					DeviceID: snap.DeviceID, ObjectIDPrefix: "ecoflow_stream"}
				g := &gate{rec: publisher.NewRecording(), hold: ha.AvailabilityTopic(), release: make(chan struct{})}
				svc := publisher.NewService(publisher.Options{Publisher: g, Config: ha, Source: fixed{snap},
					Mode: publisher.ModeBroker, Connected: func() bool { return true }})
				c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm",
					WillTopic: ha.AvailabilityTopic(), OnConnectionUp: svc.Republish})
				if err != nil {
					t.Fatal(err)
				}
				up := func() { c.cfg.OnConnectionUp(nil, nil) }
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				switch when {
				case "before StopHooks":
					up()
					synctest.Wait()
					c.StopHooks(ctx)
				case "during StopHooks":
					up()
					synctest.Wait()
					go func() {
						for range 20 {
							up()
						}
					}()
					c.StopHooks(ctx)
					synctest.Wait()
				case "after StopHooks":
					c.StopHooks(ctx)
					up()
					synctest.Wait()
				}
				if err := svc.Offline(ctx); err != nil {
					t.Fatalf("Offline: %v", err)
				}
				close(g.release)
				synctest.Wait()
				for _, topic := range []string{ha.AvailabilityTopic(), ha.DeviceAvailabilityTopic()} {
					if last, ok := g.rec.Last(topic); !ok || string(last.Payload) != homeassistant.Offline {
						t.Errorf("last retained on %s = %q (%v), want offline", topic, last.Payload, ok)
					}
				}
			})
		})
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/mqtt/` — expected: FAIL to build (no package; `autopaho` not in `go.mod`).

- [ ] **Step 3: Add the dependency (owner prompt; run by the controller, not the implementer).** Before dispatching this task the controller runs, from the repo root in the main session where the owner sees the prompt:

```sh
go get github.com/eclipse/paho.golang@v0.24.0
```

This prompts the owner for approval by design (`.claude/settings.json`). The implementer finds the requirement already in `go.mod` (uncommitted) and includes `go.mod` and `go.sum` in this task's commit after `go mod tidy`; if it is missing, the implementer stops and reports BLOCKED. Do not work around the prompt: no hand-edited `go.mod` or `go.sum`, no `GOFLAGS`, no other command that fetches the module. Reason for the dependency (recorded in REQ-SC-01): MQTT 5 with automatic reconnect for the Home Assistant bridge; the standard library has no MQTT client.

- [ ] **Step 4: Implement** `internal/mqtt/doc.go` (package doc as the spec's sketch, plus: publish-only, knows nothing of Home Assistant, why the manager outlives `serve`'s context) and `client.go` as the client shape above, with doc blocks on every type and function (`Connect`'s doc explains `context.WithoutCancel`: cancelling the manager's context sends a normal DISCONNECT, which discards the Will, before teardown could publish `offline`). Then `go mod tidy`; `go.mod`'s direct requirements are exactly `github.com/eclipse/paho.golang v0.24.0`, `github.com/joho/godotenv`, `github.com/spf13/cobra`.

- [ ] **Step 5: Run** `go test -race ./internal/mqtt/` — expected: PASS.

- [ ] **Step 6: Docs**
  - `07-mqtt-home-assistant.md`: add `## Broker client` — MQTT 5 through `autopaho`, keepalive 20 s, clean start, session expiry 0, the Will (`offline`, QoS 1, retained, bridge topic, no delay, so a blip shows the entities unavailable until the reconnect's pass), the manager running under `context.WithoutCancel` and ended only by `Disconnect`, no wait for the broker, reconnecting forever, the gated hooks and `StopHooks`, no subscription, the default ports, scrubbing, and the three log messages.
  - `00-overview.md`: the project-skeleton bullet says three dependencies (`cobra`, `godotenv`, `paho.golang` for MQTT).
  - `REQUIREMENTS.md`: replace REQ-SC-01 with the spec's amended text; add REQ-MQ-01 to REQ-MQ-05 at the top of `## MQ`, exactly as the spec words them, each `→ \`internal/mqtt/client.go\``.

- [ ] **Step 7: Verify** — per-task verification; `go list -f '{{join .Imports " "}}' ./internal/mqtt` names only stdlib, `…/paho.golang/autopaho` and `…/paho.golang/paho`; `grep -n paho go.mod` shows one direct require line.

- [ ] **Step 8: Commit**

```sh
git add go.mod go.sum internal/mqtt docs/specs/07-mqtt-home-assistant.md docs/specs/00-overview.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(mqtt): add the autopaho broker client

A publish-only MQTT 5 client with a retained offline Last Will and no
Will delay, a manager that outlives the caller's context so a signal
cannot discard the Will before offline is published, gated
connection-up hooks, and errors scrubbed of the broker's address.
Adds github.com/eclipse/paho.golang: the standard library has no MQTT
client.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 6: `serve` wiring — start-up, teardown, the hook and mock publishing

**Files:**
- Create: `internal/cmd/mqtt.go`, `internal/cmd/mqtt_internal_test.go` (package `cmd`)
- Modify: `internal/cmd/serve.go`, `internal/cmd/root.go`, `internal/cmd/serve_test.go`
- Docs: `docs/specs/05-serve.md` `## Lifecycle`; `docs/specs/06-container.md` `## Configuration` and the reference snippet; `docs/specs/07-mqtt-home-assistant.md` — add `## Configuration`, `## Start-up and teardown`, `## Mock mode`; `docs/specs/REQUIREMENTS.md` — amend REQ-SC-13, REQ-LC-02, REQ-LC-03; add REQ-LC-06.

**Interfaces:**
- Consumes: Task 2's `Config` MQTT fields and `MQTTEnabled`; Task 3's `homeassistant.Config`; Task 4's `publisher.NewService`, `Options`, `Discard`, `AwaitDeviceID`, `ErrNoSerial`, `ModeMock`, `ModeBroker`, `Service.Republish`, `Run`, `Offline`; Task 5's `mqtt.New`, `Options`, `Client`.
- Produces (unexported, `internal/cmd/mqtt.go`):

```go
const mqttTeardownTimeout = 5 * time.Second
const (
	mqttStateWaiting  = "waiting for device identity"
	mqttStateNoSerial = "off: device reported no serial number"
)
// mqttModeOf is "off" (live without MQTT_BROKER_URL), "mock" or "broker".
func mqttModeOf(cfg *config.Config) string
// mqttClient is the broker client as serve uses it; *mqtt.Client satisfies it.
type mqttClient interface {
	publisher.Publisher
	Connected() bool
	Connect(ctx context.Context) error
	StopHooks(ctx context.Context)
	Disconnect(ctx context.Context) error
}
type mqttBridge struct {
	cfg       *config.Config
	mode      string
	log       *slog.Logger
	src       publisher.SnapshotSource
	mockPub   publisher.Publisher                       // hooks.MQTTPublisher, else Discard{Log: log}
	newClient func(mqtt.Options) (mqttClient, error)    // wraps mqtt.New in production, returning a nil interface (not a typed nil) on error; tests replace it
	mu        sync.Mutex
	state     string
	svc       *publisher.Service
	client    mqttClient
}
func newMQTTBridge(cfg *config.Config, mode string, log *slog.Logger, src publisher.SnapshotSource, hooks Hooks) *mqttBridge // nil when mode is "off"
func (b *mqttBridge) run(ctx context.Context)
func (b *mqttBridge) teardown(ctx context.Context)
```

- `run`: `AwaitDeviceID(ctx, b.src, b.cfg.PollFastInterval)`; on `ErrNoSerial` log `mqtt off: device reported no serial number` at Warn, set `mqttStateNoSerial`, return; on another error (context ended) return; log `device id` with `id`; build the `homeassistant.Config` from the three prefixes. Mock: a `ModeMock` service on `mockPub` (no `Connected`), stored, then `Republish(ctx)`, then `Run(ctx, PollFastInterval)`. Broker: declare `var svc *publisher.Service`; `client, err := b.newClient(mqtt.Options{BrokerURL, Username, Password, ClientID, WillTopic: ha.AvailabilityTopic(), Log: b.log, OnConnectionUp: func(ctx context.Context) { svc.Republish(ctx) }})` (on error log `mqtt client failed` and return); `svc = publisher.NewService(… Publisher: client, Mode: ModeBroker, Connected: client.Connected)`; store both; `client.Connect(ctx)` (on error log `mqtt client failed` and return); `svc.Run(ctx, PollFastInterval)`.
- `teardown(ctx)`: read `svc` and `client` under the mutex; each step's context is `context.WithTimeout(context.WithoutCancel(ctx), mqttTeardownTimeout)`: `client.StopHooks` if a client; `svc.Offline` if a service (error → `mqtt offline failed` at Warn); `client.Disconnect` if a client (error → `mqtt disconnect failed` at Warn). Never changes serve's result.
- `serve.go`: after `serve starting`, `mode := mqttModeOf(cfg)` and `log.InfoContext(ctx, "mqtt off")` when `"off"`; after the poller is built, `bridge := newMQTTBridge(cfg, mode, log, p, hooks)`; after `wg.Go(p.Run)` and its defer, when `bridge != nil`: `mqttCtx, stopMQTT := context.WithCancel(ctx)`, a second `sync.WaitGroup` running `bridge.run(mqttCtx)`, and one deferred function `stopMQTT(); mwg.Wait(); bridge.teardown(ctx)`, registered after the poller's so it runs first. Update the file's top comment and `runServe`'s doc block with the new start-up and teardown steps.
- `root.go`: `Hooks` gains `MQTTPublisher publisher.Publisher` with the doc line from the spec's sketch; the `Hooks` doc block lists it among the mock-only fields. The root `Short` drops "(MQTT bridge planned)" and says it publishes to MQTT with Home Assistant discovery; `serve`'s `Long` gains one paragraph: with `MODE=live` and `MQTT_BROKER_URL` it publishes to the broker; in mock mode it publishes into a discarding publisher.

- [ ] **Step 0: Plan the HTTP-side change** — run the `go-http-pattern-planner` agent (read-only) on `internal/cmd/serve.go` and `internal/server` with this task's change described (a goroutine and deferred teardown added beside the HTTP server; no new route), as `CLAUDE.md` requires before HTTP server code in `cmd`. Apply what it says that fits this plan; report any conflict instead of resolving it silently.

- [ ] **Step 1: Write the failing tests**

`mqtt_internal_test.go`:

```go
// fakeClient records every call as one line, in order; connected is what
// Connected reports.
type fakeClient struct {
	mu        sync.Mutex
	calls     []string
	connected atomic.Bool
	opts      mqtt.Options
}

func (f *fakeClient) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeClient) Publish(_ context.Context, topic string, payload []byte, _ bool) error {
	f.add("publish " + topic + " " + string(payload))
	return nil
}

func (f *fakeClient) Connected() bool                  { return f.connected.Load() }
func (f *fakeClient) Connect(context.Context) error    { f.add("connect"); return nil }
func (f *fakeClient) StopHooks(context.Context)        { f.add("stophooks") }
func (f *fakeClient) Disconnect(context.Context) error { f.add("disconnect"); return nil }

// Calls returns a copy of the recorded calls.
func (f *fakeClient) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// fixedSource serves one snapshot.
type fixedSource struct{ snap *telemetry.Snapshot }

func (s fixedSource) Snapshot() *telemetry.Snapshot { return s.snap }

// brokerConfig is a live config with MQTT on; it is a value, never run.
func brokerConfig() *config.Config {
	return &config.Config{Mode: config.ModeLive, PollFastInterval: 5 * time.Second,
		MQTTBrokerURL: "mqtt://broker.example:1883", MQTTClientID: "ecoflow-stream-manager",
		MQTTTopicPrefix: "ecoflow-stream", HADiscoveryPrefix: "homeassistant", HAObjectIDPrefix: "ecoflow_stream"}
}

func TestMQTTBridgeBrokerOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		fc := &fakeClient{}
		fc.connected.Store(true)
		b := newMQTTBridge(brokerConfig(), "broker", slog.New(slog.DiscardHandler), fixedSource{snap}, Hooks{})
		b.newClient = func(o mqtt.Options) (mqttClient, error) { fc.opts = o; return fc, nil }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		if got := fc.Calls(); !slices.Equal(got, []string{"connect"}) {
			t.Fatalf("calls = %v, want [connect]", got)
		}
		if fc.opts.WillTopic != "ecoflow-stream/102c5e939dae/availability" {
			t.Errorf("WillTopic = %q", fc.opts.WillTopic)
		}
		fc.opts.OnConnectionUp(t.Context())
		if n := len(fc.Calls()); n != 42 {
			t.Fatalf("calls after the republish pass = %d, want 42", n)
		}
		cancel()
		<-done
		b.teardown(ctx)
		want := []string{"stophooks",
			"publish ecoflow-stream/102c5e939dae/device offline",
			"publish ecoflow-stream/102c5e939dae/availability offline",
			"disconnect"}
		if got := fc.Calls()[42:]; !slices.Equal(got, want) {
			t.Errorf("teardown calls = %v, want %v", got, want)
		}
	})
}
```

Also:

- `TestMQTTModeOf` — mock with and without a broker URL → `"mock"`; live without → `"off"`; live with → `"broker"`; `newMQTTBridge` returns nil for `"off"`.
- `TestMQTTBridgeNoSerial` — a source whose snapshot has `IdentityRead: true`, `DeviceID: ""`: `run` returns, the log (JSON) has `mqtt off: device reported no serial number` at `WARN`, `b.state == mqttStateNoSerial`, and `newClient` was never called.
- `TestMQTTBridgeMockRepublishesOnceAndGoesOffline` — mock config (`Mode: config.ModeMock`, the prefixes, 5 s fast interval), `Hooks{MQTTPublisher: rec}` with `rec := publisher.NewRecording()`: in a bubble, `go run(ctx)`; `synctest.Wait()`: 41 records; `cancel()`; wait; `teardown(ctx)`: 43 records, the last two device `offline` then bridge `offline`.
- `TestMQTTTeardownWithoutService` — a bridge whose `run` was cancelled while waiting for the ID: `teardown` makes no call and logs nothing.
- `TestMQTTBridgeNothingBeforeDeviceID` — in a bubble, a mock bridge with `Hooks{MQTTPublisher: rec}` on a source (mutex-guarded) serving `telemetrytest.NeverRead(t)`: `go run(ctx)`; sleep three fast intervals; `synctest.Wait()`; 0 records. Switch the source to `telemetrytest.Snapshot(t, …)`; sleep one interval; `synctest.Wait()`; 41 records. `cancel()`; wait; `teardown(ctx)`.

`serve_test.go` (package `cmd_test`):

- `TestServeMockPublishesThenGoesOffline` — `rec := publisher.NewRecording()`; `_, _, cancel, done := startServe(t, cmd.Hooks{MQTTPublisher: rec})`; `waitFor(t, 10*time.Second, "state published", …rec.Last("ecoflow-stream/102c5e939dae/state") ok…)`; `cancel()`; `awaitResult(t, done, 5*time.Second)`; the last two records are `…/device` `offline` then `…/availability` `offline`.
- `TestServeLogsDeviceID` — like `TestServeStartingLogsVersion` but run until `device id` appears (`LOG_FORMAT=json`, a `lockedBuffer`, background run, `waitFor`), then cancel: its `id` is `102c5e939dae`, and no record has `msg` `mqtt off`.

- [ ] **Step 2: Run** `go test ./internal/cmd/` — expected: FAIL to build (`undefined: newMQTTBridge`, `unknown field MQTTPublisher`).

- [ ] **Step 3: Implement** as above.

- [ ] **Step 4: Run** `go test -race ./internal/cmd/` — expected: PASS, including every existing serve test (`TestServeBindErrorBeforePolling` still sees no request and no `OnServe`; nothing MQTT starts before the bind).

- [ ] **Step 5: Docs**
  - `05-serve.md` `## Lifecycle`: step 3 adds `mqtt off` in live mode without a broker URL; a new step 8 (after starting the poller): unless MQTT is off, start the MQTT goroutine (wait for the device ID, then connect under `context.WithoutCancel` or use the discarding or hooked publisher, republish, run the loop; a broker that is down never stops start-up); the teardown paragraph lists the MQTT steps first (stop and await the goroutine; stop, cancel and drain hooks; device then bridge `offline`; disconnect; each within 5 s of a context derived with `context.WithoutCancel`; failures logged at Warn, never changing the exit status). Link `07-mqtt-home-assistant.md`.
  - `06-container.md`: `## Configuration` gains a sentence: MQTT needs `MQTT_BROKER_URL` in live mode (and usually `MQTT_USERNAME`, `MQTT_PASSWORD`), see `07-mqtt-home-assistant.md`; the reference snippet's `env` gains `MQTT_BROKER_URL` `mqtt://<broker-address>:1883`, `MQTT_USERNAME` `<mqtt-username>` and `MQTT_PASSWORD` from `secretKeyRef: { name: <secret-name>, key: <secret-key> }`, with a comment that the password belongs in a Secret.
  - `07-mqtt-home-assistant.md`: add `## Configuration` (link `05-serve.md#configuration`; MQTT on only with `MODE=live` and `MQTT_BROKER_URL`; prefixes; where entity IDs come from), `## Start-up and teardown` (the spec's two numbered lists; a device unreachable at start-up), `## Mock mode` (never a client; `Discard` at Debug; the `MQTTPublisher` hook; one pass once the ID is known; broker variables ignored).
  - `REQUIREMENTS.md`: replace REQ-SC-13, REQ-LC-02 and REQ-LC-03 with the spec's amended text; add REQ-LC-06 after REQ-LC-05, exactly as the spec words it, with the pointer `internal/cmd/mqtt.go` (where `mqttModeOf` and the bridge live).

- [ ] **Step 6: Verify** — per-task verification; the e2e `TestServeLeaksNoDeviceIdentifiers` still passes (it now also sees the `device id` line, which holds only the hash).

- [ ] **Step 7: Commit**

```sh
git add internal/cmd docs/specs/05-serve.md docs/specs/06-container.md docs/specs/07-mqtt-home-assistant.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(cmd): publish to MQTT from serve

Once the device ID is known, serve connects to MQTT_BROKER_URL in live
mode, or publishes into a discarding or hooked publisher in mock mode,
runs the republish pass and the loop, and on every exit stops hooks,
publishes device and bridge offline and disconnects before the poller
stops.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 7: status page — the MQTT section and the "AC output" labels

**Files:**
- Modify: `internal/server/server.go`, `internal/server/page.go`, `internal/server/status.html.tmpl`, `internal/server/page_test.go`, `internal/server/server_test.go`, `internal/cmd/mqtt.go`, `internal/cmd/serve.go`, `internal/cmd/mqtt_internal_test.go`
- Docs: `docs/specs/05-serve.md` `## The status page`; `docs/specs/REQUIREMENTS.md` — add REQ-HS-09.

**Interfaces:**
- Consumes: `statusView`, `buildStatusView`, `fieldView`, `formatTimeAge`, `orDash`, `dash`, `typedGroups` (`internal/server/page.go`); Task 6's `mqttBridge`; Task 4's `publisher.Status`, `ModeMock`.
- Produces: `server.MQTTStatus`, `server.Options.MQTT`, `statusView.MQTT []fieldView`, `func mqttFields(f func() MQTTStatus, now time.Time) []fieldView`, `func (b *mqttBridge) status() server.MQTTStatus`.

Rows of the MQTT section, in order: `State` (`off` when `f` is nil), `Device ID` (or `—`), `Last publish` (`formatTimeAge`), `Publish failures` (decimal), `Last error` (or `—`), `Last error at` (`formatTimeAge`). `status()`: no service → `{State: b.state}` (`waiting for device identity` from construction, or the no-serial text); a service → its `Status` fields, with `State` `mock (discarding)` for `ModeMock`, else `connected` or `disconnected` by `Status.Connected`. Labels: the `Home` group becomes `AC output` with its field labelled `Power`; the energy row `Home consumption` becomes `AC output`. Go fields and register names keep their names.

- [ ] **Step 0: Plan** — run the `go-http-pattern-planner` agent (read-only) on `internal/server` with this change described (an `Options` function the handler calls once per render; a new template section; no new route), as `CLAUDE.md` requires. Apply what fits; report conflicts.

- [ ] **Step 1: Write the failing tests**

`page_test.go`:

```go
func TestMQTTFields(t *testing.T) {
	at := viewNow.Add(-3 * time.Second)
	cases := []struct {
		name string
		f    func() MQTTStatus
		want []string // the six values, in row order
	}{
		{"off", nil, []string{"off", "—", "—", "0", "—", "—"}},
		{"no serial", func() MQTTStatus { return MQTTStatus{State: "off: device reported no serial number"} },
			[]string{"off: device reported no serial number", "—", "—", "0", "—", "—"}},
		{"waiting", func() MQTTStatus { return MQTTStatus{State: "waiting for device identity"} },
			[]string{"waiting for device identity", "—", "—", "0", "—", "—"}},
		{"mock", func() MQTTStatus {
			return MQTTStatus{State: "mock (discarding)", DeviceID: "0123456789ab", LastPublish: at}
		}, []string{"mock (discarding)", "0123456789ab", "2026-12-07 10:59:59 UTC (3s ago)", "0", "—", "—"}},
		{"connected", func() MQTTStatus {
			return MQTTStatus{State: "connected", DeviceID: "0123456789ab", LastPublish: at,
				Failures: 2, LastError: "mqtt: publish x: timeout", LastErrorAt: at}
		}, []string{"connected", "0123456789ab", "2026-12-07 10:59:59 UTC (3s ago)", "2",
			"mqtt: publish x: timeout", "2026-12-07 10:59:59 UTC (3s ago)"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, f := range mqttFields(tc.f, viewNow) {
				got = append(got, f.Value)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("values = %v, want %v", got, tc.want)
			}
		})
	}
}
```

`TestTypedLabelsACOutput` — `typedGroups` on `viewSnapshot`: a group named `AC output` whose one field is labelled `Power`; the Energy group's last field is labelled `AC output`; no group named `Home`, no label `Home consumption`.

`server_test.go`:

- `TestStatusShowsMQTTSection` — options with `MQTT` returning `{State: "connected", DeviceID: "0123456789ab"}`: the body contains `<h2>MQTT</h2>`, `<th scope="row">State</th><td>connected</td>`, `<th scope="row">Device ID</th><td>0123456789ab</td>`, and the MQTT section comes after `<h2>Link</h2>` and before `<h2>Tiers</h2>`; with `testOptions()` (nil) it contains `<th scope="row">State</th><td>off</td>`. (Add a `getWith(t, snap, opts, method, path)` variant of `get` taking options; `get` calls it with `testOptions()`.)
- `TestStatusShowsACOutputLabels` — the body of the synthetic snapshot contains `<h3>AC output</h3>`, `<th scope="row">Power</th><td class="num">312.5</td>` and `<th scope="row">AC output</th><td class="num">0</td>`, and neither `<h3>Home</h3>` nor `Home consumption`.
- `TestReadyzIgnoresMQTT` — ready snapshot with `MQTT` returning `{State: "disconnected", Failures: 9}`: `/readyz` is 200 `ready\n`; a stale snapshot with `{State: "connected"}` is 503.

`mqtt_internal_test.go`: `TestMQTTBridgeStatus` — a fresh broker bridge reports `{State: "waiting for device identity"}`; after the no-serial run, the no-serial text; after repeating `TestMQTTBridgeBrokerOrder`'s setup up to its first `synctest.Wait()`, with `fc.connected` true then false, `connected` then `disconnected` with `DeviceID` `102c5e939dae`; a mock bridge after its pass reports `mock (discarding)` and a non-zero `LastPublish`.

- [ ] **Step 2: Run** `go test ./internal/server/ ./internal/cmd/` — expected: FAIL to build (`undefined: MQTTStatus`, `mqttFields`).

- [ ] **Step 3: Implement** — `server.go`: `MQTTStatus` with a doc block (a plain value `cmd` adapts, so `server` imports neither `publisher` nor `mqtt`) and `Options.MQTT` with the spec's doc line; `page.go`: `statusView.MQTT`, `mqttFields`, the label renames; `status.html.tmpl`: a `<section><h2>MQTT</h2>` after Link, with the Link table's markup over `.MQTT`; `cmd/mqtt.go`: `status()`; `cmd/serve.go`: `server.Options{…, MQTT: mqttStatus}` where `mqttStatus` is `bridge.status` when the bridge is non-nil and nil otherwise. Update the `server` package doc (the page also shows MQTT status, supplied by a function) and `buildStatusView`'s doc.

- [ ] **Step 4: Run** `go test -race ./internal/server/ ./internal/cmd/` — expected: PASS.

- [ ] **Step 5: Docs**
  - `05-serve.md` `## The status page`: a new **MQTT** bullet after Link (the six rows and the six states); the typed-readings bullet notes the `AC output` group and energy row.
  - `REQUIREMENTS.md`: add REQ-HS-09 after REQ-HS-08, exactly as the spec words it.

- [ ] **Step 6: Verify** — per-task verification; `go list -f '{{join .Imports " "}}' ./internal/server` names neither `internal/publisher` nor `internal/mqtt`.

- [ ] **Step 7: Commit**

```sh
git add internal/server internal/cmd docs/specs/05-serve.md docs/specs/REQUIREMENTS.md
git commit -F - <<'EOF'
feat(server): show MQTT status and AC output labels on the page

A new MQTT section after Link shows the publisher's state, device ID,
last publish and failures; /readyz still ignores MQTT. The Home group
and energy row are labelled AC output, matching the entity names.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

### Task 8: end-to-end and real-broker tests, the CI job, and the remaining docs

**Files:**
- Create: `e2e/mqtt_test.go`, `internal/mqtt/integration_test.go` (package `mqtt`)
- Modify: `e2e/serve_test.go` (`startServeWith`), `Makefile` (`test-mqtt`), `.github/workflows/checks.yml` (`mqtt` job)
- Docs: `docs/specs/07-mqtt-home-assistant.md` (add `## Testing against a broker`; final read-through), `docs/specs/00-overview.md`, `README.md`, `CLAUDE.md`, `.claude/skills/home-assistant-mqtt-discovery/SKILL.md`, `docs/specs/REQUIREMENTS.md` — add REQ-MQ-14, amend REQ-SC-10, add REQ-SC-18.

**Interfaces:**
- Consumes: everything above; `cmd.Hooks.MQTTPublisher`; `publisher.NewRecording`, `Recording.Records`, `Last`; `telemetry.DeviceID`; the e2e helpers `serveEnv`, `mockEnv`, `waitReady`, `stopFunc` (`e2e/serve_test.go`, `e2e/capture_test.go`); `mqtt.New`, `c.cm.Load()` (`TerminateConnectionForTest`); `autopaho`/`paho` for the watching client.

- [ ] **Step 1: Write the e2e tests**

`e2e/serve_test.go`: rename the body of `startServe` into `startServeWith(t, getenv func(string) string, hooks cmd.Hooks)`, which sets `hooks.OnMock` and `hooks.OnServe` itself; `startServe(t)` calls `startServeWith(t, serveEnv, cmd.Hooks{})`. Every existing e2e test keeps passing unchanged.

`e2e/mqtt_test.go`:

```go
// base is the synthetic device's topic base under the default prefix.
var base = "ecoflow-stream/" + telemetry.DeviceID("ES22SYNTH0000001")

// waitLast polls rec every 50 ms until the latest record on topic satisfies
// ok, failing after 10 s, and returns it.
func waitLast(t *testing.T, rec *publisher.Recording, topic string, ok func(string) bool) string

// leaks reports which serial forms text contains.
func leaks(text string) []string // checks "SYNTH0000001" and "ES22X"

func TestServePublishesToHookedPublisher(t *testing.T) {
	if base != "ecoflow-stream/102c5e939dae" {
		t.Fatalf("base = %q", base)
	}
	rec := publisher.NewRecording()
	httpAddr, _, stop := startServeWith(t, serveEnv, cmd.Hooks{MQTTPublisher: rec})
	waitReady(t, httpAddr)
	waitLast(t, rec, base+"/device", func(p string) bool { return p == "online" })
	state := waitLast(t, rec, base+"/state", func(p string) bool { return strings.Contains(p, `"battery_soc":57`) })
	for _, want := range []string{`"grid_port_power":312.5`, `"ac_output_power":312.5`,
		`"firmware_version":"1.1.7.28"`, `"device_connected":true`} {
		if !strings.Contains(state, want) {
			t.Errorf("state lacks %s: %s", want, state)
		}
	}
	if last, ok := rec.Last(base + "/availability"); !ok || string(last.Payload) != "online" {
		t.Errorf("bridge availability = %q, want online", last.Payload)
	}
	discovery := map[string]bool{}
	for _, r := range rec.Records() {
		if strings.HasPrefix(r.Topic, "homeassistant/") && strings.HasSuffix(r.Topic, "/config") {
			discovery[r.Topic] = true
		}
		if !r.Retain {
			t.Errorf("%s published without retain", r.Topic)
		}
	}
	if len(discovery) != 38 {
		t.Errorf("discovery topics = %d, want 38", len(discovery))
	}
	stdout, stderr, err := stop()
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	recs := rec.Records()
	if n := len(recs); n < 2 || recs[n-2].Topic != base+"/device" || string(recs[n-2].Payload) != "offline" ||
		recs[n-1].Topic != base+"/availability" || string(recs[n-1].Payload) != "offline" {
		t.Errorf("last two records are not device offline then bridge offline")
	}
	for _, r := range recs {
		if l := leaks(r.Topic + string(r.Payload)); l != nil {
			t.Errorf("%s leaks %v", r.Topic, l)
		}
	}
	if l := leaks(stdout + stderr); l != nil {
		t.Errorf("output leaks %v", l)
	}
}
```

Also:

- `TestServeMockDiscardLogsNoSerial` — `startServeWith(t, getenv, cmd.Hooks{})` where `getenv` is `serveEnv` with `LOG_LEVEL=debug`; `waitReady`; `time.Sleep(3 * time.Second)` (past one fast interval, so the republish pass and a tick have run); `stop()`; stderr contains `mqtt discard` and `device id`, and `leaks(stderr)` is nil.
- `TestServeMockIgnoresBrokerURL` — `ln, _ := net.Listen("tcp", "127.0.0.1:0")`; a goroutine counts accepted connections (closing each); env `MQTT_BROKER_URL=mqtt://<ln.Addr()>` over `serveEnv`, plus `MQTT_USERNAME=esm`; serve until ready plus 3 s; `stop()`; the count is 0 and stderr lacks `mqtt connected`; close `ln`.

- [ ] **Step 2: Run** `go test ./e2e/` — expected: PASS on the code of Tasks 1–7 (these tests pin behaviour already built; if one fails, the defect belongs to the earlier task — fix it there in this commit and say so in the report).

- [ ] **Step 3: Write `internal/mqtt/integration_test.go`**

```go
// brokerURL returns MQTT_TEST_BROKER_URL, skipping the test when it is
// unset and failing it when its host is not loopback, so no test can reach
// a real broker.
func brokerURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("MQTT_TEST_BROKER_URL")
	if raw == "" {
		t.Skip("MQTT_TEST_BROKER_URL is not set; see make test-mqtt")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("MQTT_TEST_BROKER_URL is not a URL")
	}
	if h := u.Hostname(); h != "localhost" {
		if ip, err := netip.ParseAddr(h); err != nil || !ip.IsLoopback() {
			t.Fatal("MQTT_TEST_BROKER_URL must point at a broker on loopback")
		}
	}
	return raw
}
```

Helpers (doc blocks on each): `testID(t) string` (`esm-it-` + 8 random hex, from `crypto/rand`; also used to make each test's topics unique under `ecoflow-stream-test/<id>/`); `connect(t, broker, will string, hook func(context.Context)) *Client` (`New` with a discarding logger, `Connect(t.Context())`, wait up to 10 s for `Connected()`, `t.Cleanup` a 5 s `Disconnect`); `watch(t, broker, topic string) <-chan string` (a second `autopaho` connection with its own `testID`, an `OnPublishReceived` handler sending payloads to a buffered channel, `AwaitConnection`, `Subscribe` QoS 1, `t.Cleanup` disconnect); `clearRetained(t, broker string, topics ...string)` registered first in each test, publishing an empty retained payload to each topic from a fresh client at cleanup; `expect(t, ch <-chan string, want string, within time.Duration)` and `expectNone(t, ch, unwanted string, within time.Duration)`.

Tests (all named `TestBroker…`):

- `TestBrokerRetainedPublishReadBack` — publish `{"a":1}` retained to `<id>/state`; a later `watch` receives `{"a":1}` within 5 s.
- `TestBrokerWillOnDroppedConnection` — publish `online` retained to the Will topic; `w := watch(will)` receives `online`; `c.cm.Load().TerminateConnectionForTest()`; `w` receives `offline` within 5 s.
- `TestBrokerNoWillAfterDisconnect` — publish `online` retained; `Disconnect` (5 s) returns nil; a new `watch(will)` receives the retained `online` and no `offline` within 2 s.
- `TestBrokerConnectContextCancelDoesNotDisconnect` — `ctx, cancel := context.WithCancel(t.Context())`; `c.Connect(ctx)`; wait for `Connected()`; publish `online` retained to the Will topic; `w := watch(will)` receives `online`; `cancel()`; no `offline` within 2 s; `Connected()` is still true and a publish still succeeds.
- `TestBrokerHookRunsAgainAfterReconnect` — a hook sending on a buffered channel; the first run arrives within 10 s; `c.cm.Load().TerminateConnectionForTest()` (ruling 10); a second run arrives within 15 s and `Connected()` is true again.

- [ ] **Step 4: Run** `go test ./internal/mqtt/` — expected: PASS with every `TestBroker…` skipped. If `docker info` worked in pre-flight, also:

```sh
docker run --detach --rm --name esm-mosquitto --publish 127.0.0.1:1883:1883 \
  eclipse-mosquitto:2@sha256:fa12172a051310efe5bcb7a6a11b77bd5faacb82cbacd7742aa758bf024fd8e4 \
  /usr/sbin/mosquitto -c /mosquitto-no-auth.conf
MQTT_TEST_BROKER_URL=mqtt://127.0.0.1:1883 make test-mqtt
docker stop esm-mosquitto
```

Expected: five `--- PASS: TestBroker…` lines and `ok`. If Docker is not available, say so in the report; the pull request's `mqtt` job is then the proof.

- [ ] **Step 5: `Makefile`** — add `test-mqtt` to `.PHONY` and, after `test-e2e`:

```make
## test-mqtt: run the real-broker tests in internal/mqtt (the Will, reconnects,
## retained delivery). Needs MQTT_TEST_BROKER_URL pointing at a throwaway
## broker on loopback, such as mqtt://127.0.0.1:1883; the tests refuse any
## other host. make test skips them, so it needs no broker.
test-mqtt:
	@if [ -z "$$MQTT_TEST_BROKER_URL" ]; then \
	  echo "set MQTT_TEST_BROKER_URL to a throwaway broker on loopback, such as mqtt://127.0.0.1:1883"; \
	  exit 1; \
	fi
	go test -count=1 -run '^TestBroker' -v ./internal/mqtt/
```

- [ ] **Step 6: `.github/workflows/checks.yml`** — add after the `build` job:

```yaml
  # Real-broker tests of internal/mqtt: the Last Will, a reconnect and
  # retained delivery, which no unit test can observe. Mosquitto starts from
  # a `docker run` step rather than a `services:` entry because a service
  # container cannot override its command, and eclipse-mosquitto 2 without a
  # config listens only inside its own container.
  mqtt:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    permissions:
      contents: read
    env:
      MODE: mock
      # Loopback only; the tests refuse any other host.
      MQTT_TEST_BROKER_URL: mqtt://127.0.0.1:1883
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: go.mod
      # eclipse-mosquitto:2 (2.1.4-alpine when pinned), by multi-platform
      # index digest so a re-pointed tag cannot change the broker under test;
      # refresh by hand with `docker buildx imagetools inspect`. The image's
      # bundled /mosquitto-no-auth.conf is one listener on 1883 with anonymous
      # access, which suits a throwaway broker published on 127.0.0.1 only.
      - name: Start Mosquitto
        run: |
          docker run --detach --name mosquitto --publish 127.0.0.1:1883:1883 \
            eclipse-mosquitto:2@sha256:fa12172a051310efe5bcb7a6a11b77bd5faacb82cbacd7742aa758bf024fd8e4 \
            /usr/sbin/mosquitto -c /mosquitto-no-auth.conf
          for _ in $(seq 30); do
            if (echo > /dev/tcp/127.0.0.1/1883) 2>/dev/null; then exit 0; fi
            sleep 1
          done
          docker logs mosquitto
          exit 1
      - run: make test-mqtt
```

Check: `actionlint .github/workflows/checks.yml` prints nothing (only if `actionlint` is already installed; do not install it, CI is the check otherwise); `grep -n 'uses:' .github/workflows/checks.yml` shows only SHA-pinned actions; no `run:` line contains `${{`.

- [ ] **Step 7: Docs**
  - `07-mqtt-home-assistant.md`: add `## Testing against a broker` (the unit tests need no broker; `make test-mqtt` with `MQTT_TEST_BROKER_URL` on loopback; the local `docker run` line above with the digest; the CI `mqtt` job; what the five tests prove, including that a dropped connection stands in for a broker restart). Read the whole file once against the code and the spec; fix any drift.
  - `00-overview.md`: the intro says the tool bridges (present tense) the device to MQTT; "What exists" gains an **MQTT and Home Assistant** bullet (`internal/homeassistant`, `internal/publisher`, `internal/mqtt`; 38 entities, 14 enabled; retained state; bridge and device availability; mock publishes into a discarding publisher; link `07-mqtt-home-assistant.md`) and the skeleton bullet mentions the CI `mqtt` job; "What does not exist yet" drops the MQTT bullet; "What comes next": the owner runs a release image with `MODE=live`, `--live` and `MQTT_BROKER_URL` against their own broker and checks the Home Assistant device (14 enabled entities, the energy counters accepted by the Energy dashboard, readings unavailable within 3 × the fast interval when the device drops while "Device connected" reads off, both availability topics `offline` after a graceful stop); control of the device comes after that.
  - `README.md`: the intro line no longer says it reads the device only; the make-targets table gains `| \`make test-mqtt\` | Run the real-broker MQTT tests; needs \`MQTT_TEST_BROKER_URL\` on loopback |`; a new `## MQTT and Home Assistant` section after `## Serve`: the seven variables in one sentence (see `.env.dist`), that MQTT runs only with `MODE=live` and `MQTT_BROKER_URL`, that mock mode publishes into a discarding publisher (visible with `LOG_LEVEL=debug`), the device ID, the 14 enabled entities, the grid port caution for the Energy dashboard, and a link to `docs/specs/07-mqtt-home-assistant.md`; the specs list gains `07-mqtt-home-assistant.md`.
  - `CLAUDE.md`, only these edits: "What this is" says `serve` also publishes to MQTT with Home Assistant discovery when `MQTT_BROKER_URL` is set in live mode (`docs/specs/07-mqtt-home-assistant.md`), and "MQTT and control are not built yet" becomes "Control is not built yet"; the Commands block gains `make test-mqtt  # real-broker tests; needs MQTT_TEST_BROKER_URL on loopback`; Guardrails gain one bullet: the real-broker tests run only against a throwaway broker on loopback (they refuse any other host); never point `MQTT_TEST_BROKER_URL` at a real broker, and never put broker credentials in a tracked file.
  - `.claude/skills/home-assistant-mqtt-discovery/SKILL.md`, the eight changes the spec lists under "Docs to change": the hashed device ID (12 hex of `sha256(serial)`) replaces `<serial>` in topics, `unique_id` and `identifiers`; the second availability topic (`~/device`) with `availability_mode: all` and full topics in `availability` list entries, bridge-health entities on the bridge topic only; `enabled_by_default: false` for secondary entities; the null-safe binary sensor template replacing `{{ 'ON' if … else 'OFF' }}`; no device class for state of health (the cheatsheet's SOC/SOH line split); the Will without delay and an explicit `offline` (device, then bridge) before a clean disconnect; `total_increasing` for a lifetime counter whose reset behaviour is unknown (the Energy bullet and the pitfall reworded); the model `STREAM AC 5000`. Keep its frontmatter.
  - `REQUIREMENTS.md`: add REQ-MQ-14 after REQ-MQ-13, exactly as the spec words it, `→ \`internal/mqtt/integration_test.go\``; replace REQ-SC-10 with `- **REQ-SC-10** The reusable checks workflow has top-level \`permissions: {}\`, sets \`MODE=mock\` in every job, takes the Go version from \`go.mod\`, pins every action to a full commit SHA, checks out without persisted credentials, caps every job at 10 minutes, and runs a \`fmt-check vet lint\` job, separate \`test\`, \`test-e2e\` and \`build\` jobs, and an \`mqtt\` job that runs \`make test-mqtt\` against Mosquitto on loopback (REQ-MQ-14). → \`.github/workflows/checks.yml\``; add after REQ-SC-17 `- **REQ-SC-18** \`make test-mqtt\` runs the real-broker tests of \`internal/mqtt\` uncached and fails unless \`MQTT_TEST_BROKER_URL\` is set; \`make test\` skips them. → \`Makefile\``

- [ ] **Step 8: Verify** — per-task verification, then:

```sh
grep -o '→ `[^`]*`' docs/specs/REQUIREMENTS.md | sed 's/→ `\(.*\)`/\1/' | sort -u | while read -r f; do test -e "$f" || echo "missing: $f"; done
grep -o '^- \*\*REQ-[A-Z]*-[0-9]*' docs/specs/REQUIREMENTS.md | sort | uniq -d
grep -c '^- \*\*REQ-MQ-' docs/specs/REQUIREMENTS.md
grep -c '^- \*\*REQ-HA-' docs/specs/REQUIREMENTS.md
grep -rniE 'home[l]ab|/[U]sers/' docs README.md CLAUDE.md .claude internal e2e .github Makefile .env.dist
```

Expected: the first two print nothing; the counts are 14 and 10; the last prints nothing. Run `/spec-reconcile` and resolve any drift it reports.

- [ ] **Step 9: Commit**

```sh
git add e2e internal/mqtt/integration_test.go Makefile .github/workflows/checks.yml docs/specs README.md CLAUDE.md .claude/skills/home-assistant-mqtt-discovery/SKILL.md
git commit -F - <<'EOF'
test(mqtt): cover MQTT end to end and against a real broker in CI

Mock-mode serve with a recording publisher receives 38 discovery
configs, availability and state, and ends with device then bridge
offline. Real-broker tests, gated on a loopback MQTT_TEST_BROKER_URL,
prove the Will, reconnects and retained delivery; CI runs them against
a digest-pinned Mosquitto. Documents MQTT in the overview, README,
CLAUDE.md and the discovery skill.

Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
EOF
```

---

## Requirement IDs by task

Every ID the spec proposes is assigned to exactly one task; the last two are added by this plan (ruling 11).

| ID | Change | Task |
|---|---|---|
| REQ-TM-10 | new | 1 |
| REQ-PL-12 | amended | 1 |
| REQ-CF-10 | amended | 2 |
| REQ-CF-15 | amended | 2 |
| REQ-CF-16 | new | 2 |
| REQ-CF-17 | new | 2 |
| REQ-CF-18 | new | 2 |
| REQ-HA-01 to REQ-HA-10 | new | 3 |
| REQ-MQ-06 to REQ-MQ-13 | new | 4 |
| REQ-MQ-01 to REQ-MQ-05 | new | 5 |
| REQ-SC-01 | amended | 5 |
| REQ-SC-13 | amended | 6 |
| REQ-LC-02 | amended | 6 |
| REQ-LC-03 | amended | 6 |
| REQ-LC-06 | new | 6 |
| REQ-HS-09 | new | 7 |
| REQ-MQ-14 | new | 8 |
| REQ-SC-10 | amended (plan-added) | 8 |
| REQ-SC-18 | new (plan-added) | 8 |

## Design verification items by task

| Spec Verification item | Task, tests |
|---|---|
| Exact discovery payloads for representative entities | 3, `TestDiscoveryGolden` |
| Entity table invariants (REQ-HA-01) | 3, `TestEntityTable`, `TestEntityRowsMatchDesign` |
| State document: full, never read, stale slow tier, NaN | 3, `TestStateFull`, `TestStateNeverRead`, `TestStateStaleSlowTier`, `TestStateNonFiniteAndSign` |
| Device availability: ready, never ready, stale | 3, `TestDeviceAvailable` |
| Topics with non-default prefixes | 3, `TestTopics`, `TestDiscoveryUsesConfiguredPrefixes` |
| No serial in any payload, topic, status or log line | 3 `TestNoSerialInPayloads`; 4 `TestNoSerialInPayloadsOrLogs`; 8 `TestServePublishesToHookedPublisher`, `TestServeMockDiscardLogsNoSerial`; existing `TestServeLeaksNoDeviceIdentifiers` |
| `DeviceID` of a known string and `""`; set on update, masked value kept, survives reads | 1, `TestDeviceID`, `TestTableUpdateSetsDeviceID`, `TestSnapshotCarriesDeviceID` |
| Republish order | 4, `TestRepublishOrder` |
| Change-only state publishing | 4, `TestTickPublishesStateOnlyOnChange` |
| Device availability only on transitions | 4, `TestTickDeviceAvailabilityTransitions` |
| Nothing published or counted while disconnected | 4, `TestTickSkipsWhileDisconnected` |
| Failed publish retried, counted once; logging by transition | 4, `TestTickRetriesFailedPublishAndCountsOnce`, `TestFailureLoggedByTransition` |
| Discovery republished on firmware change only | 4, `TestTickRepublishesDiscoveryOnFirmwareChange` |
| Nothing before the device ID; `ErrNoSerial`; changed ID ignored | 4, `TestAwaitDeviceID`, `TestAwaitDeviceIDNoSerial`, `TestChangedDeviceIDIgnored`; 6 `TestMQTTBridgeNoSerial`, `TestMQTTBridgeNothingBeforeDeviceID` |
| Cancelled pass publishes nothing further | 4, `TestRepublishStopsWhenContextEnds` |
| `Offline` acquires or gives up while a pass holds the semaphore | 4, `TestOfflineGivesUpWhileAPassHoldsTheSemaphore`, `TestOfflineAfterCancelledPass` |
| Shutdown race: hook before, during, after `StopHooks` never leaves `online` | 5, `TestShutdownNeverLeavesOnline`; 6 `TestMQTTBridgeBrokerOrder` (teardown order) |
| Client config, `OnConnectionDown`, hook gating, scrubbing | 5, `TestClientConfig`, `TestOnConnectionDownKeepsReconnecting`, `hooks_test.go`, `TestScrubBrokerAddress` |
| Config defaults, bounds, redaction, mock ignores, URL refusals | 2, `TestLoadServeMQTT…`, `TestLoadServeBrokerURLRefused`, `TestConfigNeverLogsMQTTSecrets` |
| Page MQTT section states, AC output labels, `/readyz` unchanged | 7, `TestMQTTFields`, `TestStatusShowsMQTTSection`, `TestStatusShowsACOutputLabels`, `TestReadyzIgnoresMQTT` |
| Mock e2e with the recording publisher; mock with a broker URL opens no connection | 8, `TestServePublishesToHookedPublisher`, `TestServeMockIgnoresBrokerURL` |
| Real broker: retained read-back, Will on drop, no Will after `Disconnect`, cancel does not disconnect, hook after reconnect | 8, `TestBroker…` (five) |
