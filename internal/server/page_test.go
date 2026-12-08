package server

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// viewNow is the time every view in this file is built at.
var viewNow = time.Date(2026, 12, 7, 11, 0, 2, 0, time.UTC)

// testRaw returns a row for the named register in tier, read at readAt.
func testRaw(t *testing.T, name string, tier stream.Tier, readAt time.Time) telemetry.Raw {
	t.Helper()
	reg, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("no register %q", name)
	}
	return telemetry.Raw{Register: reg, Tier: tier, Value: stream.Value{Type: reg.Type, Int: 1}, ReadAt: readAt}
}

// viewSnapshot returns a snapshot with a fast tier of fastInterval and one
// row per case of the stale rule.
func viewSnapshot(t *testing.T, fastInterval time.Duration) *telemetry.Snapshot {
	t.Helper()
	return &telemetry.Snapshot{
		At: viewNow,
		Rows: []telemetry.Raw{
			testRaw(t, "phase_type", stream.TierIdentity, viewNow.Add(-24*time.Hour)),
			testRaw(t, "grid_power", stream.TierFast, viewNow.Add(-16*time.Second)),
			testRaw(t, "battery_power", stream.TierFast, viewNow.Add(-15*time.Second)),
			testRaw(t, "battery_charge_limit", stream.TierSlow, time.Time{}),
		},
		Tiers: []telemetry.TierStatus{
			{Tier: stream.TierIdentity},
			{Tier: stream.TierFast, Interval: fastInterval},
			{Tier: stream.TierSlow, Interval: time.Minute},
		},
	}
}

// rowByName returns the view row for the named register.
func rowByName(t *testing.T, v statusView, name string) rawView {
	t.Helper()
	for _, r := range v.Raw {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no raw row %q", name)
	return rawView{}
}

func TestBuildStatusView(t *testing.T) {
	opts := Options{Mode: "mock", Started: viewNow.Add(-time.Hour - 2*time.Second)}
	v := buildStatusView(viewSnapshot(t, 5*time.Second), opts, viewNow)

	if v.Uptime != "1h0m2s" {
		t.Errorf("Uptime = %q, want 1h0m2s", v.Uptime)
	}
	if v.RefreshSeconds != 5 {
		t.Errorf("RefreshSeconds = %d, want 5", v.RefreshSeconds)
	}
	if r := rowByName(t, v, "grid_power"); r.Stale == "" {
		t.Error("fast row read 16s ago is not marked stale")
	}
	if r := rowByName(t, v, "battery_power"); r.Stale != "" {
		t.Errorf("fast row read 15s ago is marked %q", r.Stale)
	}
	if r := rowByName(t, v, "phase_type"); r.Stale != "" {
		t.Errorf("identity row is marked %q", r.Stale)
	}
	never := rowByName(t, v, "battery_charge_limit")
	if never.Age != "never read" {
		t.Errorf("never-read Age = %q, want never read", never.Age)
	}
	if never.Stale != "" {
		t.Errorf("never-read row is marked %q", never.Stale)
	}
}

func TestBuildStatusViewNoRefresh(t *testing.T) {
	v := buildStatusView(viewSnapshot(t, 0), Options{Mode: "mock", Started: viewNow}, viewNow)
	if v.RefreshSeconds != 0 {
		t.Errorf("RefreshSeconds = %d, want 0", v.RefreshSeconds)
	}
	var b bytes.Buffer
	if err := statusTmpl.Execute(&b, v); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(b.String(), "http-equiv") {
		t.Error("page has a refresh tag with a zero fast interval")
	}
}

func TestBuildStatusViewSubSecondRefresh(t *testing.T) {
	v := buildStatusView(viewSnapshot(t, 200*time.Millisecond), Options{Started: viewNow}, viewNow)
	if v.RefreshSeconds != 1 {
		t.Errorf("RefreshSeconds = %d, want 1", v.RefreshSeconds)
	}
}

// typedRow returns the typed view row labelled label in group.
func typedRow(t *testing.T, v statusView, group, label string) typedView {
	t.Helper()
	for _, g := range v.Typed {
		if g.Name != group {
			continue
		}
		for _, f := range g.Fields {
			if f.Label == label {
				return f
			}
		}
	}
	t.Fatalf("no typed row %s / %s", group, label)
	return typedView{}
}

// socSnapshot returns a snapshot with a 5 s fast tier whose only row,
// system_soc, was read at readAt, and the link in state.
func socSnapshot(t *testing.T, readAt time.Time, state telemetry.LinkState) *telemetry.Snapshot {
	t.Helper()
	rows := []telemetry.Raw{testRaw(t, "system_soc", stream.TierFast, readAt)}
	return &telemetry.Snapshot{
		At:      viewNow,
		Rows:    rows,
		Reading: telemetry.Build(rows),
		Tiers: []telemetry.TierStatus{
			{Tier: stream.TierIdentity},
			{Tier: stream.TierFast, Interval: 5 * time.Second},
			{Tier: stream.TierSlow, Interval: time.Minute},
		},
		Link: telemetry.Link{State: state, Since: viewNow.Add(-62 * time.Second)},
	}
}

func TestTypedRowsCarrySourceAge(t *testing.T) {
	opts := Options{Mode: "mock", Started: viewNow}
	for _, tc := range []struct {
		name      string
		readAt    time.Time
		wantAge   string
		wantStale string
	}{
		{"old", viewNow.Add(-3 * time.Hour), "3h0m0s ago", "stale"},
		{"fresh", viewNow.Add(-2 * time.Second), "2s ago", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := buildStatusView(socSnapshot(t, tc.readAt, telemetry.LinkConnected), opts, viewNow)
			soc := typedRow(t, v, "Battery", "State of charge")
			if soc.Value != "1" || soc.Age != tc.wantAge || soc.Stale != tc.wantStale {
				t.Errorf("State of charge = %+v, want value 1, age %q, stale %q", soc, tc.wantAge, tc.wantStale)
			}
			never := typedRow(t, v, "Inverter", "Frequency")
			if never.Value != dash || never.Age != "never read" || never.Stale != "" {
				t.Errorf("Frequency = %+v, want a dash, never read and not stale", never)
			}
		})
	}
}

func TestTypedLinkDownBanner(t *testing.T) {
	opts := Options{Mode: "mock", Started: viewNow}
	const banner = "link down since 2026-12-07 10:59:00 UTC (1m2s ago); values are last-good"
	for _, tc := range []struct {
		state telemetry.LinkState
		want  string
	}{
		{telemetry.LinkConnected, ""},
		{telemetry.LinkBackoff, banner},
		{telemetry.LinkConnecting, banner},
	} {
		t.Run(tc.state.String(), func(t *testing.T) {
			v := buildStatusView(socSnapshot(t, viewNow.Add(-time.Hour), tc.state), opts, viewNow)
			if v.LinkDown != tc.want {
				t.Errorf("LinkDown = %q, want %q", v.LinkDown, tc.want)
			}
			var b bytes.Buffer
			if err := statusTmpl.Execute(&b, v); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := strings.Contains(b.String(), "values are last-good"); got != (tc.want != "") {
				t.Errorf("page shows the banner: %t, want %t", got, tc.want != "")
			}
		})
	}
}

func TestBuildStatusViewVersion(t *testing.T) {
	tests := []struct{ in, want string }{
		{"v1.2.3", "v1.2.3"},
		{"", "—"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			v := buildStatusView(viewSnapshot(t, 5*time.Second), Options{Mode: "mock", Version: tc.in, Started: viewNow}, viewNow)
			if v.Version != tc.want {
				t.Errorf("Version = %q, want %q", v.Version, tc.want)
			}
		})
	}
}

func TestMQTTFields(t *testing.T) {
	at := viewNow.Add(-3 * time.Second)
	cases := []struct {
		name string
		f    func() MQTTStatus
		want []string // the six values, in row order
	}{
		{"off", nil, []string{"off", "—", "—", "0", "—", "—"}},
		{"no serial", func() MQTTStatus { return MQTTStatus{State: "off: device reported no serial number"} },
			[]string{"off: device reported no serial number", "—", "—", "0", "—", "—"}},
		{"waiting", func() MQTTStatus { return MQTTStatus{State: "waiting for device identity"} },
			[]string{"waiting for device identity", "—", "—", "0", "—", "—"}},
		{"mock", func() MQTTStatus {
			return MQTTStatus{State: "mock (discarding)", DeviceID: "0123456789ab", LastPublish: at}
		}, []string{"mock (discarding)", "0123456789ab", "2026-12-07 10:59:59 UTC (3s ago)", "0", "—", "—"}},
		{"connected", func() MQTTStatus {
			return MQTTStatus{State: "connected", DeviceID: "0123456789ab", LastPublish: at,
				Failures: 2, LastError: "mqtt: publish x: timeout", LastErrorAt: at}
		}, []string{"connected", "0123456789ab", "2026-12-07 10:59:59 UTC (3s ago)", "2",
			"mqtt: publish x: timeout", "2026-12-07 10:59:59 UTC (3s ago)"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, f := range mqttFields(tc.f, viewNow) {
				got = append(got, f.Value)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("values = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMQTTFieldsLabels(t *testing.T) {
	var got []string
	for _, f := range mqttFields(nil, viewNow) {
		got = append(got, f.Label)
	}
	want := []string{"State", "Device ID", "Last publish", "Publish failures", "Last error", "Last error at"}
	if !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

func TestTypedLabelsACOutput(t *testing.T) {
	groups := typedGroups(viewSnapshot(t, 5*time.Second), viewNow)
	var acOutput, energy *groupView
	for i, g := range groups {
		switch g.Name {
		case "AC output":
			acOutput = &groups[i]
		case "Energy":
			energy = &groups[i]
		case "Home":
			t.Error("a group is still named Home")
		}
		for _, f := range g.Fields {
			if f.Label == "Home consumption" {
				t.Errorf("group %s has a field labelled Home consumption", g.Name)
			}
		}
	}
	if acOutput == nil {
		t.Fatal("no group named AC output")
	}
	if len(acOutput.Fields) != 1 || acOutput.Fields[0].Label != "Power" {
		t.Errorf("AC output fields = %+v, want one labelled Power", acOutput.Fields)
	}
	if energy == nil {
		t.Fatal("no group named Energy")
	}
	if last := energy.Fields[len(energy.Fields)-1]; last.Label != "AC output" {
		t.Errorf("Energy's last field is labelled %q, want AC output", last.Label)
	}
}
