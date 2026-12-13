package poller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// outcome scripts one read of a block start. Zero outcome = success after the
// default latency.
type outcome struct {
	delay time.Duration // extra latency before answering (still a success)
	exc   uint8         // non-zero: answer with this Modbus exception
	stall time.Duration // sleep this long, then fail wrapping os.ErrDeadlineExceeded
	eof   bool          // fail with io.EOF
	// refuse fails at once, sending nothing, with an error wrapping
	// ErrWriteRefused, as the control adapter refuses a write it does not
	// allow.
	refuse bool
}

// readRec is one read the fake answered: its block start, when it began and
// ended, and the number of the connection (from 1) it arrived on.
type readRec struct {
	start      uint16
	begin, end time.Time
	conn       int
}

// opRec is one request the fake answered, read or write, in the order the
// answers completed: its kind ("read" or "write"), address, count (reads),
// value (writes), the words a read returned (nil on failure), whether it
// failed, when it began and the connection (from 1) it arrived on.
type opRec struct {
	kind   string
	addr   uint16
	count  uint16
	value  uint16
	words  []uint16
	failed bool
	at     time.Time
	conn   int
}

// dialRec is one dial: when it happened, how many connections were open at
// that moment, and whether it was refused.
type dialRec struct {
	at      time.Time
	open    int
	refused bool
}

// fakeDevice is an in-bubble device behind [fakeDevice.dial]: it answers
// reads from words (or from sim, when set) after latency, follows per-start
// read scripts and per-address write scripts, refuses dials on request,
// fails every read after the first perConn of a connection with io.EOF when
// perConn is positive, calls onRead and onWrite (without mu held) as each
// read or write begins, and records every dial, read and write. With
// pointSticks false it acknowledges control point writes without applying
// them. Every field is guarded by mu; sim guards itself.
type fakeDevice struct {
	t           *testing.T
	mu          sync.Mutex
	words       map[uint16]uint16
	sim         *mockdevice.Sim
	latency     time.Duration
	script      map[uint16][]outcome
	wscript     map[uint16][]outcome
	onRead      func(addr, count uint16)
	onWrite     func(addr, value uint16)
	stallAll    time.Duration
	perConn     int
	pointSticks bool
	refuse      int
	dials       []dialRec
	reads       []readRec
	ops         []opRec
	open        int
	maxOpen     int
	conns       int
}

// newFake returns a fake answering mockdevice.Synthetic() words after 30 ms,
// applying every acknowledged write.
func newFake(t *testing.T) *fakeDevice {
	return &fakeDevice{
		t:           t,
		words:       mockdevice.Synthetic(),
		latency:     30 * time.Millisecond,
		script:      make(map[uint16][]outcome),
		wscript:     make(map[uint16][]outcome),
		pointSticks: true,
	}
}

// withSim makes d answer reads and writes from a simulator over words, on
// the bubble's clock, and returns d.
func (d *fakeDevice) withSim(words map[uint16]uint16) *fakeDevice {
	d.sim = mockdevice.NewSim(words)
	return d
}

// excErr is a Modbus exception as the fake reports it.
type excErr uint8

func (e excErr) Error() string        { return fmt.Sprintf("fake: exception %d", uint8(e)) }
func (e excErr) ExceptionCode() uint8 { return uint8(e) }

// errTimeout is what every fake wait returns on cancellation or a stall,
// as the real client turns cancellation into a past deadline.
var errTimeout = fmt.Errorf("fake: %w", os.ErrDeadlineExceeded)

// dial connects to the fake. It fails the test if a connection is already
// open, and refuses while refuse is positive.
func (d *fakeDevice) dial(ctx context.Context) (Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.open > 0 {
		d.t.Errorf("dial at %v with %d connection(s) open", time.Now(), d.open)
	}
	rec := dialRec{at: time.Now(), open: d.open}
	if d.refuse > 0 {
		d.refuse--
		rec.refused = true
		d.dials = append(d.dials, rec)
		return nil, errors.New("fake: connection refused")
	}
	d.dials = append(d.dials, rec)
	d.open++
	d.maxOpen = max(d.maxOpen, d.open)
	d.conns++
	return &fakeConn{d: d, id: d.conns}, nil
}

// set runs f under the fake's mutex, to script or inspect it mid-run.
func (d *fakeDevice) set(f func(d *fakeDevice)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

// readsOf returns the recorded reads of block start.
func (d *fakeDevice) readsOf(start uint16) []readRec {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []readRec
	for _, r := range d.reads {
		if r.start == start {
			out = append(out, r)
		}
	}
	return out
}

// allReads returns a copy of every recorded read.
func (d *fakeDevice) allReads() []readRec {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]readRec(nil), d.reads...)
}

// allOps returns a copy of every recorded read and write, in order.
func (d *fakeDevice) allOps() []opRec {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]opRec(nil), d.ops...)
}

// writesTo returns the recorded writes to addr, in order.
func (d *fakeDevice) writesTo(addr uint16) []opRec {
	var out []opRec
	for _, o := range d.allOps() {
		if o.kind == "write" && o.addr == addr {
			out = append(out, o)
		}
	}
	return out
}

// allDials returns a copy of every recorded dial.
func (d *fakeDevice) allDials() []dialRec {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]dialRec(nil), d.dials...)
}

// openConns returns the number of connections open now.
func (d *fakeDevice) openConns() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open
}

// fakeConn is one connection to a fakeDevice.
type fakeConn struct {
	d      *fakeDevice
	id     int
	reads  int
	closed bool
}

// wait sleeps for dur unless ctx ends first, reporting whether it slept the
// whole time.
func wait(ctx context.Context, dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ReadHolding answers a read of count words from addr, following the script
// for addr, and records it.
func (c *fakeConn) ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error) {
	d := c.d
	begin := time.Now()
	d.mu.Lock()
	var o outcome
	if q := d.script[addr]; len(q) > 0 {
		o, d.script[addr] = q[0], q[1:]
	}
	if d.stallAll > 0 {
		o.stall = d.stallAll
	}
	c.reads++
	if d.perConn > 0 && c.reads > d.perConn {
		o.eof = true
	}
	latency, hook := d.latency, d.onRead
	d.mu.Unlock()
	if hook != nil {
		hook(addr, count)
	}

	words, err := c.answer(ctx, o, latency, addr, count)

	d.mu.Lock()
	d.reads = append(d.reads, readRec{start: addr, begin: begin, end: time.Now(), conn: c.id})
	d.ops = append(d.ops, opRec{kind: "read", addr: addr, count: count, words: words, failed: err != nil, at: begin, conn: c.id})
	d.mu.Unlock()
	return words, err
}

// WriteRegister answers a function 06 write after the latency, following
// the write script for addr, then applies it to the sim (or to words, where
// a heartbeat is not stored), and records it.
func (c *fakeConn) WriteRegister(ctx context.Context, addr, value uint16) error {
	d := c.d
	begin := time.Now()
	d.mu.Lock()
	var o outcome
	if q := d.wscript[addr]; len(q) > 0 {
		o, d.wscript[addr] = q[0], q[1:]
	}
	latency, hook := d.latency, d.onWrite
	d.mu.Unlock()
	if hook != nil {
		hook(addr, value)
	}

	err := c.apply(ctx, o, latency, addr, value)

	d.mu.Lock()
	d.ops = append(d.ops, opRec{kind: "write", addr: addr, value: value, failed: err != nil, at: begin, conn: c.id})
	d.mu.Unlock()
	return err
}

// apply waits as o says and applies the write, or returns the scripted
// failure. A control point write is acknowledged without being applied when
// pointSticks is false.
func (c *fakeConn) apply(ctx context.Context, o outcome, latency time.Duration, addr, value uint16) error {
	if o.refuse {
		return fmt.Errorf("control: write refused by the control adapter: %w", ErrWriteRefused)
	}
	if o.stall > 0 {
		wait(ctx, o.stall)
		return errTimeout
	}
	if !wait(ctx, latency+o.delay) {
		return errTimeout
	}
	switch {
	case o.eof:
		return io.EOF
	case o.exc != 0:
		return excErr(o.exc)
	}
	c.d.mu.Lock()
	sticks := c.d.pointSticks
	c.d.mu.Unlock()
	if addr == stream.AddrControlPoint && !sticks {
		return nil
	}
	if c.d.sim != nil {
		if code := c.d.sim.Write(addr, value); code != 0 {
			return excErr(code)
		}
		return nil
	}
	if addr != stream.AddrHeartbeat {
		c.d.mu.Lock()
		c.d.words[addr] = value
		c.d.mu.Unlock()
	}
	return nil
}

// answer waits as o says and returns the words or the scripted failure.
func (c *fakeConn) answer(ctx context.Context, o outcome, latency time.Duration, addr, count uint16) ([]uint16, error) {
	if o.stall > 0 {
		wait(ctx, o.stall)
		return nil, errTimeout
	}
	if !wait(ctx, latency+o.delay) {
		return nil, errTimeout
	}
	switch {
	case o.eof:
		return nil, io.EOF
	case o.exc != 0:
		return nil, excErr(o.exc)
	}
	if c.d.sim != nil {
		words, code := c.d.sim.Read(addr, count)
		if code != 0 {
			return nil, excErr(code)
		}
		return words, nil
	}
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	words := make([]uint16, count)
	for i := range words {
		words[i] = c.d.words[addr+uint16(i)]
	}
	return words, nil
}

// Close closes the connection once.
func (c *fakeConn) Close() error {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	if !c.closed {
		c.closed = true
		c.d.open--
	}
	return nil
}

// testOptions returns the test defaults: fast 5 s, slow 60 s, pace 100 ms,
// dialling d.
func testOptions(d *fakeDevice) Options {
	return Options{
		Dial:         d.dial,
		FastInterval: 5 * time.Second,
		SlowInterval: 60 * time.Second,
		Pace:         100 * time.Millisecond,
	}
}

// start builds a poller from opts (dialling d when opts.Dial is nil) and runs
// it in a goroutine. stop cancels it, waits for Run to return, letting the
// bubble clock run for at most stopBound (so a shutdown release can finish),
// and gives the time it returned. With nothing to release Run returns at
// the instant of the cancel.
func start(t *testing.T, d *fakeDevice, opts Options) (p *Poller, stop func() time.Time) {
	t.Helper()
	if opts.Dial == nil {
		opts.Dial = d.dial
	}
	p, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var returned time.Time
	go func() {
		p.Run(ctx)
		returned = time.Now()
		close(done)
	}()
	return p, func() time.Time {
		t.Helper()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		case <-time.After(stopBound):
			t.Fatalf("Run did not return within %v of the cancel", stopBound)
		}
		return returned
	}
}

// stopBound is how long stop lets the bubble clock run for Run to return.
const stopBound = time.Minute

// sleepTo advances the bubble clock to elapsed since t0 and lets every
// goroutine settle.
func sleepTo(t0 time.Time, elapsed time.Duration) {
	time.Sleep(time.Until(t0.Add(elapsed)))
	synctest.Wait()
}

// row returns the raw row named name from s, failing the test if absent.
func row(t *testing.T, s *telemetry.Snapshot, name string) telemetry.Raw {
	t.Helper()
	for _, r := range s.Rows {
		if r.Register.Name == name {
			return r
		}
	}
	t.Fatalf("no row %q", name)
	return telemetry.Raw{}
}

// planCtl is a Controller whose Want is computed by f from now; set swaps f
// and signals Changed. It counts the calls to Want.
type planCtl struct {
	mu    sync.Mutex
	f     func(time.Time) Want
	ch    chan struct{}
	calls int
}

// newPlanCtl returns a planCtl computing Want with f.
func newPlanCtl(f func(time.Time) Want) *planCtl {
	return &planCtl{f: f, ch: make(chan struct{}, 1)}
}

// Want returns f(now).
func (c *planCtl) Want(now time.Time) Want {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.f(now)
}

// Changed returns the 1-buffered change channel.
func (c *planCtl) Changed() <-chan struct{} { return c.ch }

// set swaps f and signals Changed without blocking.
func (c *planCtl) set(f func(time.Time) Want) {
	c.setQuiet(f)
	select {
	case c.ch <- struct{}{}:
	default:
	}
}

// setQuiet swaps f without signalling, to model a wall-clock step.
func (c *planCtl) setQuiet(f func(time.Time) Want) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.f = f
}

// wantCalls returns how many times Want has been called.
func (c *planCtl) wantCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// noPlan is a Want function that never holds.
func noPlan(time.Time) Want { return Want{} }

// window returns a Want function holding target for [from, until) as
// window id.
func window(id uint64, target int16, from, until time.Time) func(time.Time) Want {
	return func(now time.Time) Want {
		switch {
		case now.Before(from):
			return Want{Next: from}
		case now.Before(until):
			return Want{Hold: true, TargetW: target, Window: id, Until: until, Next: until}
		}
		return Want{}
	}
}

// windows combines Want functions: the first that holds wins; otherwise the
// earliest non-zero Next.
func windows(fs ...func(time.Time) Want) func(time.Time) Want {
	return func(now time.Time) Want {
		var out Want
		for _, f := range fs {
			w := f(now)
			if w.Hold {
				return w
			}
			if !w.Next.IsZero() && (out.Next.IsZero() || w.Next.Before(out.Next)) {
				out.Next = w.Next
			}
		}
		return out
	}
}

// isControlRead reports whether o is a read of the control span 45649x2.
func isControlRead(o opRec) bool {
	return o.kind == "read" && o.addr == stream.AddrControlPoint && o.count == 2
}

// byConn returns ops grouped by connection, in order, tier reads included.
func byConn(ops []opRec) map[int][]opRec {
	out := make(map[int][]opRec)
	for _, o := range ops {
		out[o.conn] = append(out[o.conn], o)
	}
	return out
}

// assertControlInvariants checks the write rules per connection over every
// request on it, tier reads included, so nothing can come between a write
// and its reads: every write is to a ControlWritable address; every write to
// 45649 or 45650 is immediately preceded by a read of 45649x2 and
// immediately followed by one, unless it was the connection's last request;
// every heartbeat is immediately preceded by a read of 45649x2 that returned
// point 1 and the target wantTarget gives at the heartbeat's time, which
// must be a wanted hold.
func assertControlInvariants(t *testing.T, ops []opRec, wantTarget func(at time.Time) (int16, bool)) {
	t.Helper()
	for conn, cops := range byConn(ops) {
		for i, o := range cops {
			if o.kind != "write" {
				continue
			}
			if !stream.ControlWritable(o.addr) {
				t.Errorf("conn %d: write to %d, not ControlWritable", conn, o.addr)
			}
			if i == 0 || !isControlRead(cops[i-1]) {
				t.Errorf("conn %d: write %d=%d at %v not preceded by a control read", conn, o.addr, o.value, o.at)
				continue
			}
			prev := cops[i-1]
			switch o.addr {
			case stream.AddrControlPoint, stream.AddrBatteryTargetPower:
				if i+1 < len(cops) && !isControlRead(cops[i+1]) {
					t.Errorf("conn %d: write %d=%d at %v not followed by a verify read", conn, o.addr, o.value, o.at)
				}
			case stream.AddrHeartbeat:
				target, hold := wantTarget(o.at)
				if !hold {
					t.Errorf("conn %d: heartbeat at %v with no hold wanted", conn, o.at)
				}
				if len(prev.words) != 2 || prev.words[0] != 1 || int16(prev.words[1]) != target {
					t.Errorf("conn %d: heartbeat at %v after a read of %v, want [1 %d]", conn, o.at, prev.words, target)
				}
			}
		}
	}
}

// wantOf adapts a Want function to assertControlInvariants.
func wantOf(f func(time.Time) Want) func(time.Time) (int16, bool) {
	return func(at time.Time) (int16, bool) {
		w := f(at)
		return w.TargetW, w.Hold
	}
}
