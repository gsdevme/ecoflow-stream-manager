// Package telemetry turns decoded block reads into the views the rest of the
// daemon consumes: the raw table of every polled register ([Table], [Raw]),
// the typed core built from it ([Reading], [Build]) and the snapshot the
// poller publishes. The table also derives the device ID ([DeviceID]) from
// the serial number, the only identifier other packages use.
//
// The package is pure: it does no I/O, starts no goroutines and imports no
// internal package but stream. The poller owns the only live Table and
// publishes copies of its rows.
//
// Every power is exactly as the device reports it, with the catalog's sign
// convention: battery + charge / − discharge; grid + import / − export;
// inverter + generation / − charge. Nothing is re-signed.
//
// Recorded hypothesis, which nothing relies on: in two samples
// inverter_active_power ≈ system_consumption_power + grid_power (134 = 140 +
// (−6); 147 ≈ 142 + 8). If that holds, grid_power is positive when
// exporting, contradicting the catalog convention.
package telemetry
