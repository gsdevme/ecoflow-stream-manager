// Package stream is the register map of the EcoFlow STREAM AC 5000 and
// everything that captures and interprets it.
//
// The table lists every documented holding register with its address, type,
// access, unit, group and confirmation status; [All], [ByName] and
// [ByAddress] read it. [Decode] turns the raw words of one register into a
// typed [Value], and [Encode] is its inverse for fakes and tests.
// [RegistersIn] lists the registers a [Span] tiles exactly, and [DecodeSpan]
// decodes the words of one block read into a [Field] per register.
//
// [Fixture] is the capture file format: [Fixture.Redact] masks sensitive
// identifiers, and [WriteFile] writes a redacted fixture atomically, so an
// existing file is replaced only by a complete one. [Capture] runs the
// read-only capture procedure over any [Reader], and [WriteSummary] prints
// a sanitised summary of the result. The package does not import the Modbus
// client; the caller supplies the [Reader].
package stream

import "fmt"

// Type is the wire encoding of a register's value.
type Type uint8

// Register value types. The zero Type is invalid.
const (
	// U16 is an unsigned 16-bit integer in one word.
	U16 Type = iota + 1
	// S16 is a two's-complement signed 16-bit integer in one word.
	S16
	// U32 is an unsigned 32-bit integer over two words, high word first.
	U32
	// S32 is a two's-complement signed 32-bit integer over two words, high
	// word first.
	S32
	// Float32 is an IEEE-754 single-precision float over two words, high
	// word first.
	Float32
	// String is sixteen bytes of text over eight words, high byte first,
	// padded with NUL or space.
	String
)

// String returns the lower-case name of the type, such as "float32".
func (t Type) String() string {
	switch t {
	case U16:
		return "u16"
	case S16:
		return "s16"
	case U32:
		return "u32"
	case S32:
		return "s32"
	case Float32:
		return "float32"
	case String:
		return "string"
	}
	return fmt.Sprintf("type(%d)", uint8(t))
}

// Access is what the device documents a register as allowing.
type Access uint8

// Register access modes. The zero Access is invalid.
const (
	// ReadOnly registers can be read and not written.
	ReadOnly Access = iota + 1
	// ReadWrite registers can be read and written.
	ReadWrite
	// WriteOnly registers must never be read.
	WriteOnly
)

// String returns the lower-case name of the access mode, such as
// "read_only".
func (a Access) String() string {
	switch a {
	case ReadOnly:
		return "read_only"
	case ReadWrite:
		return "read_write"
	case WriteOnly:
		return "write_only"
	}
	return fmt.Sprintf("access(%d)", uint8(a))
}

// Status is how far a register's catalog entry has been confirmed against a
// real device.
type Status uint8

// Register confirmation statuses. The zero Status is invalid.
const (
	// Documented registers are in the catalog and not yet seen on a device.
	Documented Status = iota + 1
	// Confirmed registers read successfully in a committed capture and
	// decode plausibly.
	Confirmed
	// Absent registers answered with an exception in a capture: this model
	// does not have them.
	Absent
	// NotFitted registers answered with an exception or an empty value that
	// the installation explains, such as a pack 3 register on a one-pack
	// system; nothing is learned about the model.
	NotFitted
	// Mismatch registers read but disagree with the catalog.
	Mismatch
)

// String returns the lower-case name of the status, such as "not_fitted".
func (s Status) String() string {
	switch s {
	case Documented:
		return "documented"
	case Confirmed:
		return "confirmed"
	case Absent:
		return "absent"
	case NotFitted:
		return "not_fitted"
	case Mismatch:
		return "mismatch"
	}
	return fmt.Sprintf("status(%d)", uint8(s))
}

// Group is the area of the system a register describes.
type Group uint8

// Register groups. The zero Group is invalid.
const (
	// GroupIdentity holds identity, time and multi-device topology.
	GroupIdentity Group = iota + 1
	// GroupLive holds instantaneous power and state.
	GroupLive
	// GroupBattery holds capacity, pack and cell readings.
	GroupBattery
	// GroupEnergy holds lifetime energy counters.
	GroupEnergy
	// GroupFaults holds fault and error counts and codes.
	GroupFaults
	// GroupSettings holds configuration and power limits.
	GroupSettings
	// GroupControl holds the heartbeat and remote power control.
	GroupControl
)

// String returns the lower-case name of the group without its prefix, such
// as "identity".
func (g Group) String() string {
	switch g {
	case GroupIdentity:
		return "identity"
	case GroupLive:
		return "live"
	case GroupBattery:
		return "battery"
	case GroupEnergy:
		return "energy"
	case GroupFaults:
		return "faults"
	case GroupSettings:
		return "settings"
	case GroupControl:
		return "control"
	}
	return fmt.Sprintf("group(%d)", uint8(g))
}

// Register is one catalog entry: a holding register read with function 03.
type Register struct {
	// Name is the stable snake_case key of the register.
	Name string
	// Address is the catalog address as EcoFlow documents it; use
	// [WireAddress] for the address to put on the wire.
	Address uint16
	// Type is the encoding of the value.
	Type Type
	// Words is the number of 16-bit registers the value spans.
	Words uint16
	// Unit is the unit of the decoded value, or "" when it has none.
	Unit string
	// Access is the documented access mode.
	Access Access
	// Group is the area of the system the register describes.
	Group Group
	// Sensitive marks an identifier that must be redacted before the value
	// leaves the machine.
	Sensitive bool
	// Status is how far the entry has been confirmed against a device.
	Status Status
	// Description is a one-line meaning of the value.
	Description string
}

// WireAddress returns the register address to send in a Modbus request for
// r. The catalog address is used as-is, and this is where that convention is
// declared. A capture showing an offset means changing it here and also
// revisiting Fixture.WordMap, the mock device's word map, the fixed block,
// gap and SunSpec probe spans, [RegistersIn], and telemetry.NewTable's
// address index and telemetry.Table.Fail, which all compare or equate the
// catalog address with the wire address.
func WireAddress(r Register) uint16 {
	return r.Address
}
