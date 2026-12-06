package stream_test

import (
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// realCapture is the owner's redacted capture from the real Stream AC 5000.
// Every test that reads it works offline: it is a committed file.
const realCapture = "testdata/ac5000-capture.json"

// loadRealCapture reads the committed capture or fails the test.
func loadRealCapture(t *testing.T) *stream.Fixture {
	t.Helper()
	f, err := stream.ReadFile(realCapture)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", realCapture, err)
	}
	return f
}

// findRead returns the capture's read of the register called name.
func findRead(f *stream.Fixture, name string) (stream.Read, bool) {
	for _, r := range f.Registers {
		if r.Name == name {
			return r, true
		}
	}
	return stream.Read{}, false
}

// realValue decodes the captured value of the register called name. A
// register that was not captured, failed to read or does not decode fails
// the test with what the capture recorded, so the outcome is examined rather
// than skipped; the second result is then false.
func realValue(t *testing.T, f *stream.Fixture, name string) (stream.Value, bool) {
	t.Helper()
	reg, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("no register %q in the table", name)
	}
	rd, ok := findRead(f, name)
	if !ok {
		t.Errorf("%s: not in the capture", name)
		return stream.Value{}, false
	}
	words, ok := rd.Raw()
	if !ok {
		t.Errorf("%s: read failed: exception %d, error %q, words %v", name, rd.Exception, rd.Error, rd.Words)
		return stream.Value{}, false
	}
	v, err := stream.Decode(reg, words)
	if err != nil {
		t.Errorf("%s: decode: %v", name, err)
		return stream.Value{}, false
	}
	return v, true
}

// checkTopology asserts the capture saw one standalone master device with
// one pack, the installation the register statuses are read against.
func checkTopology(t *testing.T, top stream.Topology) {
	t.Helper()
	for _, c := range []struct {
		name string
		got  *uint16
		want uint16
	}{
		{"system_device_count", top.SystemDeviceCount, 1},
		{"master_flag", top.MasterFlag, 1},
		{"online_device_count", top.OnlineDeviceCount, 1},
		{"online_pack_count", top.OnlinePackCount, 1},
	} {
		switch {
		case c.got == nil:
			t.Errorf("topology %s not read (%s)", c.name, top.Error)
		case *c.got != c.want:
			t.Errorf("topology %s = %d, want %d", c.name, *c.got, c.want)
		}
	}
}

func TestRealCaptureIsPlausible(t *testing.T) {
	f := loadRealCapture(t)
	if f.Synthetic {
		t.Fatal("real capture is marked synthetic")
	}
	checkTopology(t, f.Topology)

	for _, name := range []string{"system_soc", "pack1_soc"} {
		if v, ok := realValue(t, f, name); ok && (v.Int < 0 || v.Int > 100) {
			t.Errorf("%s = %d, want 0–100", name, v.Int)
		}
	}

	if freq, ok := realValue(t, f, "inverter_frequency"); ok {
		grid, gridOK := realValue(t, f, "grid_status")
		offGridIdle := gridOK && grid.Int == 0 && freq.Float == 0
		if !offGridIdle && (freq.Float < 49 || freq.Float > 51) {
			t.Errorf("inverter_frequency = %v Hz with grid_status %d, want 49–51, or 0 off grid", freq, grid.Int)
		}
	}

	if v, ok := realValue(t, f, "battery_full_capacity"); ok && (v.Int < 4500 || v.Int > 5500) {
		t.Errorf("battery_full_capacity = %d Wh, want 4500–5500", v.Int)
	}

	if v, ok := realValue(t, f, "manufacturer"); ok && !strings.Contains(strings.ToLower(v.Text), "ecoflow") {
		t.Errorf("manufacturer = %q, want it to contain EcoFlow", v)
	}

	if v, ok := realValue(t, f, "serial_number"); ok && !strings.HasPrefix(v.Text, "ES22") {
		t.Errorf("serial_number = %q, want prefix ES22", v)
	}

	if v, ok := realValue(t, f, "firmware_version"); ok {
		if got := stream.FirmwareVersion(uint32(v.Int)); got != f.Facts.FirmwareVersion {
			t.Errorf("firmware_version decodes to %s, facts record %s", got, f.Facts.FirmwareVersion)
		}
	}

	if v, ok := realValue(t, f, "utc_time"); ok {
		skew := time.Unix(v.Int, 0).Sub(f.CapturedAt).Abs()
		if skew > 24*time.Hour {
			t.Errorf("utc_time %s is %s from captured_at %s, want within a day", time.Unix(v.Int, 0).UTC(), skew, f.CapturedAt)
		}
	}

	tMin, minOK := realValue(t, f, "cell_temperature_min")
	tMax, maxOK := realValue(t, f, "cell_temperature_max")
	for _, c := range []struct {
		name string
		v    stream.Value
		ok   bool
	}{{"cell_temperature_min", tMin, minOK}, {"cell_temperature_max", tMax, maxOK}} {
		if c.ok && (c.v.Float < -20 || c.v.Float > 70) {
			t.Errorf("%s = %v °C, want −20–70", c.name, c.v)
		}
	}
	if minOK && maxOK && tMin.Float > tMax.Float {
		t.Errorf("cell_temperature_min %v °C > cell_temperature_max %v °C", tMin, tMax)
	}
}
