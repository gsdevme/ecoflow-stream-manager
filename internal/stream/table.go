package stream

import (
	"cmp"
	"iter"
	"slices"
)

// Identity and system register addresses.
const (
	AddrPhaseType            uint16 = 40002
	AddrSerialNumber         uint16 = 40004
	AddrFirmwareVersion      uint16 = 40012
	AddrManufacturer         uint16 = 40015
	AddrUTCTime              uint16 = 40514
	AddrTimeZone             uint16 = 40518
	AddrSystemDeviceCount    uint16 = 44097
	AddrMasterFlag           uint16 = 44098
	AddrOnlineDeviceCount    uint16 = 44099
	AddrHostElectionPriority uint16 = 44100
	AddrSystemGroupID        uint16 = 44101
)

// Live power and state register addresses.
const (
	AddrInverterActivePower    uint16 = 40023
	AddrSystemConsumptionPower uint16 = 40519
	AddrGridPower              uint16 = 40521
	AddrPVPower                uint16 = 40523
	AddrBatteryPower           uint16 = 40525
	AddrSystemSOC              uint16 = 40527
	AddrInverterFrequency      uint16 = 40594
	AddrPhaseAActivePower      uint16 = 44865
	AddrPhaseBActivePower      uint16 = 44867
	AddrPhaseCActivePower      uint16 = 44869
	AddrPV1Power               uint16 = 48453
	AddrPV2Power               uint16 = 48455
	AddrPV3Power               uint16 = 48457
	AddrPV4Power               uint16 = 48459
	AddrGridStatus             uint16 = 49217
	AddrBypassAC1Power         uint16 = 49218
)

// Battery register addresses.
const (
	AddrBatteryFullCapacity uint16 = 40552
	AddrOnlinePackCount     uint16 = 42081
	AddrPack1SOC            uint16 = 42082
	AddrPack2SOC            uint16 = 42083
	AddrPack3SOC            uint16 = 42084
	AddrChargeCapability    uint16 = 45121
	AddrDischargeCapability uint16 = 45122
	AddrCellTemperatureMin  uint16 = 48707
	AddrCellTemperatureMax  uint16 = 48709
	AddrCellVoltageMax      uint16 = 48711
	AddrCellVoltageMin      uint16 = 48712
	AddrPack1SOH            uint16 = 48961
	AddrPack2SOH            uint16 = 48962
	AddrPack3SOH            uint16 = 48963
	AddrPack1SerialNumber   uint16 = 48977
	AddrPack2SerialNumber   uint16 = 48985
	AddrPack3SerialNumber   uint16 = 48993
)

// Lifetime energy register addresses.
const (
	AddrEnergyGridImport       uint16 = 42161
	AddrEnergyGridExport       uint16 = 42177
	AddrEnergyBatteryCharge    uint16 = 42225
	AddrEnergyBatteryDischarge uint16 = 42241
	AddrEnergySolar            uint16 = 42257
	AddrEnergyHomeConsumption  uint16 = 44609
)

// Fault register addresses.
const (
	AddrSystemFaultCount  uint16 = 42049
	AddrSystemFaultCode1  uint16 = 42050
	AddrSystemFaultCode2  uint16 = 42051
	AddrSystemFaultCode3  uint16 = 42052
	AddrSystemFaultCode4  uint16 = 42053
	AddrSystemFaultCode5  uint16 = 42054
	AddrSystemFaultCode6  uint16 = 42055
	AddrSystemFaultCode7  uint16 = 42056
	AddrSystemFaultCode8  uint16 = 42057
	AddrSystemFaultCode9  uint16 = 42058
	AddrSystemFaultCode10 uint16 = 42059
	AddrDeviceErrorCount  uint16 = 48209
	AddrDeviceErrorCode1  uint16 = 48210
	AddrDeviceErrorCode2  uint16 = 48211
	AddrDeviceErrorCode3  uint16 = 48212
	AddrDeviceErrorCode4  uint16 = 48213
	AddrDeviceErrorCode5  uint16 = 48214
	AddrDeviceErrorCode6  uint16 = 48215
	AddrDeviceErrorCode7  uint16 = 48216
	AddrDeviceErrorCode8  uint16 = 48217
	AddrDeviceErrorCode9  uint16 = 48218
	AddrDeviceErrorCode10 uint16 = 48219
)

// Settings and limits register addresses.
const (
	AddrBackupReserve         uint16 = 40536
	AddrBreakerCapacity       uint16 = 40540
	AddrLEDBrightness         uint16 = 40541
	AddrMaxActiveOutputPower  uint16 = 40546
	AddrMaxActiveInputPower   uint16 = 40548
	AddrBatteryChargeLimit    uint16 = 45633
	AddrBatteryDischargeLimit uint16 = 45635
	AddrMeterImportLimit      uint16 = 45637
	AddrMeterExportLimit      uint16 = 45639
	AddrInverterOutputLimit   uint16 = 45641
	AddrInverterInputLimit    uint16 = 45643
	AddrGridPortOutputLimit   uint16 = 45645
	AddrGridPortInputLimit    uint16 = 45647
	AddrSOCLowerLimit         uint16 = 48705
	AddrSOCUpperLimit         uint16 = 48706
	AddrBypassAC1Switch       uint16 = 49220
)

// Control register addresses. AddrHeartbeat is write-only and must never be
// read.
const (
	AddrHeartbeat           uint16 = 40608
	AddrControlPoint        uint16 = 45649
	AddrBatteryTargetPower  uint16 = 45650
	AddrMeterTargetPower    uint16 = 45651
	AddrInverterTargetPower uint16 = 45652
	AddrGridPortTargetPower uint16 = 45653
)

// table is the documented register map of the STREAM AC 5000, in address
// order. Each status comes from the owner's capture of 2026-12-06 (firmware
// 1.1.7.34), committed as testdata/ac5000-capture.json, by the rule in
// docs/specs/01-register-map.md; TestStatusesMatchRealCapture holds them to
// it. The heartbeat is never read, so it stays Documented.
var table = sortedByAddress([]Register{
	{Name: "phase_type", Address: AddrPhaseType, Type: U16, Words: 1, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Phase type: 1 three-phase, 2 single-phase"},
	{Name: "serial_number", Address: AddrSerialNumber, Type: String, Words: 8, Access: ReadOnly, Group: GroupIdentity, Sensitive: true, Status: Confirmed, Description: "Serial number"},
	{Name: "firmware_version", Address: AddrFirmwareVersion, Type: U32, Words: 2, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Firmware version, four bytes"},
	{Name: "manufacturer", Address: AddrManufacturer, Type: String, Words: 8, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Manufacturer"},
	{Name: "utc_time", Address: AddrUTCTime, Type: U32, Words: 2, Unit: "s", Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "UTC time"},
	{Name: "time_zone", Address: AddrTimeZone, Type: S16, Words: 1, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Time zone, UTC offset × 4 (documented as unused)"},
	{Name: "system_device_count", Address: AddrSystemDeviceCount, Type: U16, Words: 1, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "System device count"},
	{Name: "master_flag", Address: AddrMasterFlag, Type: U16, Words: 1, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Master flag"},
	{Name: "online_device_count", Address: AddrOnlineDeviceCount, Type: U16, Words: 1, Access: ReadOnly, Group: GroupIdentity, Status: Confirmed, Description: "Online device count"},
	{Name: "host_election_priority", Address: AddrHostElectionPriority, Type: U16, Words: 1, Access: ReadWrite, Group: GroupIdentity, Status: Confirmed, Description: "Host election priority"},
	{Name: "system_group_id", Address: AddrSystemGroupID, Type: U32, Words: 2, Access: ReadOnly, Group: GroupIdentity, Sensitive: true, Status: Confirmed, Description: "System group ID"},

	{Name: "inverter_active_power", Address: AddrInverterActivePower, Type: S16, Words: 1, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Inverter total active power, + generation / − charge"},
	{Name: "system_consumption_power", Address: AddrSystemConsumptionPower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "System consumption power"},
	{Name: "grid_power", Address: AddrGridPower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Grid power, + import / − export"},
	{Name: "pv_power", Address: AddrPVPower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "PV power"},
	{Name: "battery_power", Address: AddrBatteryPower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Battery power, + charge / − discharge"},
	{Name: "system_soc", Address: AddrSystemSOC, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "System state of charge"},
	{Name: "inverter_frequency", Address: AddrInverterFrequency, Type: Float32, Words: 2, Unit: "Hz", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Inverter frequency"},
	{Name: "phase_a_active_power", Address: AddrPhaseAActivePower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Phase A active power"},
	{Name: "phase_b_active_power", Address: AddrPhaseBActivePower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Phase B active power"},
	{Name: "phase_c_active_power", Address: AddrPhaseCActivePower, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Phase C active power"},
	{Name: "pv1_power", Address: AddrPV1Power, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "PV1 power"},
	{Name: "pv2_power", Address: AddrPV2Power, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "PV2 power"},
	{Name: "pv3_power", Address: AddrPV3Power, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "PV3 power"},
	{Name: "pv4_power", Address: AddrPV4Power, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "PV4 power"},
	{Name: "grid_status", Address: AddrGridStatus, Type: U16, Words: 1, Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Grid status: 0 off grid, 1 on grid"},
	{Name: "bypass_ac1_power", Address: AddrBypassAC1Power, Type: Float32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupLive, Status: Confirmed, Description: "Bypass AC1 power"},

	{Name: "battery_full_capacity", Address: AddrBatteryFullCapacity, Type: U32, Words: 2, Unit: "Wh", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Full capacity"},
	{Name: "online_pack_count", Address: AddrOnlinePackCount, Type: U16, Words: 1, Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Online pack count (0–12)"},
	{Name: "pack1_soc", Address: AddrPack1SOC, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Pack 1 state of charge"},
	{Name: "pack2_soc", Address: AddrPack2SOC, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: NotFitted, Description: "Pack 2 state of charge"},
	{Name: "pack3_soc", Address: AddrPack3SOC, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: NotFitted, Description: "Pack 3 state of charge"},
	{Name: "charge_capability", Address: AddrChargeCapability, Type: U16, Words: 1, Unit: "W", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Charge capability"},
	{Name: "discharge_capability", Address: AddrDischargeCapability, Type: U16, Words: 1, Unit: "W", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Discharge capability"},
	{Name: "cell_temperature_min", Address: AddrCellTemperatureMin, Type: Float32, Words: 2, Unit: "°C", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Minimum cell temperature"},
	{Name: "cell_temperature_max", Address: AddrCellTemperatureMax, Type: Float32, Words: 2, Unit: "°C", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Maximum cell temperature"},
	{Name: "cell_voltage_max", Address: AddrCellVoltageMax, Type: U16, Words: 1, Unit: "mV", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Maximum cell voltage"},
	{Name: "cell_voltage_min", Address: AddrCellVoltageMin, Type: U16, Words: 1, Unit: "mV", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Minimum cell voltage"},
	{Name: "pack1_soh", Address: AddrPack1SOH, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: Confirmed, Description: "Pack 1 state of health"},
	{Name: "pack2_soh", Address: AddrPack2SOH, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: NotFitted, Description: "Pack 2 state of health"},
	{Name: "pack3_soh", Address: AddrPack3SOH, Type: U16, Words: 1, Unit: "%", Access: ReadOnly, Group: GroupBattery, Status: NotFitted, Description: "Pack 3 state of health"},
	{Name: "pack1_serial_number", Address: AddrPack1SerialNumber, Type: String, Words: 8, Access: ReadOnly, Group: GroupBattery, Sensitive: true, Status: Confirmed, Description: "Pack 1 serial number"},
	{Name: "pack2_serial_number", Address: AddrPack2SerialNumber, Type: String, Words: 8, Access: ReadOnly, Group: GroupBattery, Sensitive: true, Status: NotFitted, Description: "Pack 2 serial number"},
	{Name: "pack3_serial_number", Address: AddrPack3SerialNumber, Type: String, Words: 8, Access: ReadOnly, Group: GroupBattery, Sensitive: true, Status: NotFitted, Description: "Pack 3 serial number"},

	{Name: "energy_grid_import", Address: AddrEnergyGridImport, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime grid import energy"},
	{Name: "energy_grid_export", Address: AddrEnergyGridExport, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime grid export energy"},
	{Name: "energy_battery_charge", Address: AddrEnergyBatteryCharge, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime battery charge energy"},
	{Name: "energy_battery_discharge", Address: AddrEnergyBatteryDischarge, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime battery discharge energy"},
	{Name: "energy_solar", Address: AddrEnergySolar, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime solar energy"},
	{Name: "energy_home_consumption", Address: AddrEnergyHomeConsumption, Type: Float32, Words: 2, Unit: "kWh", Access: ReadOnly, Group: GroupEnergy, Status: Confirmed, Description: "Lifetime home consumption energy"},

	{Name: "system_fault_count", Address: AddrSystemFaultCount, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault count"},
	{Name: "system_fault_code_1", Address: AddrSystemFaultCode1, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 1"},
	{Name: "system_fault_code_2", Address: AddrSystemFaultCode2, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 2"},
	{Name: "system_fault_code_3", Address: AddrSystemFaultCode3, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 3"},
	{Name: "system_fault_code_4", Address: AddrSystemFaultCode4, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 4"},
	{Name: "system_fault_code_5", Address: AddrSystemFaultCode5, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 5"},
	{Name: "system_fault_code_6", Address: AddrSystemFaultCode6, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 6"},
	{Name: "system_fault_code_7", Address: AddrSystemFaultCode7, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 7"},
	{Name: "system_fault_code_8", Address: AddrSystemFaultCode8, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 8"},
	{Name: "system_fault_code_9", Address: AddrSystemFaultCode9, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 9"},
	{Name: "system_fault_code_10", Address: AddrSystemFaultCode10, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "System fault code 10"},
	{Name: "device_error_count", Address: AddrDeviceErrorCount, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error count"},
	{Name: "device_error_code_1", Address: AddrDeviceErrorCode1, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 1"},
	{Name: "device_error_code_2", Address: AddrDeviceErrorCode2, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 2"},
	{Name: "device_error_code_3", Address: AddrDeviceErrorCode3, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 3"},
	{Name: "device_error_code_4", Address: AddrDeviceErrorCode4, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 4"},
	{Name: "device_error_code_5", Address: AddrDeviceErrorCode5, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 5"},
	{Name: "device_error_code_6", Address: AddrDeviceErrorCode6, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 6"},
	{Name: "device_error_code_7", Address: AddrDeviceErrorCode7, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 7"},
	{Name: "device_error_code_8", Address: AddrDeviceErrorCode8, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 8"},
	{Name: "device_error_code_9", Address: AddrDeviceErrorCode9, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 9"},
	{Name: "device_error_code_10", Address: AddrDeviceErrorCode10, Type: U16, Words: 1, Access: ReadOnly, Group: GroupFaults, Status: Confirmed, Description: "Device error code 10"},

	{Name: "backup_reserve", Address: AddrBackupReserve, Type: U16, Words: 1, Unit: "%", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Backup reserve, 0–100"},
	{Name: "breaker_capacity", Address: AddrBreakerCapacity, Type: U16, Words: 1, Unit: "A", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Breaker capacity, 0–120, default 32"},
	{Name: "led_brightness", Address: AddrLEDBrightness, Type: U16, Words: 1, Unit: "%", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "LED brightness"},
	{Name: "max_active_output_power", Address: AddrMaxActiveOutputPower, Type: U32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupSettings, Status: Confirmed, Description: "Maximum active output power"},
	{Name: "max_active_input_power", Address: AddrMaxActiveInputPower, Type: U32, Words: 2, Unit: "W", Access: ReadOnly, Group: GroupSettings, Status: Confirmed, Description: "Maximum active input power"},
	{Name: "battery_charge_limit", Address: AddrBatteryChargeLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Battery charge limit"},
	{Name: "battery_discharge_limit", Address: AddrBatteryDischargeLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Battery discharge limit"},
	{Name: "meter_import_limit", Address: AddrMeterImportLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Meter import limit"},
	{Name: "meter_export_limit", Address: AddrMeterExportLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Meter export (feed-in) limit"},
	{Name: "inverter_output_limit", Address: AddrInverterOutputLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Inverter output limit"},
	{Name: "inverter_input_limit", Address: AddrInverterInputLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Inverter input limit"},
	{Name: "grid_port_output_limit", Address: AddrGridPortOutputLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Grid-port output limit"},
	{Name: "grid_port_input_limit", Address: AddrGridPortInputLimit, Type: U32, Words: 2, Unit: "W", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Grid-port input limit"},
	{Name: "soc_lower_limit", Address: AddrSOCLowerLimit, Type: U16, Words: 1, Unit: "%", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Lower state-of-charge limit"},
	{Name: "soc_upper_limit", Address: AddrSOCUpperLimit, Type: U16, Words: 1, Unit: "%", Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Upper state-of-charge limit"},
	{Name: "bypass_ac1_switch", Address: AddrBypassAC1Switch, Type: U16, Words: 1, Access: ReadWrite, Group: GroupSettings, Status: Confirmed, Description: "Bypass AC1 switch"},

	{Name: "heartbeat", Address: AddrHeartbeat, Type: U16, Words: 1, Access: WriteOnly, Group: GroupControl, Status: Documented, Description: "Heartbeat; write 1 at least every 60 s. Never read"},
	{Name: "control_point", Address: AddrControlPoint, Type: U16, Words: 1, Access: ReadWrite, Group: GroupControl, Status: Confirmed, Description: "Control point: 0 none, 1 battery, 2 meter, 3 inverter, 4 grid port"},
	{Name: "battery_target_power", Address: AddrBatteryTargetPower, Type: S16, Words: 1, Unit: "W", Access: ReadWrite, Group: GroupControl, Status: Confirmed, Description: "Battery target power"},
	{Name: "meter_target_power", Address: AddrMeterTargetPower, Type: S16, Words: 1, Unit: "W", Access: ReadWrite, Group: GroupControl, Status: Confirmed, Description: "Meter target power"},
	{Name: "inverter_target_power", Address: AddrInverterTargetPower, Type: S16, Words: 1, Unit: "W", Access: ReadWrite, Group: GroupControl, Status: Confirmed, Description: "Inverter target power"},
	{Name: "grid_port_target_power", Address: AddrGridPortTargetPower, Type: S16, Words: 1, Unit: "W", Access: ReadWrite, Group: GroupControl, Status: Confirmed, Description: "Grid-port target power"},
})

var (
	byName    = indexBy(func(r Register) string { return r.Name })
	byAddress = indexBy(func(r Register) uint16 { return r.Address })
)

// sortedByAddress sorts regs in place by address and returns it.
func sortedByAddress(regs []Register) []Register {
	slices.SortFunc(regs, func(a, b Register) int { return cmp.Compare(a.Address, b.Address) })
	return regs
}

// indexBy maps key(r) to r for every register in the table.
func indexBy[K comparable](key func(Register) K) map[K]Register {
	m := make(map[K]Register, len(table))
	for _, r := range table {
		m[key(r)] = r
	}
	return m
}

// ControlWritable reports whether addr may be written: it is true for exactly
// heartbeat (40608), control_point (45649) and battery_target_power (45650),
// and false for every other address, settings, limits and reserve included.
// It is the one allowlist of writable registers; the daemon's control adapter
// and the mock device both call it.
//
// heartbeat is allowlisted although its status is Documented: a write-only
// register can never be confirmed by a capture, so it is relied on only on the
// evidence of the owner's control probe of 2026-12-13, recorded in
// docs/specs/01-register-map.md, which showed the device acknowledging the
// writes and dropping the override about 60 s after the last one.
func ControlWritable(addr uint16) bool {
	switch addr {
	case AddrHeartbeat, AddrControlPoint, AddrBatteryTargetPower:
		return true
	}
	return false
}

// All yields every register in the table in ascending address order. Each
// register is a copy; changing it does not change the table.
func All() iter.Seq[Register] {
	return slices.Values(table)
}

// ByName returns the register whose Name is name, and whether there is one.
func ByName(name string) (Register, bool) {
	r, ok := byName[name]
	return r, ok
}

// ByAddress returns the register that starts at catalog address addr, and
// whether there is one. An address inside a multi-word register, such as the
// second word of a float, is not found.
func ByAddress(addr uint16) (Register, bool) {
	r, ok := byAddress[addr]
	return r, ok
}
