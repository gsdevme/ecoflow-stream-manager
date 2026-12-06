package stream

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// maxReadWords is the most holding registers one function-03 request may ask
// for.
const maxReadWords = 125

// Reader reads holding registers with Modbus function 03. *modbus.Client
// satisfies it; tests use fakes.
type Reader interface {
	// ReadHolding reads count registers starting at wire address addr.
	ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
}

// Span is a range of holding registers that one exploratory read covers.
type Span struct {
	// Label names the read in the fixture.
	Label string
	// Start is the first wire address.
	Start uint16
	// Count is the number of registers.
	Count uint16
}

// Blocks returns the maximal contiguous runs of readable registers, in
// address order, each labelled "block" and at most 125 registers long. A
// write-only register ends a run and is never part of one, so no block covers
// the heartbeat.
func Blocks() []Span {
	var spans []Span
	for r := range All() {
		if r.Access == WriteOnly {
			continue
		}
		start := WireAddress(r)
		if n := len(spans); n > 0 {
			last := &spans[n-1]
			if int(last.Start)+int(last.Count) == int(start) && int(last.Count)+int(r.Words) <= maxReadWords {
				last.Count += r.Words
				continue
			}
		}
		spans = append(spans, Span{Label: "block", Start: start, Count: r.Words})
	}
	return spans
}

// GapReads returns the reads that bridge undocumented gaps between
// registers, to learn whether a gap fails a block read.
func GapReads() []Span {
	return []Span{
		{Label: "identity", Start: 40002, Count: 22},
		{Label: "time_to_soc", Start: 40514, Count: 14},
		{Label: "faults_to_packs", Start: 42049, Count: 36},
	}
}

// SunSpecReads returns the single-register reads of the SunSpec marker
// addresses.
func SunSpecReads() []Span {
	return []Span{
		{Label: "sunspec", Start: 40000, Count: 1},
		{Label: "sunspec", Start: 40001, Count: 1},
		{Label: "sunspec", Start: 50000, Count: 1},
	}
}

// CaptureOptions configures [Capture].
type CaptureOptions struct {
	// UnitID is the Modbus unit identifier, recorded in the fixture.
	UnitID uint8
	// Pace is the pause before every read but the first.
	Pace time.Duration
	// Synthetic marks the fixture as made from the mock device.
	Synthetic bool
	// Now gives the capture time; nil means [time.Now].
	Now func() time.Time
	// Redial returns a fresh reader after a transport error. It is called at
	// most once per capture, and must close the broken reader itself. Nil
	// disables reconnecting.
	Redial func(ctx context.Context) (Reader, error)
	// ProbeConnection, when set, opens a second connection while the first is
	// open, reads system_soc and closes it, returning the outcome. Nil skips
	// the connection probe.
	ProbeConnection func(ctx context.Context) error
}

// Capture reads the register map through r and returns what every read
// returned. It only ever reads, in this order: the four topology registers;
// every register that is not write-only, at exactly its width; each of
// [Blocks]; each of [GapReads]; each of [SunSpecReads]; and the connection
// probe if one is set. It waits opts.Pace before every read but the first.
//
// A Modbus exception — an error exposing ExceptionCode() uint8 — is recorded
// and the capture continues on the same reader. Any other error is recorded
// as text; the first one makes Capture call opts.Redial once and carry on
// with the next read on the new reader, and later ones are recorded without
// reconnecting. Error text is recorded as the reader gives it.
//
// Capture fails only when ctx ends, returning ctx.Err() and no fixture. The
// returned fixture is not redacted; [WriteFile] redacts it.
func Capture(ctx context.Context, r Reader, opts CaptureOptions) (*Fixture, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	c := &capturer{r: r, opts: opts}
	f := &Fixture{
		Synthetic:   opts.Synthetic,
		CapturedAt:  now(),
		CatalogDate: CatalogDate,
		UnitID:      opts.UnitID,
		PaceMS:      opts.Pace.Milliseconds(),
		Connections: []Probe{},
	}
	steps := []func(context.Context, *Fixture) error{
		c.topology, c.registers, c.probes, c.connection,
	}
	for _, step := range steps {
		if err := step(ctx, f); err != nil {
			return nil, err
		}
	}
	f.Facts = factsFrom(f.Registers)
	return f, nil
}

// Successes returns how many register reads returned words.
func (f *Fixture) Successes() int {
	n := 0
	for _, r := range f.Registers {
		if len(r.Words) > 0 && r.Exception == 0 && r.Error == "" {
			n++
		}
	}
	return n
}

// outcome is the result of one read.
type outcome struct {
	words     []uint16
	exception uint8
	err       string
	duration  time.Duration
}

// ok reports whether the read succeeded.
func (o outcome) ok() bool { return o.exception == 0 && o.err == "" }

// failure describes a failed read, or "" for a successful one.
func (o outcome) failure() string {
	if o.exception != 0 {
		return fmt.Sprintf("exception %d", o.exception)
	}
	return o.err
}

// probe returns o as a fixture probe of span s, keeping words only when
// keepWords is set.
func (o outcome) probe(s Span, keepWords bool) Probe {
	p := Probe{
		Label:      s.Label,
		Start:      s.Start,
		Count:      s.Count,
		OK:         o.ok(),
		Exception:  o.exception,
		Error:      o.err,
		DurationMS: o.duration.Milliseconds(),
	}
	if keepWords && p.OK {
		p.Words = formatWords(o.words)
	}
	return p
}

// capturer holds the state of one capture: the current reader, how many
// reads have started, and whether the one reconnect has been used.
type capturer struct {
	r         Reader
	opts      CaptureOptions
	reads     int
	redialled bool
}

// topology reads the four installation registers into f.Topology, recording
// the first failure.
func (c *capturer) topology(ctx context.Context, f *Fixture) error {
	fields := []struct {
		name string
		addr uint16
		dst  **uint16
	}{
		{"system_device_count", AddrSystemDeviceCount, &f.Topology.SystemDeviceCount},
		{"master_flag", AddrMasterFlag, &f.Topology.MasterFlag},
		{"online_device_count", AddrOnlineDeviceCount, &f.Topology.OnlineDeviceCount},
		{"online_pack_count", AddrOnlinePackCount, &f.Topology.OnlinePackCount},
	}
	for _, fd := range fields {
		o, err := c.read(ctx, fd.addr, 1)
		if err != nil {
			return err
		}
		failure := o.failure()
		if failure == "" && len(o.words) != 1 {
			failure = fmt.Sprintf("got %d words, want 1", len(o.words))
		}
		if failure != "" {
			if f.Topology.Error == "" {
				f.Topology.Error = fd.name + ": " + failure
			}
			continue
		}
		w := o.words[0]
		*fd.dst = &w
	}
	return nil
}

// registers reads every readable register at exactly its width.
func (c *capturer) registers(ctx context.Context, f *Fixture) error {
	for reg := range All() {
		if reg.Access == WriteOnly {
			continue
		}
		o, err := c.read(ctx, WireAddress(reg), reg.Words)
		if err != nil {
			return err
		}
		rd := Read{
			Name:       reg.Name,
			Address:    reg.Address,
			Exception:  o.exception,
			Error:      o.err,
			DurationMS: o.duration.Milliseconds(),
		}
		if o.ok() {
			rd.Words = formatWords(o.words)
		}
		f.Registers = append(f.Registers, rd)
	}
	return nil
}

// probes reads the blocks, the gap reads and the SunSpec markers. Only the
// SunSpec probes keep their words.
func (c *capturer) probes(ctx context.Context, f *Fixture) error {
	passes := []struct {
		spans     []Span
		dst       *[]Probe
		keepWords bool
	}{
		{Blocks(), &f.Blocks, false},
		{GapReads(), &f.Gaps, false},
		{SunSpecReads(), &f.SunSpec, true},
	}
	for _, pass := range passes {
		*pass.dst = make([]Probe, 0, len(pass.spans))
		for _, s := range pass.spans {
			o, err := c.read(ctx, s.Start, s.Count)
			if err != nil {
				return err
			}
			*pass.dst = append(*pass.dst, o.probe(s, pass.keepWords))
		}
	}
	return nil
}

// connection runs the second-connection probe if one is set.
func (c *capturer) connection(ctx context.Context, f *Fixture) error {
	if c.opts.ProbeConnection == nil {
		return nil
	}
	o, err := c.do(ctx, func(ctx context.Context) ([]uint16, error) {
		return nil, c.opts.ProbeConnection(ctx)
	})
	if err != nil {
		return err
	}
	s := Span{Label: "second_connection", Start: AddrSystemSOC, Count: 1}
	f.Connections = append(f.Connections, o.probe(s, false))
	return nil
}

// read reads count registers at addr on the current reader. After the first
// transport error it calls Redial once and, on success, switches to the new
// reader for every later read. It returns an error only when ctx has ended.
func (c *capturer) read(ctx context.Context, addr, count uint16) (outcome, error) {
	o, err := c.do(ctx, func(ctx context.Context) ([]uint16, error) {
		return c.r.ReadHolding(ctx, addr, count)
	})
	if err != nil || o.err == "" || c.redialled || c.opts.Redial == nil {
		return o, err
	}
	c.redialled = true
	r, rerr := c.opts.Redial(ctx)
	if err := ctx.Err(); err != nil {
		return outcome{}, err
	}
	if rerr == nil && r != nil {
		c.r = r
	}
	return o, nil
}

// do paces, runs one read and classifies its error. Whether the context has
// ended is decided from ctx alone: a broken client may wrap an earlier
// cancellation in every later error.
func (c *capturer) do(ctx context.Context, fn func(context.Context) ([]uint16, error)) (outcome, error) {
	if err := c.pace(ctx); err != nil {
		return outcome{}, err
	}
	start := time.Now()
	words, err := fn(ctx)
	o := outcome{duration: time.Since(start)}
	if cerr := ctx.Err(); cerr != nil {
		return outcome{}, cerr
	}
	var exc interface{ ExceptionCode() uint8 }
	switch {
	case err == nil:
		o.words = words
	case errors.As(err, &exc) && exc.ExceptionCode() != 0:
		o.exception = exc.ExceptionCode()
	default:
		o.err = err.Error()
	}
	return o, nil
}

// pace waits opts.Pace before every read but the first, returning early with
// ctx.Err() if ctx ends.
func (c *capturer) pace(ctx context.Context) error {
	defer func() { c.reads++ }()
	if c.reads == 0 || c.opts.Pace <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(c.opts.Pace)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// factsFrom decodes the firmware version and phase type from the register
// reads that succeeded.
func factsFrom(reads []Read) Facts {
	var facts Facts
	for _, rd := range reads {
		if rd.Name != "firmware_version" && rd.Name != "phase_type" {
			continue
		}
		v, ok := decodedValue(rd)
		if !ok {
			continue
		}
		switch rd.Name {
		case "firmware_version":
			facts.FirmwareVersion = FirmwareVersion(uint32(v.Int))
		case "phase_type":
			pt := uint16(v.Int)
			facts.PhaseType = &pt
		}
	}
	return facts
}

// decodedValue decodes a successful read of a table register, reporting false
// when the read failed, holds no usable words, or names no register at its
// address.
func decodedValue(rd Read) (Value, bool) {
	words, ok := rd.Raw()
	if !ok {
		return Value{}, false
	}
	reg, ok := ByName(rd.Name)
	if !ok || reg.Address != rd.Address {
		return Value{}, false
	}
	v, err := Decode(reg, words)
	if err != nil {
		return Value{}, false
	}
	return v, true
}
