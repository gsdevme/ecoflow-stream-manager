package telemetry

import (
	"fmt"
	"math"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// Reading is the typed core: the confirmed, non-sensitive registers grouped
// by subsystem. Every pointer is nil when its register has never been read
// or, for floats, when it decoded to NaN or ±Inf; a real zero is non-nil.
type Reading struct {
	Identity Identity
	System   System
	Battery  Battery
	Grid     Grid
	Inverter Inverter
	Home     Home
	Energy   Energy
	Faults   Faults
	Settings Settings
}

// Identity is what the device says it is. Strings are sanitised for display.
type Identity struct {
	// Manufacturer is the sanitised manufacturer string.
	Manufacturer *string
	// FirmwareVersion is the firmware version as four dotted bytes.
	FirmwareVersion *string
	// PhaseType is 1 for three-phase, 2 for single-phase.
	PhaseType *int64
}

// System is the device clock and multi-device topology.
type System struct {
	// DeviceTime is the device's clock, in UTC.
	DeviceTime        *time.Time
	DeviceCount       *int64
	MasterFlag        *int64
	OnlineDeviceCount *int64
	OnlinePackCount   *int64
}

// Battery is the system state of charge, battery power and pack 1 health.
type Battery struct {
	// SOC is the system state of charge, in percent.
	SOC *int64
	// PowerW is + charge / − discharge, in watts.
	PowerW           *float64
	FullCapacityWh   *int64
	Pack1SOC         *int64
	Pack1SOH         *int64
	CellTempMinC     *float64
	CellTempMaxC     *float64
	CellVoltageMinMV *int64
	CellVoltageMaxMV *int64
}

// Grid is the grid connection.
type Grid struct {
	// PowerW is + import / − export, in watts.
	PowerW *float64
	// OnGrid is nil when grid_status is neither 0 nor 1.
	OnGrid *bool
}

// Inverter is the inverter output.
type Inverter struct {
	// ActivePowerW is + generation / − charge, in watts.
	ActivePowerW *int64
	FrequencyHz  *float64
}

// Home is the household load.
type Home struct {
	// ConsumptionW is the system consumption power, in watts.
	ConsumptionW *float64
}

// Energy is the lifetime energy counters, in kWh.
type Energy struct {
	GridImportKWh       *float64
	GridExportKWh       *float64
	BatteryChargeKWh    *float64
	BatteryDischargeKWh *float64
	SolarKWh            *float64
	HomeConsumptionKWh  *float64
}

// Faults is the fault and error counts and their non-zero codes, in code
// order; a code slice is nil when no code is non-zero.
type Faults struct {
	SystemFaultCount *int64
	SystemFaultCodes []int64
	DeviceErrorCount *int64
	DeviceErrorCodes []int64
}

// Settings is the configuration the typed core exposes, read only.
type Settings struct {
	BackupReservePct *int64
	SOCLowerLimitPct *int64
	SOCUpperLimitPct *int64
	BreakerCapacityA *int64
	LEDBrightnessPct *int64
}

// source maps one register, by name, into a Reading: field returns a
// pointer to the field the register feeds, and set writes a value into it.
type source struct {
	name  string
	field func(r *Reading) any
	set   func(r *Reading, v stream.Value)
}

// sources is the typed core's register table, in the order [Sources] lists.
var sources = buildSources()

// buildSources returns the typed register table. Fault and error codes are
// generated in code order, so [Build] appends them in that order.
func buildSources() []source {
	s := []source{
		{"manufacturer", func(r *Reading) any { return &r.Identity.Manufacturer }, func(r *Reading, v stream.Value) {
			r.Identity.Manufacturer = new(v.String())
		}},
		{"firmware_version", func(r *Reading) any { return &r.Identity.FirmwareVersion }, func(r *Reading, v stream.Value) {
			r.Identity.FirmwareVersion = new(stream.FirmwareVersion(uint32(v.Int)))
		}},
		intSource("phase_type", func(r *Reading) **int64 { return &r.Identity.PhaseType }),
		{"utc_time", func(r *Reading) any { return &r.System.DeviceTime }, func(r *Reading, v stream.Value) {
			r.System.DeviceTime = new(time.Unix(v.Int, 0).UTC())
		}},
		intSource("system_device_count", func(r *Reading) **int64 { return &r.System.DeviceCount }),
		intSource("master_flag", func(r *Reading) **int64 { return &r.System.MasterFlag }),
		intSource("online_device_count", func(r *Reading) **int64 { return &r.System.OnlineDeviceCount }),
		intSource("online_pack_count", func(r *Reading) **int64 { return &r.System.OnlinePackCount }),
		intSource("system_soc", func(r *Reading) **int64 { return &r.Battery.SOC }),
		floatSource("battery_power", func(r *Reading) **float64 { return &r.Battery.PowerW }),
		intSource("battery_full_capacity", func(r *Reading) **int64 { return &r.Battery.FullCapacityWh }),
		intSource("pack1_soc", func(r *Reading) **int64 { return &r.Battery.Pack1SOC }),
		intSource("pack1_soh", func(r *Reading) **int64 { return &r.Battery.Pack1SOH }),
		floatSource("cell_temperature_min", func(r *Reading) **float64 { return &r.Battery.CellTempMinC }),
		floatSource("cell_temperature_max", func(r *Reading) **float64 { return &r.Battery.CellTempMaxC }),
		intSource("cell_voltage_min", func(r *Reading) **int64 { return &r.Battery.CellVoltageMinMV }),
		intSource("cell_voltage_max", func(r *Reading) **int64 { return &r.Battery.CellVoltageMaxMV }),
		floatSource("grid_power", func(r *Reading) **float64 { return &r.Grid.PowerW }),
		{"grid_status", func(r *Reading) any { return &r.Grid.OnGrid }, setOnGrid},
		intSource("inverter_active_power", func(r *Reading) **int64 { return &r.Inverter.ActivePowerW }),
		floatSource("inverter_frequency", func(r *Reading) **float64 { return &r.Inverter.FrequencyHz }),
		floatSource("system_consumption_power", func(r *Reading) **float64 { return &r.Home.ConsumptionW }),
		floatSource("energy_grid_import", func(r *Reading) **float64 { return &r.Energy.GridImportKWh }),
		floatSource("energy_grid_export", func(r *Reading) **float64 { return &r.Energy.GridExportKWh }),
		floatSource("energy_battery_charge", func(r *Reading) **float64 { return &r.Energy.BatteryChargeKWh }),
		floatSource("energy_battery_discharge", func(r *Reading) **float64 { return &r.Energy.BatteryDischargeKWh }),
		floatSource("energy_solar", func(r *Reading) **float64 { return &r.Energy.SolarKWh }),
		floatSource("energy_home_consumption", func(r *Reading) **float64 { return &r.Energy.HomeConsumptionKWh }),
		intSource("system_fault_count", func(r *Reading) **int64 { return &r.Faults.SystemFaultCount }),
	}
	s = append(s, codes("system_fault_code_%d", func(r *Reading) *[]int64 { return &r.Faults.SystemFaultCodes })...)
	s = append(s, intSource("device_error_count", func(r *Reading) **int64 { return &r.Faults.DeviceErrorCount }))
	s = append(s, codes("device_error_code_%d", func(r *Reading) *[]int64 { return &r.Faults.DeviceErrorCodes })...)
	return append(s,
		intSource("backup_reserve", func(r *Reading) **int64 { return &r.Settings.BackupReservePct }),
		intSource("soc_lower_limit", func(r *Reading) **int64 { return &r.Settings.SOCLowerLimitPct }),
		intSource("soc_upper_limit", func(r *Reading) **int64 { return &r.Settings.SOCUpperLimitPct }),
		intSource("breaker_capacity", func(r *Reading) **int64 { return &r.Settings.BreakerCapacityA }),
		intSource("led_brightness", func(r *Reading) **int64 { return &r.Settings.LEDBrightnessPct }),
	)
}

// intSource returns the source of an integer field, copying the integer
// value into it.
func intSource(name string, field func(*Reading) **int64) source {
	return source{name, func(r *Reading) any { return field(r) }, func(r *Reading, v stream.Value) {
		*field(r) = new(v.Int)
	}}
}

// floatSource returns the source of a float field, copying a finite value
// into it and leaving it nil for NaN or ±Inf.
func floatSource(name string, field func(*Reading) **float64) source {
	return source{name, func(r *Reading) any { return field(r) }, func(r *Reading, v stream.Value) {
		if math.IsNaN(v.Float) || math.IsInf(v.Float, 0) {
			return
		}
		*field(r) = new(v.Float)
	}}
}

// setOnGrid maps grid_status 0 to false and 1 to true; any other value
// leaves OnGrid nil.
func setOnGrid(r *Reading, v stream.Value) {
	switch v.Int {
	case 0:
		r.Grid.OnGrid = new(false)
	case 1:
		r.Grid.OnGrid = new(true)
	}
}

// codes returns the ten code sources named by format, each appending its
// value to the slice when it is non-zero.
func codes(format string, field func(*Reading) *[]int64) []source {
	s := make([]source, 0, 10)
	for i := 1; i <= 10; i++ {
		s = append(s, source{fmt.Sprintf(format, i), func(r *Reading) any { return field(r) }, func(r *Reading, v stream.Value) {
			if v.Int != 0 {
				p := field(r)
				*p = append(*p, v.Int)
			}
		}})
	}
	return s
}

// Sources returns the names of the registers the typed core is built from,
// in table order.
func Sources() []string {
	names := make([]string, len(sources))
	for i, s := range sources {
		names[i] = s.name
	}
	return names
}

// SourcesOf returns the names of the registers, in table order, that the
// field of r that field points at is built from: one for most fields, ten
// for a list of fault or error codes. field must be a pointer to a field of
// one of r's subsystem structs, such as &r.Battery.SOC; any other pointer
// gives nil. It lets a consumer show a typed value's age without repeating
// the mapping.
func SourcesOf(r *Reading, field any) []string {
	var names []string
	for _, s := range sources {
		if s.field(r) == field {
			names = append(names, s.name)
		}
	}
	return names
}

// Build returns the typed core of rows. Rows that have never been read, and
// rows for registers outside [Sources], are ignored.
func Build(rows []Raw) Reading {
	byName := make(map[string]Raw, len(rows))
	for _, row := range rows {
		byName[row.Register.Name] = row
	}
	var r Reading
	for _, s := range sources {
		row, ok := byName[s.name]
		if !ok || row.ReadAt.IsZero() {
			continue
		}
		s.set(&r, row.Value)
	}
	return r
}
