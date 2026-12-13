package cmd_test

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// startMockDevice runs mock-device with args and getenv in the background
// and waits for its listening line. It returns the address from that line,
// the log buffer, a cancel func and the channel RunWith's result arrives on.
func startMockDevice(t *testing.T, getenv func(string) string, args ...string) (addr string, logs *lockedBuffer, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	logs = &lockedBuffer{}
	result := make(chan error, 1)
	go func() {
		result <- cmd.RunWith(ctx, append([]string{"mock-device"}, args...), getenv, io.Discard, logs, cmd.Hooks{})
	}()
	waitFor(t, 5*time.Second, "mock-device listening", func() bool {
		select {
		case err := <-result:
			t.Fatalf("mock-device returned before listening: %v", err)
		default:
		}
		return strings.Contains(logs.String(), "mock-device listening")
	})
	return listenAddr(t, logs.String()), logs, cancel, result
}

// listenAddr returns the addr value of the text-format listening line.
func listenAddr(t *testing.T, logs string) string {
	t.Helper()
	for line := range strings.Lines(logs) {
		if !strings.Contains(line, "mock-device listening") {
			continue
		}
		_, after, ok := strings.Cut(line, " addr=")
		if !ok {
			t.Fatalf("listening line has no addr: %q", line)
		}
		return strings.Fields(after)[0]
	}
	t.Fatalf("no listening line in:\n%s", logs)
	return ""
}

// readSOC reads system_soc through a fresh modbus client on addr.
func readSOC(t *testing.T, addr string, timeout time.Duration) (uint16, error) {
	t.Helper()
	c, err := modbus.Dial(t.Context(), addr, 1, timeout)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	words, err := c.ReadHolding(t.Context(), stream.AddrSystemSOC, 1)
	if err != nil {
		return 0, err
	}
	return words[0], nil
}

func TestMockDeviceServesAndStops(t *testing.T) {
	addr, logs, cancel, done := startMockDevice(t, env(nil), "--listen", "127.0.0.1:0")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening addr = %q, want 127.0.0.1", addr)
	}
	soc, err := readSOC(t, addr, 2*time.Second)
	if err != nil || soc != 57 {
		t.Fatalf("system_soc = %d, %v; want 57", soc, err)
	}
	cancel()
	awaitResult(t, done, 5*time.Second)
	if !strings.Contains(logs.String(), "mock-device stopped") {
		t.Errorf("no mock-device stopped line in:\n%s", logs.String())
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = c.Close()
		t.Error("mock-device still listening after it stopped")
	}
}

func TestMockDeviceExclusiveFlag(t *testing.T) {
	addr, _, cancel, done := startMockDevice(t, env(nil), "--listen", "127.0.0.1:0", "--exclusive")
	first, err := modbus.Dial(t.Context(), addr, 1, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if _, err := first.ReadHolding(t.Context(), stream.AddrSystemSOC, 1); err != nil {
		t.Fatalf("first client's read: %v", err)
	}
	if soc, err := readSOC(t, addr, 2*time.Second); err != nil || soc != 57 {
		t.Fatalf("second client's read = %d, %v; want 57", soc, err)
	}
	if _, err := first.ReadHolding(t.Context(), stream.AddrSystemSOC, 1); err == nil {
		t.Fatal("first client was answered while a newer connection is open")
	}
	cancel()
	awaitResult(t, done, 5*time.Second)
}

func TestMockDeviceRefusesNonLoopback(t *testing.T) {
	var logs lockedBuffer
	err := cmd.RunWith(t.Context(), []string{"mock-device", "--listen", "192.0.2.1:5020"}, env(nil), io.Discard, &logs, cmd.Hooks{})
	if err == nil {
		t.Fatal("mock-device on a non-loopback address succeeded, want an error")
	}
	if msg := err.Error(); !strings.Contains(msg, "mock-device:") || !strings.Contains(msg, "loopback") {
		t.Errorf("error = %q, want mock-device: and loopback", msg)
	}
	if strings.Contains(logs.String(), "mock-device listening") {
		t.Errorf("refused mock-device logged listening:\n%s", logs.String())
	}
}

func TestMockDeviceRejectsArgs(t *testing.T) {
	err := cmd.RunWith(t.Context(), []string{"mock-device", "extra"}, env(nil), io.Discard, io.Discard, cmd.Hooks{})
	if err == nil {
		t.Fatal("mock-device with a positional argument succeeded, want an error")
	}
}

func TestMockDeviceIgnoresEnvironment(t *testing.T) {
	getenv := env(map[string]string{"MODE": "live", "DEVICE_HOST": "192.0.2.1", "LOG_FORMAT": "json"})
	addr, logs, cancel, done := startMockDevice(t, getenv, "--listen", "127.0.0.1:0")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening addr = %q, want 127.0.0.1", addr)
	}
	if soc, err := readSOC(t, addr, 2*time.Second); err != nil || soc != 57 {
		t.Fatalf("system_soc = %d, %v; want 57", soc, err)
	}
	cancel()
	awaitResult(t, done, 5*time.Second)
	for line := range strings.Lines(logs.String()) {
		if !strings.Contains(line, "msg=") || strings.HasPrefix(line, "{") {
			t.Errorf("log line is not text format: %q", line)
		}
	}
}
