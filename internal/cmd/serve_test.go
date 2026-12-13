package cmd_test

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
)

// serveEnv returns the base serve environment in mock mode on a free
// loopback port, with extra applied over it.
func serveEnv(extra map[string]string) map[string]string {
	vars := map[string]string{
		"MODE":               "mock",
		"HTTP_ADDR":          "127.0.0.1:0",
		"POLL_FAST_INTERVAL": "2s",
		"POLL_PACE":          "0",
	}
	maps.Copy(vars, extra)
	return vars
}

// hookRecord records which serve hooks fired.
type hookRecord struct {
	mock   *mockdevice.Server
	served bool
}

// runServeGuarded runs serve to completion with hooks that only record, and
// returns the record and the error.
func runServeGuarded(t *testing.T, vars map[string]string, args ...string) (*hookRecord, error) {
	t.Helper()
	rec := &hookRecord{}
	hooks := cmd.Hooks{
		OnMock:  func(s *mockdevice.Server) { rec.mock = s },
		OnServe: func(string) { rec.served = true },
	}
	var out, errOut bytes.Buffer
	err := cmd.RunWith(t.Context(), append([]string{"serve"}, args...), env(vars), &out, &errOut, hooks)
	return rec, err
}

// startServe runs serve in the background with hooks and returns the bound
// HTTP address, the mock device, a cancel func and the channel RunWith's
// result arrives on.
func startServe(t *testing.T, hooks cmd.Hooks) (addr string, mock *mockdevice.Server, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	return startServeWith(t, serveEnv(nil), io.Discard, hooks)
}

// startServeWith is startServe with the environment vars and the log
// destination stderr.
func startServeWith(t *testing.T, vars map[string]string, stderr io.Writer, hooks cmd.Hooks) (addr string, mock *mockdevice.Server, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	addrC := make(chan string, 1)
	mockC := make(chan *mockdevice.Server, 1)
	onMock := hooks.OnMock
	hooks.OnMock = func(s *mockdevice.Server) {
		if onMock != nil {
			onMock(s)
		}
		mockC <- s
	}
	hooks.OnServe = func(a string) { addrC <- a }
	result := make(chan error, 1)
	go func() {
		result <- cmd.RunWith(ctx, []string{"serve"}, env(vars), io.Discard, stderr, hooks)
	}()
	select {
	case addr = <-addrC:
	case err := <-result:
		t.Fatalf("serve returned before listening: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not report its address within 5s")
	}
	return addr, <-mockC, cancel, result
}

// get fetches url and returns the status code, or 0 on a transport error.
func get(t *testing.T, url string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// waitFor polls cond every 50 ms until it holds or the deadline passes.
func waitFor(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %v", what, within)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// awaitResult waits for serve's result and fails if it is late or non-nil.
func awaitResult(t *testing.T, done <-chan error, within time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v, want nil", err)
		}
	case <-time.After(within):
		t.Fatalf("serve did not return within %v of cancel", within)
	}
}

func TestServeLiveNeedsFlag(t *testing.T) {
	vars := serveEnv(map[string]string{"MODE": "live", "DEVICE_HOST": "127.0.0.1", "DEVICE_PORT": "1", "DEVICE_TIMEOUT": "50ms"})
	rec, err := runServeGuarded(t, vars)
	const want = "serve: MODE=live also requires the --live flag"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if rec.mock != nil || rec.served {
		t.Errorf("hooks fired (mock %v, serve %v), want the guard to return first", rec.mock != nil, rec.served)
	}
}

func TestServeFlagNeedsLiveMode(t *testing.T) {
	rec, err := runServeGuarded(t, serveEnv(nil), "--live")
	const want = "serve: --live requires MODE=live"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if rec.mock != nil || rec.served {
		t.Errorf("hooks fired (mock %v, serve %v), want the guard to return first", rec.mock != nil, rec.served)
	}
}

func TestServeInvalidConfig(t *testing.T) {
	rec, err := runServeGuarded(t, serveEnv(map[string]string{"POLL_PACE": "2s"}))
	if err == nil || !strings.HasPrefix(err.Error(), "serve: ") || !strings.Contains(err.Error(), "POLL_PACE") {
		t.Fatalf("err = %v, want a serve: error naming POLL_PACE", err)
	}
	if rec.mock != nil || rec.served {
		t.Errorf("hooks fired (mock %v, serve %v), want config checked first", rec.mock != nil, rec.served)
	}
}

func TestServeBindErrorBeforePolling(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	rec, err := runServeGuarded(t, serveEnv(map[string]string{"HTTP_ADDR": held.Addr().String()}))
	if err == nil || !strings.Contains(err.Error(), "serve: listen") {
		t.Fatalf("err = %v, want serve: listen", err)
	}
	if rec.served {
		t.Error("OnServe called, want the bind error first")
	}
	if rec.mock == nil {
		t.Fatal("OnMock not called")
	}
	if counts := rec.mock.FunctionCounts(); len(counts) != 0 {
		t.Errorf("mock saw requests %v, want none before the bind", counts)
	}
	var d net.Dialer
	if conn, err := d.DialContext(t.Context(), "tcp", rec.mock.Addr()); err == nil {
		_ = conn.Close()
		t.Error("mock still accepts connections, want it closed")
	}
}

func TestServeRunsUntilCancel(t *testing.T) {
	addr, _, cancel, done := startServe(t, cmd.Hooks{})
	waitFor(t, 5*time.Second, "/readyz 200", func() bool {
		return get(t, "http://"+addr+"/readyz") == http.StatusOK
	})
	cancel()
	awaitResult(t, done, 5*time.Second)
}

func TestServeCancelDuringStall(t *testing.T) {
	hooks := cmd.Hooks{OnMock: func(s *mockdevice.Server) { s.SetDelay(10 * time.Second) }}
	addr, mock, cancel, done := startServe(t, hooks)
	waitFor(t, 5*time.Second, "first read in flight", func() bool {
		return mock.FunctionCounts()[3] > 0
	})
	if code := get(t, "http://"+addr+"/"); code != http.StatusOK {
		t.Errorf("GET / = %d, want 200 while the read stalls", code)
	}
	cancel()
	awaitResult(t, done, 2*time.Second)
}

func TestServePaceTooSlowForFastPass(t *testing.T) {
	rec, err := runServeGuarded(t, serveEnv(map[string]string{"POLL_FAST_INTERVAL": "2s", "POLL_PACE": "1s"}))
	if err == nil || !strings.HasPrefix(err.Error(), "serve: poller: ") {
		t.Fatalf("err = %v, want a serve: poller: error", err)
	}
	for _, want := range []string{"POLL_PACE", "POLL_FAST_INTERVAL", "at least 6s"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
	if rec.served {
		t.Error("OnServe called, want the poller options refused before the bind")
	}
	if rec.mock != nil {
		if counts := rec.mock.FunctionCounts(); len(counts) != 0 {
			t.Errorf("mock saw requests %v, want none", counts)
		}
	}
}

func TestServeMockPublishesThenGoesOffline(t *testing.T) {
	rec := publisher.NewRecording()
	_, _, cancel, done := startServe(t, cmd.Hooks{MQTTPublisher: rec})
	waitFor(t, 10*time.Second, "state published", func() bool {
		_, ok := rec.Last("ecoflow-stream/102c5e939dae/state")
		return ok
	})
	cancel()
	awaitResult(t, done, 5*time.Second)
	got := rec.Records()
	if len(got) < 2 {
		t.Fatalf("records = %d, want at least 2", len(got))
	}
	for i, want := range []string{"ecoflow-stream/102c5e939dae/device", "ecoflow-stream/102c5e939dae/availability"} {
		r := got[len(got)-2+i]
		if r.Topic != want || string(r.Payload) != "offline" {
			t.Errorf("record %d from the end = %s %q, want %s offline", 2-i, r.Topic, r.Payload, want)
		}
	}
}

func TestServeLogsDeviceID(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs lockedBuffer
	done := make(chan error, 1)
	go func() {
		done <- cmd.RunWith(ctx, []string{"serve"}, env(serveEnv(map[string]string{"LOG_FORMAT": "json"})), io.Discard, &logs, cmd.Hooks{})
	}()
	waitFor(t, 10*time.Second, "device id logged", func() bool {
		return strings.Contains(logs.String(), `"msg":"device id"`)
	})
	cancel()
	awaitResult(t, done, 5*time.Second)
	out := logs.String()
	if got := startLine(t, out, "device id")["id"]; got != "102c5e939dae" {
		t.Errorf("device id = %v, want 102c5e939dae", got)
	}
	if strings.Contains(out, `"msg":"mqtt off"`) {
		t.Error("mock mode logged mqtt off")
	}
}

// inbox captures the dispatcher serve hands to Hooks.OnInbound.
type inbox struct {
	mu      sync.Mutex
	deliver func(topic string, payload []byte, retained bool)
}

func (i *inbox) set(d func(string, []byte, bool)) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.deliver = d
}

// await returns the dispatcher once serve has handed it over.
func (i *inbox) await(t *testing.T) func(string, []byte, bool) {
	t.Helper()
	var d func(string, []byte, bool)
	waitFor(t, 10*time.Second, "OnInbound called", func() bool {
		i.mu.Lock()
		defer i.mu.Unlock()
		d = i.deliver
		return d != nil
	})
	return d
}

func TestServeControlMockReconciles(t *testing.T) {
	var logs lockedBuffer
	in := &inbox{}
	_, mock, cancel, done := startServeWith(t, serveEnv(map[string]string{"CONTROL_ENABLED": "true", "LOG_FORMAT": "json"}), &logs,
		cmd.Hooks{OnInbound: in.set})
	deliver := in.await(t)
	until := time.Now().Add(3 * time.Minute).UTC().Format(time.RFC3339)
	deliver("ecoflow-stream/102c5e939dae/plan/set", []byte(`{"windows":[{"mode":"charge","power":200,"until":"`+until+`"}]}`), false)
	waitFor(t, 10*time.Second, "control taken at 200 W", func() bool {
		c := mock.Control()
		return c.Point == 1 && c.TargetW == 200 && c.Active
	})
	deliver("ecoflow-stream/102c5e939dae/plan/set", []byte(`{"windows":[]}`), false)
	waitFor(t, 3*time.Second, "control released", func() bool { return mock.Control().Point == 0 })
	cancel()
	awaitResult(t, done, 5*time.Second)

	out := logs.String()
	starting, on := strings.Index(out, `"msg":"serve starting"`), strings.Index(out, `"msg":"control on"`)
	if starting < 0 || on < starting {
		t.Fatalf("want serve starting followed by control on in:\n%s", out)
	}
	rec := startLine(t, out, "control on")
	if rec["level"] != "INFO" || rec["max_charge_w"] != 1000.0 || rec["max_discharge_w"] != 800.0 {
		t.Errorf("control on = %v, want INFO with max_charge_w 1000, max_discharge_w 800", rec)
	}
	startLine(t, out, "control plan recovery: none")
}

func TestServeControlOffLogsNothing(t *testing.T) {
	var logs lockedBuffer
	called := false
	_, mock, cancel, done := startServeWith(t, serveEnv(map[string]string{"LOG_FORMAT": "json"}), &logs,
		cmd.Hooks{OnInbound: func(func(string, []byte, bool)) { called = true }})
	waitFor(t, 10*time.Second, "device id logged", func() bool {
		return strings.Contains(logs.String(), `"msg":"device id"`)
	})
	cancel()
	awaitResult(t, done, 5*time.Second)
	if strings.Contains(logs.String(), `"msg":"control on"`) {
		t.Error("control off logged control on")
	}
	if n := mock.FunctionCounts()[6]; n != 0 {
		t.Errorf("mock saw %d function 06 requests with control off, want 0", n)
	}
	if called {
		t.Error("OnInbound called with control off")
	}
}
