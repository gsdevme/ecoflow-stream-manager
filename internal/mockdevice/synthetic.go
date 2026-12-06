package mockdevice

import (
	"fmt"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// syntheticValues are the non-zero readings of the synthetic installation.
// Each value's Type is taken from its register when encoded. The serials are
// made up and labelled SYNTH.
var syntheticValues = []struct {
	name  string
	value stream.Value
}{
	{"phase_type", stream.Value{Int: 2}},
	{"serial_number", stream.Value{Text: "ES22SYNTH0000001"}},
	{"firmware_version", stream.Value{Int: 0x0101071C}},
	{"manufacturer", stream.Value{Text: "EcoFlow"}},
	{"system_device_count", stream.Value{Int: 1}},
	{"master_flag", stream.Value{Int: 1}},
	{"online_device_count", stream.Value{Int: 1}},
	{"online_pack_count", stream.Value{Int: 1}},
	{"system_soc", stream.Value{Int: 57}},
	{"pack1_soc", stream.Value{Int: 57}},
	{"pack1_soh", stream.Value{Int: 100}},
	{"pack1_serial_number", stream.Value{Text: "P101SYNTH0000001"}},
	{"battery_full_capacity", stream.Value{Int: 5024}},
	{"inverter_frequency", stream.Value{Float: 50.01}},
	{"grid_status", stream.Value{Int: 1}},
	{"grid_power", stream.Value{Float: 312.5}},
	{"system_consumption_power", stream.Value{Float: 312.5}},
	{"battery_power", stream.Value{Float: 0}},
	{"cell_temperature_min", stream.Value{Float: 21.5}},
	{"cell_temperature_max", stream.Value{Float: 23.0}},
	{"cell_voltage_max", stream.Value{Int: 3312}},
	{"cell_voltage_min", stream.Value{Int: 3305}},
	{"backup_reserve", stream.Value{Int: 10}},
	{"breaker_capacity", stream.Value{Int: 32}},
	{"soc_lower_limit", stream.Value{Int: 5}},
	{"soc_upper_limit", stream.Value{Int: 100}},
	{"energy_grid_import", stream.Value{Float: 123.4}},
	{"energy_battery_charge", stream.Value{Float: 98.7}},
	{"energy_battery_discharge", stream.Value{Float: 91.2}},
}

// Synthetic returns the words of a made-up installation: one standalone
// AC 5000, master, with one battery pack of about 5,024 Wh and no PV. Every
// readable register is present, keyed by wire address; registers not set
// above hold zero, and strings are empty, including every PV, pack 2 and
// pack 3 register. Write-only registers are absent. Each call returns a new
// map.
//
// Synthetic panics if the register table and the synthetic values disagree,
// which only a change to the table can cause.
func Synthetic() map[uint16]uint16 {
	words := make(map[uint16]uint16)
	for r := range stream.All() {
		if r.Access == stream.WriteOnly {
			continue
		}
		for i := range r.Words {
			words[stream.WireAddress(r)+i] = 0
		}
	}
	for _, sv := range syntheticValues {
		r, ok := stream.ByName(sv.name)
		if !ok {
			panic(fmt.Sprintf("mockdevice: synthetic register %q not in the table", sv.name))
		}
		v := sv.value
		v.Type = r.Type
		encoded, err := stream.Encode(r, v)
		if err != nil {
			panic(fmt.Sprintf("mockdevice: synthetic %s: %v", sv.name, err))
		}
		for i, w := range encoded {
			words[stream.WireAddress(r)+uint16(i)] = w
		}
	}
	return words
}
