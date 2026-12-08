package telemetry_test

import (
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// mustPlan returns the poll plan or fails the test.
func mustPlan(t *testing.T) []stream.PollBlock {
	t.Helper()
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// rowNamed returns the row for the register called name.
func rowNamed(t *testing.T, rows []telemetry.Raw, name string) telemetry.Raw {
	t.Helper()
	for _, r := range rows {
		if r.Register.Name == name {
			return r
		}
	}
	t.Fatalf("no row %q", name)
	return telemetry.Raw{}
}

// identityFields decodes the 40004x10 identity block holding serial and
// firmware 1.1.7.34, as the poller would after a read.
func identityFields(t *testing.T, serial string) []stream.Field {
	t.Helper()
	reg, ok := stream.ByName("serial_number")
	if !ok {
		t.Fatal("no register serial_number")
	}
	words, err := stream.Encode(reg, stream.Value{Type: stream.String, Text: serial})
	if err != nil {
		t.Fatal(err)
	}
	fields, err := stream.DecodeSpan(stream.Span{Start: 40004, Count: 10}, append(words, 0x0101, 0x0722))
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestDeviceID(t *testing.T) {
	if got := telemetry.DeviceID("ES22SYNTH0000001"); got != "102c5e939dae" {
		t.Errorf("DeviceID(synthetic) = %q, want 102c5e939dae", got)
	}
	if got := telemetry.DeviceID(""); got != "" {
		t.Errorf("DeviceID(\"\") = %q, want empty", got)
	}
}

func TestTableUpdateSetsDeviceID(t *testing.T) {
	tbl := telemetry.NewTable(mustPlan(t))
	if got := tbl.DeviceID(); got != "" {
		t.Fatalf("DeviceID before any read = %q, want empty", got)
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	tbl.Update(identityFields(t, "ES22SYNTH0000001"), at)
	if got := tbl.DeviceID(); got != "102c5e939dae" {
		t.Fatalf("DeviceID = %q, want 102c5e939dae", got)
	}
	if got := rowNamed(t, tbl.Rows(), "serial_number").Value.Text; got != "ES22XXXXXXXXXXXX" {
		t.Errorf("serial row = %q, want still masked", got)
	}
	tbl.Fail(stream.Span{Start: 40004, Count: 10}, "exception 2")
	phase, err := stream.DecodeSpan(stream.Span{Start: 40002, Count: 1}, []uint16{2})
	if err != nil {
		t.Fatal(err)
	}
	tbl.Update(phase, at.Add(time.Minute))
	if got := tbl.DeviceID(); got != "102c5e939dae" {
		t.Errorf("DeviceID after a failure and another block = %q, want kept", got)
	}
}

func TestTableEmptySerialHasNoDeviceID(t *testing.T) {
	tbl := telemetry.NewTable(mustPlan(t))
	tbl.Update(identityFields(t, ""), time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	if got := tbl.DeviceID(); got != "" {
		t.Errorf("DeviceID = %q, want empty for an empty serial", got)
	}
}

func TestNewTableNeverRead(t *testing.T) {
	rows := telemetry.NewTable(mustPlan(t)).Rows()
	if len(rows) != 93 {
		t.Fatalf("rows = %d, want 93", len(rows))
	}
	for i, r := range rows {
		if i > 0 && r.Register.Address <= rows[i-1].Register.Address {
			t.Errorf("row %d address %d not after %d", i, r.Register.Address, rows[i-1].Register.Address)
		}
		if !r.ReadAt.IsZero() || r.Err != "" {
			t.Errorf("%s: ReadAt %v Err %q, want never read", r.Register.Name, r.ReadAt, r.Err)
		}
	}
	for name, want := range map[string]stream.Tier{
		"manufacturer": stream.TierFast,
		"utc_time":     stream.TierSlow,
		"phase_type":   stream.TierIdentity,
	} {
		if got := rowNamed(t, rows, name).Tier; got != want {
			t.Errorf("%s tier = %v, want %v", name, got, want)
		}
	}
}

func TestTableUpdateMasksAndFail(t *testing.T) {
	tbl := telemetry.NewTable(mustPlan(t))
	span := stream.Span{Start: 40004, Count: 10}
	fields := identityFields(t, "ES22SYNTH0000001")
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	tbl.Update(fields, at)

	row := rowNamed(t, tbl.Rows(), "serial_number")
	if row.Value.Text != "ES22XXXXXXXXXXXX" || !row.ReadAt.Equal(at) || row.Err != "" {
		t.Fatalf("serial row = %+v, want masked, read at %v, no error", row, at)
	}

	tbl.Fail(span, "exception 2")
	rows := tbl.Rows()
	for _, name := range []string{"serial_number", "firmware_version"} {
		r := rowNamed(t, rows, name)
		if r.Err != "exception 2" {
			t.Errorf("%s Err = %q, want %q", name, r.Err, "exception 2")
		}
		if !r.ReadAt.Equal(at) {
			t.Errorf("%s ReadAt = %v, want kept %v", name, r.ReadAt, at)
		}
	}
	if got := rowNamed(t, rows, "serial_number").Value.Text; got != "ES22XXXXXXXXXXXX" {
		t.Errorf("serial value after Fail = %q, want kept", got)
	}
	if got := rowNamed(t, rows, "firmware_version").Value.Int; got != 0x01010722 {
		t.Errorf("firmware value after Fail = %#x, want kept", got)
	}
	if got := rowNamed(t, rows, "manufacturer").Err; got != "" {
		t.Errorf("manufacturer Err = %q, want untouched", got)
	}

	later := at.Add(time.Minute)
	tbl.Update(fields, later)
	if r := rowNamed(t, tbl.Rows(), "firmware_version"); r.Err != "" || !r.ReadAt.Equal(later) {
		t.Errorf("after Update: Err %q ReadAt %v, want cleared at %v", r.Err, r.ReadAt, later)
	}

	got := tbl.Rows()
	got[0].Err = "mutated"
	if tbl.Rows()[0].Err == "mutated" {
		t.Error("Rows() shares storage with the table")
	}
}
