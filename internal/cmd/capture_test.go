package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
)

// env returns a getenv func backed by vars.
func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// runCapture runs args through RunWith with a hook that records whether a
// mock device was started, and returns that record and the error.
func runCapture(t *testing.T, vars map[string]string, args ...string) (mockStarted bool, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	hooks := cmd.Hooks{OnMock: func(*mockdevice.Server) { mockStarted = true }}
	err = cmd.RunWith(t.Context(), args, env(vars), &out, &errOut, hooks)
	return mockStarted, err
}

// assertAbsent fails the test if path exists.
func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists or is unreadable (stat: %v), want absent", path, err)
	}
}

func TestCaptureLiveNeedsFlag(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	start := time.Now()
	vars := map[string]string{"MODE": "live", "DEVICE_HOST": "127.0.0.1", "DEVICE_PORT": "1", "DEVICE_TIMEOUT": "50ms"}
	started, err := runCapture(t, vars, "capture", "--out", out)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("guard took %v, want it to return before any dial", elapsed)
	}
	const want = "capture: MODE=live also requires the --live flag"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if started {
		t.Error("mock device started, want the guard to return first")
	}
	assertAbsent(t, out)
}

func TestCaptureFlagNeedsLiveMode(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--live", "--out", out)
	const want = "capture: --live requires MODE=live"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if started {
		t.Error("mock device started, want the guard to return first")
	}
	assertAbsent(t, out)
}

func TestCaptureRejectsNegativePace(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--pace", "-1ms", "--out", out)
	const want = "capture: --pace must not be negative"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if started {
		t.Error("mock device started, want --pace checked before connecting")
	}
	assertAbsent(t, out)
}

func TestCaptureRequiresOut(t *testing.T) {
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture")
	if err == nil || !strings.Contains(err.Error(), "--out") {
		t.Fatalf("err = %v, want an error mentioning --out", err)
	}
	if started {
		t.Error("mock device started, want --out checked before connecting")
	}
}

func TestCaptureOutDirMissing(t *testing.T) {
	out := filepath.Join(t.TempDir(), "nope", "f.json")
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--pace", "0", "--out", out)
	if err == nil {
		t.Fatal("want an error for a missing --out directory")
	}
	if started {
		t.Error("mock device started, want --out checked before connecting")
	}
	assertAbsent(t, out)
}

func TestCaptureOutParentNotDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--pace", "0", "--out", filepath.Join(file, "f.json"))
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v, want a not-a-directory error", err)
	}
	if started {
		t.Error("mock device started, want --out checked before connecting")
	}
}

func TestCaptureOutIsDirectory(t *testing.T) {
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--pace", "0", "--out", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("err = %v, want an is-a-directory error", err)
	}
	if started {
		t.Error("mock device started, want --out checked before connecting")
	}
}

func TestCaptureOutDirUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	out := filepath.Join(dir, "f.json")
	started, err := runCapture(t, map[string]string{"MODE": "mock"}, "capture", "--pace", "0", "--out", out)
	if err == nil {
		t.Fatal("want an error for an unwritable --out directory")
	}
	if started {
		t.Error("mock device started, want --out checked before connecting")
	}
	assertAbsent(t, out)
}

func TestCaptureIgnoresServeVariables(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	vars := map[string]string{"MODE": "mock", "HTTP_ADDR": "8080", "POLL_PACE": "2s"}
	started, err := runCapture(t, vars, "capture", "--pace", "0", "--out", out)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !started {
		t.Error("mock device not started")
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("fixture not written: %v", err)
	}
}
