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
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// outcome scripts one read of a block start. Zero outcome = success after the
// default latency.
type outcome struct {
	delay time.Duration // extra latency before answering (still a success)
	exc   uint8         // non-zero: answer with this Modbus exception
	stall time.Duration // sleep this long, then fail wrapping os.ErrDeadlineExceeded
	eof   bool          // fail with io.EOF
}

// readRec is one read the fake answered: its block start, when it began and
// ended, and the number of the connection (from 1) it arrived on.
type readRec struct {
	start      uint16
	begin, end time.Time
	conn       int
}

// dialRec is one dial: when it happened, how many connections were open at
// that moment, and whether it was refused.
type dialRec struct {
	at      time.Time
	open    int
	refused bool
}

// fakeDevice is an in-bubble device behind [fakeDevice.dial]: it answers
// reads from words after latency, follows per-start scripts, refuses dials
// on request, fails every read after the first perConn of a connection with
// io.EOF when perConn is positive, and records every dial and read. Every
// field is guarded by mu.
type fakeDevice struct {
	t        *testing.T
	mu       sync.Mutex
	words    map[uint16]uint16
	latency  time.Duration
	script   map[uint16][]outcome
	stallAll time.Duration
	perConn  int
	refuse   int
	dials    []dialRec
	reads    []readRec
	open     int
	maxOpen  int
	conns    int
}

// newFake returns a fake answering mockdevice.Synthetic() words after 30 ms.
func newFake(t *testing.T) *fakeDevice {
	return &fakeDevice{
		t:       t,
		words:   mockdevice.Synthetic(),
		latency: 30 * time.Millisecond,
		script:  make(map[uint16][]outcome),
	}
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
	latency := d.latency
	d.mu.Unlock()

	words, err := c.answer(ctx, o, latency, addr, count)

	d.mu.Lock()
	d.reads = append(d.reads, readRec{start: addr, begin: begin, end: time.Now(), conn: c.id})
	d.mu.Unlock()
	return words, err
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
// it in a goroutine. stop cancels it, waits for the bubble to settle,
// asserts Run returned and gives the time it returned.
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
		default:
			t.Fatal("Run did not return after cancel")
		}
		return returned
	}
}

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
