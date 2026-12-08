package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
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
// as "cancelled <topic>".
type fakeClient struct {
	mu          sync.Mutex
	calls       []string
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

func (f *fakeClient) Publish(ctx context.Context, topic string, payload []byte, _ bool) error {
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

// fakeBrokerBridge returns a broker-mode bridge on src whose newClient
// hands out fc and counts its calls in made.
func fakeBrokerBridge(log *slog.Logger, src publisher.SnapshotSource, fc *fakeClient, made *atomic.Int32) *mqttBridge {
	b := newMQTTBridge(brokerConfig(), "broker", log, src, Hooks{})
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
	if b := newMQTTBridge(&config.Config{Mode: config.ModeLive}, "off", slog.New(slog.DiscardHandler), fixedSource{}, Hooks{}); b != nil {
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
		if n := len(fc.Calls()); n != 39 {
			t.Fatalf("calls before teardown = %d, want 39 (connect and 38 discovery)", n)
		}
		b.teardown(ctx)
		want := []string{"stophooks",
			"cancelled ecoflow-stream/102c5e939dae/availability",
			"publish ecoflow-stream/102c5e939dae/device offline",
			"publish ecoflow-stream/102c5e939dae/availability offline",
			"disconnect"}
		if got := fc.Calls()[39:]; !slices.Equal(got, want) {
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

func TestMQTTBridgeMockRepublishesOnceAndGoesOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := publisher.NewRecording()
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		b := newMQTTBridge(mockConfig(), "mock", slog.New(slog.DiscardHandler), fixedSource{snap}, Hooks{MQTTPublisher: rec})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { b.run(ctx); close(done) }()
		synctest.Wait()
		if n := len(rec.Records()); n != 41 {
			t.Fatalf("records after the republish pass = %d, want 41", n)
		}
		cancel()
		<-done
		b.teardown(ctx)
		got := rec.Records()
		if len(got) != 43 {
			t.Fatalf("records after teardown = %d, want 43", len(got))
		}
		for i, want := range []string{"ecoflow-stream/102c5e939dae/device", "ecoflow-stream/102c5e939dae/availability"} {
			r := got[41+i]
			if r.Topic != want || string(r.Payload) != "offline" || !r.Retain {
				t.Errorf("record %d = %s %q retain %v, want %s offline retained", 41+i, r.Topic, r.Payload, r.Retain, want)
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
		b := newMQTTBridge(cfg, "mock", slog.New(slog.DiscardHandler), src, Hooks{MQTTPublisher: rec})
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
		if n := len(rec.Records()); n != 41 {
			t.Fatalf("records once the device ID is known = %d, want 41", n)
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
			b := newMQTTBridge(brokerConfig(), "broker", slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, Hooks{})
			b.newClient = func(mqtt.Options) (mqttClient, error) { return nil, errors.New("mqtt: invalid broker URL") }
			b.run(t.Context())
			if got, want := b.status(), (server.MQTTStatus{State: "disconnected"}); got != want {
				t.Errorf("status = %+v, want %+v", got, want)
			}
		})
	})
	t.Run("mock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := newMQTTBridge(mockConfig(), "mock", slog.New(slog.DiscardHandler), fixedSource{telemetrytest.Snapshot(t, time.Now(), nil)}, Hooks{MQTTPublisher: publisher.NewRecording()})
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
