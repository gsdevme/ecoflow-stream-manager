package stream_test

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

func TestTableHas94Registers(t *testing.T) {
	if n := len(slices.Collect(stream.All())); n != 94 {
		t.Fatalf("table has %d registers, want 94", n)
	}
}

func TestExactlyOneWriteOnly(t *testing.T) {
	var writeOnly []stream.Register
	for r := range stream.All() {
		if r.Access == stream.WriteOnly {
			writeOnly = append(writeOnly, r)
		}
	}
	if len(writeOnly) != 1 {
		t.Fatalf("got %d write-only registers, want 1: %v", len(writeOnly), writeOnly)
	}
	if r := writeOnly[0]; r.Name != "heartbeat" || r.Address != 40608 {
		t.Errorf("write-only register is %s at %d, want heartbeat at 40608", r.Name, r.Address)
	}
}

func TestNamesUniqueAndSnakeCase(t *testing.T) {
	snake := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	seen := map[string]uint16{}
	for r := range stream.All() {
		if !snake.MatchString(r.Name) {
			t.Errorf("register %d name %q is not snake_case", r.Address, r.Name)
		}
		if prev, dup := seen[r.Name]; dup {
			t.Errorf("name %q used at %d and %d", r.Name, prev, r.Address)
		}
		seen[r.Name] = r.Address
	}
}

func TestNoOverlap(t *testing.T) {
	claimed := map[uint32]string{}
	for r := range stream.All() {
		if r.Words == 0 {
			t.Errorf("%s has zero words", r.Name)
		}
		for a := uint32(r.Address); a < uint32(r.Address)+uint32(r.Words); a++ {
			if owner, ok := claimed[a]; ok {
				t.Errorf("address %d claimed by both %s and %s", a, owner, r.Name)
			}
			claimed[a] = r.Name
		}
	}
}

func TestWordsMatchType(t *testing.T) {
	want := map[stream.Type]uint16{
		stream.U16:     1,
		stream.S16:     1,
		stream.U32:     2,
		stream.S32:     2,
		stream.Float32: 2,
		stream.String:  8,
	}
	for r := range stream.All() {
		w, ok := want[r.Type]
		if !ok {
			t.Errorf("%s has unknown type %v", r.Name, r.Type)
			continue
		}
		if r.Words != w {
			t.Errorf("%s is %v with %d words, want %d", r.Name, r.Type, r.Words, w)
		}
	}
}

func TestAllIsAddressOrdered(t *testing.T) {
	regs := slices.Collect(stream.All())
	if !slices.IsSortedFunc(regs, func(a, b stream.Register) int { return int(a.Address) - int(b.Address) }) {
		t.Fatal("All() is not in address order")
	}
	for i := 1; i < len(regs); i++ {
		if regs[i].Address == regs[i-1].Address {
			t.Errorf("address %d appears twice", regs[i].Address)
		}
	}
}

func TestSensitiveSet(t *testing.T) {
	want := []uint16{40004, 44101, 48977, 48985, 48993}
	var got []uint16
	for r := range stream.All() {
		if r.Sensitive {
			got = append(got, r.Address)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("sensitive addresses = %v, want %v", got, want)
	}
}

// realMismatches lists the registers the real capture read but that disagree
// with the catalog, each with how; 01-register-map.md records the same. It
// is empty: phase_type, the catalog's suspect entry, read 2, which the
// catalog documents as single-phase. All three per-phase power registers
// read 0 W, so they neither support nor contradict that.
var realMismatches = map[string]string{}

// expectedStatus derives a register's status from the real capture by the
// rule in 01-register-map.md. A write-only register is never read and stays
// documented, as does one the capture has no evidence for: missing, or
// failed without a Modbus exception. A pack 2 or pack 3 register that raised
// an exception or read zero or empty is not fitted; any other exception
// means absent; a register in realMismatches is a mismatch; and any other
// successful, decodable read is confirmed.
func expectedStatus(reg stream.Register, rd stream.Read, captured bool) stream.Status {
	if reg.Access == stream.WriteOnly || !captured {
		return stream.Documented
	}
	words, ok := rd.Raw()
	var v stream.Value
	var decodeErr error
	if ok {
		v, decodeErr = stream.Decode(reg, words)
	}
	if isPack2Or3(reg.Name) {
		if rd.Exception != 0 || (ok && decodeErr == nil && v == (stream.Value{Type: reg.Type})) {
			return stream.NotFitted
		}
	}
	switch {
	case rd.Exception != 0:
		return stream.Absent
	case !ok || decodeErr != nil:
		return stream.Documented
	}
	if _, bad := realMismatches[reg.Name]; bad {
		return stream.Mismatch
	}
	return stream.Confirmed
}

// isPack2Or3 reports whether name is a pack 2 or pack 3 register.
func isPack2Or3(name string) bool {
	return strings.HasPrefix(name, "pack2_") || strings.HasPrefix(name, "pack3_")
}

func TestStatusesMatchRealCapture(t *testing.T) {
	f := loadRealCapture(t)
	for name := range realMismatches {
		if _, ok := stream.ByName(name); !ok {
			t.Errorf("realMismatches names %q, which is not in the table", name)
		}
	}
	for r := range stream.All() {
		rd, captured := findRead(f, r.Name)
		if want := expectedStatus(r, rd, captured); r.Status != want {
			t.Errorf("%s status is %v, the capture says %v", r.Name, r.Status, want)
		}
	}
}

func TestGroupSizes(t *testing.T) {
	want := map[stream.Group]int{
		stream.GroupIdentity: 11,
		stream.GroupLive:     16,
		stream.GroupBattery:  17,
		stream.GroupEnergy:   6,
		stream.GroupFaults:   22,
		stream.GroupSettings: 16,
		stream.GroupControl:  6,
	}
	got := map[stream.Group]int{}
	for r := range stream.All() {
		got[r.Group]++
	}
	if !maps.Equal(got, want) {
		t.Errorf("group sizes = %v, want %v", got, want)
	}
}

func TestEveryRegisterDescribed(t *testing.T) {
	for r := range stream.All() {
		if r.Description == "" {
			t.Errorf("%s has no description", r.Name)
		}
	}
}

func TestSpotChecks(t *testing.T) {
	grid, ok := stream.ByName("grid_power")
	if !ok {
		t.Fatal(`ByName("grid_power") not found`)
	}
	if grid.Address != 40521 || grid.Type != stream.Float32 || grid.Access != stream.ReadOnly || grid.Unit != "W" {
		t.Errorf("grid_power = %+v, want 40521 float32 read-only W", grid)
	}

	target, ok := stream.ByAddress(45650)
	if !ok {
		t.Fatal("ByAddress(45650) not found")
	}
	if target.Name != "battery_target_power" || target.Type != stream.S16 || target.Access != stream.ReadWrite {
		t.Errorf("45650 = %+v, want battery_target_power s16 read-write", target)
	}

	if r, ok := stream.ByAddress(40520); ok {
		t.Errorf("ByAddress(40520) found %s, want not found (second word of 40519)", r.Name)
	}
	if r, ok := stream.ByName("no_such_register"); ok {
		t.Errorf("ByName(no_such_register) found %+v", r)
	}
}

func TestByNameAndByAddressAgreeWithAll(t *testing.T) {
	for r := range stream.All() {
		if got, ok := stream.ByName(r.Name); !ok || got != r {
			t.Errorf("ByName(%q) = %+v, %v", r.Name, got, ok)
		}
		if got, ok := stream.ByAddress(r.Address); !ok || got != r {
			t.Errorf("ByAddress(%d) = %+v, %v", r.Address, got, ok)
		}
	}
}

func TestWireAddressIsCatalogAddress(t *testing.T) {
	for r := range stream.All() {
		if got := stream.WireAddress(r); got != r.Address {
			t.Errorf("WireAddress(%s) = %d, want %d", r.Name, got, r.Address)
		}
	}
}

func TestEnumStrings(t *testing.T) {
	tests := []struct {
		got, want string
	}{
		{stream.U16.String(), "u16"},
		{stream.S16.String(), "s16"},
		{stream.U32.String(), "u32"},
		{stream.S32.String(), "s32"},
		{stream.Float32.String(), "float32"},
		{stream.String.String(), "string"},
		{stream.ReadOnly.String(), "read_only"},
		{stream.ReadWrite.String(), "read_write"},
		{stream.WriteOnly.String(), "write_only"},
		{stream.Documented.String(), "documented"},
		{stream.Confirmed.String(), "confirmed"},
		{stream.Absent.String(), "absent"},
		{stream.NotFitted.String(), "not_fitted"},
		{stream.Mismatch.String(), "mismatch"},
		{stream.GroupIdentity.String(), "identity"},
		{stream.GroupLive.String(), "live"},
		{stream.GroupBattery.String(), "battery"},
		{stream.GroupEnergy.String(), "energy"},
		{stream.GroupFaults.String(), "faults"},
		{stream.GroupSettings.String(), "settings"},
		{stream.GroupControl.String(), "control"},
		{stream.Type(0).String(), "type(0)"},
		{stream.Access(0).String(), "access(0)"},
		{stream.Status(0).String(), "status(0)"},
		{stream.Group(0).String(), "group(0)"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("String() = %q, want %q", tt.got, tt.want)
		}
	}
}

func TestControlWritable(t *testing.T) {
	want := map[uint16]bool{40608: true, 45649: true, 45650: true}
	var got []uint16
	for addr := range 1 << 16 {
		if stream.ControlWritable(uint16(addr)) {
			got = append(got, uint16(addr))
		}
	}
	if len(got) != len(want) {
		t.Fatalf("ControlWritable is true for %v, want exactly 40608, 45649 and 45650", got)
	}
	for _, addr := range got {
		if !want[addr] {
			t.Errorf("ControlWritable(%d) = true, want false", addr)
		}
	}
}
