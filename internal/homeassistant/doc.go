// Package homeassistant builds Home Assistant MQTT discovery and state
// payloads from a telemetry snapshot. It is pure: no I/O, no clock (callers
// pass now), no goroutines, and it imports no internal package but telemetry
// and stream.
//
// The device ID, the hash of the serial number that [telemetry.Snapshot]
// carries, is the only identifier in its topics, unique IDs and payloads;
// nothing here sees the serial number itself.
//
// [Entities] is the entity table; [Config] names a device's topics and
// builds its discovery configs, its state document and its availability
// payloads. Transport, QoS and retain belong to the caller.
package homeassistant
