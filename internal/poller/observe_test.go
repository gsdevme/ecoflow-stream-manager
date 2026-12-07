package poller

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// lines returns the logged lines whose message is msg.
func (s *syncBuffer) lines(msg string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for l := range strings.Lines(s.b.String()) {
		if strings.Contains(l, fmt.Sprintf("msg=%q", msg)) || strings.Contains(l, "msg="+msg+" ") {
			out = append(out, strings.TrimSuffix(l, "\n"))
		}
	}
	return out
}

// logged returns test options for d logging at Debug into a new buffer.
func logged(d *fakeDevice) (Options, *syncBuffer) {
	buf := &syncBuffer{}
	opts := testOptions(d)
	opts.Log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return opts, buf
}

// hasAll reports whether line contains every one of parts.
func hasAll(line string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(line, p) {
			return false
		}
	}
	return true
}

// setValue encodes v into d's words at the register named name.
func setValue(t *testing.T, d *fakeDevice, name string, v stream.Value) {
	t.Helper()
	r, ok := stream.ByName(name)
	if !ok {
		t.Fatalf("no register %q", name)
	}
	v.Type = r.Type
	words, err := stream.Encode(r, v)
	if err != nil {
		t.Fatalf("encode %s: %v", name, err)
	}
	d.set(func(d *fakeDevice) {
		for i, w := range words {
			d.words[stream.WireAddress(r)+uint16(i)] = w
		}
	})
}

// zeroMinutes fails the test unless every minute bucket of s is zero.
func zeroMinutes(t *testing.T, s *telemetry.Snapshot) {
	t.Helper()
	for i, m := range s.Minutes {
		if m != (telemetry.MinuteBucket{}) {
			t.Errorf("Minutes[%d] = %+v, want zero", i, m)
		}
	}
}

func TestSlowReadBucketedByStartMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 299*time.Second)
		d.set(func(d *fakeDevice) { d.script[40015] = []outcome{{delay: 1500 * time.Millisecond}} })
		sleepTo(t0, 310*time.Second)
		stop()

		s := p.Snapshot()
		if s.Link.SlowReads != 1 || s.Minutes[5].Slow != 1 {
			t.Errorf("SlowReads %d Minutes[5].Slow %d, want 1 and 1", s.Link.SlowReads, s.Minutes[5].Slow)
		}
		if got := s.Link.Slowest; got.Span.String() != "40015x9" || got.Duration < 1500*time.Millisecond {
			t.Errorf("Slowest = %+v, want 40015x9 taking ≥ 1.5s", got)
		}
		lines := buf.lines("slow read")
		if len(lines) != 1 || !hasAll(lines[0], "level=WARN", "block=40015x9", "minute=5") {
			t.Errorf("slow read lines = %q, want one with minute=5", lines)
		}
	})
}

func TestSlowestCountsReadsUnderThreshold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 9*time.Second)
		d.set(func(d *fakeDevice) { d.script[40015] = []outcome{{delay: 270 * time.Millisecond}} })
		sleepTo(t0, time.Hour)
		stop()

		s := p.Snapshot()
		if got := s.Link.Slowest; got.Span.String() != "40015x9" || got.Duration != 300*time.Millisecond || !got.At.Equal(t0.Add(10*time.Second)) {
			t.Errorf("Slowest = %+v, want 40015x9 taking 300ms at 10s", got)
		}
		if s.Link.SlowReads != 0 {
			t.Errorf("SlowReads = %d, want 0", s.Link.SlowReads)
		}
		zeroMinutes(t, s)
		if l := buf.lines("slow read"); len(l) != 0 {
			t.Errorf("slow read lines = %q, want none", l)
		}
		l := buf.lines("hourly summary")
		if len(l) != 1 || !hasAll(l[0], "slow_reads=0", "slowest=300ms") {
			t.Errorf("hourly summary lines = %q, want one with slow_reads=0 slowest=300ms", l)
		}
	})
}

func TestTimeoutBucketedByStartMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 304*time.Second)
		d.set(func(d *fakeDevice) { d.script[40518] = []outcome{{stall: 5 * time.Second}} })
		sleepTo(t0, 315*time.Second)
		stop()

		if r := d.readsOf(40518); len(r) < 62 || r[61].begin.Sub(t0) < 305*time.Second || r[61].begin.Sub(t0) >= 306*time.Second {
			t.Fatalf("40518 read 62 not started in [305 s, 306 s)")
		}
		s := p.Snapshot()
		if s.Link.Timeouts != 1 || s.Link.TransportErrors != 0 || s.Minutes[5].Failures != 1 {
			t.Errorf("Timeouts %d TransportErrors %d Minutes[5].Failures %d, want 1, 0, 1",
				s.Link.Timeouts, s.Link.TransportErrors, s.Minutes[5].Failures)
		}
		if !strings.Contains(s.Link.LastError, "i/o timeout") || s.Link.LastErrorAt.IsZero() {
			t.Errorf("LastError %q at %v, want an i/o timeout", s.Link.LastError, s.Link.LastErrorAt)
		}
		lines := buf.lines("connection lost")
		if len(lines) != 1 || !hasAll(lines[0], "level=WARN", "kind=timeout", "block=40518x10", "tier=fast", "minute=5", "duration=5s") {
			t.Errorf("connection lost lines = %q", lines)
		}
	})
}

func TestTransportErrorCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 304*time.Second)
		d.set(func(d *fakeDevice) { d.script[40518] = []outcome{{eof: true}} })
		sleepTo(t0, 310*time.Second)
		stop()

		s := p.Snapshot()
		if s.Link.TransportErrors != 1 || s.Link.Timeouts != 0 || s.Minutes[5].Failures != 1 {
			t.Errorf("TransportErrors %d Timeouts %d Minutes[5].Failures %d, want 1, 0, 1",
				s.Link.TransportErrors, s.Link.Timeouts, s.Minutes[5].Failures)
		}
		if s.Link.LastError != "EOF" {
			t.Errorf("LastError = %q, want EOF", s.Link.LastError)
		}
		lines := buf.lines("connection lost")
		if len(lines) != 1 || !hasAll(lines[0], "kind=transport", "block=40518x10", "tier=fast") {
			t.Errorf("connection lost lines = %q", lines)
		}
		if n := len(buf.lines("connected")); n != 2 {
			t.Errorf("%d connected lines, want 2", n)
		}
	})
}

func TestExceptionsAndDialFailuresNotBucketed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.refuse = 2
		d.script[44097] = []outcome{{}, {exc: 2}, {exc: 2}}
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 190*time.Second)
		stop()

		s := p.Snapshot()
		if s.Link.Exceptions != 2 || s.Link.DialFailures != 2 {
			t.Errorf("Exceptions %d DialFailures %d, want 2 and 2", s.Link.Exceptions, s.Link.DialFailures)
		}
		zeroMinutes(t, s)
		exc := buf.lines("block exception")
		if len(exc) != 1 || !hasAll(exc[0], "level=WARN", "block=44097x6", "tier=slow", "code=2") {
			t.Errorf("block exception lines = %q, want one", exc)
		}
		rec := buf.lines("block recovered")
		if len(rec) != 1 || !hasAll(rec[0], "level=INFO", "block=44097x6", "tier=slow") {
			t.Errorf("block recovered lines = %q, want one", rec)
		}
		if !strings.Contains(s.Link.LastError, "refused") {
			t.Errorf("LastError = %q, want the dial failure", s.Link.LastError)
		}
	})
}

func TestCancelCountsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.stallAll = 5 * time.Second
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Second)
		stop()

		s := p.Snapshot()
		if s.Link.Timeouts != 0 || s.Link.TransportErrors != 0 || s.Link.LastError != "" {
			t.Errorf("Timeouts %d TransportErrors %d LastError %q, want nothing", s.Link.Timeouts, s.Link.TransportErrors, s.Link.LastError)
		}
		zeroMinutes(t, s)
		if l := buf.lines("connection lost"); len(l) != 0 {
			t.Errorf("connection lost lines = %q, want none", l)
		}
	})
}

func TestDialFailedReminder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.refuse = 1000
		opts, buf := logged(d)
		t0 := time.Now()
		_, stop := start(t, d, opts)
		sleepTo(t0, 620*time.Second)

		var warnAt []time.Duration
		lines := buf.lines("dial failed")
		dials := d.allDials()
		if len(lines) != len(dials) {
			t.Fatalf("%d dial failed lines for %d dials", len(lines), len(dials))
		}
		for i, l := range lines {
			switch {
			case strings.Contains(l, "level=WARN"):
				warnAt = append(warnAt, dials[i].at.Sub(t0))
			case !strings.Contains(l, "level=DEBUG"):
				t.Errorf("dial failed line %q neither WARN nor DEBUG", l)
			}
			if !hasAll(l, fmt.Sprintf("attempts=%d", i+1), "err=") {
				t.Errorf("line %d = %q, want attempts=%d and err", i, l, i+1)
			}
		}
		if want := []time.Duration{0, 301 * time.Second, 601 * time.Second}; !slices.Equal(warnAt, want) {
			t.Errorf("WARN dial failed at %v, want %v", warnAt, want)
		}

		d.set(func(d *fakeDevice) { d.refuse = 0 })
		sleepTo(t0, 640*time.Second)
		stop()
		n := len(d.allDials())
		conn := buf.lines("connected")
		if len(conn) != 1 || !hasAll(conn[0], "level=INFO", "connection=1", fmt.Sprintf("attempts=%d", n), "outage=10m31s") {
			t.Errorf("connected lines = %q, want one with attempts=%d outage=10m31s", conn, n)
		}
	})
}

func TestHourlySummary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)

		sleepTo(t0, time.Hour-time.Millisecond)
		if l := buf.lines("hourly summary"); len(l) != 0 {
			t.Fatalf("hourly summary before an hour: %q", l)
		}
		sleepTo(t0, time.Hour)
		first := p.Snapshot().Link.Reads
		l := buf.lines("hourly summary")
		if len(l) != 1 || !hasAll(l[0], "level=INFO", fmt.Sprintf("reads=%d ", first), "reconnects=0", "timeouts=0", "transport_errors=0", "slow_reads=0", "slowest=30ms", "exceptions=0", "overruns=0") {
			t.Fatalf("hourly summary lines at 1 h = %q, want one with reads=%d", l, first)
		}

		sleepTo(t0, 2*time.Hour)
		second := p.Snapshot().Link.Reads
		stop()
		l = buf.lines("hourly summary")
		if len(l) != 2 || !strings.Contains(l[1], fmt.Sprintf("reads=%d ", second-first)) {
			t.Errorf("hourly summary lines at 2 h = %q, want a second with reads=%d", l, second-first)
		}
	})
}

func TestFirstOverrunLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		for _, s := range slowStarts {
			d.script[s] = []outcome{{delay: 4 * time.Second}, {delay: 4 * time.Second}}
		}
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 190*time.Second)
		stop()

		if n := p.Snapshot().Tier(stream.TierSlow).Overruns; n != 2 {
			t.Errorf("slow Overruns = %d, want 2", n)
		}
		l := buf.lines("tier overrun")
		if len(l) != 1 || !hasAll(l[0], "level=WARN", "tier=slow") {
			t.Errorf("tier overrun lines = %q, want one for slow", l)
		}
	})
}

func TestOdditiesWired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		setValue(t, d, "system_soc", stream.Value{Int: 150})
		setValue(t, d, "grid_status", stream.Value{Int: 2})
		bp, _ := stream.ByName("battery_power")
		d.words[stream.WireAddress(bp)] = 0x7FC0
		d.words[stream.WireAddress(bp)+1] = 0x0000
		opts, buf := logged(d)
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 11*time.Second)
		stop()

		s := p.Snapshot()
		want := map[string]telemetry.OddityKind{
			"system_soc":    telemetry.OddSOCRange,
			"grid_status":   telemetry.OddGridStatus,
			"battery_power": telemetry.OddNotFinite,
		}
		for reg, kind := range want {
			if !slices.ContainsFunc(s.Oddities, func(o telemetry.Oddity) bool { return o.Register == reg && o.Kind == kind }) {
				t.Errorf("Oddities %+v lack %s %s", s.Oddities, reg, kind)
			}
		}
		if s.Reading.Grid.OnGrid != nil || s.Reading.Battery.PowerW != nil {
			t.Errorf("OnGrid %v PowerW %v, want nil", s.Reading.Grid.OnGrid, s.Reading.Battery.PowerW)
		}
		l := buf.lines("odd value")
		if len(l) != len(want) {
			t.Fatalf("odd value lines = %q, want %d", l, len(want))
		}
		for reg, kind := range want {
			if !slices.ContainsFunc(l, func(line string) bool {
				return hasAll(line, "level=WARN", "register="+reg, "kind="+string(kind))
			}) {
				t.Errorf("no odd value line for %s %s in %q", reg, kind, l)
			}
		}
	})
}

func TestEnergyDecreaseAcrossReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		setValue(t, d, "energy_grid_import", stream.Value{Float: 10.0})
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 4*time.Second)
		setValue(t, d, "energy_grid_import", stream.Value{Float: 9.0})
		d.set(func(d *fakeDevice) { d.script[40015] = []outcome{{eof: true}} })
		sleepTo(t0, 15*time.Second)
		stop()

		s := p.Snapshot()
		if s.Link.Connections != 2 {
			t.Fatalf("Connections = %d, want 2", s.Link.Connections)
		}
		if !slices.ContainsFunc(s.Oddities, func(o telemetry.Oddity) bool {
			return o.Register == "energy_grid_import" && o.Kind == telemetry.OddEnergyDecrease
		}) {
			t.Errorf("Oddities %+v lack energy_grid_import energy_decreased", s.Oddities)
		}
	})
}
