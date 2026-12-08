package homeassistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// enabledKeys are the 14 entities enabled by default, in table order.
var enabledKeys = []string{
	"battery_soc", "battery_power", "grid_port_power", "ac_output_power", "inverter_power", "on_grid",
	"grid_port_import_energy", "grid_port_export_energy", "battery_charge_energy",
	"battery_discharge_energy", "solar_energy", "ac_output_energy", "device_connected", "last_update",
}

func TestEntityTable(t *testing.T) {
	es := Entities()
	if len(es) != 38 {
		t.Fatalf("entities = %d, want 38", len(es))
	}
	var enabled []string
	keys := map[string]bool{}
	fed := map[string]int{}
	var r telemetry.Reading
	for _, e := range es {
		if keys[e.Key] {
			t.Errorf("duplicate key %q", e.Key)
		}
		keys[e.Key] = true
		if e.Enabled {
			enabled = append(enabled, e.Key)
		}
		if e.Bridge() {
			continue
		}
		for _, name := range telemetry.SourcesOf(&r, e.field(&r)) {
			fed[name]++
		}
	}
	if !slices.Equal(enabled, enabledKeys) {
		t.Errorf("enabled = %v, want %v", enabled, enabledKeys)
	}
	for _, name := range telemetry.Sources() {
		want := 1
		if name == "manufacturer" {
			want = 0
		}
		if fed[name] != want {
			t.Errorf("register %s feeds %d rows, want %d", name, fed[name], want)
		}
	}
}

func TestEntitiesReturnsNewSlice(t *testing.T) {
	a := Entities()
	a[0].Key = "changed"
	if Entities()[0].Key != "battery_soc" {
		t.Error("Entities shares its backing array with callers")
	}
}

func TestEnergyCounters(t *testing.T) {
	energy := []string{
		"grid_port_import_energy", "grid_port_export_energy", "battery_charge_energy",
		"battery_discharge_energy", "solar_energy", "ac_output_energy",
	}
	es := Entities()
	msgs, err := testConfig.BuildDiscovery("1.1.7.34")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range energy {
		i := slices.IndexFunc(es, func(e Entity) bool { return e.Key == key })
		if i < 0 {
			t.Errorf("%s: no row", key)
			continue
		}
		e := es[i]
		if e.Component != Sensor || e.DeviceClass != "energy" || e.StateClass != "total_increasing" || e.Unit != "kWh" || e.Precision != 2 {
			t.Errorf("%s: row %+v, want sensor energy total_increasing kWh precision 2", key, e)
		}
		var p map[string]any
		if err := json.Unmarshal(msgs[i].Payload, &p); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"last_reset", "last_reset_value_template"} {
			if _, ok := p[k]; ok {
				t.Errorf("%s: payload has %s", key, k)
			}
		}
	}
}

// designRow is one row of the design's entity tables, column for column; a
// dash in Prec is -1. source is the register half of the Source column: the
// registers the row's typed field is built from, comma-separated in table
// order, and empty on a bridge-health row.
type designRow struct {
	key, comp, name, class, stateClass, unit, cat string
	prec                                          int
	enabled                                       bool
	source                                        string
}

// codeRegisters returns the source of a code-list row: the ten registers
// prefix1 to prefix10, comma-separated.
func codeRegisters(prefix string) string {
	names := make([]string, 10)
	for i := range names {
		names[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return strings.Join(names, ",")
}

// rowSource returns the registers e's typed field is built from,
// comma-separated in table order, or "" for a bridge-health row.
func rowSource(e Entity) string {
	if e.Bridge() {
		return ""
	}
	var r telemetry.Reading
	return strings.Join(telemetry.SourcesOf(&r, e.field(&r)), ",")
}

// designRows are the design's two entity tables: enabled by default, then
// disabled by default.
var designRows = []designRow{
	{"battery_soc", Sensor, "Battery state of charge", "battery", "measurement", "%", "", -1, true, "system_soc"},
	{"battery_power", Sensor, "Battery power", "power", "measurement", "W", "", 0, true, "battery_power"},
	{"grid_port_power", Sensor, "Grid port power", "power", "measurement", "W", "", 0, true, "grid_power"},
	{"ac_output_power", Sensor, "AC output power", "power", "measurement", "W", "", 0, true, "system_consumption_power"},
	{"inverter_power", Sensor, "Inverter power", "power", "measurement", "W", "", 0, true, "inverter_active_power"},
	{"on_grid", BinarySensor, "On grid", "power", "", "", "", -1, true, "grid_status"},
	{"grid_port_import_energy", Sensor, "Grid port import energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_grid_import"},
	{"grid_port_export_energy", Sensor, "Grid port export energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_grid_export"},
	{"battery_charge_energy", Sensor, "Battery charge energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_battery_charge"},
	{"battery_discharge_energy", Sensor, "Battery discharge energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_battery_discharge"},
	{"solar_energy", Sensor, "Solar energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_solar"},
	{"ac_output_energy", Sensor, "AC output energy", "energy", "total_increasing", "kWh", "", 2, true, "energy_home_consumption"},
	{"device_connected", BinarySensor, "Device connected", "connectivity", "", "", "diagnostic", -1, true, ""},
	{"last_update", Sensor, "Last update", "timestamp", "", "", "diagnostic", -1, true, ""},

	{"battery_full_capacity", Sensor, "Battery full capacity", "energy_storage", "measurement", "Wh", "", -1, false, "battery_full_capacity"},
	{"pack1_soc", Sensor, "Pack 1 state of charge", "battery", "measurement", "%", "", -1, false, "pack1_soc"},
	{"pack1_soh", Sensor, "Pack 1 state of health", "", "measurement", "%", "diagnostic", -1, false, "pack1_soh"},
	{"cell_temperature_min", Sensor, "Cell temperature min", "temperature", "measurement", "°C", "", 1, false, "cell_temperature_min"},
	{"cell_temperature_max", Sensor, "Cell temperature max", "temperature", "measurement", "°C", "", 1, false, "cell_temperature_max"},
	{"cell_voltage_min", Sensor, "Cell voltage min", "voltage", "measurement", "mV", "", -1, false, "cell_voltage_min"},
	{"cell_voltage_max", Sensor, "Cell voltage max", "voltage", "measurement", "mV", "", -1, false, "cell_voltage_max"},
	{"inverter_frequency", Sensor, "Inverter frequency", "frequency", "measurement", "Hz", "", 2, false, "inverter_frequency"},
	{"device_count", Sensor, "System device count", "", "measurement", "", "diagnostic", -1, false, "system_device_count"},
	{"online_device_count", Sensor, "Online device count", "", "measurement", "", "diagnostic", -1, false, "online_device_count"},
	{"online_pack_count", Sensor, "Online pack count", "", "measurement", "", "diagnostic", -1, false, "online_pack_count"},
	{"master_flag", Sensor, "Master flag", "", "", "", "diagnostic", -1, false, "master_flag"},
	{"system_fault_count", Sensor, "System fault count", "", "measurement", "", "diagnostic", -1, false, "system_fault_count"},
	{"system_fault_codes", Sensor, "System fault codes", "", "", "", "diagnostic", -1, false, codeRegisters("system_fault_code_")},
	{"device_error_count", Sensor, "Device error count", "", "measurement", "", "diagnostic", -1, false, "device_error_count"},
	{"device_error_codes", Sensor, "Device error codes", "", "", "", "diagnostic", -1, false, codeRegisters("device_error_code_")},
	{"backup_reserve", Sensor, "Backup reserve", "", "", "%", "diagnostic", -1, false, "backup_reserve"},
	{"soc_lower_limit", Sensor, "SoC lower limit", "", "", "%", "diagnostic", -1, false, "soc_lower_limit"},
	{"soc_upper_limit", Sensor, "SoC upper limit", "", "", "%", "diagnostic", -1, false, "soc_upper_limit"},
	{"breaker_capacity", Sensor, "Breaker capacity", "current", "", "A", "diagnostic", -1, false, "breaker_capacity"},
	{"led_brightness", Sensor, "LED brightness", "", "", "%", "diagnostic", -1, false, "led_brightness"},
	{"firmware_version", Sensor, "Firmware version", "", "", "", "diagnostic", -1, false, "firmware_version"},
	{"phase_type", Sensor, "Phase type", "", "", "", "diagnostic", -1, false, "phase_type"},
	{"device_time", Sensor, "Device time", "timestamp", "", "", "diagnostic", -1, false, "utc_time"},
}

func TestEntityRowsMatchDesign(t *testing.T) {
	es := Entities()
	if len(es) != len(designRows) {
		t.Fatalf("entities = %d, want %d", len(es), len(designRows))
	}
	for i, d := range designRows {
		e := es[i]
		got := designRow{e.Key, e.Component, e.Name, e.DeviceClass, e.StateClass, e.Unit, e.Category, e.Precision, e.Enabled, rowSource(e)}
		if got != d {
			t.Errorf("row %d:\n got %+v\nwant %+v", i, got, d)
		}
		if !e.Bridge() && got.source == "" {
			t.Errorf("row %d (%s): reading row with no source register", i, e.Key)
		}
	}
}

func TestCodeRowsHaveCount(t *testing.T) {
	var r telemetry.Reading
	lists := 0
	for _, e := range Entities() {
		if e.Bridge() {
			continue
		}
		if _, ok := e.field(&r).(*[]int64); !ok {
			continue
		}
		lists++
		if e.count == nil {
			t.Errorf("%s: code-list row has no count accessor", e.Key)
			continue
		}
		got := telemetry.SourcesOf(&r, e.count(&r))
		if prefix := strings.TrimSuffix(e.Key, "_codes"); len(got) != 1 || got[0] != prefix+"_count" {
			t.Errorf("%s: count reads %v, want [%s_count]", e.Key, got, prefix)
		}
	}
	if lists != 2 {
		t.Errorf("code-list rows = %d, want 2", lists)
	}
}
