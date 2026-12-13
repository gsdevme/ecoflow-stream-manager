package homeassistant

import (
	"encoding/json"
	"testing"
	"time"
)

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
		{testConfig.PlanTopic(), "ecoflow-stream/0123456789ab/plan"},
		{testConfig.PlanCommandTopic(), "ecoflow-stream/0123456789ab/plan/set"},
		{c.DiscoveryTopic(Sensor, "battery_power"), "ha/sensor/0123456789ab_battery_power/config"},
	} {
		if tc.got != tc.want {
			t.Errorf("topic %q, want %q", tc.got, tc.want)
		}
	}
}

func TestDiscoveryUsesConfiguredPrefixes(t *testing.T) {
	c := Config{DiscoveryPrefix: "ha", TopicPrefix: "home/ecoflow", DeviceID: "0123456789ab", ObjectIDPrefix: "stream"}
	msgs, err := c.BuildDiscovery("")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 {
		t.Fatal("no discovery messages")
	}
	first := msgs[0]
	if want := "ha/sensor/0123456789ab_battery_soc/config"; first.Topic != want {
		t.Errorf("topic %q, want %q", first.Topic, want)
	}
	var p map[string]any
	if err := json.Unmarshal(first.Payload, &p); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"~":                 "home/ecoflow/0123456789ab",
		"object_id":         "stream_battery_soc",
		"default_entity_id": "sensor.stream_battery_soc",
	} {
		if p[key] != want {
			t.Errorf("%s = %v, want %q", key, p[key], want)
		}
	}
}

func TestAvailabilityMessages(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got       Message
		topic     string
		wantValue string
	}{
		{"bridge online", testConfig.Availability(true), "ecoflow-stream/0123456789ab/availability", "online"},
		{"bridge offline", testConfig.Availability(false), "ecoflow-stream/0123456789ab/availability", "offline"},
		{"device online", testConfig.DeviceAvailability(true), "ecoflow-stream/0123456789ab/device", "online"},
		{"device offline", testConfig.DeviceAvailability(false), "ecoflow-stream/0123456789ab/device", "offline"},
	} {
		if tc.got.Topic != tc.topic || string(tc.got.Payload) != tc.wantValue {
			t.Errorf("%s: {%s, %q}, want {%s, %q}", tc.name, tc.got.Topic, tc.got.Payload, tc.topic, tc.wantValue)
		}
	}
}
