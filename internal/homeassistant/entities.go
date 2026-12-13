package homeassistant

import (
	"slices"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// Entity is one row of the entity table: a Home Assistant entity and the
// value it publishes.
//
// Key is the state-document key and the suffix of the unique ID and the
// discovery topic. Once published it is permanent: renaming it orphans the
// entity in Home Assistant.
type Entity struct {
	Component, Key, Name                    string
	DeviceClass, StateClass, Unit, Category string
	// Precision is suggested_display_precision; -1 omits the key.
	Precision int
	// Enabled false adds "enabled_by_default": false.
	Enabled bool

	// Options lists the states of an enum sensor; nil omits the key.
	Options []string
	// StateTopic and ValueTemplate are a control sensor's state_topic and
	// value_template; a table row leaves them empty and reads ~/state at its
	// key.
	StateTopic, ValueTemplate string
	// JSONAttributesTemplate, when set, adds json_attributes_template and
	// json_attributes_topic ~/plan.
	JSONAttributesTemplate string
	// CommandTopic and PayloadPress are a button's command_topic and
	// payload_press.
	CommandTopic, PayloadPress string

	// control marks a row of [ControlEntities]: it describes the daemon, so
	// it uses bridge availability only.
	control bool

	// field returns a pointer to the typed field the row reads, in the form
	// telemetry.SourcesOf takes; nil on a bridge row.
	field func(*telemetry.Reading) any
	// count returns the fault or error count of a code row, whose sources
	// also decide whether the codes are stale; nil on any other row.
	count func(*telemetry.Reading) **int64
	// bridge returns the value of a bridge-health row from the snapshot;
	// nil on a reading row.
	bridge func(*telemetry.Snapshot, time.Time) any
}

// Bridge reports whether e is available on the bridge topic alone: a
// bridge-health entity, read from the snapshot rather than the device, or a
// control entity, which describes the daemon.
func (e Entity) Bridge() bool {
	return e.bridge != nil || e.control
}

// Entities returns the entity table, in publishing order: the 14 entities
// enabled by default, then the 24 disabled. Each call returns a new slice.
func Entities() []Entity {
	return slices.Clone(entities)
}

// Row flags and the precision that omits suggested_display_precision.
const (
	on          = true
	off         = false
	noPrecision = -1
)

// entities is the entity table of the MQTT spec, row for row. The typed
// manufacturer has no row: the device block carries the constant.
var entities = []Entity{
	sensor("battery_soc", "Battery state of charge", "battery", "measurement", "%", "", noPrecision, on, func(r *telemetry.Reading) any { return &r.Battery.SOC }),
	sensor("battery_power", "Battery power", "power", "measurement", "W", "", 0, on, func(r *telemetry.Reading) any { return &r.Battery.PowerW }),
	sensor("grid_port_power", "Grid port power", "power", "measurement", "W", "", 0, on, func(r *telemetry.Reading) any { return &r.Grid.PowerW }),
	sensor("ac_output_power", "AC output power", "power", "measurement", "W", "", 0, on, func(r *telemetry.Reading) any { return &r.Home.ConsumptionW }),
	sensor("inverter_power", "Inverter power", "power", "measurement", "W", "", 0, on, func(r *telemetry.Reading) any { return &r.Inverter.ActivePowerW }),
	binary("on_grid", "On grid", "power", func(r *telemetry.Reading) any { return &r.Grid.OnGrid }),
	sensor("grid_port_import_energy", "Grid port import energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.GridImportKWh }),
	sensor("grid_port_export_energy", "Grid port export energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.GridExportKWh }),
	sensor("battery_charge_energy", "Battery charge energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.BatteryChargeKWh }),
	sensor("battery_discharge_energy", "Battery discharge energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.BatteryDischargeKWh }),
	sensor("solar_energy", "Solar energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.SolarKWh }),
	sensor("ac_output_energy", "AC output energy", "energy", "total_increasing", "kWh", "", 2, on, func(r *telemetry.Reading) any { return &r.Energy.HomeConsumptionKWh }),
	bridge(BinarySensor, "device_connected", "Device connected", "connectivity", deviceConnected),
	bridge(Sensor, "last_update", "Last update", "timestamp", lastUpdate),

	sensor("battery_full_capacity", "Battery full capacity", "energy_storage", "measurement", "Wh", "", noPrecision, off, func(r *telemetry.Reading) any { return &r.Battery.FullCapacityWh }),
	sensor("pack1_soc", "Pack 1 state of charge", "battery", "measurement", "%", "", noPrecision, off, func(r *telemetry.Reading) any { return &r.Battery.Pack1SOC }),
	sensor("pack1_soh", "Pack 1 state of health", "", "measurement", "%", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Battery.Pack1SOH }),
	sensor("cell_temperature_min", "Cell temperature min", "temperature", "measurement", "°C", "", 1, off, func(r *telemetry.Reading) any { return &r.Battery.CellTempMinC }),
	sensor("cell_temperature_max", "Cell temperature max", "temperature", "measurement", "°C", "", 1, off, func(r *telemetry.Reading) any { return &r.Battery.CellTempMaxC }),
	sensor("cell_voltage_min", "Cell voltage min", "voltage", "measurement", "mV", "", noPrecision, off, func(r *telemetry.Reading) any { return &r.Battery.CellVoltageMinMV }),
	sensor("cell_voltage_max", "Cell voltage max", "voltage", "measurement", "mV", "", noPrecision, off, func(r *telemetry.Reading) any { return &r.Battery.CellVoltageMaxMV }),
	sensor("inverter_frequency", "Inverter frequency", "frequency", "measurement", "Hz", "", 2, off, func(r *telemetry.Reading) any { return &r.Inverter.FrequencyHz }),
	sensor("device_count", "System device count", "", "measurement", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.System.DeviceCount }),
	sensor("online_device_count", "Online device count", "", "measurement", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.System.OnlineDeviceCount }),
	sensor("online_pack_count", "Online pack count", "", "measurement", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.System.OnlinePackCount }),
	sensor("master_flag", "Master flag", "", "", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.System.MasterFlag }),
	sensor("system_fault_count", "System fault count", "", "measurement", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Faults.SystemFaultCount }),
	codes("system_fault_codes", "System fault codes", func(r *telemetry.Reading) any { return &r.Faults.SystemFaultCodes }, func(r *telemetry.Reading) **int64 { return &r.Faults.SystemFaultCount }),
	sensor("device_error_count", "Device error count", "", "measurement", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Faults.DeviceErrorCount }),
	codes("device_error_codes", "Device error codes", func(r *telemetry.Reading) any { return &r.Faults.DeviceErrorCodes }, func(r *telemetry.Reading) **int64 { return &r.Faults.DeviceErrorCount }),
	sensor("backup_reserve", "Backup reserve", "", "", "%", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Settings.BackupReservePct }),
	sensor("soc_lower_limit", "SoC lower limit", "", "", "%", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Settings.SOCLowerLimitPct }),
	sensor("soc_upper_limit", "SoC upper limit", "", "", "%", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Settings.SOCUpperLimitPct }),
	sensor("breaker_capacity", "Breaker capacity", "current", "", "A", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Settings.BreakerCapacityA }),
	sensor("led_brightness", "LED brightness", "", "", "%", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Settings.LEDBrightnessPct }),
	sensor("firmware_version", "Firmware version", "", "", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Identity.FirmwareVersion }),
	sensor("phase_type", "Phase type", "", "", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.Identity.PhaseType }),
	sensor("device_time", "Device time", "timestamp", "", "", "diagnostic", noPrecision, off, func(r *telemetry.Reading) any { return &r.System.DeviceTime }),
}

// sensor returns a sensor row reading the typed field field.
func sensor(key, name, class, stateClass, unit, category string, precision int, enabled bool, field func(*telemetry.Reading) any) Entity {
	return Entity{
		Component: Sensor, Key: key, Name: name,
		DeviceClass: class, StateClass: stateClass, Unit: unit, Category: category,
		Precision: precision, Enabled: enabled, field: field,
	}
}

// binary returns an enabled binary sensor reading the boolean field field.
func binary(key, name, class string, field func(*telemetry.Reading) any) Entity {
	e := sensor(key, name, class, "", "", "", noPrecision, on, field)
	e.Component = BinarySensor
	return e
}

// codes returns a disabled diagnostic text sensor of the fault or error
// codes at field, whose count is at count.
func codes(key, name string, field func(*telemetry.Reading) any, count func(*telemetry.Reading) **int64) Entity {
	e := sensor(key, name, "", "", "", "diagnostic", noPrecision, off, field)
	e.count = count
	return e
}

// bridge returns an enabled diagnostic bridge-health row whose value value
// computes from the snapshot.
func bridge(component, key, name, class string, value func(*telemetry.Snapshot, time.Time) any) Entity {
	return Entity{
		Component: component, Key: key, Name: name, DeviceClass: class, Category: "diagnostic",
		Precision: noPrecision, Enabled: on, bridge: value,
	}
}

// deviceConnected reports whether the poller holds a connection to the
// device; it is never null.
func deviceConnected(snap *telemetry.Snapshot, _ time.Time) any {
	return snap.Link.State == telemetry.LinkConnected
}

// lastUpdate returns the fast tier's last complete pass in RFC 3339 UTC, or
// nil before the first. It is never nulled for staleness: its age is its
// meaning.
func lastUpdate(snap *telemetry.Snapshot, _ time.Time) any {
	t := snap.Tier(stream.TierFast).LastComplete
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}
