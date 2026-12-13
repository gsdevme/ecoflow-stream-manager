// Tests for the simulator, driven directly without sockets on a fake clock.
package mockdevice

import (
	"math"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// clock is a fake clock that moves only when a test advances it.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

// newClock returns a clock reading 2026-12-13T12:00:00Z.
func newClock() *clock {
	return &clock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
}

// now returns the clock's time.
func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// advance moves the clock forward by d.
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// simWords returns the synthetic installation's words with both control
// registers assigned and zero.
func simWords() map[uint16]uint16 {
	words := Synthetic()
	words[stream.AddrControlPoint] = 0
	words[stream.AddrBatteryTargetPower] = 0
	return words
}

// mustWrite fails the test unless s accepts the write.
func mustWrite(t *testing.T, s *Sim, addr, value uint16) {
	t.Helper()
	if code := s.Write(addr, value); code != 0 {
		t.Fatalf("Write(%d, %d) = exception %d, want accepted", addr, value, code)
	}
}

// take writes target, control point 1 and a heartbeat, in that order.
func take(t *testing.T, s *Sim, target int16) {
	t.Helper()
	mustWrite(t, s, stream.AddrBatteryTargetPower, uint16(target))
	mustWrite(t, s, stream.AddrControlPoint, 1)
	mustWrite(t, s, stream.AddrHeartbeat, 1)
}

// readValue reads and decodes the named register from s.
func readValue(t *testing.T, s *Sim, name string) stream.Value {
	t.Helper()
	r, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("%s not in the table", name)
	}
	words, code := s.Read(stream.WireAddress(r), r.Words)
	if code != 0 {
		t.Fatalf("Read %s = exception %d", name, code)
	}
	v, err := stream.Decode(r, words)
	if err != nil {
		t.Fatalf("Decode %s: %v", name, err)
	}
	return v
}

// wantFloat fails the test unless the named float register reads want.
func wantFloat(t *testing.T, s *Sim, name string, want float64) {
	t.Helper()
	if got := readValue(t, s, name).Float; math.Abs(got-want) > 1e-3 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// wantInt fails the test unless the named integer register reads want.
func wantInt(t *testing.T, s *Sim, name string, want int64) {
	t.Helper()
	if got := readValue(t, s, name).Int; got != want {
		t.Errorf("%s = %d, want %d", name, got, want)
	}
}

func TestSimReadsUnchangedWithoutWrites(t *testing.T) {
	words := simWords()
	s := NewSim(words, WithClock(newClock().now))
	for addr, want := range words {
		got, code := s.Read(addr, 1)
		if code != 0 {
			t.Errorf("Read(%d) = exception %d", addr, code)
			continue
		}
		if got[0] != want {
			t.Errorf("Read(%d) = %#04x, want %#04x", addr, got[0], want)
		}
	}
	if _, code := s.Read(stream.AddrHeartbeat, 1); code != 2 {
		t.Fatalf("Read(heartbeat) = exception %d, want 2", code)
	}
}

func TestSimReadsUnchangedWithNonFiniteBatteryPower(t *testing.T) {
	for name, f := range map[string]float64{"NaN": math.NaN(), "+Inf": math.Inf(1), "-Inf": math.Inf(-1)} {
		t.Run(name, func(t *testing.T) {
			words := simWords()
			encoded, err := stream.Encode(batteryPowerReg, stream.Value{Type: stream.Float32, Float: f})
			if err != nil {
				t.Fatalf("Encode battery_power %v: %v", f, err)
			}
			for i, w := range encoded {
				words[stream.WireAddress(batteryPowerReg)+uint16(i)] = w
			}
			s := NewSim(words, WithClock(newClock().now))
			for addr, want := range words {
				got, code := s.Read(addr, 1)
				if code != 0 {
					t.Errorf("Read(%d) = exception %d", addr, code)
					continue
				}
				if got[0] != want {
					t.Errorf("Read(%d) = %#04x, want %#04x", addr, got[0], want)
				}
			}
		})
	}
}

func TestSimWriteExceptions(t *testing.T) {
	tests := []struct {
		addr, value uint16
		want        uint8
	}{
		{45649, 0, 0},
		{45649, 1, 0},
		{45649, 2, 0},
		{45649, 3, 0},
		{45649, 4, 0},
		{45649, 5, 3},
		{45650, 0xFF6A, 0},
		{40608, 1, 0},
		{40608, 2, 3},
		{40536, 10, 2},
		{100, 1, 2},
	}
	for _, tt := range tests {
		s := NewSim(simWords(), WithClock(newClock().now))
		if got := s.Write(tt.addr, tt.value); got != tt.want {
			t.Errorf("Write(%d, %#x) = %d, want %d", tt.addr, tt.value, got, tt.want)
		}
	}
}

func TestSimWatchdog(t *testing.T) {
	c := newClock()
	s := NewSim(simWords(), WithClock(c.now))
	take(t, s, 150)

	c.advance(59 * time.Second)
	if !s.Control().Active {
		t.Fatal("Active = false at t0+59s, want true")
	}
	c.advance(time.Second)
	if s.Control().Active {
		t.Fatal("Active = true at t0+60s, want false")
	}
}

func TestSimTimeoutKeepsRegisters(t *testing.T) {
	c := newClock()
	s := NewSim(simWords(), WithClock(c.now))
	take(t, s, 150)
	c.advance(61 * time.Second)

	got, code := s.Read(stream.AddrControlPoint, 2)
	if code != 0 {
		t.Fatalf("Read = exception %d", code)
	}
	if got[0] != 1 || got[1] != 150 {
		t.Fatalf("control registers = %v, want [1 150]", got)
	}
}

func TestSimHeartbeatRevives(t *testing.T) {
	c := newClock()
	s := NewSim(simWords(), WithClock(c.now))
	take(t, s, 150)
	c.advance(60*time.Second + 90*time.Second)
	if s.Control().Active {
		t.Fatal("Active = true after the timeout")
	}

	mustWrite(t, s, stream.AddrHeartbeat, 1)
	got := s.Control()
	if !got.Active || got.TargetW != 150 || got.Point != 1 {
		t.Fatalf("Control = %+v, want active with point 1 and target 150", got)
	}
	if !got.LastHeartbeat.Equal(c.now()) {
		t.Fatalf("LastHeartbeat = %v, want %v", got.LastHeartbeat, c.now())
	}
}

func TestSimRamp(t *testing.T) {
	c := newClock()
	s := NewSim(simWords(), WithClock(c.now), WithRamp(6*time.Second))
	take(t, s, 150)

	check := func(delta float64) {
		t.Helper()
		wantFloat(t, s, "battery_power", delta)
		wantFloat(t, s, "grid_power", 312.5+delta)
		wantInt(t, s, "inverter_active_power", int64(-delta))
		wantFloat(t, s, "system_consumption_power", 312.5)
		wantInt(t, s, "system_soc", 57)
	}
	check(0)
	c.advance(3 * time.Second)
	check(75)
	c.advance(3 * time.Second)
	check(150)

	c.advance(54 * time.Second)
	check(150)
	c.advance(3 * time.Second)
	check(75)
	c.advance(3 * time.Second)
	check(0)
}

func TestSimRampInterruptedStartsFromCurrent(t *testing.T) {
	c := newClock()
	s := NewSim(simWords(), WithClock(c.now), WithRamp(6*time.Second))
	take(t, s, 150)
	c.advance(3 * time.Second)
	wantFloat(t, s, "battery_power", 75)

	mustWrite(t, s, stream.AddrBatteryTargetPower, uint16(0xFF6A))
	c.advance(3 * time.Second)
	wantFloat(t, s, "battery_power", -37.5)
}

// TestSimNoGoroutines retries the measurement a few times because goroutines
// left by earlier tests may still be exiting; a Sim that started goroutines
// would leave the count higher on every attempt.
func TestSimNoGoroutines(t *testing.T) {
	for range 5 {
		before := runtime.NumGoroutine()
		c := newClock()
		s := NewSim(simWords(), WithClock(c.now))
		for i := range 100 {
			switch i % 4 {
			case 0:
				s.Read(stream.AddrBatteryPower, 2)
			case 1:
				s.Write(stream.AddrBatteryTargetPower, uint16(i))
			case 2:
				s.Write(stream.AddrControlPoint, 1)
			default:
				s.Write(stream.AddrHeartbeat, 1)
			}
			c.advance(time.Second)
		}
		_ = s.Control()
		if runtime.NumGoroutine() == before {
			return
		}
	}
	t.Fatal("goroutine count changed across NewSim and 100 requests")
}
