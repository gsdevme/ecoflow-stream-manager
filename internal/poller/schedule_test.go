package poller

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

var (
	identityStarts = []uint16{40002, 40004}
	fastStarts     = []uint16{40015, 40518, 40594, 44865, 48453, 49217}
	slowStarts     = []uint16{
		40514, 40536, 40540, 40546, 40552, 42049, 42081, 42161, 42177, 42225,
		42241, 42257, 44097, 44609, 45121, 45633, 48209, 48705, 48961, 48977,
	}
)

// starts returns the block start of each read in reads.
func starts(reads []readRec) []uint16 {
	out := make([]uint16, len(reads))
	for i, r := range reads {
		out[i] = r.start
	}
	return out
}

// rowsIn returns the rows of s whose address lies in [start, start+count).
func rowsIn(s *telemetry.Snapshot, start, count uint16) []telemetry.Raw {
	var out []telemetry.Raw
	for _, r := range s.Rows {
		if a := r.Register.Address; a >= start && a < start+count {
			out = append(out, r)
		}
	}
	return out
}

// beginsAt returns how long after t0 each read began.
func beginsAt(t0 time.Time, reads []readRec) []time.Duration {
	out := make([]time.Duration, len(reads))
	for i, r := range reads {
		out[i] = r.begin.Sub(t0)
	}
	return out
}

func TestPostConnectOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 4900*time.Millisecond)

		want := slices.Concat(identityStarts, fastStarts, slowStarts)
		if got := starts(d.allReads()); !slices.Equal(got, want) {
			t.Errorf("read order = %v, want %v", got, want)
		}
		s := p.Snapshot()
		for _, ts := range s.Tiers {
			if ts.Passes != 1 || ts.Overruns != 0 {
				t.Errorf("tier %v: Passes %d Overruns %d, want 1 and 0", ts.Tier, ts.Passes, ts.Overruns)
			}
		}
		if !s.IdentityRead {
			t.Error("IdentityRead false")
		}
		if ok, why := s.Ready(time.Now()); !ok {
			t.Errorf("Ready = false, %q", why)
		}
		if soc := row(t, s, "system_soc"); soc.Value.Int != 57 || soc.ReadAt.IsZero() {
			t.Errorf("system_soc = %+v, want 57 and read", soc)
		}
		if sn := row(t, s, "serial_number").Value.Text; sn == "" || sn == "ES22SYNTH0000001" {
			t.Errorf("serial_number = %q, want masked", sn)
		}
		if s.Reading.Battery.SOC == nil || *s.Reading.Battery.SOC != 57 {
			t.Errorf("Reading.Battery.SOC = %v, want 57", s.Reading.Battery.SOC)
		}
		stop()
	})
}

func TestTierTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		t0 := time.Now()
		_, stop := start(t, d, testOptions(d))
		sleepTo(t0, 70*time.Second)
		stop()

		fast := beginsAt(t0, d.readsOf(40015))
		wantFast := []time.Duration{260 * time.Millisecond, 5 * time.Second, 10 * time.Second, 15 * time.Second}
		if len(fast) < len(wantFast) || !slices.Equal(fast[:len(wantFast)], wantFast) {
			t.Errorf("40015 begins = %v, want prefix %v", fast, wantFast)
		}
		slow := beginsAt(t0, d.readsOf(40514))
		if len(slow) != 2 || slow[0] != 1040*time.Millisecond || slow[1] < 60*time.Second || slow[1] >= 61*time.Second {
			t.Errorf("40514 begins = %v, want [1.04s, [60s, 61s)]", slow)
		}
		if n := len(d.readsOf(40002)); n != 1 {
			t.Errorf("40002 read %d times in 70 s, want 1", n)
		}
	})
}

func TestFastPreemptsSlowAtBlockBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts := testOptions(d)
		opts.FastInterval = 2 * time.Second
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 10*time.Second)
		stop()

		reads := d.allReads()
		i := slices.IndexFunc(reads, func(r readRec) bool { return r.begin.Sub(t0) >= 2*time.Second })
		if i < 0 {
			t.Fatal("no read at or after 2 s")
		}
		if reads[i].start != 40015 {
			t.Fatalf("first read at or after 2 s is %d, want 40015", reads[i].start)
		}
		if lag := reads[i].begin.Sub(t0) - 2*time.Second; lag > 130*time.Millisecond {
			t.Errorf("fast pass began %v after the tick, want ≤ 130ms", lag)
		}
		if got := starts(reads[i : i+len(fastStarts)]); !slices.Equal(got, fastStarts) {
			t.Errorf("reads after tick = %v, want %v", got, fastStarts)
		}
		before := starts(reads[:i])
		lastSlow := slices.Index(slowStarts, before[len(before)-1])
		if lastSlow < 0 {
			t.Fatalf("read before the tick %d is not slow", before[len(before)-1])
		}
		if next := reads[i+len(fastStarts)].start; next != slowStarts[lastSlow+1] {
			t.Errorf("slow resumed at %d, want %d", next, slowStarts[lastSlow+1])
		}
		slow := p.Snapshot().Tier(stream.TierSlow)
		if slow.Passes != 1 || slow.Partial != 0 {
			t.Errorf("slow Passes %d Partial %d, want 1 and 0", slow.Passes, slow.Partial)
		}
	})
}

func TestPacing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pace     time.Duration
		wantZero bool
	}{
		{"pace 100ms", 100 * time.Millisecond, false},
		{"pace 0", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newFake(t)
				opts := testOptions(d)
				opts.Pace = tc.pace
				t0 := time.Now()
				_, stop := start(t, d, opts)
				sleepTo(t0, 20*time.Second)
				stop()

				reads := d.allReads()
				if len(reads) < 2 {
					t.Fatalf("%d reads, want at least 2", len(reads))
				}
				for i := 1; i < len(reads); i++ {
					gap := reads[i].begin.Sub(reads[i-1].end)
					if gap < tc.pace {
						t.Errorf("gap before read %d (%d) = %v, want ≥ %v", i, reads[i].start, gap, tc.pace)
					}
					if tc.wantZero && i < 28 && gap != 0 {
						t.Errorf("post-connect gap before read %d = %v, want 0", i, gap)
					}
				}
			})
		})
	}
}

func TestSlowOverrun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		for _, s := range slowStarts {
			d.script[s] = []outcome{{delay: 4 * time.Second}}
		}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 60*time.Second)
		if n := p.Snapshot().Tier(stream.TierSlow).Passes; n != 0 {
			t.Errorf("slow Passes at 60 s = %d, want 0 (pass takes > 60 s)", n)
		}
		sleepTo(t0, 110*time.Second)
		slow := p.Snapshot().Tier(stream.TierSlow)
		if slow.Passes != 1 || slow.LastDuration <= 60*time.Second {
			t.Errorf("slow at 110 s: Passes %d LastDuration %v, want 1 and > 60 s", slow.Passes, slow.LastDuration)
		}
		sleepTo(t0, 125*time.Second)
		stop()

		s := p.Snapshot()
		if n := s.Tier(stream.TierSlow).Overruns; n != 1 {
			t.Errorf("slow Overruns = %d, want 1", n)
		}
		if n := s.Tier(stream.TierFast).Overruns; n != 0 {
			t.Errorf("fast Overruns = %d, want 0", n)
		}
		got := beginsAt(t0, d.readsOf(40514))
		if len(got) != 2 || got[0] >= 120*time.Second || got[1] < 120*time.Second || got[1] >= 121*time.Second {
			t.Errorf("40514 begins = %v, want one before 120 s and one in [120 s, 121 s)", got)
		}
	})
}

func TestExceptionKeepsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[44097] = []outcome{{}, {exc: 2}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 30*time.Second)
		before := rowsIn(p.Snapshot(), 44097, 6)

		sleepTo(t0, 65*time.Second)
		s := p.Snapshot()
		after := rowsIn(s, 44097, 6)
		if len(after) == 0 || len(after) != len(before) {
			t.Fatalf("44097 rows: %d before, %d after", len(before), len(after))
		}
		for i, r := range after {
			if r.Err == "" {
				t.Errorf("%s Err empty after exception", r.Register.Name)
			}
			if r.Value != before[i].Value || !r.ReadAt.Equal(before[i].ReadAt) || r.ReadAt.IsZero() {
				t.Errorf("%s changed: %+v → %+v", r.Register.Name, before[i], r)
			}
		}
		slow := s.Tier(stream.TierSlow)
		if slow.Exceptions != 1 || slow.Passes != 2 || slow.Partial != 0 {
			t.Errorf("slow Exceptions %d Passes %d Partial %d, want 1, 2, 0", slow.Exceptions, slow.Passes, slow.Partial)
		}
		if s.Link.Connections != 1 {
			t.Errorf("Connections = %d, want 1", s.Link.Connections)
		}
		if ok, why := s.Ready(time.Now()); !ok {
			t.Errorf("Ready = false, %q", why)
		}

		sleepTo(t0, 125*time.Second)
		for _, r := range rowsIn(p.Snapshot(), 44097, 6) {
			if r.Err != "" {
				t.Errorf("%s Err = %q at 125 s, want empty", r.Register.Name, r.Err)
			}
		}
		stop()
	})
}

func TestIdentityExceptionRetriedOnFastTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[40004] = []outcome{{exc: 2}, {exc: 2}, {exc: 2}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 14*time.Second)
		if p.Snapshot().IdentityRead {
			t.Error("IdentityRead true at 14 s")
		}
		sleepTo(t0, 16*time.Second)
		if !p.Snapshot().IdentityRead {
			t.Error("IdentityRead false at 16 s")
		}
		sleepTo(t0, 22*time.Second)
		stop()

		got := beginsAt(t0, d.readsOf(40004))
		want := []time.Duration{130 * time.Millisecond, 5 * time.Second, 10 * time.Second, 15 * time.Second}
		if !slices.Equal(got, want) {
			t.Errorf("40004 begins = %v, want %v", got, want)
		}
		if n := p.Snapshot().Tier(stream.TierIdentity).Exceptions; n != 3 {
			t.Errorf("identity Exceptions = %d, want 3", n)
		}
	})
}

func TestSnapshotConcurrentReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		p, err := New(testOptions(d))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if p.Snapshot() == nil {
			t.Fatal("Snapshot nil before Run")
		}
		ctx, cancel := context.WithCancel(t.Context())
		var runDone sync.WaitGroup
		runDone.Go(func() { p.Run(ctx) })

		done := make(chan struct{})
		var readers sync.WaitGroup
		for range 2 {
			readers.Go(func() {
				for {
					select {
					case <-done:
						return
					default:
					}
					s := p.Snapshot()
					if s == nil {
						t.Error("Snapshot nil")
						return
					}
					n := 0
					for _, r := range s.Rows {
						if !r.ReadAt.IsZero() {
							n++
						}
					}
					if s.Reading.Battery.SOC != nil && n == 0 {
						t.Error("Reading has a SoC but no row was read")
					}
					time.Sleep(10 * time.Millisecond)
				}
			})
		}
		time.Sleep(30 * time.Second)
		close(done)
		readers.Wait()
		cancel()
		runDone.Wait()
	})
}
