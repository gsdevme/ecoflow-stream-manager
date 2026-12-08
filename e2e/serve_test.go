package e2e_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/cmd"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// serveEnv is mockEnv plus loopback HTTP, the fastest legal fast interval and no pace.
func serveEnv(k string) string {
	switch k {
	case "HTTP_ADDR":
		return "127.0.0.1:0"
	case "POLL_FAST_INTERVAL":
		return "2s"
	case "POLL_PACE":
		return "0"
	}
	return mockEnv(k)
}

// stopFunc cancels a running serve and returns what it wrote and returned.
type stopFunc func() (stdout, stderr string, err error)

// startServe runs "serve" in mock mode with serveEnv and no extra hooks; see
// startServeWith.
func startServe(t *testing.T) (httpAddr string, mock *mockdevice.Server, stop stopFunc) {
	t.Helper()
	return startServeWith(t, serveEnv, cmd.Hooks{})
}

// startServeWith runs "serve" in the background with getenv and hooks, whose
// OnMock and OnServe it sets itself, and returns the bound HTTP address, the
// mock device and a stop func. stop cancels serve, waits up to 5 s for
// RunWith to return and is safe to call more than once; it is also
// registered as a cleanup.
func startServeWith(t *testing.T, getenv func(string) string, hooks cmd.Hooks) (httpAddr string, mock *mockdevice.Server, stop stopFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	addrC := make(chan string, 1)
	mockC := make(chan *mockdevice.Server, 1)
	hooks.OnMock = func(s *mockdevice.Server) { mockC <- s }
	hooks.OnServe = func(a string) { addrC <- a }
	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- cmd.RunWith(ctx, []string{"serve"}, getenv, &stdout, &stderr, hooks)
	}()

	var (
		once    sync.Once
		outText string
		errText string
		runErr  error
	)
	stop = func() (string, string, error) {
		once.Do(func() {
			cancel()
			select {
			case runErr = <-done:
				outText, errText = stdout.String(), stderr.String()
			case <-time.After(5 * time.Second):
				t.Fatal("serve did not return within 5s of cancellation")
			}
		})
		return outText, errText, runErr
	}
	t.Cleanup(func() { _, _, _ = stop() })

	select {
	case httpAddr = <-addrC:
	case err := <-done:
		t.Fatalf("serve returned before listening: %v\nstderr:\n%s", err, stderr.String())
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not report its HTTP address within 5s")
	}
	select {
	case mock = <-mockC:
	default:
		t.Fatal("serve listened without starting the mock device")
	}
	return httpAddr, mock, stop
}

// fetch GETs url and returns the status code and body, or 0 and "" on a
// transport error.
func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, ""
	}
	return resp.StatusCode, string(body)
}

// waitReady polls /readyz every 50 ms until it answers 200, failing the test
// after 10 s.
func waitReady(t *testing.T, httpAddr string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := fetch(t, "http://"+httpAddr+"/readyz")
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz not 200 within 10s: last %d %q", code, body)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// page fetches the status page and fails the test unless it answers 200.
func page(t *testing.T, httpAddr string) string {
	t.Helper()
	code, body := fetch(t, "http://"+httpAddr+"/")
	if code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", code)
	}
	return body
}

// waitMQTTDeviceID polls the status page every 50 ms until its MQTT section
// shows the synthetic device's ID, failing the test after 10 s, and returns
// that page. The MQTT bridge logs the "device id" line before it stores the
// service the section reads, so once the ID shows, serve's output holds that
// line; serve's output buffer cannot be read safely while it runs.
func waitMQTTDeviceID(t *testing.T, httpAddr string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		body := page(t, httpAddr)
		if strings.Contains(mqttSection(body), "102c5e939dae") {
			return body
		}
		if time.Now().After(deadline) {
			t.Fatal("page MQTT section did not show the device ID within 10s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestServeBecomesReadyAndShowsValues(t *testing.T) {
	httpAddr, _, _ := startServe(t)
	waitReady(t, httpAddr)
	body := page(t, httpAddr)
	for _, want := range []string{
		`<th scope="row">State of charge</th><td class="num">57</td>`,
		`<th scope="row">Manufacturer</th><td class="num">EcoFlow</td>`,
		"ES22XXXXXXXXXXXX",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("status page missing %q", want)
		}
	}
	if !rawGridPower.MatchString(body) {
		t.Errorf("raw grid_power row does not hold the polled value 312.5")
	}
}

// rawGridPower matches the raw-register row for grid_power (40521) whose
// Value cell holds the synthetic device's 312.5 W, skipping the Group and
// Tier cells between the name and the value.
var rawGridPower = regexp.MustCompile(`<td class="num">40521</td><th scope="row" class="code">grid_power</th>(?:<td>[^<]*</td>){2}<td class="code">312\.5</td>`)

func TestServeLeaksNoDeviceIdentifiers(t *testing.T) {
	httpAddr, mock, stop := startServe(t)
	mockAddr := mock.Addr()
	_, port, err := net.SplitHostPort(mockAddr)
	if err != nil {
		t.Fatalf("mock address: %v", err)
	}
	portNum, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatalf("mock port: %v", err)
	}
	waitReady(t, httpAddr)
	body := waitMQTTDeviceID(t, httpAddr)
	stdout, stderr, err := stop()
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	if !strings.Contains(stderr, "device id") {
		t.Fatal("serve stopped before logging the device id, so the leak check would not cover it")
	}

	outputs := map[string]string{"stdout": stdout, "stderr": stderr, "page": body}
	for name, text := range outputs {
		for _, banned := range []string{mockAddr, ":" + port, "SYNTH0000001"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s contains %q", name, banned)
			}
		}
	}
	portWord := regexp.MustCompile(`\b` + port + `\b`)
	for _, name := range []string{"stdout", "stderr"} {
		if portWord.MatchString(outputs[name]) {
			t.Errorf("%s contains the mock port %s", name, port)
		}
	}
	if _, isRegister := stream.ByAddress(uint16(portNum)); !isRegister && portWord.MatchString(body) {
		t.Errorf("page contains the mock port %s", port)
	}
}

func TestServeSendsOnlyFunction03(t *testing.T) {
	httpAddr, mock, _ := startServe(t)
	waitReady(t, httpAddr)
	deadline := time.Now().Add(5 * time.Second)
	for mock.FunctionCounts()[0x03] < 28 {
		if time.Now().After(deadline) {
			t.Fatalf("function 03 count %d within 5s of ready, want at least 28", mock.FunctionCounts()[0x03])
		}
		time.Sleep(50 * time.Millisecond)
	}
	if counts := mock.FunctionCounts(); len(counts) != 1 {
		t.Errorf("function counts %v, want only function 03", counts)
	}
}

func TestServeLiveKeysAloneRefused(t *testing.T) {
	liveEnv := func(k string) string {
		switch k {
		case "MODE":
			return "live"
		case "DEVICE_HOST":
			return "127.0.0.1"
		case "DEVICE_PORT":
			return "1"
		case "DEVICE_TIMEOUT":
			return "50ms"
		}
		return serveEnv(k)
	}
	tests := []struct {
		name   string
		getenv func(string) string
		args   []string
	}{
		{"MODE=live without --live", liveEnv, []string{"serve"}},
		{"--live with MODE=mock", serveEnv, []string{"serve", "--live"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mockCalled, serveCalled bool
			hooks := cmd.Hooks{
				OnMock:  func(*mockdevice.Server) { mockCalled = true },
				OnServe: func(string) { serveCalled = true },
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var stdout, stderr bytes.Buffer
			err := cmd.RunWith(ctx, tt.args, tt.getenv, &stdout, &stderr, hooks)
			if err == nil || !strings.Contains(err.Error(), "--live") {
				t.Fatalf("err = %v, want the --live guard's refusal", err)
			}
			if mockCalled || serveCalled {
				t.Errorf("OnMock called %v, OnServe called %v; want neither", mockCalled, serveCalled)
			}
		})
	}
}

func TestServeCancelReturnsCleanly(t *testing.T) {
	httpAddr, _, stop := startServe(t)
	waitReady(t, httpAddr)
	if _, stderr, err := stop(); err != nil {
		t.Errorf("serve returned %v, want nil\nstderr:\n%s", err, stderr)
	}
}
