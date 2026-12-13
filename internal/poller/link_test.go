package poller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// dialTimes returns how long after t0 each dial happened.
func dialTimes(t0 time.Time, dials []dialRec) []time.Duration {
	out := make([]time.Duration, len(dials))
	for i, d := range dials {
		out[i] = d.at.Sub(t0)
	}
	return out
}

// readsOn returns the starts of the reads made on connection conn.
func readsOn(reads []readRec, conn int) []uint16 {
	var out []uint16
	for _, r := range reads {
		if r.conn == conn {
			out = append(out, r.start)
		}
	}
	return out
}

func TestStallClosesThenRedials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[40594] = []outcome{{}, {stall: 5 * time.Second}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 10270*time.Millisecond)
		stalled := d.readsOf(40594)[1]
		dials := d.allDials()
		if len(dials) != 2 {
			t.Fatalf("%d dials, want 2", len(dials))
		}
		if dials[1].open != 0 {
			t.Errorf("redial saw %d open connections, want 0", dials[1].open)
		}
		if !dials[1].at.Equal(stalled.end) {
			t.Errorf("redial at %v, want immediately at the loss %v", dials[1].at.Sub(t0), stalled.end.Sub(t0))
		}
		lastFast := d.readsOf(40015)[1]
		for _, r := range rowsIn(p.Snapshot(), 40015, 9) {
			if !r.ReadAt.Equal(lastFast.end) || r.Err != "" {
				t.Errorf("%s: ReadAt %v Err %q, want kept from the read ending %v", r.Register.Name, r.ReadAt.Sub(t0), r.Err, lastFast.end.Sub(t0))
			}
		}

		sleepTo(t0, 15*time.Second)
		stop()
		if !slices.Contains(readsOn(d.allReads(), 2), 40002) {
			t.Error("40002 not read on connection 2")
		}
		s := p.Snapshot()
		if n := s.Tier(stream.TierFast).Partial; n != 1 {
			t.Errorf("fast Partial = %d, want 1", n)
		}
		if s.Link.Connections != 2 {
			t.Errorf("Connections = %d, want 2", s.Link.Connections)
		}
	})
}

func TestDropMidPassAbandonsRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[42161] = []outcome{{eof: true}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 8*time.Second)
		stop()

		reads := d.allReads()
		on1 := readsOn(reads, 1)
		if on1[len(on1)-1] != 42161 {
			t.Errorf("connection 1 reads end with %d, want 42161", on1[len(on1)-1])
		}
		on2 := readsOn(reads, 2)
		for _, s := range slowStarts {
			if !slices.Contains(on2, s) {
				t.Errorf("slow block %d not read on connection 2", s)
			}
		}
		s := p.Snapshot()
		if n := s.Tier(stream.TierSlow).Partial; n != 1 {
			t.Errorf("slow Partial = %d, want 1", n)
		}
		for _, tier := range []stream.Tier{stream.TierIdentity, stream.TierFast} {
			if n := s.Tier(tier).Partial; n != 0 {
				t.Errorf("%v Partial = %d, want 0", tier, n)
			}
		}
		for _, r := range rowsIn(s, 42081, 4) {
			if r.ReadAt.IsZero() || r.Err != "" {
				t.Errorf("%s: ReadAt %v Err %q, want read before the drop", r.Register.Name, r.ReadAt, r.Err)
			}
		}
	})
}

func TestNoOverrunsWhileDisconnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 4900*time.Millisecond)
		d.set(func(d *fakeDevice) {
			d.script[40015] = []outcome{{eof: true}}
			d.refuse = 5
		})

		sleepTo(t0, 6*time.Second)
		lost := d.readsOf(40015)[1].end
		sleepTo(t0, 41*time.Second)
		stop()

		got := dialTimes(lost, d.allDials()[1:])
		want := []time.Duration{0, 1 * time.Second, 3 * time.Second, 7 * time.Second, 15 * time.Second, 31 * time.Second}
		if !slices.Equal(got, want) {
			t.Errorf("redials after the loss = %v, want %v", got, want)
		}
		back := lost.Add(31 * time.Second)
		for _, r := range d.allReads() {
			if r.begin.After(lost) && r.begin.Before(back) {
				t.Errorf("read of %d at %v during the outage", r.start, r.begin.Sub(t0))
			}
		}
		s := p.Snapshot()
		for _, ts := range s.Tiers {
			if ts.Overruns != 0 {
				t.Errorf("%v Overruns = %d, want 0", ts.Tier, ts.Overruns)
			}
		}
		on2 := readsOn(d.allReads(), 2)
		want2 := slices.Concat(identityStarts, fastStarts, slowStarts)
		if len(on2) < len(want2) || !slices.Equal(on2[:len(want2)], want2) {
			t.Errorf("connection 2 reads = %v, want a clean post-connect pass %v", on2, want2)
		}
	})
}

func TestBackoffSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.refuse = 8
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 50*time.Second)
		link := p.Snapshot().Link
		if link.State != telemetry.LinkBackoff {
			t.Errorf("State at 50 s = %v, want backoff", link.State)
		}
		if link.Since.Sub(t0) != 31*time.Second || link.NextRetry.Sub(link.Since) != 30*time.Second {
			t.Errorf("Since %v NextRetry %v, want 31s and 61s", link.Since.Sub(t0), link.NextRetry.Sub(t0))
		}

		sleepTo(t0, 120*time.Second)
		if n := p.Snapshot().Link.DialFailures; n != 8 {
			t.Errorf("DialFailures before 121 s = %d, want 8", n)
		}
		sleepTo(t0, 125*time.Second)
		got := dialTimes(t0, d.allDials())
		want := []time.Duration{0, 1, 3, 7, 15, 31, 61, 91, 121}
		for i := range want {
			want[i] *= time.Second
		}
		if !slices.Equal(got, want) {
			t.Errorf("dial times = %v, want %v", got, want)
		}
		if len(readsOn(d.allReads(), 1)) == 0 {
			t.Error("no reads after the 121 s dial")
		}

		d.set(func(d *fakeDevice) {
			d.script[40015] = []outcome{{eof: true}}
			d.refuse = 1
		})
		sleepTo(t0, 130*time.Second)
		stop()
		fast := d.readsOf(40015)
		lost := fast[1].end
		got = dialTimes(lost, d.allDials()[9:])
		if want := []time.Duration{0, time.Second}; !slices.Equal(got, want) {
			t.Errorf("redials after the loss = %v, want %v", got, want)
		}
	})
}

func TestDialOKReadsTimeOutBackoffGrows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.stallAll = 5 * time.Second
		t0 := time.Now()
		_, stop := start(t, d, testOptions(d))
		sleepTo(t0, 25*time.Second)
		stop()

		got := dialTimes(t0, d.allDials())
		want := []time.Duration{0, 6 * time.Second, 13 * time.Second, 22 * time.Second}
		if !slices.Equal(got, want) {
			t.Errorf("dial times = %v, want %v", got, want)
		}
	})
}

func TestOneReadPerConnectionBackoffGrows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.perConn = 1
		t0 := time.Now()
		_, stop := start(t, d, testOptions(d))
		sleepTo(t0, 100*time.Second)
		stop()

		want := []time.Duration{0, 1, 2, 4, 8, 16, 30, 30}
		for i := range want {
			want[i] *= time.Second
		}
		dials, reads := d.allDials(), d.allReads()
		if len(dials) < len(want) {
			t.Fatalf("%d dials, want at least %d", len(dials), len(want))
		}
		if got := lossToDialGaps(t0, dials, reads, len(want)); !slices.Equal(got, want) {
			t.Errorf("gaps before each dial = %v, want %v", got, want)
		}
		d.set(func(d *fakeDevice) {
			if d.maxOpen != 1 {
				t.Errorf("maxOpen = %d, want 1", d.maxOpen)
			}
		})
	})
}

// lossToDialGaps returns, for each connection from 1 to n−1, the gap between
// the end of its last read and the next dial, after the first dial's offset
// from t0.
func lossToDialGaps(t0 time.Time, dials []dialRec, reads []readRec, n int) []time.Duration {
	got := []time.Duration{dials[0].at.Sub(t0)}
	for conn := 1; conn < n; conn++ {
		var lost time.Time
		for _, r := range reads {
			if r.conn == conn {
				lost = r.end
			}
		}
		got = append(got, dials[conn].at.Sub(lost))
	}
	return got
}

func TestSlowPassAlwaysLostBackoffGrows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		for range 20 {
			d.script[42161] = append(d.script[42161], outcome{eof: true})
		}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 130*time.Second)
		stop()

		want := []time.Duration{0, 1, 2, 4, 8, 16, 30, 30}
		for i := range want {
			want[i] *= time.Second
		}
		dials, reads := d.allDials(), d.allReads()
		if len(dials) < len(want) {
			t.Fatalf("%d dials, want at least %d", len(dials), len(want))
		}
		if got := lossToDialGaps(t0, dials, reads, len(want)); !slices.Equal(got, want) {
			t.Errorf("gaps before each dial = %v, want %v", got, want)
		}
		s := p.Snapshot()
		if n := s.Tier(stream.TierFast).Passes; n < len(want) {
			t.Errorf("fast Passes = %d, want at least one per connection (%d)", n, len(want))
		}
		if n := s.Tier(stream.TierSlow).Passes; n != 0 {
			t.Errorf("slow Passes = %d, want 0", n)
		}
	})
}

func TestBackoffResetsAfterFullSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[42161] = []outcome{{eof: true}}
		d.script[40015] = []outcome{{}, {}, {eof: true}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 20*time.Second)
		stop()

		dials, reads := d.allDials(), d.allReads()
		if len(dials) < 3 {
			t.Fatalf("%d dials, want at least 3", len(dials))
		}
		want := []time.Duration{0, time.Second, 0}
		if got := lossToDialGaps(t0, dials, reads, 3); !slices.Equal(got, want) {
			t.Errorf("gaps before each dial = %v, want %v: 1 s after a loss mid first sweep, none after a full sweep", got, want)
		}
		if n := p.Snapshot().Tier(stream.TierSlow).Passes; n < 1 {
			t.Errorf("slow Passes = %d, want connection 2 to complete one", n)
		}
	})
}

func TestPaceAppliesAcrossReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[40015] = []outcome{{}, {eof: true}}
		t0 := time.Now()
		_, stop := start(t, d, testOptions(d))
		sleepTo(t0, 6*time.Second)
		stop()

		lost := d.readsOf(40015)[1].end
		dials := d.allDials()
		if len(dials) != 2 || !dials[1].at.Equal(lost) {
			t.Fatalf("dials at %v, want the second immediately at the loss %v", dialTimes(t0, dials), lost.Sub(t0))
		}
		i := slices.IndexFunc(d.allReads(), func(r readRec) bool { return r.conn == 2 })
		if i < 0 {
			t.Fatal("no read on connection 2")
		}
		if gap := d.allReads()[i].begin.Sub(lost); gap != 100*time.Millisecond {
			t.Errorf("first read on connection 2 began %v after the loss, want the 100ms pace", gap)
		}
	})
}

func TestDialErrorWithConnClosesIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		opts := testOptions(d)
		calls := 0
		opts.Dial = func(ctx context.Context) (Conn, error) {
			calls++
			c, err := d.dial(ctx)
			if calls == 1 && err == nil {
				return c, errors.New("fake: handshake failed")
			}
			return c, err
		}
		t0 := time.Now()
		p, stop := start(t, d, opts)
		sleepTo(t0, 500*time.Millisecond)
		if n := d.openConns(); n != 0 {
			t.Errorf("%d connections open after the failed dial, want 0", n)
		}
		sleepTo(t0, 2*time.Second)
		stop()

		dials := d.allDials()
		if len(dials) != 2 || dials[1].open != 0 {
			t.Errorf("dials = %+v, want two with none open at the second", dials)
		}
		if n := p.Snapshot().Link.DialFailures; n != 1 {
			t.Errorf("DialFailures = %d, want 1", n)
		}
	})
}

func TestNeverTwoConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.script[40594] = []outcome{{}, {stall: 5 * time.Second}}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))

		sleepTo(t0, 12*time.Second)
		d.set(func(d *fakeDevice) {
			d.script[40015] = []outcome{{eof: true}}
			d.refuse = 2
		})
		sleepTo(t0, 25*time.Second)

		s := p.Snapshot()
		if s.Link.State != telemetry.LinkConnected || s.Link.Connections != 3 {
			t.Errorf("Link %v with %d connections, want connected with 3", s.Link.State, s.Link.Connections)
		}
		if ok, why := s.Ready(time.Now()); !ok {
			t.Errorf("Ready = false, %q", why)
		}
		stop()

		d.set(func(d *fakeDevice) {
			if d.maxOpen != 1 {
				t.Errorf("maxOpen = %d, want 1", d.maxOpen)
			}
			if len(d.dials) != 5 {
				t.Errorf("%d dials, want 5", len(d.dials))
			}
			for i, dr := range d.dials {
				if dr.open != 0 {
					t.Errorf("dial %d saw %d open connections", i, dr.open)
				}
			}
		})
	})
}

func TestShutdownDuringStalledRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.stallAll = 5 * time.Second
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 2*time.Second)
		returned := stop()

		if got := returned.Sub(t0); got != 2*time.Second {
			t.Errorf("Run returned at %v, want 2s", got)
		}
		if n := d.openConns(); n != 0 {
			t.Errorf("%d connections open after Run returned", n)
		}
		for _, ts := range p.Snapshot().Tiers {
			if ts.Partial != 0 {
				t.Errorf("%v Partial = %d, want 0", ts.Tier, ts.Partial)
			}
		}
		time.Sleep(30 * time.Second)
		if n := len(d.allDials()); n != 1 {
			t.Errorf("%d dials, want 1", n)
		}
	})
}

func TestShutdownDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		d.refuse = 100
		t0 := time.Now()
		_, stop := start(t, d, testOptions(d))
		sleepTo(t0, 20*time.Second)
		returned := stop()

		if got := returned.Sub(t0); got != 20*time.Second {
			t.Errorf("Run returned at %v, want 20s", got)
		}
		if n := len(d.allDials()); n != 5 {
			t.Errorf("%d dials, want 5", n)
		}
	})
}

func TestNewValidates(t *testing.T) {
	dial := func(context.Context) (Conn, error) { return nil, nil }
	valid := Options{Dial: dial, FastInterval: 5 * time.Second, SlowInterval: 60 * time.Second, Pace: 100 * time.Millisecond}
	for _, tc := range []struct {
		name   string
		field  string
		modify func(*Options)
	}{
		{"nil Dial", "Dial", func(o *Options) { o.Dial = nil }},
		{"zero FastInterval", "FastInterval", func(o *Options) { o.FastInterval = 0 }},
		{"SlowInterval below FastInterval", "SlowInterval", func(o *Options) { o.SlowInterval = 4 * time.Second }},
		{"negative Pace", "Pace", func(o *Options) { o.Pace = -time.Millisecond }},
		{"negative MinChange", "MinChange", func(o *Options) { o.MinChange = -time.Second }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := valid
			tc.modify(&opts)
			p, err := New(opts)
			if err == nil || p != nil {
				t.Fatalf("New = %v, %v; want nil and an error", p, err)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error %q does not name %s", err, tc.field)
			}
		})
	}
}

func TestNewPaceMustFitFastPass(t *testing.T) {
	dial := func(context.Context) (Conn, error) { return nil, nil }
	for _, tc := range []struct {
		name       string
		fast, pace time.Duration
		wantErr    bool
	}{
		{"fast 2s pace 1s", 2 * time.Second, time.Second, true},
		{"fast 5s pace 1s", 5 * time.Second, time.Second, true},
		{"fast 6s pace 1s", 6 * time.Second, time.Second, false},
		{"fast 2s pace 333ms", 2 * time.Second, 333 * time.Millisecond, false},
		{"fast 2s pace 334ms", 2 * time.Second, 334 * time.Millisecond, true},
		{"fast 2s pace 0", 2 * time.Second, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(Options{Dial: dial, FastInterval: tc.fast, SlowInterval: time.Hour, Pace: tc.pace})
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				return
			}
			if err == nil || p != nil {
				t.Fatalf("New = %v, %v; want nil and an error", p, err)
			}
			minimum := (time.Duration(len(fastStarts)) * tc.pace).String()
			for _, want := range []string{"poller: ", "Pace", "FastInterval", "POLL_PACE", "POLL_FAST_INTERVAL", minimum} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %s", err, want)
				}
			}
		})
	}
}

func TestTierIndexCoversPlan(t *testing.T) {
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatalf("PollPlan: %v", err)
	}
	seen := make(map[stream.Tier]int)
	for _, b := range plan {
		i, ok := tierIndex(b.Tier)
		if !ok || i < 0 || i >= tierCount {
			t.Fatalf("tierIndex(%v) = %d, %t; want an index in [0, %d)", b.Tier, i, ok, tierCount)
		}
		seen[b.Tier] = i
	}
	used := make(map[int]stream.Tier)
	for tier, i := range seen {
		if other, dup := used[i]; dup {
			t.Errorf("tiers %v and %v share index %d", tier, other, i)
		}
		used[i] = tier
	}
	for i, tier := range tierOrder {
		if got, ok := tierIndex(tier); !ok || got != i {
			t.Errorf("tierIndex(tierOrder[%d] = %v) = %d, %t; want %d", i, tier, got, ok, i)
		}
	}
	if _, ok := tierIndex(stream.Tier(0)); ok {
		t.Error("tierIndex(0) is ok, want unknown")
	}
	if _, ok := tierIndex(stream.TierSlow + 1); ok {
		t.Errorf("tierIndex(%d) is ok, want unknown", stream.TierSlow+1)
	}
}

func TestNewInitialSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t)
		p, err := New(testOptions(d))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		s := p.Snapshot()
		if s.Link.State != telemetry.LinkConnecting || !s.Link.Since.Equal(time.Now()) {
			t.Errorf("Link = %+v, want connecting since now", s.Link)
		}
		wantTiers := []telemetry.TierStatus{
			{Tier: stream.TierIdentity},
			{Tier: stream.TierFast, Interval: 5 * time.Second},
			{Tier: stream.TierSlow, Interval: 60 * time.Second},
		}
		if !slices.Equal(s.Tiers, wantTiers) {
			t.Errorf("Tiers = %+v, want %+v", s.Tiers, wantTiers)
		}
		if len(s.Rows) == 0 {
			t.Fatal("no rows")
		}
		for _, r := range s.Rows {
			if !r.ReadAt.IsZero() {
				t.Errorf("%s read before Run", r.Register.Name)
			}
		}
		if s.IdentityRead {
			t.Error("IdentityRead true before Run")
		}
	})
}
