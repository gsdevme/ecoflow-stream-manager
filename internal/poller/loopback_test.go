// Loopback tests run the poller against the mock device through the real
// Modbus client, in real time, with millisecond intervals. Each test starts
// its own mock and poller, and each assertion polls Snapshot until a
// condition holds or a deadline passes.
package poller_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/modbus"
	"github.com/gsdevme/ecoflow-stream-manager/internal/poller"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

const (
	loopFast     = 50 * time.Millisecond
	loopSlow     = 200 * time.Millisecond
	loopTimeout  = 100 * time.Millisecond
	loopDeadline = 5 * time.Second
	loopPoll     = 10 * time.Millisecond
)

// dialer returns a DialFunc for the address addr() currently returns, with a literal nil Conn on error.
func dialer(addr func() string, timeout time.Duration) poller.DialFunc {
	return func(ctx context.Context) (poller.Conn, error) {
		c, err := modbus.Dial(ctx, addr(), 1, timeout)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
}

// startMock starts a mock serving the synthetic words and closes it when the
// test ends.
func startMock(t *testing.T) *mockdevice.Server {
	t.Helper()
	m := mockdevice.New(mockdevice.Synthetic())
	if _, err := m.Start(); err != nil {
		t.Fatalf("mock Start: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// runPoller builds a poller that dials addr(), runs it, and stops it and
// waits for Run to return when the test ends.
func runPoller(t *testing.T, addr func() string) *poller.Poller {
	t.Helper()
	p, err := poller.New(poller.Options{
		Dial:         dialer(addr, loopTimeout),
		FastInterval: loopFast,
		SlowInterval: loopSlow,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return p
}

// eventually polls p's snapshot until cond holds, failing the test with what
// when within does not see it.
func eventually(t *testing.T, p *poller.Poller, within time.Duration, what string, cond func(*telemetry.Snapshot) bool) *telemetry.Snapshot {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		s := p.Snapshot()
		if cond(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %v: %s never held; link %+v", within, what, s.Link)
		}
		time.Sleep(loopPoll)
	}
}

// ready reports whether s is ready now.
func ready(s *telemetry.Snapshot) bool {
	ok, _ := s.Ready(time.Now())
	return ok
}

// fixedAddr returns an address func for m.
func fixedAddr(m *mockdevice.Server) func() string {
	addr := m.Addr()
	return func() string { return addr }
}

func TestLoopbackChangedWordsSeen(t *testing.T) {
	m := startMock(t)
	p := runPoller(t, fixedAddr(m))
	eventually(t, p, loopDeadline, "ready", ready)

	m.SetWords(map[uint16]uint16{40527: 80})
	eventually(t, p, loopDeadline, "Battery.SOC == 80", func(s *telemetry.Snapshot) bool {
		soc := s.Reading.Battery.SOC
		return soc != nil && *soc == 80
	})
}

func TestLoopbackDelayTimeoutReconnect(t *testing.T) {
	m := startMock(t)
	p := runPoller(t, fixedAddr(m))
	eventually(t, p, loopDeadline, "ready", ready)

	m.SetDelay(300 * time.Millisecond)
	timedOut := eventually(t, p, loopDeadline, "Timeouts >= 1", func(s *telemetry.Snapshot) bool {
		return s.Link.Timeouts >= 1
	})

	m.SetDelay(0)
	reads := timedOut.Link.Reads
	eventually(t, p, loopDeadline, "reconnected, reading again and ready", func(s *telemetry.Snapshot) bool {
		return s.Link.Reads > reads && s.Link.Connections >= 2 && ready(s)
	})
}

func TestLoopbackDrop(t *testing.T) {
	m := startMock(t)
	p := runPoller(t, fixedAddr(m))
	eventually(t, p, loopDeadline, "ready", ready)

	m.DropNext()
	dropped := eventually(t, p, loopDeadline, "TransportErrors >= 1", func(s *telemetry.Snapshot) bool {
		return s.Link.TransportErrors >= 1
	})
	reads := dropped.Link.Reads
	eventually(t, p, loopDeadline, "reconnected, reading again and ready", func(s *telemetry.Snapshot) bool {
		return s.Link.Reads > reads && s.Link.Connections >= 2 && ready(s)
	})
}

func TestLoopbackRefuseThenRecover(t *testing.T) {
	m := startMock(t)
	p := runPoller(t, fixedAddr(m))
	eventually(t, p, loopDeadline, "ready", ready)

	m.SetRefuse(true)
	m.DropNext()
	refused := eventually(t, p, loopDeadline, "TransportErrors >= 2 while refused", func(s *telemetry.Snapshot) bool {
		return s.Link.TransportErrors >= 2
	})

	m.SetRefuse(false)
	reads := refused.Link.Reads
	eventually(t, p, 8*time.Second, "reading again and ready", func(s *telemetry.Snapshot) bool {
		return s.Link.Reads > reads && ready(s)
	})
}

func TestLoopbackClosedListenerThenRecover(t *testing.T) {
	a := startMock(t)
	var mu sync.Mutex
	addr := a.Addr()
	current := func() string {
		mu.Lock()
		defer mu.Unlock()
		return addr
	}
	p := runPoller(t, current)
	eventually(t, p, loopDeadline, "ready on A", ready)

	if err := a.Close(); err != nil {
		t.Fatalf("close A: %v", err)
	}
	failed := eventually(t, p, loopDeadline, "DialFailures >= 1", func(s *telemetry.Snapshot) bool {
		return s.Link.DialFailures >= 1
	})

	b := startMock(t)
	mu.Lock()
	addr = b.Addr()
	mu.Unlock()
	reads := failed.Link.Reads
	eventually(t, p, 8*time.Second, "reading on B and ready", func(s *telemetry.Snapshot) bool {
		return s.Link.Reads > reads && ready(s)
	})
	if b.FunctionCounts()[0x03] == 0 {
		t.Fatal("mock B received no function 03 request")
	}
}

func TestLoopbackOnlyFunction03(t *testing.T) {
	m := startMock(t)
	p := runPoller(t, fixedAddr(m))
	eventually(t, p, loopDeadline, "ready and a slow pass complete", func(s *telemetry.Snapshot) bool {
		return ready(s) && s.Tier(stream.TierSlow).Passes >= 1
	})

	got := m.FunctionCounts()
	if len(got) != 1 || got[0x03] == 0 {
		t.Fatalf("FunctionCounts = %v, want only function 0x03", got)
	}
}
