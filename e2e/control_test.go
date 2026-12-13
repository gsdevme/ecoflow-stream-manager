package e2e_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
)

// controlEnv is serveEnv with CONTROL_ENABLED=true.
func controlEnv(k string) string {
	if k == "CONTROL_ENABLED" {
		return "true"
	}
	return serveEnv(k)
}

// controlConfigTopics returns the 8 control discovery topics of the
// synthetic device under the default prefixes.
func controlConfigTopics() []string {
	cfg := homeassistant.Config{DiscoveryPrefix: "homeassistant", TopicPrefix: "ecoflow-stream", DeviceID: strings.TrimPrefix(base, "ecoflow-stream/")}
	var out []string
	for _, e := range homeassistant.ControlEntities() {
		out = append(out, cfg.DiscoveryTopic(e.Component, e.Key))
	}
	return out
}

// dispatcher captures the deliver function serve hands to Hooks.OnInbound.
type dispatcher struct {
	mu      sync.Mutex
	deliver func(topic string, payload []byte, retained bool)
}

func (d *dispatcher) set(f func(string, []byte, bool)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deliver = f
}

// await polls every 50 ms, up to 10 s, until serve has handed over its
// dispatcher, and returns it.
func (d *dispatcher) await(t *testing.T) func(string, []byte, bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		d.mu.Lock()
		f := d.deliver
		d.mu.Unlock()
		if f != nil {
			return f
		}
		if time.Now().After(deadline) {
			t.Fatal("OnInbound not called within 10s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitControl polls the mock device's control state every 50 ms until ok
// holds, failing after 10 s.
func waitControl(t *testing.T, mock *mockdevice.Server, what string, ok func(mockdevice.SimControl) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok(mock.Control()) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within 10s (control %+v)", what, mock.Control())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestServeControlPlanThroughOnInbound(t *testing.T) {
	rec := publisher.NewRecording()
	in := &dispatcher{}
	httpAddr, mock, stop := startServeWith(t, controlEnv, cmd.Hooks{MQTTPublisher: rec, OnInbound: in.set})
	waitReady(t, httpAddr)
	deliver := in.await(t)

	until := time.Now().Add(3 * time.Minute).UTC().Format(time.RFC3339)
	deliver(base+"/plan/set", []byte(`{"windows":[{"mode":"charge","power":200,"until":"`+until+`"}]}`), false)
	waitControl(t, mock, "control taken at 200 W", func(c mockdevice.SimControl) bool {
		return c.Point == 1 && c.TargetW == 200 && c.Active
	})
	time.Sleep(2 * time.Second)
	if n := mock.FunctionCounts()[0x06]; n < 3 || n > 5 {
		t.Errorf("function 06 count %d about 2s after the take, want 3 to 5", n)
	}

	var cancel struct {
		CommandTopic string `json:"command_topic"`
		PayloadPress string `json:"payload_press"`
	}
	for _, topic := range controlConfigTopics() {
		last, ok := rec.Last(topic)
		if !ok || len(last.Payload) == 0 {
			t.Errorf("%s: want a non-empty control config, got %q (found %v)", topic, last.Payload, ok)
			continue
		}
		if strings.HasSuffix(topic, "_control_cancel/config") {
			if err := json.Unmarshal(last.Payload, &cancel); err != nil {
				t.Fatalf("decode the cancel config: %v", err)
			}
		}
	}
	doc := waitLast(t, rec, base+"/plan", func(p string) bool { return strings.Contains(p, `"state":"holding"`) })
	if !strings.Contains(doc, `"mode":"charge","power":200`) || !strings.Contains(doc, `"until":"`+until+`"`) {
		t.Errorf("plan document lacks the window: %s", doc)
	}
	if last, _ := rec.Last(base + "/plan"); !last.Retain {
		t.Error("plan document published without retain")
	}

	if cancel.CommandTopic != "~/plan/set" || cancel.PayloadPress != `{"windows":[]}` {
		t.Fatalf("cancel button = %+v, want ~/plan/set with the empty plan", cancel)
	}
	deliver(base+strings.TrimPrefix(cancel.CommandTopic, "~"), []byte(cancel.PayloadPress), false)
	waitControl(t, mock, "control released", func(c mockdevice.SimControl) bool { return c.Point == 0 })

	_, stderr, err := stop()
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	if l := leaks(stderr); l != nil {
		t.Errorf("stderr leaks %v", l)
	}
}

func TestServeControlOffRemovesEntities(t *testing.T) {
	rec := publisher.NewRecording()
	httpAddr, mock, stop := startServeWith(t, serveEnv, cmd.Hooks{MQTTPublisher: rec})
	waitReady(t, httpAddr)
	waitLast(t, rec, base+"/state", func(string) bool { return true })
	if _, _, err := stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	removal := append(controlConfigTopics(), base+"/plan")
	if len(removal) != 9 {
		t.Fatalf("removal topics = %d, want 9", len(removal))
	}
	for _, topic := range removal {
		last, ok := rec.Last(topic)
		if !ok || len(last.Payload) != 0 || !last.Retain {
			t.Errorf("%s: want an empty retained record, got %q retain %v (found %v)", topic, last.Payload, last.Retain, ok)
		}
	}
	if _, ok := mock.FunctionCounts()[0x06]; ok {
		t.Errorf("function counts %v, want no function 06 with control off", mock.FunctionCounts())
	}
}
