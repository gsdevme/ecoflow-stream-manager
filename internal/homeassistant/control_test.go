package homeassistant

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// controlConfig is testConfig with control on.
var controlConfig = func() Config {
	c := testConfig
	c.Control = true
	return c
}()

// releaseOptions is the seven release reasons as Home Assistant enum options.
var releaseOptions = []string{"window_ended", "plan_changed", "start_up", "stale_override", "fault", "target_not_held", "shutdown"}

// controlPayload returns the decoded discovery payload of the control entity
// key, built with control on.
func controlPayload(t *testing.T, component, key string) map[string]any {
	t.Helper()
	msgs, err := controlConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	topic := controlConfig.DiscoveryTopic(component, key)
	for _, m := range msgs {
		if m.Topic != topic {
			continue
		}
		var p map[string]any
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Fatalf("no discovery message on %s", topic)
	return nil
}

func TestControlEntities(t *testing.T) {
	want := []struct {
		key, component, name, class, category string
		options                               []string
	}{
		{"control_state", Sensor, "Control state", "enum", "", []string{"off", "idle", "holding", "releasing", "fault"}},
		{"control_mode", Sensor, "Control mode", "enum", "", []string{"none", "charge", "discharge"}},
		{"control_power", Sensor, "Control power", "power", "", nil},
		{"control_until", Sensor, "Control until", "timestamp", "", nil},
		{"control_plan", Sensor, "Control plan", "", "", nil},
		{"control_last_rejection", Sensor, "Control last rejection", "", "diagnostic", nil},
		{"control_last_release", Sensor, "Last release", "enum", "diagnostic", releaseOptions},
		{"control_cancel", Button, "Cancel plan", "", "", nil},
	}
	es := ControlEntities()
	if len(es) != len(want) {
		t.Fatalf("control entities = %d, want %d", len(es), len(want))
	}
	for i, w := range want {
		e := es[i]
		if e.Key != w.key || e.Component != w.component || e.Name != w.name || e.DeviceClass != w.class || e.Category != w.category {
			t.Errorf("row %d = {%s %s %q %s %s}, want {%s %s %q %s %s}", i, e.Key, e.Component, e.Name, e.DeviceClass, e.Category, w.key, w.component, w.name, w.class, w.category)
		}
		if !slices.Equal(e.Options, w.options) {
			t.Errorf("%s: options %v, want %v", e.Key, e.Options, w.options)
		}
		if !e.Enabled || !e.Bridge() {
			t.Errorf("%s: enabled %v bridge %v, want both true", e.Key, e.Enabled, e.Bridge())
		}
		wantPrecision := noPrecision
		if e.Key == "control_power" {
			wantPrecision = 0
		}
		if e.Precision != wantPrecision {
			t.Errorf("%s: precision %d, want %d", e.Key, e.Precision, wantPrecision)
		}
	}
	es[0].Key = "changed"
	es[0].Options[0] = "changed"
	if again := ControlEntities(); again[0].Key != "control_state" || again[0].Options[0] != "off" {
		t.Error("ControlEntities shares its slice between calls")
	}
}

func TestControlDiscoveryGolden(t *testing.T) {
	msgs, err := controlConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	byTopic := map[string][]byte{}
	for _, m := range msgs {
		byTopic[m.Topic] = m.Payload
	}
	for key, component := range map[string]string{
		"control_state": Sensor, "control_plan": Sensor, "control_last_rejection": Sensor,
		"control_last_release": Sensor, "control_cancel": Button,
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
			got := byTopic[controlConfig.DiscoveryTopic(component, key)]
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("payload\n got %s\nwant %s", got, want.Bytes())
			}
		})
	}
}

func TestLastReleaseOptionsMatchTelemetry(t *testing.T) {
	var want []string
	for _, r := range telemetry.ReleaseReasons() {
		want = append(want, string(r))
	}
	got := controlPayload(t, Sensor, "control_last_release")["options"]
	var opts []string
	for _, o := range got.([]any) {
		opts = append(opts, o.(string))
	}
	if !slices.Equal(opts, want) {
		t.Errorf("options %v, want %v", opts, want)
	}
}

func TestControlPowerTemplate(t *testing.T) {
	p := controlPayload(t, Sensor, "control_power")
	for key, want := range map[string]any{
		"device_class":                "power",
		"state_class":                 "measurement",
		"unit_of_measurement":         "W",
		"suggested_display_precision": float64(0),
		"state_topic":                 "~/plan",
		"value_template":              "{% if value_json.active %}{{ value_json.active.power if value_json.active.mode == 'charge' else -value_json.active.power }}{% else %}None{% endif %}",
	} {
		if p[key] != want {
			t.Errorf("%s = %v, want %v", key, p[key], want)
		}
	}
	for _, key := range []string{"control_state", "control_mode", "control_until", "control_plan", "control_last_rejection", "control_last_release"} {
		if v, ok := controlPayload(t, Sensor, key)["suggested_display_precision"]; ok {
			t.Errorf("%s: suggested_display_precision %v, want omitted", key, v)
		}
	}
}

func TestBuildDiscoveryWithControl(t *testing.T) {
	msgs, err := controlConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 46 {
		t.Fatalf("messages = %d, want 46", len(msgs))
	}
	es := Entities()
	for i, e := range es {
		if want := controlConfig.DiscoveryTopic(e.Component, e.Key); msgs[i].Topic != want {
			t.Errorf("message %d topic %q, want %q", i, msgs[i].Topic, want)
		}
	}
	wantControl := []string{
		"homeassistant/sensor/0123456789ab_control_state/config",
		"homeassistant/sensor/0123456789ab_control_mode/config",
		"homeassistant/sensor/0123456789ab_control_power/config",
		"homeassistant/sensor/0123456789ab_control_until/config",
		"homeassistant/sensor/0123456789ab_control_plan/config",
		"homeassistant/sensor/0123456789ab_control_last_rejection/config",
		"homeassistant/sensor/0123456789ab_control_last_release/config",
		"homeassistant/button/0123456789ab_control_cancel/config",
	}
	for i, want := range wantControl {
		if got := msgs[len(es)+i].Topic; got != want {
			t.Errorf("control message %d topic %q, want %q", i, got, want)
		}
	}
	plain, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != 38 {
		t.Errorf("messages with control off = %d, want 38", len(plain))
	}
	if !reflect.DeepEqual(plain, msgs[:38]) {
		t.Error("control on changed the 38 table configs")
	}
}

func TestBuildControlRemoval(t *testing.T) {
	msgs := testConfig.BuildControlRemoval()
	want := []string{
		"homeassistant/sensor/0123456789ab_control_state/config",
		"homeassistant/sensor/0123456789ab_control_mode/config",
		"homeassistant/sensor/0123456789ab_control_power/config",
		"homeassistant/sensor/0123456789ab_control_until/config",
		"homeassistant/sensor/0123456789ab_control_plan/config",
		"homeassistant/sensor/0123456789ab_control_last_rejection/config",
		"homeassistant/sensor/0123456789ab_control_last_release/config",
		"homeassistant/button/0123456789ab_control_cancel/config",
		"ecoflow-stream/0123456789ab/plan",
	}
	if len(msgs) != len(want) {
		t.Fatalf("messages = %d, want %d", len(msgs), len(want))
	}
	for i, m := range msgs {
		if m.Topic != want[i] || len(m.Payload) != 0 {
			t.Errorf("message %d = {%s, %q}, want {%s, empty}", i, m.Topic, m.Payload, want[i])
		}
	}
}

func TestControlButtonHasNoStateTopic(t *testing.T) {
	p := controlPayload(t, Button, "control_cancel")
	for _, key := range []string{"state_topic", "value_template"} {
		if v, ok := p[key]; ok {
			t.Errorf("%s = %v, want omitted", key, v)
		}
	}
	for key, want := range map[string]any{
		"command_topic": "~/plan/set",
		"payload_press": `{"windows":[]}`,
		"qos":           float64(1),
		"retain":        false,
	} {
		if p[key] != want {
			t.Errorf("%s = %v, want %v", key, p[key], want)
		}
	}
}
