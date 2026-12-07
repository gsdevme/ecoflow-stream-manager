package telemetry_test

import (
	"math"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// fixtureRows decodes the committed capture through the plan, as the poller would.
func fixtureRows(t *testing.T, at time.Time) []telemetry.Raw {
	t.Helper()
	f, err := stream.ReadFile("../stream/testdata/ac5000-capture.json")
	if err != nil {
		t.Fatal(err)
	}
	words := f.WordMap()
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatal(err)
	}
	tbl := telemetry.NewTable(plan)
	for _, b := range plan {
		ws := make([]uint16, b.Span.Count)
		for i := range ws {
			ws[i] = words[b.Span.Start+uint16(i)]
		}
		fields, err := stream.DecodeSpan(b.Span, ws)
		if err != nil {
			t.Fatal(err)
		}
		tbl.Update(fields, at)
	}
	return tbl.Rows()
}

// neverRead returns the rows of a table that has never been updated.
func neverRead(t *testing.T) []telemetry.Raw {
	t.Helper()
	return telemetry.NewTable(mustPlan(t)).Rows()
}

// set marks the row called name as read with v, failing the test when there
// is no such row.
func set(t *testing.T, rows []telemetry.Raw, name string, v stream.Value) {
	t.Helper()
	for i := range rows {
		if rows[i].Register.Name == name {
			rows[i].Value = v
			rows[i].ReadAt = time.Unix(1, 0)
			return
		}
	}
	t.Fatalf("no row %q", name)
}

func wantInt(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %d", name, deref(got), want)
	}
}

func wantFloat(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-3 {
		t.Errorf("%s = %v, want %v", name, deref(got), want)
	}
}

func wantString(t *testing.T, name string, got *string, want string) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %q", name, deref(got), want)
	}
}

// deref formats a possibly nil pointer for a failure message.
func deref[T any](p *T) any {
	if p == nil {
		return "nil"
	}
	return *p
}

func TestBuildFromRealCapture(t *testing.T) {
	at := time.Date(2026, 12, 6, 13, 30, 0, 0, time.UTC)
	r := telemetry.Build(fixtureRows(t, at))

	wantString(t, "Manufacturer", r.Identity.Manufacturer, "EcoFlow")
	wantString(t, "FirmwareVersion", r.Identity.FirmwareVersion, "1.1.7.34")
	wantInt(t, "PhaseType", r.Identity.PhaseType, 2)

	wantTime := time.Date(2026, 12, 6, 13, 27, 29, 0, time.UTC)
	if r.System.DeviceTime == nil || !r.System.DeviceTime.Equal(wantTime) || r.System.DeviceTime.Unix() != 1796563649 || r.System.DeviceTime.Location() != time.UTC {
		t.Errorf("DeviceTime = %v, want %v UTC", deref(r.System.DeviceTime), wantTime)
	}
	wantInt(t, "DeviceCount", r.System.DeviceCount, 1)
	wantInt(t, "MasterFlag", r.System.MasterFlag, 1)
	wantInt(t, "OnlineDeviceCount", r.System.OnlineDeviceCount, 1)
	wantInt(t, "OnlinePackCount", r.System.OnlinePackCount, 1)

	wantInt(t, "SOC", r.Battery.SOC, 56)
	wantFloat(t, "Battery.PowerW", r.Battery.PowerW, -139)
	wantInt(t, "FullCapacityWh", r.Battery.FullCapacityWh, 5008)
	wantInt(t, "Pack1SOC", r.Battery.Pack1SOC, 56)
	wantInt(t, "Pack1SOH", r.Battery.Pack1SOH, 100)
	wantFloat(t, "CellTempMinC", r.Battery.CellTempMinC, 18)
	wantFloat(t, "CellTempMaxC", r.Battery.CellTempMaxC, 21)
	wantInt(t, "CellVoltageMinMV", r.Battery.CellVoltageMinMV, 3273)
	wantInt(t, "CellVoltageMaxMV", r.Battery.CellVoltageMaxMV, 3276)

	wantFloat(t, "Grid.PowerW", r.Grid.PowerW, 8)
	if r.Grid.OnGrid == nil || !*r.Grid.OnGrid {
		t.Errorf("OnGrid = %v, want true", deref(r.Grid.OnGrid))
	}
	wantInt(t, "Inverter.ActivePowerW", r.Inverter.ActivePowerW, 147)
	wantFloat(t, "Inverter.FrequencyHz", r.Inverter.FrequencyHz, 50.07)
	wantFloat(t, "Home.ConsumptionW", r.Home.ConsumptionW, 142)

	wantFloat(t, "GridImportKWh", r.Energy.GridImportKWh, 7.443)
	wantFloat(t, "GridExportKWh", r.Energy.GridExportKWh, 0.204)
	wantFloat(t, "BatteryChargeKWh", r.Energy.BatteryChargeKWh, 4.651)
	wantFloat(t, "BatteryDischargeKWh", r.Energy.BatteryDischargeKWh, 6.489)
	wantFloat(t, "SolarKWh", r.Energy.SolarKWh, 0)
	wantFloat(t, "HomeConsumptionKWh", r.Energy.HomeConsumptionKWh, 9.077)

	wantInt(t, "SystemFaultCount", r.Faults.SystemFaultCount, 0)
	wantInt(t, "DeviceErrorCount", r.Faults.DeviceErrorCount, 0)
	if len(r.Faults.SystemFaultCodes) != 0 || len(r.Faults.DeviceErrorCodes) != 0 {
		t.Errorf("codes = %v / %v, want none", r.Faults.SystemFaultCodes, r.Faults.DeviceErrorCodes)
	}

	wantInt(t, "BackupReservePct", r.Settings.BackupReservePct, 40)
	wantInt(t, "SOCLowerLimitPct", r.Settings.SOCLowerLimitPct, 0)
	wantInt(t, "SOCUpperLimitPct", r.Settings.SOCUpperLimitPct, 100)
	wantInt(t, "BreakerCapacityA", r.Settings.BreakerCapacityA, 63)
	wantInt(t, "LEDBrightnessPct", r.Settings.LEDBrightnessPct, 100)
}

// rawOnly are the readable registers deliberately left out of the typed core.
var rawOnly = []string{
	"bypass_ac1_power", "bypass_ac1_switch",
	"phase_a_active_power", "phase_b_active_power", "phase_c_active_power",
	"pv_power", "pv1_power", "pv2_power", "pv3_power", "pv4_power",
	"battery_charge_limit", "battery_discharge_limit", "meter_import_limit", "meter_export_limit",
	"inverter_output_limit", "inverter_input_limit", "grid_port_output_limit", "grid_port_input_limit",
	"max_active_output_power", "max_active_input_power", "charge_capability", "discharge_capability",
	"time_zone", "host_election_priority",
	"control_point", "battery_target_power", "meter_target_power", "inverter_target_power", "grid_port_target_power",
	"pack2_soc", "pack3_soc", "pack2_soh", "pack3_soh", "pack2_serial_number", "pack3_serial_number",
	"serial_number", "pack1_serial_number", "system_group_id",
}

func TestSourcesAreConfirmedAndNotRawOnly(t *testing.T) {
	src := telemetry.Sources()
	if len(src) != 55 {
		t.Fatalf("len(Sources()) = %d, want 55", len(src))
	}
	if len(rawOnly) != 38 {
		t.Fatalf("len(rawOnly) = %d, want 38", len(rawOnly))
	}
	seen := map[string]bool{}
	for _, name := range src {
		if seen[name] {
			t.Errorf("%s listed twice", name)
		}
		seen[name] = true
		reg, ok := stream.ByName(name)
		switch {
		case !ok:
			t.Errorf("%s: no such register", name)
		case reg.Status != stream.Confirmed:
			t.Errorf("%s: status %v, want confirmed", name, reg.Status)
		case reg.Sensitive:
			t.Errorf("%s: sensitive", name)
		}
		if slices.Contains(rawOnly, name) {
			t.Errorf("%s is raw-only", name)
		}
	}
	all := append(slices.Clone(src), rawOnly...)
	var rows []string
	for _, r := range neverRead(t) {
		rows = append(rows, r.Register.Name)
	}
	slices.Sort(all)
	slices.Sort(rows)
	if !slices.Equal(all, rows) {
		t.Errorf("Sources() + raw-only = %v\nwant the 93 polled registers %v", all, rows)
	}
}

func TestBuildNeverReadIsNil(t *testing.T) {
	got := telemetry.Build(neverRead(t))
	want := telemetry.Reading{}
	if got.Identity != want.Identity || got.System != want.System || got.Battery != want.Battery ||
		got.Grid != want.Grid || got.Inverter != want.Inverter || got.Home != want.Home ||
		got.Energy != want.Energy || got.Settings != want.Settings {
		t.Errorf("Build(never read) = %+v, want every pointer nil", got)
	}
	f := got.Faults
	if f.SystemFaultCount != nil || f.DeviceErrorCount != nil || f.SystemFaultCodes != nil || f.DeviceErrorCodes != nil {
		t.Errorf("Faults = %+v, want all nil", f)
	}
}

func TestBuildNonFiniteIsNil(t *testing.T) {
	rows := neverRead(t)
	set(t, rows, "battery_power", stream.Value{Type: stream.Float32, Float: math.NaN()})
	set(t, rows, "grid_power", stream.Value{Type: stream.Float32, Float: math.Inf(1)})
	set(t, rows, "system_consumption_power", stream.Value{Type: stream.Float32, Float: 0})
	r := telemetry.Build(rows)
	if r.Battery.PowerW != nil {
		t.Errorf("Battery.PowerW = %v, want nil for NaN", *r.Battery.PowerW)
	}
	if r.Grid.PowerW != nil {
		t.Errorf("Grid.PowerW = %v, want nil for +Inf", *r.Grid.PowerW)
	}
	if r.Home.ConsumptionW == nil || *r.Home.ConsumptionW != 0 {
		t.Errorf("Home.ConsumptionW = %v, want 0", deref(r.Home.ConsumptionW))
	}
}

func TestBuildGridStatusUnknownIsNil(t *testing.T) {
	for _, tc := range []struct {
		status int64
		want   *bool
	}{
		{0, new(false)},
		{1, new(true)},
		{2, nil},
	} {
		rows := neverRead(t)
		set(t, rows, "grid_status", stream.Value{Type: stream.U16, Int: tc.status})
		got := telemetry.Build(rows).Grid.OnGrid
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("grid_status %d: OnGrid = %v, want %v", tc.status, deref(got), deref(tc.want))
		}
	}
}

func TestBuildSanitisesStrings(t *testing.T) {
	rows := neverRead(t)
	set(t, rows, "manufacturer", stream.Value{Type: stream.String, Text: "Eco\x07<b>"})
	wantString(t, "Manufacturer", telemetry.Build(rows).Identity.Manufacturer, "Eco?<b>")
}

func TestBuildFaultCodes(t *testing.T) {
	rows := neverRead(t)
	for i := 1; i <= 10; i++ {
		set(t, rows, "system_fault_code_"+strconv.Itoa(i), stream.Value{Type: stream.U16})
	}
	set(t, rows, "system_fault_code_3", stream.Value{Type: stream.U16, Int: 12})
	set(t, rows, "system_fault_code_7", stream.Value{Type: stream.U16, Int: 99})
	got := telemetry.Build(rows).Faults
	if !slices.Equal(got.SystemFaultCodes, []int64{12, 99}) {
		t.Errorf("SystemFaultCodes = %v, want [12 99]", got.SystemFaultCodes)
	}
	if got.DeviceErrorCodes != nil {
		t.Errorf("DeviceErrorCodes = %v, want nil", got.DeviceErrorCodes)
	}
}

// fieldPointers returns a pointer to every leaf field of the subsystem
// structs of r, with its dotted path.
func fieldPointers(r *telemetry.Reading) map[string]any {
	out := make(map[string]any)
	rv := reflect.ValueOf(r).Elem()
	for i := range rv.NumField() {
		group := rv.Field(i)
		for j := range group.NumField() {
			path := rv.Type().Field(i).Name + "." + group.Type().Field(j).Name
			out[path] = group.Field(j).Addr().Interface()
		}
	}
	return out
}

func TestSourcesOfCoversEveryFieldAndSource(t *testing.T) {
	var r telemetry.Reading
	seen := make(map[string]string)
	for path, field := range fieldPointers(&r) {
		names := telemetry.SourcesOf(&r, field)
		if len(names) == 0 {
			t.Errorf("%s has no source", path)
		}
		for _, n := range names {
			if prev, dup := seen[n]; dup {
				t.Errorf("source %s feeds both %s and %s", n, prev, path)
			}
			seen[n] = path
		}
	}
	for _, n := range telemetry.Sources() {
		if _, ok := seen[n]; !ok {
			t.Errorf("source %s feeds no field", n)
		}
	}
	if got := telemetry.SourcesOf(&r, &r.Faults.DeviceErrorCodes); len(got) != 10 || got[0] != "device_error_code_1" {
		t.Errorf("SourcesOf(DeviceErrorCodes) = %v, want device_error_code_1..10", got)
	}
	var other telemetry.Reading
	if got := telemetry.SourcesOf(&r, &other.Battery.SOC); got != nil {
		t.Errorf("SourcesOf another Reading's field = %v, want nil", got)
	}
}
