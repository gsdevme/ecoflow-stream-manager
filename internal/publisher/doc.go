// Package publisher publishes Home Assistant discovery, availability, state
// and, with device control on, the plan document for one device through a
// Publisher, and runs the publish loop. The plan document comes from an
// [Options] function, so the package never imports internal/control.
//
// [Service] builds every payload with internal/homeassistant from the
// current [telemetry.Snapshot] and hands it to a [Publisher], the only seam
// to a transport: the service never imports one. In broker mode the
// publisher is the MQTT client; mock mode and tests use [Discard] and
// [Recording].
//
// The device ID, never the serial number, is the only identifier in what
// the service publishes, reports or logs.
package publisher
