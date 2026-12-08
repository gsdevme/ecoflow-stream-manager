package telemetry

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// serialRegister is the register whose decoded text [Table.Update] hashes
// into the device ID.
const serialRegister = "serial_number"

// DeviceID returns the device ID for serial: the first 12 lower-case hex
// characters of sha256 of serial, or "" when serial is empty. The hash is
// unkeyed, so the ID is not a secret; it is the only form of the serial that
// leaves the poller besides the masked raw row.
func DeviceID(serial string) string {
	if serial == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(serial))
	return hex.EncodeToString(sum[:])[:12]
}

// Raw is one polled register in the raw view: its catalog entry, the tier of
// its block, its last value and when and how its block was last read.
type Raw struct {
	// Register is the catalog entry.
	Register stream.Register
	// Tier is the tier of the block the register is read in.
	Tier stream.Tier
	// Value is the last value read, already passed through [stream.Masked].
	Value stream.Value
	// ReadAt is the last successful read of the register's block; zero
	// means never read.
	ReadAt time.Time
	// Err is the last error of the register's block; "" when the last read
	// succeeded.
	Err string
}

// Table is the mutable raw view: one [Raw] per register of a poll plan, in
// address order. It is not safe for concurrent use; the owner publishes
// copies from [Table.Rows].
type Table struct {
	rows     []Raw
	index    map[uint16]int
	deviceID string
}

// NewTable returns a table with one never-read row per register in plan, in
// address order.
func NewTable(plan []stream.PollBlock) *Table {
	t := &Table{index: make(map[uint16]int)}
	for _, b := range plan {
		for _, reg := range b.Registers {
			t.rows = append(t.rows, Raw{Register: reg, Tier: b.Tier})
		}
	}
	slices.SortFunc(t.rows, func(a, b Raw) int {
		return cmp.Compare(a.Register.Address, b.Register.Address)
	})
	for i, r := range t.rows {
		t.index[r.Register.Address] = i
	}
	return t
}

// Update records fields, read successfully at at: each matching row gets the
// masked value, ReadAt set to at and its error cleared. Fields for registers
// not in the table are ignored. A serial_number field also sets the device
// ID ([DeviceID] of its decoded text) before its value is masked.
func (t *Table) Update(fields []stream.Field, at time.Time) {
	for _, f := range fields {
		i, ok := t.index[f.Register.Address]
		if !ok {
			continue
		}
		if f.Register.Name == serialRegister {
			t.deviceID = DeviceID(f.Value.Text)
		}
		t.rows[i].Value = stream.Masked(f.Register, f.Value)
		t.rows[i].ReadAt = at
		t.rows[i].Err = ""
	}
}

// Fail records err against every row whose address lies in span; values and
// ReadAt are kept.
func (t *Table) Fail(span stream.Span, err string) {
	end := int(span.Start) + int(span.Count)
	for i := range t.rows {
		if a := int(t.rows[i].Register.Address); a >= int(span.Start) && a < end {
			t.rows[i].Err = err
		}
	}
}

// DeviceID returns the device ID from the last serial_number read, "" until
// it has been read or when it read empty.
func (t *Table) DeviceID() string {
	return t.deviceID
}

// Rows returns a copy of the rows, in address order.
func (t *Table) Rows() []Raw {
	return slices.Clone(t.rows)
}
