package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// call is one ReadHolding request seen by a fakeReader.
type call struct{ addr, count uint16 }

// fakeException is a Modbus exception as the real client reports one.
type fakeException uint8

func (e fakeException) Error() string        { return fmt.Sprintf("modbus exception %d", uint8(e)) }
func (e fakeException) ExceptionCode() uint8 { return uint8(e) }

// fakeReader serves words from a map and records every call. A request that
// touches an address missing from the map answers exception 2, as the device
// does for an unassigned address.
type fakeReader struct {
	mu     sync.Mutex
	words  map[uint16]uint16
	failAt map[uint16]error
	fail   error
	after  func(n int)
	calls  []call
}

func (f *fakeReader) ReadHolding(_ context.Context, addr, count uint16) ([]uint16, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{addr, count})
	n := len(f.calls)
	f.mu.Unlock()
	if f.after != nil {
		defer f.after(n)
	}
	if f.fail != nil {
		return nil, f.fail
	}
	if err := f.failAt[addr]; err != nil {
		return nil, err
	}
	out := make([]uint16, count)
	for i := range count {
		w, ok := f.words[addr+i]
		if !ok {
			return nil, fakeException(2)
		}
		out[i] = w
	}
	return out, nil
}

func (f *fakeReader) recorded() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// syntheticWords returns the words of a one-pack installation like the mock
// device's: every readable register present, the named ones set.
func syntheticWords(t *testing.T) map[uint16]uint16 {
	t.Helper()
	m := make(map[uint16]uint16)
	for r := range All() {
		if r.Access == WriteOnly {
			continue
		}
		for i := range r.Words {
			m[WireAddress(r)+i] = 0
		}
	}
	set := func(name string, v Value) {
		r := mustRegister(t, name)
		v.Type = r.Type
		words, err := Encode(r, v)
		if err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
		for i, w := range words {
			m[WireAddress(r)+uint16(i)] = w
		}
	}
	set("phase_type", Value{Int: 2})
	set("firmware_version", Value{Int: 0x0101071C})
	set("manufacturer", Value{Text: "EcoFlow"})
	set("serial_number", Value{Text: "ES22SYNTH0000001"})
	set("system_device_count", Value{Int: 1})
	set("master_flag", Value{Int: 1})
	set("online_device_count", Value{Int: 1})
	set("online_pack_count", Value{Int: 1})
	set("grid_power", Value{Float: 312.5})
	set("system_soc", Value{Int: 57})
	return m
}

func readable() []Register {
	var regs []Register
	for r := range All() {
		if r.Access != WriteOnly {
			regs = append(regs, r)
		}
	}
	return regs
}

func fixedNow() time.Time { return time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC) }

func mustCapture(t *testing.T, r Reader, opts CaptureOptions) *Fixture {
	t.Helper()
	if opts.Now == nil {
		opts.Now = fixedNow
	}
	f, err := Capture(t.Context(), r, opts)
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if f == nil {
		t.Fatal("Capture returned a nil fixture")
	}
	return f
}

func covers(addr, count, target uint16) bool {
	return int(addr) <= int(target) && int(target) < int(addr)+int(count)
}

func TestBlocksAreContiguousAndSkipHeartbeat(t *testing.T) {
	spans := Blocks()
	if len(spans) == 0 {
		t.Fatal("no blocks")
	}
	coverage := make(map[uint16]int)
	total := 0
	for _, s := range spans {
		if s.Label != "block" {
			t.Errorf("span %+v: label %q, want block", s, s.Label)
		}
		if s.Count == 0 || s.Count > 125 {
			t.Errorf("span %+v: count out of 1..125", s)
		}
		if covers(s.Start, s.Count, AddrHeartbeat) {
			t.Errorf("span %+v covers the heartbeat", s)
		}
		for i := range s.Count {
			coverage[s.Start+i]++
		}
		total += int(s.Count)
	}
	want := 0
	for _, r := range readable() {
		want += int(r.Words)
		for i := range r.Words {
			if n := coverage[r.Address+i]; n != 1 {
				t.Errorf("%s word %d covered %d times, want 1", r.Name, i, n)
			}
		}
	}
	if total != want {
		t.Errorf("blocks cover %d words, readable registers span %d", total, want)
	}
	if !slices.Contains(spans, Span{Label: "block", Start: 40518, Count: 10}) {
		t.Errorf("no block {40518, 10} in %+v", spans)
	}
	if !slices.IsSortedFunc(spans, func(a, b Span) int { return int(a.Start) - int(b.Start) }) {
		t.Error("blocks not in address order")
	}
}

func TestCaptureNeverReadsHeartbeat(t *testing.T) {
	fr := &fakeReader{words: syntheticWords(t)}
	mustCapture(t, fr, CaptureOptions{UnitID: 1})
	calls := fr.recorded()
	if len(calls) == 0 {
		t.Fatal("no reads")
	}
	for _, c := range calls {
		if covers(c.addr, c.count, AddrHeartbeat) {
			t.Errorf("read %+v covers 40608", c)
		}
	}
}

func TestCaptureReadsTopologyFirst(t *testing.T) {
	fr := &fakeReader{words: syntheticWords(t)}
	f := mustCapture(t, fr, CaptureOptions{UnitID: 1})
	want := []call{{44097, 1}, {44098, 1}, {44099, 1}, {42081, 1}}
	if got := fr.recorded()[:4]; !slices.Equal(got, want) {
		t.Errorf("first calls = %v, want %v", got, want)
	}
	tp := f.Topology
	for name, p := range map[string]*uint16{
		"system_device_count": tp.SystemDeviceCount,
		"master_flag":         tp.MasterFlag,
		"online_device_count": tp.OnlineDeviceCount,
		"online_pack_count":   tp.OnlinePackCount,
	} {
		if p == nil || *p != 1 {
			t.Errorf("topology %s = %v, want 1", name, p)
		}
	}
	if tp.Error != "" {
		t.Errorf("topology error = %q", tp.Error)
	}
}

func TestCaptureTopologyFailureIsRecorded(t *testing.T) {
	words := syntheticWords(t)
	delete(words, AddrMasterFlag)
	f := mustCapture(t, &fakeReader{words: words}, CaptureOptions{})
	if f.Topology.MasterFlag != nil {
		t.Errorf("master flag = %d, want nil", *f.Topology.MasterFlag)
	}
	if f.Topology.SystemDeviceCount == nil || f.Topology.OnlinePackCount == nil {
		t.Error("other topology reads not recorded")
	}
	if f.Topology.Error == "" {
		t.Error("topology error not recorded")
	}
}

func TestCaptureRecordsEveryReadableRegister(t *testing.T) {
	f := mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{UnitID: 1, Pace: 0})
	regs := readable()
	if len(f.Registers) != 93 || len(regs) != 93 {
		t.Fatalf("got %d reads for %d readable registers, want 93", len(f.Registers), len(regs))
	}
	for i, rd := range f.Registers {
		r := regs[i]
		if rd.Name != r.Name || rd.Address != r.Address {
			t.Errorf("read %d = %s@%d, want %s@%d", i, rd.Name, rd.Address, r.Name, r.Address)
		}
		if len(rd.Words) != int(r.Words) || rd.Exception != 0 || rd.Error != "" {
			t.Errorf("%s: %+v, want %d words", r.Name, rd, r.Words)
		}
	}
	if got := f.Successes(); got != 93 {
		t.Errorf("Successes() = %d, want 93", got)
	}
	if f.UnitID != 1 || f.CatalogDate != CatalogDate || !f.CapturedAt.Equal(fixedNow()) || f.Redacted {
		t.Errorf("header = unit %d, catalog %q, at %v, redacted %v", f.UnitID, f.CatalogDate, f.CapturedAt, f.Redacted)
	}
}

func TestCaptureRecordsException(t *testing.T) {
	words := syntheticWords(t)
	delete(words, AddrPV1Power)
	redials := 0
	fr := &fakeReader{words: words}
	f := mustCapture(t, fr, CaptureOptions{Redial: func(context.Context) (Reader, error) {
		redials++
		return fr, nil
	}})
	rd := findRead(t, f, "pv1_power")
	if rd.Exception != 2 || len(rd.Words) != 0 || rd.Error != "" {
		t.Errorf("pv1_power = %+v, want exception 2 and no words", rd)
	}
	if next := findRead(t, f, "pv2_power"); len(next.Words) != 2 {
		t.Errorf("pv2_power after the exception = %+v, want words", next)
	}
	if redials != 0 {
		t.Errorf("redialled %d times after an exception, want 0", redials)
	}
	if got := f.Successes(); got != 92 {
		t.Errorf("Successes() = %d, want 92", got)
	}
}

func TestCaptureRedialsOnceOnTransportError(t *testing.T) {
	first := &fakeReader{words: syntheticWords(t), failAt: map[uint16]error{AddrGridPower: io.ErrUnexpectedEOF}}
	second := &fakeReader{words: syntheticWords(t), failAt: map[uint16]error{AddrCellVoltageMax: io.ErrUnexpectedEOF}}
	redials := 0
	f := mustCapture(t, first, CaptureOptions{Redial: func(context.Context) (Reader, error) {
		redials++
		return second, nil
	}})
	if redials != 1 {
		t.Fatalf("Redial called %d times, want 1", redials)
	}
	gp := findRead(t, f, "grid_power")
	if gp.Error != io.ErrUnexpectedEOF.Error() || len(gp.Words) != 0 {
		t.Errorf("grid_power = %+v, want error %q", gp, io.ErrUnexpectedEOF)
	}
	if last := first.recorded(); last[len(last)-1] != (call{AddrGridPower, 2}) {
		t.Errorf("first reader's last call = %v, want grid_power", last[len(last)-1])
	}
	if got := second.recorded()[0]; got != (call{AddrPVPower, 2}) {
		t.Errorf("second reader's first call = %v, want pv_power", got)
	}
	if pv := findRead(t, f, "pv_power"); len(pv.Words) != 2 {
		t.Errorf("pv_power = %+v, want words from the second reader", pv)
	}
	cv := findRead(t, f, "cell_voltage_max")
	if cv.Error == "" {
		t.Errorf("second transport error not recorded: %+v", cv)
	}
	if after := findRead(t, f, "cell_voltage_min"); len(after.Words) != 1 {
		t.Errorf("cell_voltage_min after the second error = %+v, want words", after)
	}
	if got := f.Successes(); got != 91 {
		t.Errorf("Successes() = %d, want 91", got)
	}
}

func TestCaptureRedialFailureKeepsGoing(t *testing.T) {
	fr := &fakeReader{words: syntheticWords(t), failAt: map[uint16]error{AddrGridPower: io.ErrUnexpectedEOF}}
	redials := 0
	f := mustCapture(t, fr, CaptureOptions{Redial: func(context.Context) (Reader, error) {
		redials++
		return nil, errors.New("dial: connection refused")
	}})
	if redials != 1 {
		t.Errorf("Redial called %d times, want 1", redials)
	}
	if got := f.Successes(); got != 92 {
		t.Errorf("Successes() = %d, want 92 on the original reader", got)
	}
}

func TestCaptureAllFail(t *testing.T) {
	fr := &fakeReader{fail: io.ErrUnexpectedEOF}
	redials := 0
	f := mustCapture(t, fr, CaptureOptions{Redial: func(context.Context) (Reader, error) {
		redials++
		return fr, nil
	}})
	if got := f.Successes(); got != 0 {
		t.Errorf("Successes() = %d, want 0", got)
	}
	if len(f.Registers) != 93 {
		t.Errorf("got %d reads, want 93", len(f.Registers))
	}
	for _, rd := range f.Registers {
		if rd.Error == "" {
			t.Errorf("%s has no error", rd.Name)
		}
	}
	if redials != 1 {
		t.Errorf("Redial called %d times, want 1", redials)
	}
	if f.Topology.Error == "" || f.Topology.SystemDeviceCount != nil {
		t.Errorf("topology = %+v, want an error and no values", f.Topology)
	}
	if f.Facts.FirmwareVersion != "" || f.Facts.PhaseType != nil {
		t.Errorf("facts = %+v, want empty", f.Facts)
	}
}

func TestCaptureProbes(t *testing.T) {
	words := syntheticWords(t)
	words[40000] = 0x5375
	f := mustCapture(t, &fakeReader{words: words}, CaptureOptions{})

	if len(f.Blocks) != len(Blocks()) {
		t.Fatalf("got %d block probes, want %d", len(f.Blocks), len(Blocks()))
	}
	for i, p := range f.Blocks {
		s := Blocks()[i]
		if p.Label != s.Label || p.Start != s.Start || p.Count != s.Count || !p.OK || p.Words != nil {
			t.Errorf("block probe %+v for span %+v: want OK without words", p, s)
		}
	}
	if len(f.Gaps) != 3 {
		t.Fatalf("got %d gap probes, want 3", len(f.Gaps))
	}
	for i, p := range f.Gaps {
		s := GapReads()[i]
		if p.Label != s.Label || p.Start != s.Start || p.Count != s.Count || p.Words != nil {
			t.Errorf("gap probe %+v for span %+v", p, s)
		}
		if p.OK || p.Exception != 2 {
			t.Errorf("gap probe %+v: want exception 2 across an unassigned address", p)
		}
	}
	if len(f.SunSpec) != 3 {
		t.Fatalf("got %d SunSpec probes, want 3", len(f.SunSpec))
	}
	if p := f.SunSpec[0]; !p.OK || p.Start != 40000 || !slices.Equal(p.Words, []string{"0x5375"}) {
		t.Errorf("SunSpec 40000 = %+v, want OK with 0x5375", p)
	}
	for _, p := range f.SunSpec[1:] {
		if p.OK || p.Exception != 2 || p.Words != nil {
			t.Errorf("SunSpec probe %+v: want exception 2", p)
		}
	}
}

func TestSpanLists(t *testing.T) {
	wantGaps := []Span{{"identity", 40002, 22}, {"time_to_soc", 40514, 14}, {"faults_to_packs", 42049, 36}}
	if got := GapReads(); !slices.Equal(got, wantGaps) {
		t.Errorf("GapReads() = %v, want %v", got, wantGaps)
	}
	wantSunSpec := []Span{{"sunspec", 40000, 1}, {"sunspec", 40001, 1}, {"sunspec", 50000, 1}}
	if got := SunSpecReads(); !slices.Equal(got, wantSunSpec) {
		t.Errorf("SunSpecReads() = %v, want %v", got, wantSunSpec)
	}
	for _, s := range slices.Concat(GapReads(), SunSpecReads()) {
		if covers(s.Start, s.Count, AddrHeartbeat) {
			t.Errorf("span %+v covers the heartbeat", s)
		}
	}
}

func TestCaptureConnectionProbeOptIn(t *testing.T) {
	f := mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{})
	if len(f.Connections) != 0 {
		t.Errorf("connections = %+v without a probe, want none", f.Connections)
	}

	probes := 0
	f = mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{ProbeConnection: func(context.Context) error {
		probes++
		return nil
	}})
	if probes != 1 || len(f.Connections) != 1 || !f.Connections[0].OK {
		t.Fatalf("probes = %d, connections = %+v, want one OK probe", probes, f.Connections)
	}
	if p := f.Connections[0]; p.Start != AddrSystemSOC || p.Count != 1 {
		t.Errorf("connection probe at %d x%d, want system_soc %d x1", p.Start, p.Count, AddrSystemSOC)
	}

	f = mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{ProbeConnection: func(context.Context) error {
		return errors.New("connection refused")
	}})
	if len(f.Connections) != 1 || f.Connections[0].OK || f.Connections[0].Error != "connection refused" {
		t.Errorf("connections = %+v, want one refused probe", f.Connections)
	}
}

func TestCapturePaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fr := &fakeReader{words: syntheticWords(t)}
		start := time.Now()
		f, err := Capture(t.Context(), fr, CaptureOptions{Pace: 100 * time.Millisecond})
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		reads := len(fr.recorded())
		if got, want := time.Since(start), 100*time.Millisecond*time.Duration(reads-1); got != want {
			t.Errorf("elapsed %v over %d reads, want %v", got, reads, want)
		}
		if f.PaceMS != 100 {
			t.Errorf("PaceMS = %d, want 100", f.PaceMS)
		}
	})
}

func TestCaptureStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fr := &fakeReader{words: syntheticWords(t), after: func(n int) {
		if n == 10 {
			cancel()
		}
	}}
	f, err := Capture(ctx, fr, CaptureOptions{Pace: time.Millisecond})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if f != nil {
		t.Errorf("fixture = %+v, want nil", f)
	}
	if n := len(fr.recorded()); n != 10 {
		t.Errorf("%d reads, want 10", n)
	}
}

func TestCaptureStopsOnCancelDuringRedial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fr := &fakeReader{fail: context.Canceled}
	f, err := Capture(ctx, fr, CaptureOptions{Redial: func(context.Context) (Reader, error) {
		cancel()
		return nil, context.Canceled
	}})
	if !errors.Is(err, context.Canceled) || f != nil {
		t.Errorf("Capture = %v, %v; want nil, context.Canceled", f, err)
	}
	if n := len(fr.recorded()); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
}

func TestCaptureFacts(t *testing.T) {
	f := mustCapture(t, &fakeReader{words: syntheticWords(t)}, CaptureOptions{})
	if f.Facts.FirmwareVersion != "1.1.7.28" {
		t.Errorf("FirmwareVersion = %q, want 1.1.7.28", f.Facts.FirmwareVersion)
	}
	if f.Facts.PhaseType == nil || *f.Facts.PhaseType != 2 {
		t.Errorf("PhaseType = %v, want 2", f.Facts.PhaseType)
	}
}

func TestSuccessesCountsOnlyWords(t *testing.T) {
	f := &Fixture{Registers: []Read{
		wordsRead(t, "system_soc", 57),
		{Name: "pv1_power", Address: AddrPV1Power, Exception: 2},
		{Name: "grid_power", Address: AddrGridPower, Error: "unexpected EOF"},
		{Name: "system_group_id", Address: AddrSystemGroupID},
	}}
	if got := f.Successes(); got != 1 {
		t.Errorf("Successes() = %d, want 1", got)
	}
}
