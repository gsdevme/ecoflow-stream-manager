package server_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// t0 is the fixed time every block of the test snapshot was read at.
var t0 = time.Date(2026, 12, 7, 10, 5, 0, 0, time.UTC)

// skippedBlock is the slow block the test snapshot leaves never read.
const skippedBlock = 45633

// fakeSource serves one fixed snapshot.
type fakeSource struct{ snap *telemetry.Snapshot }

// Snapshot returns the fixed snapshot.
func (f fakeSource) Snapshot() *telemetry.Snapshot { return f.snap }

// testOptions is the server options of every test: mock mode, version
// v9.9.9, started an hour before t0, with the clock two seconds after t0.
func testOptions() server.Options {
	return server.Options{
		Mode:    "mock",
		Version: "v9.9.9",
		Started: t0.Add(-time.Hour),
		Now:     func() time.Time { return t0.Add(2 * time.Second) },
	}
}

// testSnapshot decodes the synthetic device, with values overridden by name,
// into a ready snapshot read at t0, except for the block at skippedBlock.
func testSnapshot(t *testing.T, overrides map[string]stream.Value) *telemetry.Snapshot {
	t.Helper()
	words := mockdevice.Synthetic()
	for name, v := range overrides {
		reg, ok := stream.ByName(name)
		if !ok {
			t.Fatalf("no register %q", name)
		}
		v.Type = reg.Type
		encoded, err := stream.Encode(reg, v)
		if err != nil {
			t.Fatalf("Encode %s: %v", name, err)
		}
		for i, w := range encoded {
			words[stream.WireAddress(reg)+uint16(i)] = w
		}
	}
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatalf("PollPlan: %v", err)
	}
	table := telemetry.NewTable(plan)
	for _, b := range plan {
		if b.Span.Start == skippedBlock {
			continue
		}
		span := make([]uint16, b.Span.Count)
		for i := range span {
			span[i] = words[b.Span.Start+uint16(i)]
		}
		fields, err := stream.DecodeSpan(b.Span, span)
		if err != nil {
			t.Fatalf("DecodeSpan %v: %v", b.Span, err)
		}
		table.Update(fields, t0)
	}
	rows := table.Rows()
	return &telemetry.Snapshot{
		At:      t0,
		Rows:    rows,
		Reading: telemetry.Build(rows),
		Tiers: []telemetry.TierStatus{
			{Tier: stream.TierIdentity, LastComplete: t0, Passes: 1},
			{Tier: stream.TierFast, Interval: 5 * time.Second, LastComplete: t0, Passes: 1},
			{Tier: stream.TierSlow, Interval: time.Minute, LastComplete: t0, Passes: 1},
		},
		IdentityRead: true,
		Link:         telemetry.Link{State: telemetry.LinkConnected, Since: t0.Add(-time.Minute), Connections: 1},
	}
}

// get issues method on path against a server for snap with [testOptions]
// and returns the response with its body read.
func get(t *testing.T, snap *telemetry.Snapshot, method, path string) (*http.Response, string) {
	t.Helper()
	return getWith(t, snap, testOptions(), method, path)
}

// getWith issues method on path against a server for snap with opts and
// returns the response with its body read.
func getWith(t *testing.T, snap *telemetry.Snapshot, opts server.Options, method, path string) (*http.Response, string) {
	t.Helper()
	srv := httptest.NewServer(server.NewServer(slog.New(slog.DiscardHandler), fakeSource{snap}, opts))
	t.Cleanup(srv.Close)
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(body)
}

// statusPage returns the body of GET / for snap, failing unless it is 200.
func statusPage(t *testing.T, snap *telemetry.Snapshot) string {
	t.Helper()
	resp, body := get(t, snap, http.MethodGet, "/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", resp.StatusCode)
	}
	return body
}

func TestRoutes(t *testing.T) {
	snap := testSnapshot(t, nil)
	tests := []struct {
		name, method, path string
		code               int
		contentType        string
		body               string
	}{
		{"status", http.MethodGet, "/", 200, "text/html; charset=utf-8", ""},
		{"healthz", http.MethodGet, "/healthz", 200, "text/plain; charset=utf-8", "ok\n"},
		{"readyz", http.MethodGet, "/readyz", 200, "text/plain; charset=utf-8", "ready\n"},
		{"unknown path", http.MethodGet, "/nope", 404, "", ""},
		{"no index alias", http.MethodGet, "/index.html", 404, "", ""},
		{"wrong method", http.MethodPost, "/healthz", 405, "", ""},
	}
	headers := map[string]string{
		"Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'",
		"X-Content-Type-Options":  "nosniff",
		"Cache-Control":           "no-store",
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := get(t, snap, tt.method, tt.path)
			if resp.StatusCode != tt.code {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.code)
			}
			if tt.contentType != "" {
				if got := resp.Header.Get("Content-Type"); got != tt.contentType {
					t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
				}
			}
			if tt.body != "" && body != tt.body {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
			for k, want := range headers {
				if got := resp.Header.Get(k); got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
		})
	}
}

func TestReadyzReasons(t *testing.T) {
	notIdentity := testSnapshot(t, nil)
	notIdentity.IdentityRead = false
	stale := testSnapshot(t, nil)
	stale.Tiers[1].LastComplete = t0.Add(2*time.Second - 42*time.Second)

	tests := []struct {
		name string
		snap *telemetry.Snapshot
		body string
	}{
		{"identity not read", notIdentity, "not ready: identity not read\n"},
		{"fast tier stale", stale, "not ready: fast tier stale 42s\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := get(t, tt.snap, http.MethodGet, "/readyz")
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503", resp.StatusCode)
			}
			if body != tt.body {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
			if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
		})
	}
}

func TestStatusRefreshTag(t *testing.T) {
	body := statusPage(t, testSnapshot(t, nil))
	if want := `<meta http-equiv="refresh" content="5">`; !strings.Contains(body, want) {
		t.Errorf("body lacks %s", want)
	}
}

func TestStatusEscapesDeviceText(t *testing.T) {
	snap := testSnapshot(t, map[string]stream.Value{"manufacturer": {Text: "<script>alert(1"}})
	body := statusPage(t, snap)
	if strings.Contains(body, "<script") {
		t.Error("body contains an unescaped <script")
	}
	if n := strings.Count(body, "&lt;script&gt;alert(1"); n < 2 {
		t.Errorf("escaped manufacturer appears %d times, want it in the typed and the raw table", n)
	}
}

func TestStatusMasksSerial(t *testing.T) {
	body := statusPage(t, testSnapshot(t, nil))
	if !strings.Contains(body, "ES22XXXXXXXXXXXX") {
		t.Error("body lacks the masked serial")
	}
	if strings.Contains(body, "SYNTH0000001") {
		t.Error("body contains the full serial")
	}
}

func TestStatusShowsNeverReadAndDash(t *testing.T) {
	snap := testSnapshot(t, nil)
	snap.Reading.Grid.OnGrid = nil
	body := statusPage(t, snap)
	for _, want := range []string{"never read", "—"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
}

func TestStatusShowsTypedAndRaw(t *testing.T) {
	body := statusPage(t, testSnapshot(t, nil))
	battery := strings.Index(body, "Battery")
	if battery < 0 {
		t.Fatal("body lacks the Battery section")
	}
	row := body[battery:]
	label := strings.Index(row, "State of charge")
	if label < 0 {
		t.Fatal("Battery section lacks the State of charge row")
	}
	row = row[label:]
	row = row[:strings.Index(row, "</tr>")]
	if !strings.Contains(row, "57") {
		t.Errorf("State of charge row %q lacks 57", row)
	}
	for _, want := range []string{"battery_power", "EcoFlow", "mock", "connected"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
}

func TestStatusShowsVersion(t *testing.T) {
	body := statusPage(t, testSnapshot(t, nil))
	if want := "<dt>Version</dt><dd>v9.9.9</dd>"; !strings.Contains(body, want) {
		t.Errorf("status page lacks %q", want)
	}
}

// mqttSection returns the part of body from the MQTT heading to the next
// section heading, failing when the page has no MQTT section. Assertions
// are scoped to it because the Link section has rows with the same labels.
func mqttSection(t *testing.T, body string) string {
	t.Helper()
	_, section, ok := strings.Cut(body, "<h2>MQTT</h2>")
	if !ok {
		t.Fatal("body lacks <h2>MQTT</h2>")
	}
	section, _, _ = strings.Cut(section, "<h2>")
	return section
}

func TestStatusShowsMQTTSection(t *testing.T) {
	opts := testOptions()
	opts.MQTT = func() server.MQTTStatus { return server.MQTTStatus{State: "connected", DeviceID: "0123456789ab"} }
	resp, body := getWith(t, testSnapshot(t, nil), opts, http.MethodGet, "/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", resp.StatusCode)
	}
	section := mqttSection(t, body)
	for _, want := range []string{
		`<th scope="row">State</th><td>connected</td>`,
		`<th scope="row">Device ID</th><td>0123456789ab</td>`,
	} {
		if !strings.Contains(section, want) {
			t.Errorf("MQTT section lacks %s", want)
		}
	}
	link, mqtt, tiers := strings.Index(body, "<h2>Link</h2>"), strings.Index(body, "<h2>MQTT</h2>"), strings.Index(body, "<h2>Tiers</h2>")
	if link < 0 || mqtt < link || tiers < mqtt {
		t.Errorf("headings at Link %d, MQTT %d, Tiers %d; want MQTT between Link and Tiers", link, mqtt, tiers)
	}

	off := mqttSection(t, statusPage(t, testSnapshot(t, nil)))
	if want := `<th scope="row">State</th><td>off</td>`; !strings.Contains(off, want) {
		t.Errorf("MQTT section with no MQTT func lacks %s", want)
	}
}

// controlSection returns the part of body from the Control heading to the
// next section heading, failing when the page has no Control section.
// Assertions are scoped to it because other sections have rows with the
// same labels.
func controlSection(t *testing.T, body string) string {
	t.Helper()
	_, section, ok := strings.Cut(body, "<h2>Control</h2>")
	if !ok {
		t.Fatal("body lacks <h2>Control</h2>")
	}
	section, _, _ = strings.Cut(section, "<h2>")
	return section
}

func TestStatusShowsControlSection(t *testing.T) {
	snap := testSnapshot(t, nil)
	snap.Control = telemetry.Control{Enabled: true, State: telemetry.ControlIdle, Since: t0}
	opts := testOptions()
	opts.Control = func() server.ControlStatus {
		w := server.ControlWindow{Mode: "discharge", PowerW: 400, From: t0.Add(time.Hour), Until: t0.Add(2 * time.Hour)}
		return server.ControlStatus{Recovery: "none", Revision: 1, Source: "command", AcceptedAt: t0,
			Windows: []server.ControlWindow{w}, MaxChargeW: 1000, MaxDischargeW: 800}
	}
	resp, body := getWith(t, snap, opts, http.MethodGet, "/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", resp.StatusCode)
	}
	mqtt, ctl, tiers := strings.Index(body, "<h2>MQTT</h2>"), strings.Index(body, "<h2>Control</h2>"), strings.Index(body, "<h2>Tiers</h2>")
	if mqtt < 0 || ctl < mqtt || tiers < ctl {
		t.Errorf("headings at MQTT %d, Control %d, Tiers %d; want Control between MQTT and Tiers", mqtt, ctl, tiers)
	}
	section := controlSection(t, body)
	for _, want := range []string{
		`<th scope="row">State</th><td>idle since 2026-12-07 10:05:00 UTC (2s ago)</td>`,
		`<th scope="row">Limits</th><td>charge 1000 W, discharge 800 W</td>`,
		`<h3>Queued windows</h3>`,
		`<td>discharge</td><td class="num">400 W</td><td>2026-12-07 11:05:00 UTC</td><td>2026-12-07 12:05:00 UTC</td>`,
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Control section lacks %s", want)
		}
	}
	for _, banned := range []string{"<form", "<script"} {
		if strings.Contains(section, banned) {
			t.Errorf("Control section contains %s", banned)
		}
	}

	off := controlSection(t, statusPage(t, testSnapshot(t, nil)))
	for _, want := range []string{`<th scope="row">State</th><td>off</td>`, "None queued."} {
		if !strings.Contains(off, want) {
			t.Errorf("Control section with no Control func lacks %s", want)
		}
	}
}

func TestStatusControlTableLayout(t *testing.T) {
	_, body := get(t, testSnapshot(t, nil), http.MethodGet, "/")
	if !strings.Contains(body, "<section class=\"control\">\n<h2>Control</h2>\n<div class=\"scroll\"><table class=\"kv\">") {
		t.Error("the Control section's table is not a fixed-layout kv table")
	}
	for _, name := range []string{"Link", "MQTT"} {
		if !strings.Contains(body, "<h2>"+name+"</h2>\n<div class=\"scroll\"><table>") {
			t.Errorf("the %s table changed; only the Control table gets the fixed label column", name)
		}
	}
	for _, rule := range []string{"table.kv { table-layout: fixed; }", "table.kv th { width: 9.5rem; }", "section.control td { overflow-wrap: anywhere; }"} {
		if !strings.Contains(body, rule) {
			t.Errorf("style lacks %q", rule)
		}
	}
}

func TestReadyzIgnoresControl(t *testing.T) {
	snap := testSnapshot(t, nil)
	snap.Control = telemetry.Control{Enabled: true, State: telemetry.ControlFault, Reason: "modbus: function 0x06 exception 4 (device failure)",
		Since: t0, WriteFailures: 3, Streak: 3}
	opts := testOptions()
	opts.Control = func() server.ControlStatus {
		return server.ControlStatus{Recovery: "unavailable", LastRejection: "too many windows", LastRejectionAt: t0}
	}
	resp, body := getWith(t, snap, opts, http.MethodGet, "/readyz")
	if resp.StatusCode != http.StatusOK || body != "ready\n" {
		t.Errorf("/readyz with control in fault = %d %q, want 200 \"ready\\n\"", resp.StatusCode, body)
	}
}

func TestStatusShowsACOutputLabels(t *testing.T) {
	body := statusPage(t, testSnapshot(t, nil))
	_, group, ok := strings.Cut(body, `<h3>AC output</h3>`)
	if !ok {
		t.Fatal("body lacks <h3>AC output</h3>")
	}
	group, _, _ = strings.Cut(group, "</table>")
	if want := `<th scope="row">Power</th><td class="num">312.5</td>`; !strings.Contains(group, want) {
		t.Errorf("AC output group lacks %s", want)
	}
	if want := `<th scope="row">AC output</th><td class="num">0</td>`; !strings.Contains(body, want) {
		t.Errorf("body lacks %s", want)
	}
	for _, old := range []string{"<h3>Home</h3>", "Home consumption"} {
		if strings.Contains(body, old) {
			t.Errorf("body still contains %s", old)
		}
	}
}

func TestReadyzIgnoresMQTT(t *testing.T) {
	down := testOptions()
	down.MQTT = func() server.MQTTStatus { return server.MQTTStatus{State: "disconnected", Failures: 9} }
	resp, body := getWith(t, testSnapshot(t, nil), down, http.MethodGet, "/readyz")
	if resp.StatusCode != http.StatusOK || body != "ready\n" {
		t.Errorf("/readyz with MQTT disconnected = %d %q, want 200 \"ready\\n\"", resp.StatusCode, body)
	}

	stale := testSnapshot(t, nil)
	stale.Tiers[1].LastComplete = t0.Add(-time.Minute)
	up := testOptions()
	up.MQTT = func() server.MQTTStatus { return server.MQTTStatus{State: "connected"} }
	if resp, _ := getWith(t, stale, up, http.MethodGet, "/readyz"); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("/readyz stale with MQTT connected = %d, want 503", resp.StatusCode)
	}
}
