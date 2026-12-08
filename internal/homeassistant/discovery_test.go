package homeassistant

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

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

func TestDiscoveryTopicsInTableOrder(t *testing.T) {
	msgs, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	es := Entities()
	if len(msgs) != 38 || len(es) != 38 {
		t.Fatalf("messages = %d, entities = %d, want 38", len(msgs), len(es))
	}
	for i, m := range msgs {
		if want := testConfig.DiscoveryTopic(es[i].Component, es[i].Key); m.Topic != want {
			t.Errorf("message %d topic %q, want %q", i, m.Topic, want)
		}
	}
}

// decodeAll unmarshals every discovery payload of msgs, in order.
func decodeAll(t *testing.T, msgs []Message) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(msgs))
	for i, m := range msgs {
		if err := json.Unmarshal(m.Payload, &out[i]); err != nil {
			t.Fatalf("%s: %v", m.Topic, err)
		}
	}
	return out
}

func TestDiscoveryOmitsSwVersionWithoutFirmware(t *testing.T) {
	msgs, err := testConfig.BuildDiscovery("")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"identifiers":  []any{"0123456789ab"},
		"manufacturer": Manufacturer,
		"model":        Model,
		"name":         DeviceName,
	}
	for i, p := range decodeAll(t, msgs) {
		if !reflect.DeepEqual(p["device"], want) {
			t.Errorf("%s: device %v, want %v", msgs[i].Topic, p["device"], want)
		}
	}
}

func TestDiscoveryAvailabilityByRow(t *testing.T) {
	msgs, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	wantList := []any{
		map[string]any{"topic": "ecoflow-stream/0123456789ab/availability", "payload_available": "online", "payload_not_available": "offline"},
		map[string]any{"topic": "ecoflow-stream/0123456789ab/device", "payload_available": "online", "payload_not_available": "offline"},
	}
	es := Entities()
	bridges := 0
	for i, p := range decodeAll(t, msgs) {
		_, hasList := p["availability"]
		_, hasTopic := p["availability_topic"]
		if es[i].Bridge() {
			bridges++
			if hasList || p["availability_topic"] != "~/availability" ||
				p["payload_available"] != Online || p["payload_not_available"] != Offline {
				t.Errorf("%s: bridge availability %v %v", es[i].Key, p["availability"], p["availability_topic"])
			}
			continue
		}
		if hasTopic || p["availability_mode"] != "all" || !reflect.DeepEqual(p["availability"], wantList) {
			t.Errorf("%s: availability %v mode %v topic %v", es[i].Key, p["availability"], p["availability_mode"], p["availability_topic"])
		}
	}
	if bridges != 2 {
		t.Errorf("bridge rows = %d, want 2", bridges)
	}
}

func TestBinarySensorsNullSafe(t *testing.T) {
	msgs, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	es := Entities()
	binaries := 0
	for i, p := range decodeAll(t, msgs) {
		if es[i].Component != BinarySensor {
			continue
		}
		binaries++
		k := es[i].Key
		want := "{% if value_json." + k + " is none %}None{% elif value_json." + k + " %}ON{% else %}OFF{% endif %}"
		if p["value_template"] != want || p["payload_on"] != "ON" || p["payload_off"] != "OFF" {
			t.Errorf("%s: template %v on %v off %v", k, p["value_template"], p["payload_on"], p["payload_off"])
		}
	}
	if binaries != 2 {
		t.Errorf("binary sensors = %d, want 2", binaries)
	}
}
