package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/control"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mqtt"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

// fakeClient records every call as one line, in order; connected is what
// Connected reports. Like mqtt.Client, fire runs the connection-up hook in
// a tracked goroutine under a hook context, and StopHooks refuses new hooks,
// cancels the hook context and waits for running hooks. With stallOnline
// set, a publish of "online" blocks until its context ends and is recorded
// as "cancelled <topic>". unretained lists the topics of publishes made
// without the retain flag.
type fakeClient struct {
	mu          sync.Mutex
	calls       []string
	unretained  []string
	connected   atomic.Bool
	stallOnline atomic.Bool
	opts        mqtt.Options
	closing     bool
	hookCtx     context.Context
	cancelHooks context.CancelFunc
	hooks       sync.WaitGroup
}

func (f *fakeClient) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeClient) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	if !retain {
		f.mu.Lock()
		f.unretained = append(f.unretained, topic)
		f.mu.Unlock()
	}
	if f.stallOnline.Load() && string(payload) == "online" {
		<-ctx.Done()
		f.add("cancelled " + topic)
		return ctx.Err()
	}
	f.add("publish " + topic + " " + string(payload))
	return nil
}

func (f *fakeClient) Connected() bool               { return f.connected.Load() }
func (f *fakeClient) Connect(context.Context) error { f.add("connect"); return nil }

func (f *fakeClient) StopHooks(context.Context) {
	f.add("stophooks")
	f.mu.Lock()
	f.closing = true
	cancel := f.cancelHooks
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	f.hooks.Wait()
}

func (f *fakeClient) Disconnect(context.Context) error { f.add("disconnect"); return nil }

// setOptions records the options newClient was given.
func (f *fakeClient) setOptions(o mqtt.Options) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts = o
}

// options returns the options newClient was given.
func (f *fakeClient) options() mqtt.Options {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opts
}

// fire starts the connection-up hook in a tracked goroutine, unless
// StopHooks has been called.
func (f *fakeClient) fire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closing {
		return
	}
	if f.hookCtx == nil {
		f.hookCtx, f.cancelHooks = context.WithCancel(context.Background())
	}
	ctx, hook := f.hookCtx, f.opts.OnConnectionUp
	f.hooks.Go(func() { hook(ctx) })
}

// Calls returns a copy of the recorded calls.
func (f *fakeClient) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// fixedSource serves one snapshot.
type fixedSource struct{ snap *telemetry.Snapshot }

func (s fixedSource) Snapshot() *telemetry.Snapshot { return s.snap }

// switchSource serves the snapshot last set, safe for concurrent use.
type switchSource struct {
	mu   sync.Mutex
	snap *telemetry.Snapshot
}

func (s *switchSource) Snapshot() *telemetry.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

func (s *switchSource) set(snap *telemetry.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap = snap
}

// brokerConfig is a live config with MQTT on; it is a value, never run.
func brokerConfig() *config.Config {
	return &config.Config{Mode: config.ModeLive, PollFastInterval: 5 * time.Second,
		MQTTBrokerURL: "mqtt://broker.example:1883", MQTTClientID: "ecoflow-stream-manager",
		MQTTTopicPrefix: "ecoflow-stream", HADiscoveryPrefix: "homeassistant", HAObjectIDPrefix: "ecoflow_stream"}
}

// mockConfig is a mock config with the default prefixes.
func mockConfig() *config.Config {
	return &config.Config{Mode: config.ModeMock, PollFastInterval: 5 * time.Second,
		MQTTTopicPrefix: "ecoflow-stream", HADiscoveryPrefix: "homeassistant", HAObjectIDPrefix: "ecoflow_stream"}
}

// fakeBrokerBridge returns a broker-mode bridge on src, with control off,
// whose newClient hands out fc and counts its calls in made.
func fakeBrokerBridge(log *slog.Logger, src publisher.SnapshotSource, fc *fakeClient, made *atomic.Int32) *mqttBridge {
	return fakeControlBrokerBridge(log, src, fc, made, nil)
}

// fakeControlBrokerBridge is fakeBrokerBridge with the plan store store (nil:
// control off).
func fakeControlBrokerBridge(log *slog.Logger, src publisher.SnapshotSource, fc *fakeClient, made *atomic.Int32, store *control.Store) *mqttBridge {
	b := newMQTTBridge(brokerConfig(), "broker", log, src, Hooks{}, store)
	b.newClient = func(o mqtt.Options) (mqttClient, error) {
		made.Add(1)
		fc.setOptions(o)
		return fc, nil
	}
	return b
}

func TestMQTTModeOf(t *testing.T) {
	withURL := func(c *config.Config) *config.Config { c.MQTTBrokerURL = "mqtt://broker.example:1883"; return c }
	tests := []struct {
		name string
		cfg  *config.Config
		want string
	}{
		{"mock without a broker URL", mockConfig(), "mock"},
		{"mock with a broker URL", withURL(mockConfig()), "mock"},
		{"live without a broker URL", &config.Config{Mode: config.ModeLive}, "off"},
		{"live with a broker URL", brokerConfig(), "broker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mqttModeOf(tt.cfg); got != tt.want {
				t.Errorf("mqttModeOf = %q, want %q", got, tt.want)
			}
		})
	}
	if b := newMQTTBridge(&config.Config{Mode: config.ModeLive}, "off", slog.New(slog.DiscardHandler), fixedSource{}, Hooks{}, nil); b != nil {
		t.Errorf("newMQTTBridge(off) = %v, want nil", b)
	}
}

func TestMQTTBridgeBrokerOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		fc := &fakeClient{}
		fc.connected.Store(true)
		var made atomic.Int32
		b := fakeBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{snap}, fc, &made)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		if got := fc.Calls(); !slices.Equal(got, []string{"connect"}) {
			t.Fatalf("calls = %v, want [connect]", got)
		}
		opts := fc.options()
		if opts.WillTopic != "ecoflow-stream/102c5e939dae/availability" {
			t.Errorf("WillTopic = %q", opts.WillTopic)
		}
		if opts.BrokerURL != "mqtt://broker.example:1883" || opts.ClientID != "ecoflow-stream-manager" {
			t.Errorf("BrokerURL, ClientID = %q, %q", opts.BrokerURL, opts.ClientID)
		}
		opts.OnConnectionUp(t.Context())
		if n := len(fc.Calls()); n != 51 {
			t.Fatalf("calls after the republish pass = %d, want 51", n)
		}
		cancel()
		<-done
		b.teardown(ctx)
		want := []string{"stophooks",
			"publish ecoflow-stream/102c5e939dae/device offline",
			"publish ecoflow-stream/102c5e939dae/availability offline",
			"disconnect"}
		if got := fc.Calls()[51:]; !slices.Equal(got, want) {
			t.Errorf("teardown calls = %v, want %v", got, want)
		}
	})
}

// TestMQTTTeardownDrainsHookBeforeOffline starts a connection-up hook after
// the loop has stopped, as a reconnect arriving during shutdown would, and
// stalls its bridge online publish: teardown must cancel and drain it
// before publishing offline, so online is never the last message.
func TestMQTTTeardownDrainsHookBeforeOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		fc := &fakeClient{}
		fc.connected.Store(true)
		fc.stallOnline.Store(true)
		var made atomic.Int32
		b := fakeBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{snap}, fc, &made)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		cancel()
		<-done
		fc.fire()
		synctest.Wait()
		if n := len(fc.Calls()); n != 48 {
			t.Fatalf("calls before teardown = %d, want 48 (connect, 38 discovery and 9 control removals)", n)
		}
		b.teardown(ctx)
		want := []string{"stophooks",
			"cancelled ecoflow-stream/102c5e939dae/availability",
			"publish ecoflow-stream/102c5e939dae/device offline",
			"publish ecoflow-stream/102c5e939dae/availability offline",
			"disconnect"}
		if got := fc.Calls()[48:]; !slices.Equal(got, want) {
			t.Errorf("teardown calls = %v, want %v", got, want)
		}
		fc.fire()
		synctest.Wait()
		if got := fc.Calls(); got[len(got)-1] != "disconnect" {
			t.Errorf("a hook ran after StopHooks: last call %q", got[len(got)-1])
		}
	})
}

func TestMQTTBridgeNoSerial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := *telemetrytest.Snapshot(t, time.Now(), nil)
		snap.DeviceID = ""
		snap.IdentityRead = true
		var logs bytes.Buffer
		fc := &fakeClient{}
		var made atomic.Int32
		b := fakeBrokerBridge(slog.New(slog.NewJSONHandler(&logs, nil)), fixedSource{&snap}, fc, &made)
		b.run(t.Context())
		if n := made.Load(); n != 0 {
			t.Errorf("newClient called %d times, want 0", n)
		}
		b.mu.Lock()
		state := b.state
		b.mu.Unlock()
		if state != mqttStateNoSerial {
			t.Errorf("state = %q, want %q", state, mqttStateNoSerial)
		}
		var rec map[string]any
		if err := json.Unmarshal(logs.Bytes(), &rec); err != nil {
			t.Fatalf("want one JSON log record: %v\n%s", err, logs.String())
		}
		if rec["msg"] != "mqtt off: device reported no serial number" || rec["level"] != "WARN" {
			t.Errorf("log = %v, want the no-serial warning at WARN", rec)
		}
	})
}

func TestMQTTBridgeIdleMarksRecoveryUnavailable(t *testing.T) {
	noSerial := func(t *testing.T) publisher.SnapshotSource {
		snap := *telemetrytest.Snapshot(t, time.Now(), nil)
		snap.DeviceID = ""
		snap.IdentityRead = true
		return fixedSource{&snap}
	}
	for _, tc := range []struct {
		name      string
		src       func(t *testing.T) publisher.SnapshotSource
		clientErr error
	}{
		{"no serial", noSerial, nil},
		{"client not built", func(t *testing.T) publisher.SnapshotSource {
			return fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}
		}, errors.New("mqtt: invalid broker URL")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := newPlanStore()
				var made atomic.Int32
				b := fakeControlBrokerBridge(slog.New(slog.DiscardHandler), tc.src(t), &fakeClient{}, &made, store)
				if tc.clientErr != nil {
					b.newClient = func(mqtt.Options) (mqttClient, error) { return nil, tc.clientErr }
				}
				b.run(t.Context())
				now := time.Now()
				if v := store.View(now); v.Recovery != control.RecoveryUnavailable {
					t.Errorf("recovery = %s, want unavailable", v.Recovery)
				}
				if store.Want(now).Hold || store.RecoveryClosed() {
					t.Error("an idle bridge left the store holding or recovery closed")
				}
			})
		})
	}
}

func TestMQTTBridgeMockRepublishesOnceAndGoesOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := publisher.NewRecording()
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		b := newMQTTBridge(mockConfig(), "mock", slog.New(slog.DiscardHandler), fixedSource{snap}, Hooks{MQTTPublisher: rec}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		if n := len(rec.Records()); n != 50 {
			t.Fatalf("records after the republish pass = %d, want 50", n)
		}
		cancel()
		<-done
		b.teardown(ctx)
		got := rec.Records()
		if len(got) != 52 {
			t.Fatalf("records after teardown = %d, want 52", len(got))
		}
		for i, want := range []string{"ecoflow-stream/102c5e939dae/device", "ecoflow-stream/102c5e939dae/availability"} {
			r := got[50+i]
			if r.Topic != want || string(r.Payload) != "offline" || !r.Retain {
				t.Errorf("record %d = %s %q retain %v, want %s offline retained", 50+i, r.Topic, r.Payload, r.Retain, want)
			}
		}
	})
}

func TestMQTTTeardownWithoutService(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		fc := &fakeClient{}
		var made atomic.Int32
		b := fakeBrokerBridge(slog.New(slog.NewTextHandler(&logs, nil)), fixedSource{telemetrytest.NeverRead(t)}, fc, &made)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		cancel()
		<-done
		b.teardown(ctx)
		if n := made.Load(); n != 0 {
			t.Errorf("newClient called %d times, want 0", n)
		}
		if got := fc.Calls(); len(got) != 0 {
			t.Errorf("calls = %v, want none", got)
		}
		if logs.Len() != 0 {
			t.Errorf("logs = %q, want none", logs.String())
		}
	})
}

func TestMQTTBridgeNothingBeforeDeviceID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := publisher.NewRecording()
		src := &switchSource{snap: telemetrytest.NeverRead(t)}
		cfg := mockConfig()
		b := newMQTTBridge(cfg, "mock", slog.New(slog.DiscardHandler), src, Hooks{MQTTPublisher: rec}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		time.Sleep(3 * cfg.PollFastInterval)
		synctest.Wait()
		if n := len(rec.Records()); n != 0 {
			t.Fatalf("records before the device ID = %d, want 0", n)
		}
		src.set(telemetrytest.Snapshot(t, time.Now(), nil))
		time.Sleep(cfg.PollFastInterval)
		synctest.Wait()
		if n := len(rec.Records()); n != 50 {
			t.Fatalf("records once the device ID is known = %d, want 50", n)
		}
		cancel()
		<-done
		b.teardown(ctx)
	})
}

func TestMQTTBridgeStatus(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		var made atomic.Int32
		b := fakeBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{}, &fakeClient{}, &made)
		if got, want := b.status(), (server.MQTTStatus{State: "waiting for device identity"}); got != want {
			t.Errorf("status = %+v, want %+v", got, want)
		}
	})
	t.Run("no serial", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			snap := *telemetrytest.Snapshot(t, time.Now(), nil)
			snap.DeviceID = ""
			snap.IdentityRead = true
			var made atomic.Int32
			b := fakeBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{&snap}, &fakeClient{}, &made)
			b.run(t.Context())
			if got, want := b.status(), (server.MQTTStatus{State: "off: device reported no serial number"}); got != want {
				t.Errorf("status = %+v, want %+v", got, want)
			}
		})
	})
	t.Run("broker", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := &fakeClient{}
			fc.connected.Store(true)
			var made atomic.Int32
			b := fakeBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, fc, &made)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { b.run(ctx); close(done) }()
			synctest.Wait()
			for _, tc := range []struct {
				connected bool
				want      string
			}{{true, "connected"}, {false, "disconnected"}} {
				fc.connected.Store(tc.connected)
				got := b.status()
				if got.State != tc.want || got.DeviceID != "102c5e939dae" {
					t.Errorf("connected %t: State, DeviceID = %q, %q, want %q, 102c5e939dae", tc.connected, got.State, got.DeviceID, tc.want)
				}
			}
			cancel()
			<-done
			b.teardown(ctx)
		})
	})
	t.Run("client not built", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := newMQTTBridge(brokerConfig(), "broker", slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, Hooks{}, nil)
			b.newClient = func(mqtt.Options) (mqttClient, error) { return nil, errors.New("mqtt: invalid broker URL") }
			b.run(t.Context())
			if got, want := b.status(), (server.MQTTStatus{State: "disconnected"}); got != want {
				t.Errorf("status = %+v, want %+v", got, want)
			}
		})
	})
	t.Run("mock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := newMQTTBridge(mockConfig(), "mock", slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, Hooks{MQTTPublisher: publisher.NewRecording()}, nil)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { b.run(ctx); close(done) }()
			synctest.Wait()
			got := b.status()
			if got.State != "mock (discarding)" || got.DeviceID != "102c5e939dae" || got.LastPublish.IsZero() {
				t.Errorf("status = %+v, want mock (discarding), 102c5e939dae and a last publish", got)
			}
			cancel()
			<-done
			b.teardown(ctx)
		})
	})
}

// base is the topic base of the synthetic device under the default prefix.
const base = "ecoflow-stream/102c5e939dae"

// logSink is a log destination safe to read while the bridge writes to it.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// records returns the decoded JSON log records whose msg is msg.
func (l *logSink) records(t *testing.T, msg string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	text := l.buf.String()
	l.mu.Unlock()
	var out []map[string]any
	for line := range strings.Lines(text) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// logger returns a JSON logger at Debug writing to l.
func (l *logSink) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// newPlanStore returns a store with the default caps.
func newPlanStore() *control.Store {
	return control.NewStore(control.DefaultLimits(1000, 800))
}

// startControlBridge runs a mock-mode bridge with control on over store in
// the current synctest bubble until its service exists, and returns it with
// a stop function that ends run and tears the bridge down.
func startControlBridge(t *testing.T, logs *logSink, store *control.Store) (*mqttBridge, func()) {
	t.Helper()
	b := newMQTTBridge(mockConfig(), "mock", logs.logger(), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)},
		Hooks{MQTTPublisher: publisher.NewRecording()}, store)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { b.run(ctx); close(done) }()
	synctest.Wait()
	return b, func() {
		cancel()
		<-done
		b.teardown(ctx)
	}
}

// window returns one command window of mode and power from from to until
// (from omitted when zero).
func window(mode string, power int, from, until time.Time) string {
	w := fmt.Sprintf(`{"mode":%q,"power":%d,`, mode, power)
	if !from.IsZero() {
		w += fmt.Sprintf(`"from":%q,`, from.UTC().Format(time.RFC3339))
	}
	return w + fmt.Sprintf(`"until":%q}`, until.UTC().Format(time.RFC3339))
}

// plan returns a plan command or recovered document holding windows.
func plan(windows ...string) []byte {
	return []byte(`{"windows":[` + strings.Join(windows, ",") + `]}`)
}

func TestPlanHandlers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()
		now := time.Now()

		b.deliver(base+"/plan/set", plan(window("charge", 200, time.Time{}, now.Add(time.Hour))), false)
		accepted := logs.records(t, "control plan accepted")
		if len(accepted) != 1 || accepted[0]["level"] != "INFO" || accepted[0]["revision"] != 1.0 ||
			accepted[0]["windows"] != 1.0 || accepted[0]["active"] != true {
			t.Fatalf("accepted logs = %v, want one at INFO with revision 1, windows 1, active true", accepted)
		}
		if !store.Want(now).Hold {
			t.Error("accepted plan holds nothing")
		}

		for _, tc := range []struct {
			name    string
			payload []byte
			reason  string
		}{
			{"overlapping", plan(window("charge", 200, now, now.Add(time.Hour)), window("discharge", 100, now.Add(30*time.Minute), now.Add(2*time.Hour))), "windows 1 and 2 overlap"},
			{"over cap", plan(window("charge", 1020, time.Time{}, now.Add(time.Hour))), "window 1: charge power 1020 W is over the 1000 W limit"},
			{"misspelt", []byte(`{"window":[]}`), `unknown field "window"`},
		} {
			b.deliver(base+"/plan/set", tc.payload, false)
			rejected := logs.records(t, "control plan rejected")
			last := rejected[len(rejected)-1]
			if last["level"] != "WARN" || last["reason"] != tc.reason || last["bytes"] != float64(len(tc.payload)) {
				t.Errorf("%s: rejected log = %v, want WARN with reason %q and bytes %d", tc.name, last, tc.reason, len(tc.payload))
			}
		}
		if n := len(logs.records(t, "control plan rejected")); n != 3 {
			t.Errorf("got %d rejected logs, want 3", n)
		}
		if rev := store.View(now).Plan.Revision; rev != 1 {
			t.Errorf("revision after rejections = %d, want 1", rev)
		}

		b.deliver(base+"/plan/set", plan(), false)
		accepted = logs.records(t, "control plan accepted")
		if len(accepted) != 2 || accepted[1]["revision"] != 2.0 || accepted[1]["windows"] != 0.0 || accepted[1]["active"] != false {
			t.Errorf("cancel logs = %v, want a second accepted with revision 2, windows 0, active false", accepted)
		}

		b.deliver(base+"/plan/set", plan(window("charge", 200, time.Time{}, now.Add(time.Hour))), true)
		ignored := logs.records(t, "control plan command retained; ignored")
		if len(ignored) != 1 || ignored[0]["level"] != "WARN" {
			t.Errorf("retained command logs = %v, want one at WARN", ignored)
		}
		if v := store.View(now); v.Plan.Revision != 2 || len(v.Windows) != 0 {
			t.Errorf("store after a retained command = revision %d, %d windows; want 2, 0", v.Plan.Revision, len(v.Windows))
		}

		b.deliver(base+"/plan/set", plan(), false)
		unchanged := logs.records(t, "control plan unchanged")
		if len(unchanged) != 1 || unchanged[0]["level"] != "DEBUG" || unchanged[0]["revision"] != 2.0 {
			t.Errorf("unchanged logs = %v, want one at DEBUG with revision 2", unchanged)
		}
		if n := len(logs.records(t, "control plan accepted")); n != 2 {
			t.Errorf("an identical re-send logged accepted (%d accepted logs)", n)
		}
	})
}

func TestRecoveryFromRetainedPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()
		now := time.Now()

		doc := []byte(`{"revision":7,"source":"command","windows":[` + window("charge", 200, now, now.Add(time.Hour)) + `],"active":null}`)
		b.deliver(base+"/plan", doc, true)
		recovered := logs.records(t, "control plan recovered")
		if len(recovered) != 1 || recovered[0]["level"] != "INFO" || recovered[0]["revision"] != 1.0 || recovered[0]["windows"] != 1.0 {
			t.Fatalf("recovered logs = %v, want one at INFO with revision 1, windows 1", recovered)
		}
		if v := store.View(now); v.Recovery != control.RecoveryRecovered || !store.RecoveryClosed() {
			t.Fatalf("recovery = %s, closed %v; want recovered, closed", v.Recovery, store.RecoveryClosed())
		}

		other := plan(window("discharge", 400, now, now.Add(2*time.Hour)))
		b.deliver(base+"/plan", other, true)
		b.deliver(base+"/plan", other, false)
		if v := store.View(now); v.Plan.Revision != 1 || v.Plan.Source != control.SourceRecovered || v.Windows[0].Mode != control.Charge {
			t.Errorf("store after later plan messages = %+v, want the recovered plan", v.Plan)
		}
		if n := len(logs.records(t, "control plan recovered")); n != 1 {
			t.Errorf("got %d recovered logs, want 1", n)
		}
	})

	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()
		now := time.Now()

		b.deliver(base+"/plan", plan(window("charge", 1020, now, now.Add(time.Hour))), false)
		if store.RecoveryClosed() {
			t.Fatal("a live plan message closed recovery")
		}
		b.deliver(base+"/plan", plan(window("charge", 1020, now, now.Add(time.Hour))), true)
		discarded := logs.records(t, "control plan recovery discarded")
		if len(discarded) != 1 || discarded[0]["level"] != "WARN" ||
			discarded[0]["reason"] != "window 1: charge power 1020 W is over the 1000 W limit" {
			t.Errorf("discarded logs = %v, want one at WARN with the rule 13 reason", discarded)
		}
		if v := store.View(now); v.Recovery != control.RecoveryDiscarded {
			t.Errorf("recovery = %s, want discarded", v.Recovery)
		}
	})
}

func TestRecoveryTimerClosesAndLogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()

		b.onSubscribed(true)
		time.Sleep(recoveryGrace - time.Nanosecond)
		synctest.Wait()
		if store.RecoveryClosed() {
			t.Fatal("recovery closed before the grace ended")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !store.RecoveryClosed() {
			t.Fatal("recovery still open after the grace")
		}
		none := logs.records(t, "control plan recovery: none")
		if len(none) != 1 || none[0]["level"] != "INFO" {
			t.Fatalf("recovery none logs = %v, want one at INFO", none)
		}

		b.mu.Lock()
		timer := b.recoveryTimer
		b.mu.Unlock()
		b.onSubscribed(true)
		b.mu.Lock()
		again := b.recoveryTimer
		b.mu.Unlock()
		if again != timer {
			t.Error("a granted subscribe after closing started a timer")
		}
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if n := len(logs.records(t, "control plan recovery: none")); n != 1 {
			t.Errorf("got %d recovery none logs, want 1", n)
		}
	})
}

func TestRecoveryUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()
		doc := planDocument(store, fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)})

		b.onSubscribed(false)
		b.onSubscribed(false)
		unavailable := logs.records(t, "control plan recovery unavailable")
		if len(unavailable) != 1 || unavailable[0]["level"] != "ERROR" || unavailable[0]["topic"] != base+"/plan" {
			t.Fatalf("unavailable logs = %v, want one at ERROR with topic %s/plan", unavailable, base)
		}
		if v := store.View(time.Now()); v.Recovery != control.RecoveryUnavailable {
			t.Errorf("recovery = %s, want unavailable", v.Recovery)
		}
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if _, ok := doc(time.Now()); ok || store.RecoveryClosed() {
			t.Fatal("recovery closed, or a plan document offered, while unavailable")
		}

		b.onSubscribed(true)
		if v := store.View(time.Now()); v.Recovery != control.RecoveryPending {
			t.Errorf("recovery after a granted subscribe = %s, want pending", v.Recovery)
		}
		time.Sleep(recoveryGrace)
		synctest.Wait()
		if _, ok := doc(time.Now()); !ok {
			t.Error("no plan document after the grace following a granted subscribe")
		}

		b.onSubscribed(false)
		if n := len(logs.records(t, "control plan recovery unavailable")); n != 1 {
			t.Errorf("a refusal after recovery closed logged unavailable (%d logs)", n)
		}
	})
}

func TestRecoveryRefusalStopsPendingGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()

		b.onSubscribed(true)
		time.Sleep(time.Second)
		b.onSubscribed(false)
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if store.RecoveryClosed() {
			t.Fatal("the grace of an earlier subscribe closed recovery after a refusal")
		}
		b.onSubscribed(true)
		time.Sleep(recoveryGrace)
		synctest.Wait()
		if !store.RecoveryClosed() {
			t.Error("a granted subscribe after the refusal did not start a new grace")
		}
	})
}

func TestRecoveryGraceStopsOnConnectionLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		defer stop()

		b.onSubscribed(true)
		time.Sleep(2 * time.Second)
		b.onConnectionDown()
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if store.RecoveryClosed() {
			t.Fatal("the grace closed recovery while the connection was down")
		}
		if n := len(logs.records(t, "control plan recovery: none")); n != 0 {
			t.Errorf("got %d recovery none logs while offline, want 0", n)
		}

		b.onSubscribed(true)
		time.Sleep(time.Second)
		now := time.Now()
		doc := []byte(`{"revision":3,"source":"command","windows":[` + window("charge", 200, now, now.Add(time.Hour)) + `],"active":null}`)
		b.deliver(base+"/plan", doc, true)
		if v := store.View(now); v.Recovery != control.RecoveryRecovered || len(v.Windows) != 1 {
			t.Fatalf("recovery after reconnect = %s with %d windows, want recovered with 1", v.Recovery, len(v.Windows))
		}
	})

	synctest.Test(t, func(t *testing.T) {
		store := newPlanStore()
		b, stop := startControlBridge(t, &logSink{}, store)
		defer stop()

		b.onSubscribed(true)
		time.Sleep(4 * time.Second)
		b.onConnectionDown()
		b.onSubscribed(true)
		time.Sleep(recoveryGrace - time.Second)
		synctest.Wait()
		if store.RecoveryClosed() {
			t.Fatal("recovery closed less than a grace after the latest granted subscribe")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !store.RecoveryClosed() {
			t.Error("recovery still open a full grace after the latest granted subscribe")
		}
	})
}

func TestMQTTBridgeSubscriptions(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprintf("control %t", on), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var store *control.Store
				if on {
					store = newPlanStore()
				}
				fc := &fakeClient{}
				var made atomic.Int32
				b := fakeControlBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, fc, &made, store)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { b.run(ctx); close(done) }()
				synctest.Wait()
				opts := fc.options()
				cancel()
				<-done
				b.teardown(ctx)

				if !on {
					if len(opts.Subscriptions) != 0 || opts.OnSubscribed != nil || opts.OnConnectionDown != nil {
						t.Errorf("control off: %d subscriptions, OnSubscribed set %v, OnConnectionDown set %v; want none",
							len(opts.Subscriptions), opts.OnSubscribed != nil, opts.OnConnectionDown != nil)
					}
					return
				}
				subs := opts.Subscriptions
				if len(subs) != 2 {
					t.Fatalf("got %d subscriptions, want 2", len(subs))
				}
				for i, want := range []struct {
					topic  string
					retain byte
				}{{base + "/plan/set", 2}, {base + "/plan", 0}} {
					if subs[i].Topic != want.topic || subs[i].RetainHandling != want.retain || subs[i].Handle == nil {
						t.Errorf("subscription %d = %s retain handling %d handler %v, want %s retain handling %d with a handler",
							i, subs[i].Topic, subs[i].RetainHandling, subs[i].Handle != nil, want.topic, want.retain)
					}
				}
				if opts.OnSubscribed == nil || opts.OnConnectionDown == nil {
					t.Errorf("OnSubscribed set %v, OnConnectionDown set %v; want both", opts.OnSubscribed != nil, opts.OnConnectionDown != nil)
				}
				subs[0].Handle(mqtt.Message{Topic: base + "/plan/set", Payload: plan(window("charge", 200, time.Time{}, time.Now().Add(time.Hour)))})
				if !store.Want(time.Now()).Hold || store.View(time.Now()).Plan.Source != control.SourceCommand {
					t.Error("the plan/set handler did not reach the store")
				}
			})
		})
	}
}

func TestMQTTBridgeMockOnInbound(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprintf("control %t", on), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var store *control.Store
				if on {
					store = newPlanStore()
				}
				var (
					calls       int
					serviceSeen bool
					deliver     func(string, []byte, bool)
					b           *mqttBridge
				)
				hooks := Hooks{
					MQTTPublisher: publisher.NewRecording(),
					OnInbound: func(d func(string, []byte, bool)) {
						calls++
						deliver = d
						b.mu.Lock()
						serviceSeen = b.svc != nil
						b.mu.Unlock()
					},
				}
				b = newMQTTBridge(mockConfig(), "mock", slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, hooks, store)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { b.run(ctx); close(done) }()
				synctest.Wait()
				defer func() {
					cancel()
					<-done
					b.teardown(ctx)
				}()

				if !on {
					if calls != 0 {
						t.Errorf("OnInbound called %d times with control off, want 0", calls)
					}
					return
				}
				if calls != 1 || !serviceSeen {
					t.Fatalf("OnInbound called %d times, service existed %v; want once, after the service", calls, serviceSeen)
				}
				deliver(base+"/plan/set", plan(window("charge", 200, time.Time{}, time.Now().Add(time.Hour))), false)
				if !store.Want(time.Now()).Hold {
					t.Error("a plan delivered through OnInbound holds nothing")
				}
			})
		})
	}
}

func TestMQTTTeardownStopsRecoveryTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logSink{}
		store := newPlanStore()
		b, stop := startControlBridge(t, logs, store)
		b.onSubscribed(true)
		time.Sleep(time.Second)
		stop()
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if n := len(logs.records(t, "control plan recovery: none")); n != 0 {
			t.Errorf("got %d recovery none logs after teardown, want 0", n)
		}
		if store.RecoveryClosed() {
			t.Error("recovery closed after teardown")
		}
		b.onSubscribed(true)
		time.Sleep(2 * recoveryGrace)
		synctest.Wait()
		if store.RecoveryClosed() {
			t.Error("a subscribe after teardown started a timer")
		}
	})
}

// planCalls returns the recorded publishes on the plan topic.
func planCalls(fc *fakeClient) []string {
	var out []string
	for _, c := range fc.Calls() {
		if strings.HasPrefix(c, "publish "+base+"/plan ") {
			out = append(out, c)
		}
	}
	return out
}

func TestPlanDocumentNotPublishedBeforeRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newPlanStore()
		fc := &fakeClient{}
		fc.connected.Store(true)
		var made atomic.Int32
		b := fakeControlBrokerBridge(slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, fc, &made, store)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		defer func() {
			cancel()
			<-done
			b.teardown(ctx)
		}()

		fc.fire()
		synctest.Wait()
		if got := planCalls(fc); len(got) != 0 {
			t.Fatalf("plan published before recovery: %v", got)
		}
		if n := len(fc.Calls()); n < 47 {
			t.Fatalf("the republish pass made %d calls, want at least 47", n)
		}

		b.onSubscribed(false)
		fc.fire()
		synctest.Wait()
		if got := planCalls(fc); len(got) != 0 {
			t.Fatalf("plan published while recovery is unavailable: %v", got)
		}

		b.onSubscribed(true)
		time.Sleep(recoveryGrace)
		synctest.Wait()
		time.Sleep(b.cfg.PollFastInterval)
		synctest.Wait()
		got := planCalls(fc)
		if len(got) != 1 || !strings.Contains(got[0], `"revision":0`) || !strings.Contains(got[0], `"source":"none"`) {
			t.Fatalf("plan publishes after recovery = %v, want one plan document", got)
		}
		fc.mu.Lock()
		unretained := slices.Clone(fc.unretained)
		fc.mu.Unlock()
		if slices.Contains(unretained, base+"/plan") {
			t.Error("plan document published without retain")
		}
	})
}
