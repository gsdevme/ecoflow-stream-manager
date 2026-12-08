package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo"
	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
)

// lockedBuffer is an io.Writer safe for the concurrent writes of serve's
// goroutines sharing one logger.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p under the lock.
func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns everything written so far.
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startLine returns the JSON log record whose msg is msg, failing if none.
func startLine(t *testing.T, logs, msg string) map[string]any {
	t.Helper()
	for line := range strings.Lines(logs) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		if rec["msg"] == msg {
			return rec
		}
	}
	t.Fatalf("no %q record in:\n%s", msg, logs)
	return nil
}

// assertVersionOutput runs args and checks stdout is cobra's version line
// and stderr is empty.
func assertVersionOutput(t *testing.T, args ...string) {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := cmd.Run(t.Context(), args, func(string) string { return "" }, &out, &errOut); err != nil {
		t.Fatalf("Run %v: %v", args, err)
	}
	if want := "ecoflow-stream-manager version " + buildinfo.Version + "\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}
}

func TestRunVersionFlag(t *testing.T) {
	assertVersionOutput(t, "--version")
}

func TestRunVersionShorthand(t *testing.T) {
	assertVersionOutput(t, "-v")
}

func TestServeStartingLogsVersion(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var logs lockedBuffer
	err := cmd.RunWith(ctx, []string{"serve"}, env(serveEnv(map[string]string{"LOG_FORMAT": "json"})), io.Discard, &logs, cmd.Hooks{})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	if got := startLine(t, logs.String(), "serve starting")["version"]; got != buildinfo.Version {
		t.Errorf("serve starting version = %v, want %q", got, buildinfo.Version)
	}
}

func TestCaptureStartingLogsVersion(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	var logs lockedBuffer
	err := cmd.RunWith(t.Context(), []string{"capture", "--pace", "0", "--out", out}, env(map[string]string{"MODE": "mock", "LOG_FORMAT": "json"}), io.Discard, &logs, cmd.Hooks{})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if got := startLine(t, logs.String(), "capture starting")["version"]; got != buildinfo.Version {
		t.Errorf("capture starting version = %v, want %q", got, buildinfo.Version)
	}
}
