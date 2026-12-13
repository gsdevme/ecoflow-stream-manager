// The simulator behind the mock device. Its model of the STREAM's control
// registers comes from the owner's control probe of 2026-12-13 (recorded in
// docs/specs/01-register-map.md): control point 1 with a battery target makes
// the battery follow the target while a heartbeat arrives at least every
// 60 s; a timeout drops the override without clearing either register, and a
// later heartbeat revives it; battery power moves to a new target over a few
// seconds, grid power moves by the same amount and inverter power by its
// negative.

package mockdevice

import (
	"fmt"
	"maps"
	"math"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

const (
	defaultWatchdog = 60 * time.Second
	defaultRamp     = 6 * time.Second
	maxControlPoint = 4
)

var (
	batteryPowerReg  = mustRegister("battery_power")
	gridPowerReg     = mustRegister("grid_power")
	inverterPowerReg = mustRegister("inverter_active_power")
)

// mustRegister returns the named register, panicking if the table lacks it,
// which only a change to the table can cause.
func mustRegister(name string) stream.Register {
	r, ok := stream.ByName(name)
	if !ok {
		panic(fmt.Sprintf("mockdevice: register %q not in the table", name))
	}
	return r
}

// SimControl is the simulated control state, for tests.
type SimControl struct {
	// Point is the control point register (45649).
	Point uint16
	// TargetW is the battery target power register (45650), in watts.
	TargetW int16
	// LastHeartbeat is when the last heartbeat was accepted; zero if none.
	LastHeartbeat time.Time
	// Active reports whether the override is in force: Point is 1 and the
	// last heartbeat is within the watchdog.
	Active bool
}

// ramp is a linear move of battery power from one value to another, starting
// at start and lasting the simulator's ramp time.
type ramp struct {
	from, to float64
	start    time.Time
}

// Sim simulates the device's registers: the baseline words (standing in for
// the app's schedule), the control point and battery target (stored in the
// words at 45649 and 45650), the last heartbeat and the battery power ramp.
//
// A Sim starts no goroutines: it is evaluated lazily at its clock's time on
// each call, so the values it returns depend only on the calls made and the
// times they were made at. It is safe for concurrent use.
type Sim struct {
	now      func() time.Time
	watchdog time.Duration
	rampTime time.Duration

	mu            sync.Mutex
	words         map[uint16]uint16
	beat          bool
	lastHeartbeat time.Time
	ramp          ramp
}

// NewSim returns a Sim over a copy of words, keyed by wire address, with the
// addresses of write-only registers removed. The control point and battery
// target start as the words at 45649 and 45650, so a test can preload a stale
// override; no heartbeat has been sent. WithClock, WithWatchdog and WithRamp
// apply; the server's options are accepted and ignored.
func NewSim(words map[uint16]uint16, opts ...Option) *Sim {
	return newSim(words, buildOptions(opts))
}

// newSim returns a Sim over a copy of words with the simulator settings in o.
func newSim(words map[uint16]uint16, o options) *Sim {
	s := &Sim{
		now:      o.clock,
		watchdog: o.watchdog,
		rampTime: o.ramp,
		words:    maps.Clone(words),
	}
	if s.words == nil {
		s.words = make(map[uint16]uint16)
	}
	dropWriteOnly(s.words)
	base := s.baseline(batteryPowerReg)
	s.ramp = ramp{from: base, to: base}
	return s
}

// Read returns count words from addr and exception code 0, or nil and the
// exception code a function 03 read gets: 03 for a count of 0 or over 125,
// 02 for a range past the last address or covering an unassigned address.
// The control registers read as last written; battery, grid and inverter
// power read their ramped values. With no write, Read returns exactly the
// words the Sim was given; it also returns them unchanged whenever the ramp's
// offset from the baseline is not finite, as when the baseline battery power
// is NaN or infinite.
func (s *Sim) Read(addr, count uint16) ([]uint16, uint8) {
	if count == 0 || count > maxReadCount {
		return nil, excIllegalValue
	}
	if int(addr)+int(count) > 1<<16 {
		return nil, excIllegalAddress
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.settle(now)

	out := make([]uint16, count)
	for i := range out {
		w, ok := s.words[addr+uint16(i)]
		if !ok {
			return nil, excIllegalAddress
		}
		out[i] = w
	}
	delta := s.value(now) - s.baseline(batteryPowerReg)
	if delta == 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return out, 0
	}
	s.overlay(out, addr, batteryPowerReg, stream.Value{Float: s.baseline(batteryPowerReg) + delta})
	s.overlay(out, addr, gridPowerReg, stream.Value{Float: s.baseline(gridPowerReg) + delta})
	inverter := math.Round(s.baseline(inverterPowerReg) - delta)
	s.overlay(out, addr, inverterPowerReg, stream.Value{Int: int64(min(max(inverter, math.MinInt16), math.MaxInt16))})
	return out, 0
}

// Write applies a function 06 write and returns 0 when it is accepted, or the
// exception code: 02 where stream.ControlWritable is false, 03 for a control
// point outside 0 to 4 or a heartbeat other than 1. Control point values 2 to
// 4 are stored but have no effect. A heartbeat is recorded at the clock's
// time. Exception 02 off the allowlist is mock policy, possibly stricter than
// the device.
func (s *Sim) Write(addr, value uint16) uint8 {
	if !stream.ControlWritable(addr) {
		return excIllegalAddress
	}
	if (addr == stream.AddrControlPoint && value > maxControlPoint) || (addr == stream.AddrHeartbeat && value != 1) {
		return excIllegalValue
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.settle(now)
	if addr == stream.AddrHeartbeat {
		s.beat = true
		s.lastHeartbeat = now
	} else {
		s.words[addr] = value
	}
	s.retarget(now)
	return 0
}

// Control returns the simulated control state at the clock's time.
func (s *Sim) Control() SimControl {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SimControl{
		Point:         s.words[stream.AddrControlPoint],
		TargetW:       int16(s.words[stream.AddrBatteryTargetPower]),
		LastHeartbeat: s.lastHeartbeat,
		Active:        s.active(s.now()),
	}
}

// setWords merges words into the baseline, skipping write-only addresses. A
// change to the control point, the battery target or the baseline battery
// power starts a ramp at the clock's time, as a write would.
func (s *Sim) setWords(words map[uint16]uint16) {
	merged := maps.Clone(words)
	dropWriteOnly(merged)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.settle(now)
	maps.Copy(s.words, merged)
	s.retarget(now)
}

// active reports whether the override is in force at now. It is inactive at
// exactly the watchdog after the last heartbeat.
func (s *Sim) active(now time.Time) bool {
	return s.words[stream.AddrControlPoint] == 1 && s.beat && now.Sub(s.lastHeartbeat) < s.watchdog
}

// want returns the battery power the ramp heads for at now: the target while
// the override is active, else the baseline word's value.
func (s *Sim) want(now time.Time) float64 {
	if s.active(now) {
		return float64(int16(s.words[stream.AddrBatteryTargetPower]))
	}
	return s.baseline(batteryPowerReg)
}

// settle catches the ramp up with a watchdog expiry that happened since the
// last call: the ramp back to the baseline starts at the expiry, not at now,
// so the values are the same whenever the next call comes.
func (s *Sim) settle(now time.Time) {
	if s.words[stream.AddrControlPoint] != 1 || !s.beat || s.active(now) {
		return
	}
	base := s.baseline(batteryPowerReg)
	if s.ramp.to == base {
		return
	}
	start := s.lastHeartbeat.Add(s.watchdog)
	if s.ramp.start.After(start) {
		start = s.ramp.start
	}
	s.startRamp(start, base)
}

// retarget starts a ramp at now towards what the state wants, if that
// differs from where the current ramp is heading.
func (s *Sim) retarget(now time.Time) {
	if to := s.want(now); to != s.ramp.to {
		s.startRamp(now, to)
	}
}

// startRamp starts a ramp at start from the value at that time towards to.
func (s *Sim) startRamp(start time.Time, to float64) {
	s.ramp = ramp{from: s.value(start), to: to, start: start}
}

// value returns the ramped battery power at t.
func (s *Sim) value(t time.Time) float64 {
	elapsed := t.Sub(s.ramp.start)
	switch {
	case elapsed <= 0:
		return s.ramp.from
	case s.rampTime <= 0 || elapsed >= s.rampTime:
		return s.ramp.to
	}
	return s.ramp.from + (s.ramp.to-s.ramp.from)*float64(elapsed)/float64(s.rampTime)
}

// baseline returns register r's value decoded from the baseline words, or 0
// when any of its words is unassigned.
func (s *Sim) baseline(r stream.Register) float64 {
	words := make([]uint16, r.Words)
	for i := range words {
		w, ok := s.words[stream.WireAddress(r)+uint16(i)]
		if !ok {
			return 0
		}
		words[i] = w
	}
	v, err := stream.Decode(r, words)
	if err != nil {
		return 0
	}
	if r.Type == stream.Float32 {
		return v.Float
	}
	return float64(v.Int)
}

// overlay encodes v into register r and writes the words that fall inside
// out, which holds the words read from addr. A register with an unassigned
// word is left as read.
func (s *Sim) overlay(out []uint16, addr uint16, r stream.Register, v stream.Value) {
	base := stream.WireAddress(r)
	for i := range r.Words {
		if _, ok := s.words[base+i]; !ok {
			return
		}
	}
	v.Type = r.Type
	encoded, err := stream.Encode(r, v)
	if err != nil {
		return
	}
	for i, w := range encoded {
		if pos := int(base) + i - int(addr); pos >= 0 && pos < len(out) {
			out[pos] = w
		}
	}
}
