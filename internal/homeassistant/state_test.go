package homeassistant

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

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

func TestStateStaleSlowTier(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, nil)
	now := t0.Add(4 * time.Minute)
	for i := range snap.Rows {
		if snap.Rows[i].Tier != stream.TierSlow {
			snap.Rows[i].ReadAt = now
		}
	}
	for i := range snap.Tiers {
		if snap.Tiers[i].Tier == stream.TierFast {
			snap.Tiers[i].LastComplete = now
		}
	}
	msg, err := testConfig.BuildState(snap, now)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(msg.Payload, &doc); err != nil {
		t.Fatal(err)
	}
	for _, e := range Entities() {
		if e.Bridge() {
			continue
		}
		slow := slices.ContainsFunc(snap.SourceRows(e.field(&snap.Reading)), func(r telemetry.Raw) bool {
			return r.Tier == stream.TierSlow
		})
		if got := doc[e.Key]; slow != (got == nil) {
			t.Errorf("%s = %v, slow source %v", e.Key, got, slow)
		}
	}
	for key, want := range map[string]any{
		"battery_soc":             float64(57),
		"grid_port_import_energy": nil,
		"device_time":             nil,
		"last_update":             now.Format(time.RFC3339),
	} {
		if doc[key] != want {
			t.Errorf("%s = %v, want %v", key, doc[key], want)
		}
	}
}

func TestStateNonFiniteAndSign(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, map[string]stream.Value{
		"battery_power":            {Float: math.NaN()},
		"grid_power":               {Float: -6},
		"system_consumption_power": {Float: 140.15},
	})
	msg, err := testConfig.BuildState(snap, t0)
	if err != nil {
		t.Fatal(err)
	}
	p := string(msg.Payload)
	for _, want := range []string{`"battery_power":null`, `"grid_port_power":-6`, `"ac_output_power":140.15`} {
		if !strings.Contains(p, want) {
			t.Errorf("payload lacks %s:\n%s", want, p)
		}
	}
	if strings.Contains(p, `"battery_power":0`) {
		t.Errorf("battery_power replaced by zero:\n%s", p)
	}
}

func TestStateCodes(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, map[string]stream.Value{
		"system_fault_count":  {Int: 2},
		"system_fault_code_3": {Int: 12},
		"system_fault_code_7": {Int: 99},
	})
	msg, err := testConfig.BuildState(snap, t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"system_fault_codes":"12, 99"`; !strings.Contains(string(msg.Payload), want) {
		t.Errorf("payload lacks %s:\n%s", want, msg.Payload)
	}
	never, err := testConfig.BuildState(telemetrytest.NeverRead(t), t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"system_fault_codes":null`; !strings.Contains(string(never.Payload), want) {
		t.Errorf("never-read payload lacks %s:\n%s", want, never.Payload)
	}
}

func TestDeviceAvailable(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, nil)
	noIdentity := telemetrytest.Snapshot(t, t0, nil)
	noIdentity.IdentityRead = false
	for _, tc := range []struct {
		name string
		snap *telemetry.Snapshot
		now  time.Time
		want bool
	}{
		{"fresh at 15s", snap, t0.Add(15 * time.Second), true},
		{"stale at 16s", snap, t0.Add(16 * time.Second), false},
		{"identity not read", noIdentity, t0, false},
		{"never read", telemetrytest.NeverRead(t), t0, false},
	} {
		if got := DeviceAvailable(tc.snap, tc.now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNoSerialInPayloads(t *testing.T) {
	snap := telemetrytest.Snapshot(t, t0, nil)
	c := testConfig
	c.DeviceID = snap.DeviceID
	if snap.DeviceID != "102c5e939dae" {
		t.Fatalf("device ID %q, want 102c5e939dae", snap.DeviceID)
	}
	msgs, err := c.BuildDiscovery(Firmware(snap))
	if err != nil {
		t.Fatal(err)
	}
	state, err := c.BuildState(snap, t0)
	if err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, state,
		c.Availability(true), c.Availability(false),
		c.DeviceAvailability(true), c.DeviceAvailability(false))
	for _, m := range msgs {
		for _, s := range []string{m.Topic, string(m.Payload)} {
			if strings.Contains(s, "SYNTH0000001") || strings.Contains(s, "ES22X") {
				t.Errorf("serial in %s: %s", m.Topic, s)
			}
		}
	}
}

func TestFirmware(t *testing.T) {
	if got := Firmware(telemetrytest.Snapshot(t, t0, nil)); got != "1.1.7.28" {
		t.Errorf("Firmware = %q, want 1.1.7.28", got)
	}
	if got := Firmware(telemetrytest.NeverRead(t)); got != "" {
		t.Errorf("Firmware on never read = %q, want empty", got)
	}
}
