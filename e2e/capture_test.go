package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// registerCount is how many readable registers the catalog lists.
const registerCount = 93

// mockEnv is the environment of every e2e run: mock mode and nothing else.
func mockEnv(k string) string {
	if k == "MODE" {
		return "mock"
	}
	return ""
}

// result is what one capture run produced.
type result struct {
	err    error
	stdout string
	stderr string
	server *mockdevice.Server
}

// capture runs "capture --pace 0 --out out" plus extra args in mock mode
// with hooks, recording the mock device the run started.
func capture(t *testing.T, out string, hooks cmd.Hooks, extra ...string) result {
	t.Helper()
	var res result
	onMock := hooks.OnMock
	hooks.OnMock = func(s *mockdevice.Server) {
		res.server = s
		if onMock != nil {
			onMock(s)
		}
	}
	var stdout, stderr bytes.Buffer
	args := append([]string{"capture", "--pace", "0", "--out", out}, extra...)
	res.err = cmd.RunWith(t.Context(), args, mockEnv, &stdout, &stderr, hooks)
	res.stdout, res.stderr = stdout.String(), stderr.String()
	return res
}

// readFixture loads the fixture at path, failing the test if it cannot.
func readFixture(t *testing.T, path string) *stream.Fixture {
	t.Helper()
	f, err := stream.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return f
}

func TestCaptureWritesFixture(t *testing.T) {
	out := filepath.Join(t.TempDir(), "mock.json")
	res := capture(t, out, cmd.Hooks{})
	if res.err != nil {
		t.Fatalf("capture: %v\nstderr:\n%s", res.err, res.stderr)
	}
	f := readFixture(t, out)
	if !f.Synthetic || !f.Redacted {
		t.Errorf("synthetic %v redacted %v, want both true", f.Synthetic, f.Redacted)
	}
	if len(f.Registers) != registerCount {
		t.Errorf("%d registers, want %d", len(f.Registers), registerCount)
	}
	for _, r := range f.Registers {
		if len(r.Words) == 0 {
			t.Errorf("register %s has no words (exception %d, error %q)", r.Name, r.Exception, r.Error)
		}
	}
	tp := f.Topology
	for name, v := range map[string]*uint16{
		"system_device_count": tp.SystemDeviceCount,
		"master_flag":         tp.MasterFlag,
		"online_device_count": tp.OnlineDeviceCount,
		"online_pack_count":   tp.OnlinePackCount,
	} {
		if v == nil || *v != 1 {
			t.Errorf("topology %s = %v, want 1", name, v)
		}
	}
	for _, want := range []string{"SYNTHETIC", "Open questions"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, res.stdout)
		}
	}
}

func TestCaptureFixtureCarriesNoIdentifiers(t *testing.T) {
	out := filepath.Join(t.TempDir(), "mock.json")
	res := capture(t, out, cmd.Hooks{})
	if res.err != nil {
		t.Fatalf("capture: %v", res.err)
	}
	_, port, err := net.SplitHostPort(res.server.Addr())
	if err != nil {
		t.Fatalf("mock address: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"SYNTH0000001", "127.0.0.1"} {
		if bytes.Contains(raw, []byte(banned)) {
			t.Errorf("fixture contains %q", banned)
		}
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("fixture is not JSON: %v", err)
	}
	if leaks := leakedStrings(doc, port); len(leaks) > 0 {
		t.Errorf("fixture strings carry the mock address: %q", leaks)
	}
	for _, banned := range []string{"SYNTH0000001", "127.0.0.1", ":" + port} {
		if strings.Contains(res.stdout+res.stderr, banned) {
			t.Errorf("output contains %q", banned)
		}
	}
}

func TestCaptureSendsOnlyFunction03(t *testing.T) {
	out := filepath.Join(t.TempDir(), "mock.json")
	res := capture(t, out, cmd.Hooks{}, "--probe-connections")
	if res.err != nil {
		t.Fatalf("capture: %v", res.err)
	}
	counts := res.server.FunctionCounts()
	if len(counts) != 1 || counts[3] == 0 {
		t.Errorf("function counts %v, want only function 3", counts)
	}
}

func TestCaptureFixtureRoundTrips(t *testing.T) {
	dir := t.TempDir()
	pathA, pathB := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	if res := capture(t, pathA, cmd.Hooks{}); res.err != nil {
		t.Fatalf("capture A: %v", res.err)
	}
	a := readFixture(t, pathA)
	if res := capture(t, pathB, cmd.Hooks{MockWords: a.WordMap()}); res.err != nil {
		t.Fatalf("capture B: %v", res.err)
	}
	b := readFixture(t, pathB)
	if len(a.Registers) != len(b.Registers) {
		t.Fatalf("A has %d registers, B has %d", len(a.Registers), len(b.Registers))
	}
	for i, ra := range a.Registers {
		rb := b.Registers[i]
		if ra.Name != rb.Name || !slices.Equal(ra.Words, rb.Words) {
			t.Errorf("register %d: A %s %v, B %s %v", i, ra.Name, ra.Words, rb.Name, rb.Words)
		}
	}
}

func TestCaptureDeviceStopsAnswering(t *testing.T) {
	out := filepath.Join(t.TempDir(), "mock.json")
	hooks := cmd.Hooks{MockOptions: []mockdevice.Option{mockdevice.WithDropAfter(20)}}
	res := capture(t, out, hooks)
	if res.err != nil {
		t.Fatalf("capture: %v\nstderr:\n%s", res.err, res.stderr)
	}
	f := readFixture(t, out)
	var failed []string
	for _, r := range f.Registers {
		switch {
		case r.Error != "":
			failed = append(failed, r.Name)
		case len(r.Words) == 0:
			t.Errorf("register %s has neither words nor error (exception %d)", r.Name, r.Exception)
		}
	}
	if len(failed) != 1 {
		t.Errorf("registers with an error: %v, want exactly one", failed)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("127.0.0.1")) || strings.Contains(res.stderr, "127.0.0.1") {
		t.Errorf("transport error text leaked the address:\nstderr:\n%s", res.stderr)
	}
	if res.server.Connections() != 2 {
		t.Errorf("mock accepted %d connections, want 2 (one reconnect)", res.server.Connections())
	}
}

func TestCaptureNothingReadable(t *testing.T) {
	out := filepath.Join(t.TempDir(), "mock.json")
	res := capture(t, out, cmd.Hooks{MockWords: map[uint16]uint16{}})
	const want = "capture: no register could be read"
	if res.err == nil || res.err.Error() != want {
		t.Fatalf("err = %v, want %q", res.err, want)
	}
	f := readFixture(t, out)
	if len(f.Registers) != registerCount {
		t.Errorf("%d registers, want %d", len(f.Registers), registerCount)
	}
	for _, r := range f.Registers {
		if r.Exception != 2 {
			t.Errorf("register %s exception %d, want 2", r.Name, r.Exception)
		}
	}
}

func TestCaptureProbeConnections(t *testing.T) {
	tests := []struct {
		name       string
		extra      []string
		probes     int
		wantAccept int
	}{
		{"with flag", []string{"--probe-connections"}, 1, 2},
		{"without flag", nil, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "mock.json")
			res := capture(t, out, cmd.Hooks{}, tt.extra...)
			if res.err != nil {
				t.Fatalf("capture: %v", res.err)
			}
			f := readFixture(t, out)
			if len(f.Connections) != tt.probes {
				t.Fatalf("%d connection probes, want %d", len(f.Connections), tt.probes)
			}
			for _, p := range f.Connections {
				if !p.OK || p.Start != stream.AddrSystemSOC || p.Count != 1 {
					t.Errorf("probe %+v, want an OK read of system_soc", p)
				}
			}
			if got := res.server.Connections(); got != tt.wantAccept {
				t.Errorf("mock accepted %d connections, want %d", got, tt.wantAccept)
			}
		})
	}
}

func TestCaptureInterrupted(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "mock.json")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		err := cmd.RunWith(ctx, []string{"capture", "--pace", "50ms", "--out", out}, mockEnv, &stdout, &stderr, cmd.Hooks{})
		done <- result{err: err, stdout: stdout.String(), stderr: stderr.String()}
	}()

	time.Sleep(100 * time.Millisecond)
	cancel()
	cancelled := time.Now()

	var res result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not return within 5s of cancellation")
	}
	if elapsed := time.Since(cancelled); elapsed > time.Second {
		t.Errorf("capture returned %v after cancellation, want under 1s", elapsed)
	}
	if !errors.Is(res.err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", res.err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("out directory holds %v, want nothing", names)
	}
}

// leakedStrings returns every string value in the decoded JSON doc, at any
// depth, that contains 127.0.0.1 or the mock's port. Only string fields,
// such as error or words, can carry a leaked host or port: numbers are
// skipped because register addresses and probe starts are five-digit values
// inside the ephemeral port range and would match the port by chance. For
// the same reason captured_at is exempt from the port check, since its
// fractional seconds may contain the port's digits; it is still checked for
// 127.0.0.1.
func leakedStrings(doc any, port string) []string {
	var leaks []string
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				walk(k, e)
			}
		case []any:
			for _, e := range v {
				walk(key, e)
			}
		case string:
			if strings.Contains(v, "127.0.0.1") || (key != "captured_at" && strings.Contains(v, port)) {
				leaks = append(leaks, key+"="+v)
			}
		}
	}
	walk("", doc)
	return leaks
}

func TestLeakedStrings(t *testing.T) {
	const port = "40527"
	tests := []struct {
		name  string
		doc   string
		leaks int
	}{
		{"port as a number is not a leak", `{"registers":[{"address":40527,"duration_ms":40527}]}`, 0},
		{"port in captured_at is not a leak", `{"captured_at":"2026-12-06T09:42:34.405271Z"}`, 0},
		{"loopback in captured_at is a leak", `{"captured_at":"127.0.0.1"}`, 1},
		{"port in an error is a leak", `{"registers":[{"error":"dial tcp REDACTED:40527: refused"}]}`, 1},
		{"loopback in a nested probe is a leak", `{"connections":[{"error":"read 127.0.0.1: reset"}]}`, 1},
		{"port in words is a leak", `{"sunspec":[{"words":["0x0001","40527"]}]}`, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var doc any
			if err := json.Unmarshal([]byte(tt.doc), &doc); err != nil {
				t.Fatal(err)
			}
			if got := leakedStrings(doc, port); len(got) != tt.leaks {
				t.Errorf("leaks %q, want %d", got, tt.leaks)
			}
		})
	}
}
