package e2e_test

import (
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// base is the synthetic device's topic base under the default prefix.
var base = "ecoflow-stream/" + telemetry.DeviceID("ES22SYNTH0000001")

// waitLast polls rec every 50 ms until the latest record on topic satisfies
// ok, failing after 10 s, and returns it.
func waitLast(t *testing.T, rec *publisher.Recording, topic string, ok func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		last, found := rec.Last(topic)
		if found && ok(string(last.Payload)) {
			return string(last.Payload)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: no matching record within 10s (last %q, found %v)", topic, last.Payload, found)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// leaks reports which serial forms text contains: the synthetic serial's
// unique tail and the masked serial's prefix.
func leaks(text string) []string {
	var found []string
	for _, form := range []string{"SYNTH0000001", "ES22X"} {
		if strings.Contains(text, form) {
			found = append(found, form)
		}
	}
	return found
}

// mqttSection returns the status page HTML from the MQTT heading up to the
// next heading, or "" when the page has no MQTT section.
func mqttSection(body string) string {
	_, after, ok := strings.Cut(body, "<h2>MQTT</h2>")
	if !ok {
		return ""
	}
	section, _, _ := strings.Cut(after, "<h2>")
	return section
}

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
	discovery, removed := map[string]bool{}, map[string]bool{}
	for _, r := range rec.Records() {
		if strings.HasPrefix(r.Topic, "homeassistant/") && strings.HasSuffix(r.Topic, "/config") {
			if len(r.Payload) == 0 {
				removed[r.Topic] = true
			} else {
				discovery[r.Topic] = true
			}
		}
		if !r.Retain {
			t.Errorf("%s published without retain", r.Topic)
		}
	}
	if len(discovery) != 38 {
		t.Errorf("discovery topics = %d, want 38", len(discovery))
	}
	for _, topic := range controlConfigTopics() {
		if !removed[topic] || discovery[topic] {
			t.Errorf("%s: want only an empty control removal with control off", topic)
		}
	}
	if len(removed) != 8 {
		t.Errorf("empty discovery payloads = %d, want 8", len(removed))
	}
	section := mqttSection(page(t, httpAddr))
	if !strings.Contains(section, "mock (discarding)") {
		t.Errorf("page MQTT section does not show mock (discarding):\n%s", section)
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
	if l := leaks(section); l != nil {
		t.Errorf("page MQTT section leaks %v", l)
	}
	if l := leaks(stdout + stderr); l != nil {
		t.Errorf("output leaks %v", l)
	}
}

func TestServeMockDiscardLogsNoSerial(t *testing.T) {
	getenv := func(k string) string {
		if k == "LOG_LEVEL" {
			return "debug"
		}
		return serveEnv(k)
	}
	httpAddr, _, stop := startServeWith(t, getenv, cmd.Hooks{})
	waitReady(t, httpAddr)
	time.Sleep(3 * time.Second)
	_, stderr, err := stop()
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	for _, want := range []string{"mqtt discard", "device id"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q", want)
		}
	}
	if l := leaks(stderr); l != nil {
		t.Errorf("stderr leaks %v", l)
	}
}

func TestServeMockIgnoresBrokerURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = conn.Close()
		}
	}()
	defer func() { _ = ln.Close() }()

	getenv := func(k string) string {
		switch k {
		case "MQTT_BROKER_URL":
			return "mqtt://" + ln.Addr().String()
		case "MQTT_USERNAME":
			return "esm"
		}
		return serveEnv(k)
	}
	httpAddr, _, stop := startServeWith(t, getenv, cmd.Hooks{})
	waitReady(t, httpAddr)
	time.Sleep(3 * time.Second)
	_, stderr, err := stop()
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	if n := accepted.Load(); n != 0 {
		t.Errorf("mock mode opened %d connections to the broker URL, want 0", n)
	}
	if strings.Contains(stderr, "mqtt connected") {
		t.Error("mock mode logged mqtt connected")
	}
}
