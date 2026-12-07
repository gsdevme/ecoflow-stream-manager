package telemetry_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// intField returns a field for the register called name holding n.
func intField(t *testing.T, name string, n int64) stream.Field {
	t.Helper()
	reg, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("no register %q", name)
	}
	return stream.Field{Register: reg, Value: stream.Value{Type: reg.Type, Int: n}}
}

// floatField returns a field for the register called name holding x.
func floatField(t *testing.T, name string, x float64) stream.Field {
	t.Helper()
	reg, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("no register %q", name)
	}
	return stream.Field{Register: reg, Value: stream.Value{Type: reg.Type, Float: x}}
}

func TestOddityChecks(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		field stream.Field
		want  telemetry.OddityKind
	}{
		{"battery_power NaN", floatField(t, "battery_power", math.NaN()), telemetry.OddNotFinite},
		{"grid_power -Inf", floatField(t, "grid_power", math.Inf(-1)), telemetry.OddNotFinite},
		{"system_soc 101", intField(t, "system_soc", 101), telemetry.OddSOCRange},
		{"pack1_soc 101", intField(t, "pack1_soc", 101), telemetry.OddSOCRange},
		{"grid_status 2", intField(t, "grid_status", 2), telemetry.OddGridStatus},
		{"frequency 44.9", floatField(t, "inverter_frequency", 44.9), telemetry.OddFrequencyRange},
		{"frequency 65.1", floatField(t, "inverter_frequency", 65.1), telemetry.OddFrequencyRange},
		{"frequency NaN", floatField(t, "inverter_frequency", math.NaN()), telemetry.OddNotFinite},
		{"frequency 45", floatField(t, "inverter_frequency", 45), ""},
		{"frequency 65", floatField(t, "inverter_frequency", 65), ""},
		{"system_soc 100", intField(t, "system_soc", 100), ""},
		{"grid_status 1", intField(t, "grid_status", 1), ""},
		{"time_zone unchecked", intField(t, "time_zone", 9999), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := telemetry.NewOddityLog().Check([]stream.Field{tc.field}, t0)
			if tc.want == "" {
				if len(got) != 0 {
					t.Errorf("Check = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Kind != tc.want || got[0].Register != tc.field.Register.Name {
				t.Fatalf("Check = %+v, want one %s on %s", got, tc.want, tc.field.Register.Name)
			}
			o := got[0]
			if o.Count != 1 || !o.FirstSeen.Equal(t0) || !o.LastSeen.Equal(t0) || o.Value != tc.field.Value.String() {
				t.Errorf("oddity = %+v, want count 1 at %v value %q", o, t0, tc.field.Value.String())
			}
		})
	}
}

func TestOddityEnergyDecrease(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	l := telemetry.NewOddityLog()
	if got := l.Check([]stream.Field{floatField(t, "energy_grid_import", 10.0)}, t0); len(got) != 0 {
		t.Fatalf("first reading: %+v, want none", got)
	}
	got := l.Check([]stream.Field{floatField(t, "energy_grid_import", 9.5)}, t0.Add(time.Minute))
	if len(got) != 1 || got[0].Kind != telemetry.OddEnergyDecrease || got[0].Register != "energy_grid_import" {
		t.Fatalf("decrease: %+v, want one energy_decreased", got)
	}
	if got := l.Check([]stream.Field{floatField(t, "energy_grid_import", 9.6)}, t0.Add(2*time.Minute)); len(got) != 0 {
		t.Errorf("9.6 after 9.5: %+v, want none", got)
	}
	if r := l.Recent(); len(r) != 1 || r[0].Count != 1 {
		t.Errorf("Recent = %+v, want the one decrease", r)
	}
}

func TestOddityEnergyNaNKeepsBaseline(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	l := telemetry.NewOddityLog()
	l.Check([]stream.Field{floatField(t, "energy_grid_import", 10.0)}, t0)
	got := l.Check([]stream.Field{floatField(t, "energy_grid_import", math.NaN())}, t0.Add(time.Minute))
	if len(got) != 1 || got[0].Kind != telemetry.OddNotFinite {
		t.Fatalf("NaN: %+v, want one not_finite", got)
	}
	got = l.Check([]stream.Field{floatField(t, "energy_grid_import", 9.9)}, t0.Add(2*time.Minute))
	if len(got) != 1 || got[0].Kind != telemetry.OddEnergyDecrease {
		t.Errorf("9.9 after 10 then NaN: %+v, want one energy_decreased", got)
	}
}

func TestOddityFirstOccurrenceOnly(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(time.Minute), t0.Add(2*time.Minute)
	l := telemetry.NewOddityLog()
	if got := l.Check([]stream.Field{intField(t, "system_soc", 101)}, t0); len(got) != 1 {
		t.Fatalf("t0: %+v, want one", got)
	}
	for _, at := range []time.Time{t1, t2} {
		if got := l.Check([]stream.Field{intField(t, "system_soc", 102)}, at); len(got) != 0 {
			t.Errorf("%v: %+v, want none (repeat)", at, got)
		}
	}
	r := l.Recent()
	if len(r) != 1 {
		t.Fatalf("Recent = %+v, want one entry", r)
	}
	if o := r[0]; o.Count != 3 || !o.FirstSeen.Equal(t0) || !o.LastSeen.Equal(t2) || o.Value != "102" {
		t.Errorf("entry = %+v, want count 3, first %v, last %v, value 102", o, t0, t2)
	}
}

func TestOddityCap(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	reg, _ := stream.ByName("battery_power")
	nan := func(i int) stream.Field {
		r := reg
		r.Name = fmt.Sprintf("synthetic_%02d", i)
		return stream.Field{Register: r, Value: stream.Value{Type: stream.Float32, Float: math.NaN()}}
	}
	l := telemetry.NewOddityLog()
	for i := range telemetry.MaxOddities {
		if got := l.Check([]stream.Field{nan(i)}, t0.Add(time.Duration(i)*time.Second)); len(got) != 1 {
			t.Fatalf("pair %d: %+v, want one", i, got)
		}
	}
	l.Check([]stream.Field{nan(0)}, t0.Add(time.Hour))
	if got := l.Check([]stream.Field{nan(telemetry.MaxOddities)}, t0.Add(2*time.Hour)); len(got) != 1 {
		t.Fatalf("pair %d at the cap: %+v, want one", telemetry.MaxOddities, got)
	}
	got := l.Recent()
	if len(got) != telemetry.MaxOddities {
		t.Fatalf("len(Recent) = %d, want %d", len(got), telemetry.MaxOddities)
	}
	for i, o := range got {
		if o.Register == "synthetic_01" {
			t.Errorf("synthetic_01 (oldest LastSeen) kept at %d", i)
		}
	}
	if got[0].Register != "synthetic_00" || got[1].Register != "synthetic_02" || got[len(got)-1].Register != fmt.Sprintf("synthetic_%02d", telemetry.MaxOddities) {
		t.Errorf("Recent order %s, %s .. %s; want synthetic_00, synthetic_02 .. synthetic_%02d (oldest FirstSeen first)",
			got[0].Register, got[1].Register, got[len(got)-1].Register, telemetry.MaxOddities)
	}
	got[0].Count = 999
	if l.Recent()[0].Count == 999 {
		t.Error("Recent() shares storage with the log")
	}
}
