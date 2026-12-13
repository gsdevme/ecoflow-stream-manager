package mqtt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

// subReply is what the fake subscriber answers: the SUBACK and error a
// paho Subscribe call returns.
type subReply struct {
	sa  *paho.Suback
	err error
}

// granted is a SUBACK granting both test subscriptions at QoS 1.
var granted = subReply{sa: &paho.Suback{Reasons: []byte{1, 1}}}

// fakeSubscriber stands in for the connection manager's Subscribe: it
// records every SUBSCRIBE and blocks until the test sends a reply or the
// call's context ends.
type fakeSubscriber struct {
	mu    sync.Mutex
	sent  []*paho.Subscribe
	reply chan subReply
}

func (f *fakeSubscriber) subscribe(ctx context.Context, s *paho.Subscribe) (*paho.Suback, error) {
	f.mu.Lock()
	f.sent = append(f.sent, s)
	f.mu.Unlock()
	select {
	case r := <-f.reply:
		return r.sa, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// count returns how many SUBSCRIBE packets have been sent.
func (f *fakeSubscriber) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// syncBuffer is a bytes.Buffer safe for the client's goroutines to log to
// while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// subHarness is a client with two subscriptions, a/plan/set (retain
// handling 2) and a/plan (retain handling 0), whose subscribe step goes to
// a fakeSubscriber, and which records what OnSubscribed, the hook and the
// handlers saw.
type subHarness struct {
	c    *Client
	fake *fakeSubscriber
	logs *syncBuffer

	mu                   sync.Mutex
	subscribed           []bool
	connectedAtReport    []bool
	hookRuns             int
	connectedAtHook      bool
	plan, planSet        []Message
	subscribedBeforeHook bool
}

// newSubHarness builds the harness; hook, when non-nil, runs inside the
// recorded connection-up hook.
func newSubHarness(t *testing.T, hook func(ctx context.Context)) *subHarness {
	t.Helper()
	h := &subHarness{fake: &fakeSubscriber{reply: make(chan subReply)}, logs: &syncBuffer{}}
	c, err := New(Options{
		BrokerURL: "mqtt://broker.example:1883", ClientID: "esm",
		Log: slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Subscriptions: []Subscription{
			{Topic: "a/plan/set", RetainHandling: 2, Handle: func(m Message) { h.record(&h.planSet, m) }},
			{Topic: "a/plan", RetainHandling: 0, Handle: func(m Message) { h.record(&h.plan, m) }},
		},
		OnSubscribed: func(ok bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.subscribed = append(h.subscribed, ok)
			h.connectedAtReport = append(h.connectedAtReport, h.c.Connected())
		},
		OnConnectionUp: func(ctx context.Context) {
			h.mu.Lock()
			h.hookRuns++
			h.connectedAtHook = h.c.Connected()
			h.subscribedBeforeHook = len(h.subscribed) > 0
			h.mu.Unlock()
			if hook != nil {
				hook(ctx)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	c.subscribe = h.fake.subscribe
	return h
}

func (h *subHarness) record(to *[]Message, m Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	*to = append(*to, m)
}

// reports returns a copy of every OnSubscribed value so far.
func (h *subHarness) reports() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.subscribed...)
}

// hooks returns how many times the hook has run.
func (h *subHarness) hooks() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hookRuns
}

func TestSubscribeBeforeConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := telemetrytest.Snapshot(t, time.Now(), nil)
		ha := homeassistant.Config{DiscoveryPrefix: "homeassistant", TopicPrefix: "ecoflow-stream",
			DeviceID: snap.DeviceID, ObjectIDPrefix: "ecoflow_stream"}
		rec := publisher.NewRecording()
		var svc *publisher.Service
		h := newSubHarness(t, func(ctx context.Context) { svc.Republish(ctx) })
		defer h.c.StopHooks(t.Context())
		svc = publisher.NewService(publisher.Options{Publisher: rec, Config: ha, Source: fixed{snap},
			Mode: publisher.ModeBroker, Connected: h.c.Connected})

		h.c.cfg.OnConnectionUp(nil, nil)
		synctest.Wait()
		if h.c.Connected() {
			t.Error("Connected true while the subscribe is outstanding")
		}
		svc.Tick(t.Context(), time.Now())
		if n := len(rec.Records()); n != 0 {
			t.Errorf("a tick during the subscribe published %d messages, want none", n)
		}
		if _, ok := rec.Last(ha.AvailabilityTopic()); ok {
			t.Error("bridge online published before the SUBACK")
		}
		if n := h.hooks(); n != 0 {
			t.Errorf("hook ran %d times before the SUBACK, want 0", n)
		}

		h.fake.reply <- granted
		synctest.Wait()
		if got := h.reports(); len(got) != 1 || !got[0] {
			t.Fatalf("OnSubscribed calls = %v, want [true]", got)
		}
		h.mu.Lock()
		if h.connectedAtReport[0] {
			t.Error("Connected true inside OnSubscribed, want false until it returns")
		}
		if !h.subscribedBeforeHook || !h.connectedAtHook {
			t.Errorf("hook ran with OnSubscribed called %v and Connected %v, want both true",
				h.subscribedBeforeHook, h.connectedAtHook)
		}
		h.mu.Unlock()
		if !h.c.Connected() {
			t.Error("Connected false after a granted SUBACK")
		}
		if h.hooks() != 1 {
			t.Errorf("hook ran %d times, want 1", h.hooks())
		}
		if last, ok := rec.Last(ha.AvailabilityTopic()); !ok || string(last.Payload) != homeassistant.Online {
			t.Errorf("bridge availability = %q (%v), want online", last.Payload, ok)
		}

		h.fake.mu.Lock()
		defer h.fake.mu.Unlock()
		if len(h.fake.sent) != 1 {
			t.Fatalf("sent %d SUBSCRIBE packets, want 1", len(h.fake.sent))
		}
		want := []paho.SubscribeOptions{
			{Topic: "a/plan/set", QoS: 1, RetainHandling: 2},
			{Topic: "a/plan", QoS: 1, RetainHandling: 0},
		}
		got := h.fake.sent[0].Subscriptions
		if len(got) != len(want) {
			t.Fatalf("subscriptions = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("subscription %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	})
}

func TestConnectionLostMidSubscribe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSubHarness(t, nil)
		defer h.c.StopHooks(t.Context())
		h.c.cfg.OnConnectionUp(nil, nil)
		synctest.Wait()
		h.c.cfg.OnConnectionDown()
		h.fake.reply <- granted
		synctest.Wait()
		if h.c.Connected() {
			t.Error("Connected true for a connection lost mid-subscribe")
		}
		if n := h.hooks(); n != 0 {
			t.Errorf("hook ran %d times, want 0", n)
		}
		if got := h.reports(); len(got) != 0 {
			t.Errorf("OnSubscribed calls = %v, want none for a connection no longer current", got)
		}
	})
}

// refusedLog is the part of a JSON log record TestPartlyRefusedSuback
// checks.
type refusedLog struct {
	Level      string `json:"level"`
	Msg        string `json:"msg"`
	Topic      string `json:"topic"`
	ReasonCode int    `json:"reason_code"`
}

func TestPartlyRefusedSuback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSubHarness(t, nil)
		defer h.c.StopHooks(t.Context())
		h.c.cfg.OnConnectionUp(nil, nil)
		synctest.Wait()
		h.fake.reply <- subReply{sa: &paho.Suback{Reasons: []byte{1, 0x87}},
			err: errors.New("at least one requested subscription failed")}
		synctest.Wait()

		if got := h.reports(); len(got) != 1 || got[0] {
			t.Errorf("OnSubscribed calls = %v, want [false]", got)
		}
		var refused []refusedLog
		for raw := range strings.Lines(h.logs.String()) {
			var l refusedLog
			if err := json.Unmarshal([]byte(raw), &l); err != nil {
				t.Fatalf("decode log line %q: %v", raw, err)
			}
			if l.Msg == "mqtt subscribe refused" {
				refused = append(refused, l)
			}
		}
		if len(refused) != 1 || refused[0].Level != "WARN" || refused[0].Topic != "a/plan" || refused[0].ReasonCode != 135 {
			t.Errorf("refusal logs = %+v, want one WARN for a/plan with reason_code 135", refused)
		}
		if !h.c.Connected() {
			t.Error("Connected false after a refused SUBACK; readings must keep publishing")
		}
		if n := h.hooks(); n != 1 {
			t.Errorf("hook ran %d times, want 1", n)
		}

		time.Sleep(5*time.Minute - time.Second)
		synctest.Wait()
		if n := h.fake.count(); n != 1 {
			t.Fatalf("sent %d SUBSCRIBE packets before 5 minutes, want 1", n)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if n := h.fake.count(); n != 2 {
			t.Fatalf("sent %d SUBSCRIBE packets after 5 minutes, want 2", n)
		}
		h.fake.reply <- granted
		synctest.Wait()
		if got := h.reports(); len(got) != 2 || !got[1] {
			t.Errorf("OnSubscribed calls = %v, want [false true]", got)
		}
		if n := h.hooks(); n != 1 {
			t.Errorf("hook ran %d times after the retry, want 1", n)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := h.fake.count(); n != 2 {
			t.Errorf("sent %d SUBSCRIBE packets after a granted retry, want 2", n)
		}
	})
}

func TestSubscribeTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSubHarness(t, nil)
		defer h.c.StopHooks(t.Context())
		start := time.Now()
		h.c.cfg.OnConnectionUp(nil, nil)
		time.Sleep(5*time.Second - time.Millisecond)
		synctest.Wait()
		if got := h.reports(); len(got) != 0 {
			t.Fatalf("OnSubscribed called before 5s: %v", got)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := h.reports(); len(got) != 1 || got[0] {
			t.Errorf("OnSubscribed calls = %v, want [false] at %v", got, time.Since(start))
		}
		if !h.c.Connected() {
			t.Error("Connected false after a timed-out subscribe")
		}
		if n := h.hooks(); n != 1 {
			t.Errorf("hook ran %d times, want 1", n)
		}
	})
}

func TestNoSubscriptionsConnectedAsBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeSubscriber{reply: make(chan subReply)}
		c, up := newHooked(t, nil)
		c.subscribe = fake.subscribe
		up()
		if !c.Connected() {
			t.Error("Connected false straight after OnConnectionUp with no subscriptions")
		}
		synctest.Wait()
		if n := fake.count(); n != 0 {
			t.Errorf("sent %d SUBSCRIBE packets, want none", n)
		}
		if n := len(c.cfg.OnPublishReceived); n != 0 {
			t.Errorf("%d inbound handlers installed, want none", n)
		}
	})
}

func TestInboundDispatch(t *testing.T) {
	h := newSubHarness(t, nil)
	handlers := h.c.cfg.OnPublishReceived
	if len(handlers) != 1 {
		t.Fatalf("%d inbound handlers installed, want 1", len(handlers))
	}
	p := []byte(`{"windows":[]}`)
	handled, err := handlers[0](paho.PublishReceived{Packet: &paho.Publish{Topic: "a/plan", Payload: p, Retain: true}})
	if !handled || err != nil {
		t.Errorf("handler returned (%v, %v), want (true, nil)", handled, err)
	}
	p[0] = 'X'
	if _, err := handlers[0](paho.PublishReceived{Packet: &paho.Publish{Topic: "a/other", Payload: []byte("x")}}); err != nil {
		t.Errorf("handler for an unknown topic returned %v", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.plan) != 1 {
		t.Fatalf("a/plan handler got %d messages, want 1", len(h.plan))
	}
	m := h.plan[0]
	if m.Topic != "a/plan" || string(m.Payload) != `{"windows":[]}` || !m.Retained {
		t.Errorf("message = {%q %q %v}, want {a/plan {\"windows\":[]} true}", m.Topic, m.Payload, m.Retained)
	}
	if len(h.planSet) != 0 {
		t.Errorf("a/plan/set handler got %d messages, want none", len(h.planSet))
	}
}

func TestStopHooksStopsResubscribe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSubHarness(t, nil)
		h.c.cfg.OnConnectionUp(nil, nil)
		synctest.Wait()
		h.fake.reply <- subReply{sa: &paho.Suback{Reasons: []byte{0x87, 0x87}},
			err: errors.New("at least one requested subscription failed")}
		synctest.Wait()
		h.c.StopHooks(t.Context())
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := h.fake.count(); n != 1 {
			t.Errorf("sent %d SUBSCRIBE packets after StopHooks, want 1", n)
		}
	})
}

func TestResubscribeWaitEndsWithGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSubHarness(t, nil)
		defer h.c.StopHooks(t.Context())
		h.c.cfg.OnConnectionUp(nil, nil)
		synctest.Wait()
		h.fake.reply <- subReply{sa: &paho.Suback{Reasons: []byte{0x87, 0x87}},
			err: errors.New("at least one requested subscription failed")}
		synctest.Wait()

		h.c.cfg.OnConnectionDown()
		done := make(chan struct{})
		go func() {
			h.c.hooks.Wait()
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("subscribe goroutine still waiting out the retry after its connection ended")
		}
		if n := h.fake.count(); n != 1 {
			t.Errorf("sent %d SUBSCRIBE packets, want 1", n)
		}
	})
}
