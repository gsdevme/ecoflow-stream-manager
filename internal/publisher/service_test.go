package publisher_test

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

	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

// deviceID is the device ID of telemetrytest.Serial.
const deviceID = "102c5e939dae"

// source is a snapshot source a test can change.
type source struct {
	p atomic.Pointer[telemetry.Snapshot]
}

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

// fail makes the next n publishes to topic fail.
func (f *flaky) fail(topic string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fails[topic] = n
}

// newFlaky returns a flaky publisher that fails nothing yet.
func newFlaky() *flaky {
	return &flaky{Recording: publisher.NewRecording(), fails: map[string]int{}}
}

// publishFunc adapts a function to publisher.Publisher.
type publishFunc func(ctx context.Context, topic string, payload []byte, retain bool) error

func (f publishFunc) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	return f(ctx, topic, payload, retain)
}

// logBuffer is a log sink safe to read while the service writes to it.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// harness is one service under test with its source, publisher and log.
type harness struct {
	svc  *publisher.Service
	src  *source
	pub  *flaky
	logs *logBuffer
	cfg  homeassistant.Config
}

// testConfig is the Home Assistant config of the synthetic installation.
func testConfig() homeassistant.Config {
	return homeassistant.Config{
		DiscoveryPrefix: "homeassistant",
		TopicPrefix:     "ecoflow-stream",
		DeviceID:        telemetry.DeviceID(telemetrytest.Serial),
		ObjectIDPrefix:  "ecoflow_stream",
	}
}

// debugLogger returns a JSON logger at Debug writing to w.
func debugLogger(w *logBuffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// newHarness builds a broker-mode service on a ready synthetic snapshot
// taken now, connected unless connected says otherwise, with control off and
// no plan document.
func newHarness(t *testing.T, connected func() bool) *harness {
	t.Helper()
	return newControlHarness(t, connected, false, nil)
}

// newControlHarness is newHarness with Config.Control set to control and
// Options.Plan set to plan.
func newControlHarness(t *testing.T, connected func() bool, control bool, plan func(time.Time) ([]byte, bool)) *harness {
	t.Helper()
	if connected == nil {
		connected = func() bool { return true }
	}
	h := &harness{src: &source{}, pub: newFlaky(), logs: &logBuffer{}, cfg: testConfig()}
	h.cfg.Control = control
	h.src.p.Store(telemetrytest.Snapshot(t, time.Now(), nil))
	h.svc = publisher.NewService(publisher.Options{
		Publisher: h.pub,
		Config:    h.cfg,
		Source:    h.src,
		Log:       debugLogger(h.logs),
		Mode:      publisher.ModeBroker,
		Connected: connected,
		Plan:      plan,
	})
	return h
}

// serviceOn builds a connected broker-mode service like h's on pub.
func (h *harness) serviceOn(pub publisher.Publisher) *publisher.Service {
	return publisher.NewService(publisher.Options{
		Publisher: pub,
		Config:    h.cfg,
		Source:    h.src,
		Log:       debugLogger(h.logs),
		Mode:      publisher.ModeBroker,
		Connected: func() bool { return true },
	})
}

// topicsOf returns the topic of each record, in order.
func topicsOf(recs []publisher.Record) []string {
	topics := make([]string, len(recs))
	for i, r := range recs {
		topics[i] = r.Topic
	}
	return topics
}

// payloadsOn returns the payloads published to topic, in order.
func payloadsOn(recs []publisher.Record, topic string) []string {
	var out []string
	for _, r := range recs {
		if r.Topic == topic {
			out = append(out, string(r.Payload))
		}
	}
	return out
}

// discoveryTopics returns every discovery topic of cfg in entity order.
func discoveryTopics(cfg homeassistant.Config) []string {
	var out []string
	for _, e := range homeassistant.Entities() {
		out = append(out, cfg.DiscoveryTopic(e.Component, e.Key))
	}
	return out
}

// controlRemovalTopics returns the topics of the control removal: each control
// discovery topic in table order, then the plan topic.
func controlRemovalTopics(cfg homeassistant.Config) []string {
	var out []string
	for _, e := range homeassistant.ControlEntities() {
		out = append(out, cfg.DiscoveryTopic(e.Component, e.Key))
	}
	return append(out, cfg.PlanTopic())
}

// logsWith returns the decoded JSON log records whose msg is msg.
func logsWith(t *testing.T, logs *logBuffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(logs.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// count returns how many log records have msg msg.
func count(t *testing.T, logs *logBuffer, msg string) int {
	t.Helper()
	return len(logsWith(t, logs, msg))
}

// wantFullPass checks recs is one full pass: every discovery config, then,
// when removal is set (a republish pass with control off), the 9 empty
// control removal records, then bridge online, device online and the state
// document, all retained.
func wantFullPass(t *testing.T, cfg homeassistant.Config, recs []publisher.Record, removal bool) {
	t.Helper()
	disc := discoveryTopics(cfg)
	if len(disc) != 38 {
		t.Fatalf("got %d entities, want 38", len(disc))
	}
	want := disc
	if removal {
		want = append(want, controlRemovalTopics(cfg)...)
	}
	n := len(want)
	want = append(want, cfg.AvailabilityTopic(), cfg.DeviceAvailabilityTopic(), cfg.StateTopic())
	if got := topicsOf(recs); !slices.Equal(got, want) {
		t.Fatalf("topics =\n%v\nwant\n%v", got, want)
	}
	for _, r := range recs[len(disc):n] {
		if len(r.Payload) != 0 {
			t.Errorf("removal %s payload = %q, want empty", r.Topic, r.Payload)
		}
	}
	if got := string(recs[n].Payload); got != homeassistant.Online {
		t.Errorf("bridge payload = %q, want online", got)
	}
	if got := string(recs[n+1].Payload); got != homeassistant.Online {
		t.Errorf("device payload = %q, want online", got)
	}
	for _, r := range recs {
		if !r.Retain {
			t.Errorf("%s published without retain", r.Topic)
		}
	}
}

func TestRepublishOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		h.svc.Republish(t.Context())
		recs := h.pub.Records()
		if len(recs) != 50 {
			t.Fatalf("got %d records, want 50", len(recs))
		}
		wantFullPass(t, h.cfg, recs, true)
	})
}

func TestRepublishStopsWhenContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		h.svc.Republish(ctx)
		if recs := h.pub.Records(); len(recs) != 0 {
			t.Fatalf("pre-cancelled pass published %v", topicsOf(recs))
		}

		ctx, cancel = context.WithCancel(t.Context())
		defer cancel()
		rec := publisher.NewRecording()
		svc := h.serviceOn(publishFunc(func(ctx context.Context, topic string, payload []byte, retain bool) error {
			err := rec.Publish(ctx, topic, payload, retain)
			if len(rec.Records()) == 3 {
				cancel()
			}
			return err
		}))
		svc.Republish(ctx)
		recs := rec.Records()
		if len(recs) != 3 {
			t.Fatalf("got %d records, want 3: %v", len(recs), topicsOf(recs))
		}
		for _, topic := range []string{h.cfg.AvailabilityTopic(), h.cfg.DeviceAvailabilityTopic()} {
			if slices.Contains(payloadsOn(recs, topic), homeassistant.Online) {
				t.Errorf("cancelled pass published online on %s", topic)
			}
		}
	})
}

func TestRepublishContinuesPastFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		failing := h.cfg.DiscoveryTopic(homeassistant.Sensor, "battery_power")
		h.pub.fail(failing, 1)
		h.svc.Republish(t.Context())

		want := slices.Concat(discoveryTopics(h.cfg), controlRemovalTopics(h.cfg),
			[]string{h.cfg.AvailabilityTopic(), h.cfg.DeviceAvailabilityTopic(), h.cfg.StateTopic()})
		want = slices.DeleteFunc(want, func(topic string) bool { return topic == failing })
		if got := topicsOf(h.pub.Records()); !slices.Equal(got, want) {
			t.Fatalf("topics =\n%v\nwant\n%v", got, want)
		}
		if len(want) != 49 {
			t.Fatalf("want %d topics, expected 49", len(want))
		}
		failed := logsWith(t, h.logs, "mqtt publish failed")
		if len(failed) != 1 {
			t.Fatalf("got %d 'mqtt publish failed' logs, want 1", len(failed))
		}
		if failed[0]["level"] != "WARN" || failed[0]["topic"] != failing || failed[0]["err"] != errBroker.Error() {
			t.Errorf("failure log = %v", failed[0])
		}
		st := h.svc.Status()
		if st.Failures != 1 || st.LastError != "broker said no" {
			t.Errorf("Status = %+v, want Failures 1, LastError %q", st, "broker said no")
		}
	})
}

func TestTickPublishesStateOnlyOnChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx, now := t.Context(), time.Now()
		h.svc.Republish(ctx)
		n := len(h.pub.Records())
		for range 3 {
			h.svc.Tick(ctx, now)
		}
		if recs := h.pub.Records()[n:]; len(recs) != 0 {
			t.Fatalf("unchanged ticks published %v", topicsOf(recs))
		}

		h.src.p.Store(telemetrytest.Snapshot(t, now, map[string]stream.Value{"system_soc": {Int: 80}}))
		h.svc.Tick(ctx, now)
		recs := h.pub.Records()[n:]
		if len(recs) != 1 || recs[0].Topic != h.cfg.StateTopic() {
			t.Fatalf("tick published %v, want only the state topic", topicsOf(recs))
		}
		if !bytes.Contains(recs[0].Payload, []byte(`"battery_soc":80`)) {
			t.Errorf("state = %s, want battery_soc 80", recs[0].Payload)
		}
	})
}

func TestTickDeviceAvailabilityTransitions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx := t.Context()
		h.svc.Republish(ctx)
		time.Sleep(16 * time.Second)
		for range 3 {
			h.svc.Tick(ctx, time.Now())
		}
		h.src.p.Store(telemetrytest.Snapshot(t, time.Now(), nil))
		h.svc.Tick(ctx, time.Now())

		got := payloadsOn(h.pub.Records(), h.cfg.DeviceAvailabilityTopic())
		if want := []string{"online", "offline", "online"}; !slices.Equal(got, want) {
			t.Errorf("device payloads = %v, want %v", got, want)
		}
	})
}

func TestTickSkipsWhileDisconnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var up atomic.Bool
		h := newHarness(t, up.Load)
		ctx := t.Context()
		for range 3 {
			h.svc.Tick(ctx, time.Now())
		}
		if recs := h.pub.Records(); len(recs) != 0 {
			t.Fatalf("disconnected ticks published %v", topicsOf(recs))
		}
		if st := h.svc.Status(); st.Failures != 0 || st.Connected {
			t.Errorf("Status = %+v, want Failures 0, Connected false", st)
		}

		up.Store(true)
		h.svc.Tick(ctx, time.Now())
		recs := h.pub.Records()
		if len(recs) != 41 {
			t.Fatalf("got %d records, want 41", len(recs))
		}
		wantFullPass(t, h.cfg, recs, false)
	})
}

func TestTickRetriesFailedPublishAndCountsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx := t.Context()
		h.pub.fail(h.cfg.StateTopic(), 1)
		h.svc.Republish(ctx)
		if _, ok := h.pub.Last(h.cfg.StateTopic()); ok {
			t.Fatal("failed state publish was recorded")
		}
		if st := h.svc.Status(); st.Failures != 1 {
			t.Fatalf("Failures = %d, want 1", st.Failures)
		}

		h.svc.Tick(ctx, time.Now())
		if _, ok := h.pub.Last(h.cfg.StateTopic()); !ok {
			t.Fatal("tick did not retry the state")
		}
		if n := count(t, h.logs, "mqtt publish failed"); n != 1 {
			t.Errorf("got %d 'mqtt publish failed' logs, want 1", n)
		}
		recovered := logsWith(t, h.logs, "mqtt publish recovered")
		if len(recovered) != 1 || recovered[0]["failures"] != 1.0 || recovered[0]["level"] != "INFO" {
			t.Errorf("recovered logs = %v, want one at INFO with failures 1", recovered)
		}
		st := h.svc.Status()
		if st.Failures != 1 {
			t.Errorf("Failures = %d, want 1", st.Failures)
		}
		if !st.LastPublish.Equal(time.Now()) {
			t.Errorf("LastPublish = %v, want %v", st.LastPublish, time.Now())
		}
	})
}

func TestFailureLoggedByTransition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx := t.Context()
		h.pub.fail(h.cfg.StateTopic(), 3)
		h.svc.Republish(ctx)
		for range 3 {
			h.svc.Tick(ctx, time.Now())
		}
		if got := payloadsOn(h.pub.Records(), h.cfg.StateTopic()); len(got) != 1 {
			t.Fatalf("got %d state records, want 1", len(got))
		}
		if n := count(t, h.logs, "mqtt publish failed"); n != 1 {
			t.Errorf("got %d 'mqtt publish failed' logs, want 1", n)
		}
		recovered := logsWith(t, h.logs, "mqtt publish recovered")
		if len(recovered) != 1 || recovered[0]["failures"] != 3.0 {
			t.Errorf("recovered logs = %v, want one with failures 3", recovered)
		}
		if st := h.svc.Status(); st.Failures != 3 {
			t.Errorf("Failures = %d, want 3", st.Failures)
		}
	})
}

func TestTickRetriesBridgeOnline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx := t.Context()
		h.pub.fail(h.cfg.AvailabilityTopic(), 1)
		h.svc.Republish(ctx)
		if got := payloadsOn(h.pub.Records(), h.cfg.AvailabilityTopic()); len(got) != 0 {
			t.Fatalf("bridge records after a failed pass = %v, want none", got)
		}
		h.svc.Tick(ctx, time.Now())
		if got := payloadsOn(h.pub.Records(), h.cfg.AvailabilityTopic()); !slices.Equal(got, []string{"online"}) {
			t.Fatalf("bridge records after a tick = %v, want [online]", got)
		}
		h.svc.Tick(ctx, time.Now())
		if got := payloadsOn(h.pub.Records(), h.cfg.AvailabilityTopic()); len(got) != 1 {
			t.Errorf("bridge records after a second tick = %v, want one", got)
		}
	})
}

func TestTickRetriesAfterFailedRepublish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		topic func(homeassistant.Config) string
	}{
		{"device", homeassistant.Config.DeviceAvailabilityTopic},
		{"state", homeassistant.Config.StateTopic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, nil)
				ctx := t.Context()
				topic := tc.topic(h.cfg)
				h.svc.Republish(ctx)
				h.pub.fail(topic, 1)
				h.svc.Republish(ctx)
				if got := payloadsOn(h.pub.Records(), topic); len(got) != 1 {
					t.Fatalf("records on %s after the failed pass = %d, want 1", topic, len(got))
				}

				h.svc.Tick(ctx, time.Now())
				got := payloadsOn(h.pub.Records(), topic)
				if len(got) != 2 || got[1] != got[0] {
					t.Fatalf("records on %s after a tick = %q, want the first republished", topic, got)
				}
			})
		})
	}
}

func TestCancelledPublishNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		rec := publisher.NewRecording()
		svc := h.serviceOn(publishFunc(func(ctx context.Context, topic string, payload []byte, retain bool) error {
			if topic == h.cfg.StateTopic() {
				<-ctx.Done()
				return ctx.Err()
			}
			return rec.Publish(ctx, topic, payload, retain)
		}))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			svc.Republish(ctx)
			close(done)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("Republish did not return after its context was cancelled")
		}
		if st := svc.Status(); st.Failures != 0 {
			t.Errorf("Failures after a cancelled publish = %d, want 0", st.Failures)
		}
		if n := count(t, h.logs, "mqtt publish failed"); n != 0 {
			t.Errorf("got %d 'mqtt publish failed' logs after a cancelled publish, want 0", n)
		}

		start := time.Now()
		svc.Republish(t.Context())
		if took := time.Since(start); took != publisher.PublishTimeout {
			t.Errorf("pass took %v, want %v", took, publisher.PublishTimeout)
		}
		if st := svc.Status(); st.Failures != 1 {
			t.Errorf("Failures after a timed-out publish = %d, want 1", st.Failures)
		}
		if n := count(t, h.logs, "mqtt publish failed"); n != 1 {
			t.Errorf("got %d 'mqtt publish failed' logs after a timeout, want 1", n)
		}
	})
}

func TestTickRepublishesDiscoveryOnFirmwareChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		ctx, now := t.Context(), time.Now()
		h.svc.Republish(ctx)
		n := len(h.pub.Records())
		h.svc.Tick(ctx, now)
		if recs := h.pub.Records()[n:]; len(recs) != 0 {
			t.Fatalf("tick on the same snapshot published %v", topicsOf(recs))
		}

		h.src.p.Store(telemetrytest.Snapshot(t, now, map[string]stream.Value{"firmware_version": {Int: 0x01010723}}))
		h.svc.Tick(ctx, now)
		recs := h.pub.Records()[n:]
		want := append(discoveryTopics(h.cfg), h.cfg.StateTopic())
		if got := topicsOf(recs); !slices.Equal(got, want) {
			t.Fatalf("topics =\n%v\nwant\n%v", got, want)
		}
		for _, r := range recs[:38] {
			if !bytes.Contains(r.Payload, []byte(`"sw_version":"1.1.7.35"`)) {
				t.Errorf("%s lacks the new sw_version: %s", r.Topic, r.Payload)
			}
		}

		n = len(h.pub.Records())
		h.svc.Tick(ctx, now)
		if recs := h.pub.Records()[n:]; len(recs) != 0 {
			t.Errorf("tick after rediscovery published %v", topicsOf(recs))
		}
	})
}

func TestChangedDeviceIDIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		otherID := telemetry.DeviceID("ES22SYNTH0000002")
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		snap.DeviceID = otherID
		h.src.p.Store(snap)
		for range 2 {
			h.svc.Tick(t.Context(), time.Now())
		}

		changed := logsWith(t, h.logs, "device id changed; restart to rediscover")
		if len(changed) != 1 {
			t.Fatalf("got %d 'device id changed' logs, want 1", len(changed))
		}
		if changed[0]["level"] != "ERROR" || changed[0]["id"] != deviceID || changed[0]["new_id"] != otherID {
			t.Errorf("changed log = %v", changed[0])
		}
		recs := h.pub.Records()
		if len(recs) == 0 {
			t.Fatal("nothing published under the configured ID")
		}
		for _, r := range recs {
			if !strings.Contains(r.Topic, deviceID) || strings.Contains(r.Topic, otherID) {
				t.Errorf("topic %s does not hold the configured ID only", r.Topic)
			}
		}
	})
}

func TestOfflineOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		h.svc.Republish(t.Context())
		if err := h.svc.Offline(t.Context()); err != nil {
			t.Fatalf("Offline: %v", err)
		}
		recs := h.pub.Records()
		last := recs[len(recs)-2:]
		want := []publisher.Record{
			{Topic: h.cfg.DeviceAvailabilityTopic(), Payload: []byte("offline"), Retain: true},
			{Topic: h.cfg.AvailabilityTopic(), Payload: []byte("offline"), Retain: true},
		}
		for i := range want {
			if last[i].Topic != want[i].Topic || string(last[i].Payload) != string(want[i].Payload) || last[i].Retain != want[i].Retain {
				t.Errorf("record %d = %s %q retain %v, want %s %q retained", i, last[i].Topic, last[i].Payload, last[i].Retain, want[i].Topic, want[i].Payload)
			}
		}
	})
}

func TestOfflineGivesUpWhileAPassHoldsTheSemaphore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		rec := publisher.NewRecording()
		release := make(chan struct{})
		svc := h.serviceOn(publishFunc(func(_ context.Context, topic string, payload []byte, retain bool) error {
			<-release
			return rec.Publish(context.Background(), topic, payload, retain)
		}))
		done := make(chan struct{})
		go func() {
			svc.Republish(context.Background())
			close(done)
		}()
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		err := svc.Offline(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Offline = %v, want %v", err, context.DeadlineExceeded)
		}
		if took := time.Since(start); took != 5*time.Second {
			t.Errorf("Offline took %v, want 5s", took)
		}
		if recs := rec.Records(); len(recs) != 0 {
			t.Errorf("recorded %v while the pass was blocked", topicsOf(recs))
		}
		close(release)
		<-done
		synctest.Wait()
	})
}

func TestOfflineAfterCancelledPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		rec := publisher.NewRecording()
		svc := h.serviceOn(publishFunc(func(ctx context.Context, topic string, payload []byte, retain bool) error {
			if topic == h.cfg.AvailabilityTopic() && string(payload) == homeassistant.Online {
				<-ctx.Done()
				return ctx.Err()
			}
			return rec.Publish(ctx, topic, payload, retain)
		}))
		hookCtx, cancelHook := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			svc.Republish(hookCtx)
			close(done)
		}()
		synctest.Wait()
		cancelHook()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := svc.Offline(ctx); err != nil {
			t.Fatalf("Offline: %v", err)
		}
		<-done
		recs := rec.Records()
		last := recs[len(recs)-2:]
		if last[0].Topic != h.cfg.DeviceAvailabilityTopic() || string(last[0].Payload) != "offline" ||
			last[1].Topic != h.cfg.AvailabilityTopic() || string(last[1].Payload) != "offline" {
			t.Errorf("last two records = %s %q, %s %q; want device then bridge offline",
				last[0].Topic, last[0].Payload, last[1].Topic, last[1].Payload)
		}
		for _, topic := range []string{h.cfg.AvailabilityTopic(), h.cfg.DeviceAvailabilityTopic()} {
			if slices.Contains(payloadsOn(recs, topic), homeassistant.Online) {
				t.Errorf("online recorded on %s", topic)
			}
		}
	})
}

func TestStatusDoesNotWaitForPublish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		release := make(chan struct{})
		svc := h.serviceOn(publishFunc(func(context.Context, string, []byte, bool) error {
			<-release
			return nil
		}))
		done := make(chan struct{})
		go func() {
			svc.Republish(t.Context())
			close(done)
		}()
		synctest.Wait()

		got := make(chan publisher.Status, 1)
		go func() { got <- svc.Status() }()
		synctest.Wait()
		select {
		case st := <-got:
			if st.Mode != "broker" || st.DeviceID != deviceID {
				t.Errorf("Status = %+v, want Mode broker, DeviceID %s", st, deviceID)
			}
		default:
			t.Error("Status waited for the blocked publish")
		}
		close(release)
		<-done
		synctest.Wait()
	})
}

func TestStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		src := &source{}
		src.p.Store(telemetrytest.Snapshot(t, time.Now(), nil))
		pub := newFlaky()
		svc := publisher.NewService(publisher.Options{Publisher: pub, Config: cfg, Source: src, Mode: publisher.ModeMock})

		want := publisher.Status{Mode: "mock", Connected: true, DeviceID: deviceID}
		if st := svc.Status(); st != want {
			t.Errorf("Status = %+v, want %+v", st, want)
		}

		pub.fail(cfg.StateTopic(), 1)
		failedAt := time.Now()
		svc.Republish(t.Context())
		time.Sleep(time.Second)
		okAt := time.Now()
		svc.Tick(t.Context(), okAt)

		want.Failures, want.LastError, want.LastErrorAt, want.LastPublish = 1, "broker said no", failedAt, okAt
		if st := svc.Status(); st != want {
			t.Errorf("Status = %+v, want %+v", st, want)
		}
	})
}

func TestRunTicksAtInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		h.svc.Republish(t.Context())
		n := len(h.pub.Records())

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			h.svc.Run(ctx, 5*time.Second)
			close(done)
		}()
		h.src.p.Store(telemetrytest.Snapshot(t, time.Now(), map[string]stream.Value{"system_soc": {Int: 80}}))
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if recs := h.pub.Records()[n:]; len(recs) != 1 || recs[0].Topic != h.cfg.StateTopic() {
			t.Errorf("one interval published %v, want one state record", topicsOf(recs))
		}

		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("Run did not return after its context ended")
		}
	})
}

// awaitResult is what AwaitDeviceID returned.
type awaitResult struct {
	id  string
	err error
}

// await runs AwaitDeviceID in a goroutine and delivers its result.
func await(ctx context.Context, src publisher.SnapshotSource) <-chan awaitResult {
	got := make(chan awaitResult, 1)
	go func() {
		id, err := publisher.AwaitDeviceID(ctx, src, 5*time.Second)
		got <- awaitResult{id, err}
	}()
	return got
}

func TestAwaitDeviceID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{}
		src.p.Store(telemetrytest.NeverRead(t))
		got := await(t.Context(), src)
		time.Sleep(15 * time.Second)
		synctest.Wait()
		select {
		case r := <-got:
			t.Fatalf("AwaitDeviceID returned %q, %v before an identity read", r.id, r.err)
		default:
		}

		src.p.Store(telemetrytest.Snapshot(t, time.Now(), nil))
		time.Sleep(5 * time.Second)
		synctest.Wait()
		select {
		case r := <-got:
			if r.id != deviceID || r.err != nil {
				t.Errorf("AwaitDeviceID = %q, %v; want %q, nil", r.id, r.err, deviceID)
			}
		default:
			t.Fatal("AwaitDeviceID did not return after the next interval")
		}
	})
}

func TestAwaitDeviceIDNoSerial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		snap.DeviceID = ""
		src := &source{}
		src.p.Store(snap)
		start := time.Now()
		id, err := publisher.AwaitDeviceID(t.Context(), src, 5*time.Second)
		if id != "" || !errors.Is(err, publisher.ErrNoSerial) {
			t.Errorf("AwaitDeviceID = %q, %v; want \"\", ErrNoSerial", id, err)
		}
		if took := time.Since(start); took != 0 {
			t.Errorf("AwaitDeviceID took %v, want an immediate return", took)
		}
	})
}

func TestAwaitDeviceIDContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{}
		src.p.Store(telemetrytest.NeverRead(t))
		ctx, cancel := context.WithCancel(t.Context())
		got := await(ctx, src)
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case r := <-got:
			if r.id != "" || !errors.Is(r.err, context.Canceled) {
				t.Errorf("AwaitDeviceID = %q, %v; want \"\", context.Canceled", r.id, r.err)
			}
		default:
			t.Fatal("AwaitDeviceID did not return after its context was cancelled")
		}
	})
}

func TestNilSnapshotPublishesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		h.src.p.Store(nil)
		h.svc.Republish(t.Context())
		h.svc.Tick(t.Context(), time.Now())
		if recs := h.pub.Records(); len(recs) != 0 {
			t.Errorf("published %v with no snapshot", topicsOf(recs))
		}
		if st := h.svc.Status(); st.Failures != 0 {
			t.Errorf("Failures = %d, want 0", st.Failures)
		}

		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		if id, err := publisher.AwaitDeviceID(ctx, h.src, 5*time.Second); id != "" || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("AwaitDeviceID on no snapshot = %q, %v; want \"\", DeadlineExceeded", id, err)
		}
	})
}

func TestNoSerialInPayloadsOrLogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &logBuffer{}
		src := &source{}
		src.p.Store(telemetrytest.Snapshot(t, time.Now(), nil))
		svc := publisher.NewService(publisher.Options{
			Publisher: publisher.Discard{Log: debugLogger(logs)},
			Config:    testConfig(),
			Source:    src,
			Log:       debugLogger(logs),
			Mode:      publisher.ModeMock,
		})
		svc.Republish(t.Context())
		svc.Tick(t.Context(), time.Now())
		if err := svc.Offline(t.Context()); err != nil {
			t.Fatalf("Offline: %v", err)
		}
		if n := count(t, logs, "mqtt discard"); n != 52 {
			t.Errorf("got %d 'mqtt discard' logs, want 52", n)
		}
		text := logs.String() + fmt.Sprint(svc.Status())
		for _, bad := range []string{"SYNTH0000001", "ES22X"} {
			if strings.Contains(text, bad) {
				t.Errorf("log or status contains %q", bad)
			}
		}
	})
}

// planSource is an Options.Plan function a test can change: it returns the
// current payload, or not ok while the payload is nil.
type planSource struct {
	mu      sync.Mutex
	payload []byte
}

func (p *planSource) set(payload string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.payload = []byte(payload)
}

func (p *planSource) plan(time.Time) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.payload, p.payload != nil
}

func TestRepublishPublishesPlanAfterState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t, nil, true, func(time.Time) ([]byte, bool) { return []byte("P"), true })
		h.svc.Republish(t.Context())
		recs := h.pub.Records()
		if len(recs) != 50 {
			t.Fatalf("got %d records, want 50: %v", len(recs), topicsOf(recs))
		}
		if got := recs[48].Topic; got != h.cfg.StateTopic() {
			t.Errorf("record 48 = %s, want the state topic", got)
		}
		last := recs[49]
		if last.Topic != h.cfg.PlanTopic() || string(last.Payload) != "P" || !last.Retain {
			t.Errorf("last record = %s %q retain %v, want %s \"P\" retained", last.Topic, last.Payload, last.Retain, h.cfg.PlanTopic())
		}
	})
}

func TestTickPublishesPlanOnChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ps := &planSource{}
		ps.set("P1")
		h := newControlHarness(t, nil, true, ps.plan)
		ctx, now := t.Context(), time.Now()
		h.svc.Republish(ctx)
		n := len(h.pub.Records())
		h.svc.Tick(ctx, now)
		if recs := h.pub.Records()[n:]; len(recs) != 0 {
			t.Fatalf("tick with an unchanged plan published %v", topicsOf(recs))
		}

		ps.set("P2")
		h.svc.Tick(ctx, now)
		recs := h.pub.Records()[n:]
		if len(recs) != 1 || recs[0].Topic != h.cfg.PlanTopic() || string(recs[0].Payload) != "P2" {
			t.Fatalf("tick after a plan change published %v, want only P2 on the plan topic", topicsOf(recs))
		}

		h.pub.fail(h.cfg.PlanTopic(), 1)
		ps.set("P3")
		h.svc.Tick(ctx, now)
		h.svc.Tick(ctx, now)
		h.svc.Tick(ctx, now)
		if got := payloadsOn(h.pub.Records(), h.cfg.PlanTopic()); !slices.Equal(got, []string{"P1", "P2", "P3"}) {
			t.Errorf("plan records = %v, want [P1 P2 P3] (the failed P3 retried once)", got)
		}
	})
}

func TestPlanPublishedDespiteStateBuildFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ps := &planSource{}
		ps.set("P1")
		h := newControlHarness(t, nil, true, ps.plan)
		h.svc.SetBuildState(func(*telemetry.Snapshot, time.Time) (homeassistant.Message, error) {
			return homeassistant.Message{}, errors.New("state: boom")
		})
		ctx, now := t.Context(), time.Now()
		h.svc.Republish(ctx)
		recs := h.pub.Records()
		if got := payloadsOn(recs, h.cfg.StateTopic()); len(got) != 0 {
			t.Errorf("state records = %v, want none after a build failure", got)
		}
		if last := recs[len(recs)-1]; last.Topic != h.cfg.PlanTopic() || string(last.Payload) != "P1" {
			t.Errorf("last record = %s %q, want P1 on the plan topic", last.Topic, last.Payload)
		}
		if !strings.Contains(h.logs.String(), `"msg":"mqtt build failed"`) {
			t.Error("no mqtt build failed log")
		}

		ps.set("P2")
		n := len(recs)
		h.svc.Tick(ctx, now)
		if got := payloadsOn(h.pub.Records()[n:], h.cfg.PlanTopic()); !slices.Equal(got, []string{"P2"}) {
			t.Errorf("tick plan records = %v, want [P2] despite the state build failure", got)
		}
	})
}

func TestNoPlanBeforeRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t, nil, true, func(time.Time) ([]byte, bool) { return nil, false })
		h.svc.Republish(t.Context())
		h.src.p.Store(telemetrytest.Snapshot(t, time.Now(), map[string]stream.Value{"system_soc": {Int: 80}}))
		h.svc.Tick(t.Context(), time.Now())
		h.svc.Tick(t.Context(), time.Now())
		if got := payloadsOn(h.pub.Records(), h.cfg.PlanTopic()); len(got) != 0 {
			t.Errorf("plan records before recovery = %q, want none", got)
		}
	})
}

func TestRepublishRemovesControlWhenOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, nil)
		h.svc.Republish(t.Context())
		recs := h.pub.Records()
		if len(recs) != 50 {
			t.Fatalf("got %d records, want 50", len(recs))
		}
		removal := controlRemovalTopics(h.cfg)
		if len(removal) != 9 || removal[8] != h.cfg.PlanTopic() {
			t.Fatalf("removal topics = %v, want 8 control discovery topics then the plan topic", removal)
		}
		wantFullPass(t, h.cfg, recs, true)
		for _, r := range recs[38:47] {
			if !r.Retain || len(r.Payload) != 0 {
				t.Errorf("removal %s = %q retain %v, want empty retained", r.Topic, r.Payload, r.Retain)
			}
		}

		n := len(recs)
		h.src.p.Store(telemetrytest.Snapshot(t, time.Now(), map[string]stream.Value{"firmware_version": {Int: 0x01010723}}))
		h.svc.Tick(t.Context(), time.Now())
		for _, r := range h.pub.Records()[n:] {
			if slices.Contains(removal, r.Topic) {
				t.Errorf("tick repeated the removal on %s", r.Topic)
			}
		}
	})
}

func TestRepublishControlDiscoveryWhenOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t, nil, true, nil)
		h.svc.Republish(t.Context())
		recs := h.pub.Records()
		if len(recs) != 49 {
			t.Fatalf("got %d records, want 49 (46 configs, bridge, device, state)", len(recs))
		}
		for _, r := range recs[:46] {
			if len(r.Payload) == 0 {
				t.Errorf("%s published an empty payload with control on", r.Topic)
			}
		}
		for _, topic := range controlRemovalTopics(h.cfg)[:8] {
			if got := payloadsOn(recs, topic); len(got) != 1 || got[0] == "" {
				t.Errorf("control config on %s = %q, want one non-empty", topic, got)
			}
		}
		if got := payloadsOn(recs, h.cfg.PlanTopic()); len(got) != 0 {
			t.Errorf("plan records = %q, want none without a Plan function", got)
		}
	})
}
