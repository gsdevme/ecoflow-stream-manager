package poller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// ctlOptions returns options for d logging at Debug, with control c.
func ctlOptions(d *fakeDevice, c Controller) (Options, *syncBuffer) {
	opts, buf := logged(d)
	opts.Control = c
	return opts, buf
}

// ctlRec is one control operation: its description and when it began.
type ctlRec struct {
	desc string
	at   time.Time
	conn int
}

// describe names a control operation: "read", "target N", "point N" or
// "heartbeat"; a failed request gets " failed".
func describe(o opRec) string {
	var s string
	switch {
	case isControlRead(o):
		s = "read"
	case o.addr == stream.AddrBatteryTargetPower:
		s = fmt.Sprintf("target %d", int16(o.value))
	case o.addr == stream.AddrControlPoint:
		s = fmt.Sprintf("point %d", o.value)
	case o.addr == stream.AddrHeartbeat:
		s = "heartbeat"
	default:
		s = fmt.Sprintf("write %d=%d", o.addr, o.value)
	}
	if o.failed {
		s += " failed"
	}
	return s
}

// controlLog returns the control operations of ops in order.
func controlLog(ops []opRec) []ctlRec {
	var out []ctlRec
	for _, o := range ops {
		if isControlRead(o) || o.kind == "write" {
			out = append(out, ctlRec{desc: describe(o), at: o.at, conn: o.conn})
		}
	}
	return out
}

// descs returns the descriptions of recs.
func descs(recs []ctlRec) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.desc
	}
	return out
}

// after returns the recs that began strictly after at.
func after(recs []ctlRec, at time.Time) []ctlRec {
	i := slices.IndexFunc(recs, func(r ctlRec) bool { return r.at.After(at) })
	if i < 0 {
		return nil
	}
	return recs[i:]
}

// firstIndex returns the index of the first rec described as desc, or -1.
func firstIndex(recs []ctlRec, desc string) int {
	return slices.IndexFunc(recs, func(r ctlRec) bool { return r.desc == desc })
}

// countDesc returns how many recs are described as desc.
func countDesc(recs []ctlRec, desc string) int {
	n := 0
	for _, r := range recs {
		if r.desc == desc {
			n++
		}
	}
	return n
}

// hasPrefix reports whether got starts with want.
func hasPrefix(got, want []string) bool {
	return len(got) >= len(want) && slices.Equal(got[:len(want)], want)
}

// takeSeq is a full take from a read showing point 0 and a different target.
func takeSeq(target int16) []string {
	return []string{"read", fmt.Sprintf("target %d", target), "read", "point 1", "read", "heartbeat"}
}

// stoppedWords returns the synthetic words with a control point and target
// preloaded, as a stale override would leave them.
func stoppedWords(point uint16, target int16) map[uint16]uint16 {
	words := mockdevice.Synthetic()
	words[stream.AddrControlPoint] = point
	words[stream.AddrBatteryTargetPower] = uint16(target)
	return words
}

// dropWhileTargetChanges loses the connection at the next fast pass,
// refuses two redials and, while no connection is open, sets the
// simulator's target to target. It returns once the target is set.
func dropWhileTargetChanges(t *testing.T, d *fakeDevice, target int16) {
	t.Helper()
	d.set(func(d *fakeDevice) {
		d.script[fastStarts[0]] = []outcome{{eof: true}}
		d.refuse = 2
	})
	for range 200 {
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if d.openConns() == 0 {
			if code := d.sim.Write(stream.AddrBatteryTargetPower, uint16(target)); code != 0 {
				t.Fatalf("sim.Write target: exception %d", code)
			}
			return
		}
	}
	t.Fatal("connection never dropped")
}

func TestControlWindowTakeHoldRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		from, until := t0.Add(10*time.Second), t0.Add(5*time.Minute)
		f := window(0x101, 200, from, until)
		opts, buf := ctlOptions(d, newPlanCtl(f))
		_, stop := start(t, d, opts)

		sleepTo(t0, time.Minute)
		if !d.sim.Control().Active {
			t.Errorf("sim override not active at t0+1m: %+v", d.sim.Control())
		}
		sleepTo(t0, 16*time.Minute)
		stop()

		log := controlLog(d.allOps())
		i := firstIndex(log, "target 200")
		if i < 1 {
			t.Fatalf("no target write after a read: %v", descs(log))
		}
		got := descs(log[i-1:])
		if !hasPrefix(got, takeSeq(200)) {
			t.Errorf("take = %v, want %v", got[:min(len(got), 6)], takeSeq(200))
		}
		if at := log[i-1].at; at.Before(from) || at.After(from.Add(time.Second)) {
			t.Errorf("take began at t0+%v, want within a second of t0+10s", at.Sub(t0))
		}

		var beats []time.Time
		for _, r := range log {
			if r.desc == "heartbeat" {
				beats = append(beats, r.at)
			}
		}
		for j := 1; j < len(beats); j++ {
			if gap := beats[j].Sub(beats[j-1]); gap < 20*time.Second || gap > 21*time.Second {
				t.Errorf("heartbeat gap %v at t0+%v, want 20 s (+ pace and round trips)", gap, beats[j].Sub(t0))
			}
		}
		if len(beats) == 0 || beats[len(beats)-1].Before(until.Add(-21*time.Second)) || !beats[len(beats)-1].Before(until) {
			t.Errorf("heartbeats %v, want them to run until the window's end", beats)
		}

		r := firstIndex(log, "point 0")
		if r < 0 {
			t.Fatalf("no release: %v", descs(log))
		}
		if at := log[r].at; at.Before(until) || at.After(until.Add(time.Second)) {
			t.Errorf("release at t0+%v, want within a second of t0+5m", at.Sub(t0))
		}
		if rest := descs(log[r+1:]); !slices.Equal(rest, []string{"read"}) {
			t.Errorf("after the release: %v, want only its verify read for 10 minutes", rest)
		}
		assertControlInvariants(t, d.allOps(), wantOf(f))

		takes := buf.lines("control take")
		if len(takes) != 1 || !hasAll(takes[0], "level=INFO", "target_w=200", "until=") {
			t.Errorf("control take lines = %q", takes)
		}
		rels := buf.lines("control release")
		if len(rels) != 1 || !hasAll(rels[0], "level=INFO", "reason=window_ended") {
			t.Errorf("control release lines = %q", rels)
		}
	})
}

func TestControlStartUpClearsStaleOverride(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(stoppedWords(1, -150))
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(noPlan))
		p, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Minute)
		stop()

		ops := d.allOps()
		if len(ops) < 2 || !isControlRead(ops[0]) || describe(ops[1]) != "point 0" {
			t.Fatalf("first requests = %v, want the control read then point 0", descs(controlLog(ops[:min(len(ops), 3)])))
		}
		if n := len(d.writesTo(stream.AddrHeartbeat)); n != 0 {
			t.Errorf("%d heartbeats, want none", n)
		}
		c := p.Snapshot().Control
		if c.LastReleaseReason != telemetry.ReleaseStartUp || c.LastReleaseAt.IsZero() {
			t.Errorf("last release = %q at %v, want start_up with a time", c.LastReleaseReason, c.LastReleaseAt)
		}
		if c.State != telemetry.ControlIdle {
			t.Errorf("State = %q, want idle", c.State)
		}
		if rels := buf.lines("control release"); len(rels) != 1 || !strings.Contains(rels[0], "reason=start_up") {
			t.Errorf("control release lines = %q", rels)
		}
	})
}

func TestControlStartUpClearsMatchingRegisters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(stoppedWords(1, 200))
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(-time.Minute), t0.Add(time.Hour))
		opts, _ := ctlOptions(d, newPlanCtl(f))
		_, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		stop()

		want := []string{"read", "point 0", "read", "point 1", "read", "heartbeat"}
		if got := descs(controlLog(d.allOps())); !hasPrefix(got, want) {
			t.Errorf("control requests = %v, want them to start %v", got[:min(len(got), 6)], want)
		}
		assertControlInvariants(t, d.allOps(), wantOf(f))
	})
}

func TestControlSimDropsOverrideWhenHeartbeatsStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		_, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		if !d.sim.Control().Active {
			t.Fatalf("not holding at t0+1m: %+v", d.sim.Control())
		}
		d.set(func(d *fakeDevice) {
			d.perConn = 1
			d.refuse = 1 << 30
		})
		sleepTo(t0, time.Minute+10*time.Second)
		if n := d.openConns(); n != 0 {
			t.Fatalf("%d connections open, want the link dropped", n)
		}
		last := d.sim.Control().LastHeartbeat
		time.Sleep(time.Until(last.Add(59 * time.Second)))
		synctest.Wait()
		if !d.sim.Control().Active {
			t.Errorf("override inactive 59 s after the last heartbeat")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if c := d.sim.Control(); c.Active || !c.LastHeartbeat.Equal(last) {
			t.Errorf("60 s after the last heartbeat: %+v, want inactive with no new heartbeat", c)
		}
		stop()
	})
}

func TestControlTouchingWindowsHandOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		edge := t0.Add(2 * time.Minute)
		f := windows(window(0x101, 200, t0.Add(10*time.Second), edge), window(0x102, 400, edge, t0.Add(4*time.Minute)))
		opts, _ := ctlOptions(d, newPlanCtl(f))
		_, stop := start(t, d, opts)
		sleepTo(t0, 5*time.Minute)
		stop()

		log := controlLog(d.allOps())
		i := firstIndex(log, "target 400")
		if i < 0 {
			t.Fatalf("no target write 400: %v", descs(log))
		}
		if at := log[i].at; at.Before(edge) || at.After(edge.Add(time.Second)) {
			t.Errorf("target 400 at t0+%v, want within a second of t0+2m", at.Sub(t0))
		}
		if countDesc(log, "target 400") != 1 || i+1 >= len(log) || log[i+1].desc != "read" {
			t.Errorf("handover = %v, want one target write 400 and its verify", descs(log[i:min(len(log), i+3)]))
		}
		if countDesc(log, "point 1") != 1 {
			t.Errorf("%d takes, want 1", countDesc(log, "point 1"))
		}
		if r := firstIndex(log, "point 0"); r < 0 || log[r].at.Before(t0.Add(4*time.Minute)) {
			t.Errorf("first release at index %d, want only after the second window ends: %v", r, descs(log))
		}
		assertControlInvariants(t, d.allOps(), wantOf(f))
	})
}

// slowHeartbeatAcross scripts the heartbeat decided after the last control
// read before until to be answered 200 ms after until, as a slow device
// would, failing it with exception 4 when fail is set. It returns a function
// reporting whether that heartbeat was scripted.
func slowHeartbeatAcross(d *fakeDevice, until time.Time, heartbeat time.Duration, fail bool) func() bool {
	var mu sync.Mutex
	scripted := false
	d.onRead = func(addr, count uint16) {
		now := time.Now()
		if addr != stream.AddrControlPoint || count != 2 || !now.Before(until) || now.Add(heartbeat).Before(until) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if scripted {
			return
		}
		scripted = true
		o := outcome{delay: until.Sub(now) + 200*time.Millisecond}
		if fail {
			o.exc = 4
		}
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrHeartbeat] = []outcome{o} })
	}
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		return scripted
	}
}

func TestControlHeartbeatInFlightAtWindowEnd(t *testing.T) {
	cases := []struct {
		name     string
		touching bool
		fail     bool
		want     string
	}{
		{"acknowledged then release", false, false, "point 0"},
		{"acknowledged then next window", true, false, "target 400"},
		{"failed then release", false, true, "point 0"},
		{"failed then next window", true, true, "target 400"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newFake(t).withSim(mockdevice.Synthetic())
				t0 := time.Now()
				edge := t0.Add(3 * time.Minute)
				f := window(0x101, 200, t0.Add(10*time.Second), edge)
				if tc.touching {
					f = windows(f, window(0x102, 400, edge, t0.Add(6*time.Minute)))
				}
				scripted := slowHeartbeatAcross(d, edge, DefaultHeartbeat, tc.fail)
				opts, _ := ctlOptions(d, newPlanCtl(f))
				_, stop := start(t, d, opts)
				sleepTo(t0, 4*time.Minute)
				stop()

				if !scripted() {
					t.Fatal("no control read in the last heartbeat interval before the window's end")
				}
				log := controlLog(d.allOps())
				beat := "heartbeat"
				if tc.fail {
					beat = "heartbeat failed"
				}
				var slow []ctlRec
				for _, r := range log {
					if r.desc == beat && r.at.Before(edge) && !r.at.Add(DefaultHeartbeat).Before(edge) {
						slow = append(slow, r)
					}
				}
				if len(slow) != 1 {
					t.Fatalf("%d %q in the last interval before the window's end, want 1: %v", len(slow), beat, descs(log))
				}
				rest := after(log, slow[0].at)
				i := firstIndex(rest, tc.want)
				if i < 1 || rest[i-1].desc != "read" {
					t.Fatalf("after the slow %s: %v, want a read then %q", beat, descs(rest), tc.want)
				}
				if at := rest[i].at; at.Before(edge) || at.After(edge.Add(time.Second)) {
					t.Errorf("%q at the window's end + %v, want within a second of it", tc.want, at.Sub(edge))
				}
				assertControlInvariants(t, d.allOps(), wantOf(f))
			})
		})
	}
}

func TestControlCancelDropsQueuedWrites(t *testing.T) {
	t.Run("target write in flight", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			d.latency = time.Second
			t0 := time.Now()
			ctl := newPlanCtl(window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour)))
			var cancelAt time.Time
			d.onWrite = func(addr, _ uint16) {
				if addr == stream.AddrBatteryTargetPower && cancelAt.IsZero() {
					cancelAt = time.Now()
					ctl.set(noPlan)
				}
			}
			opts, _ := ctlOptions(d, ctl)
			opts.FastInterval = 10 * time.Second
			_, stop := start(t, d, opts)
			sleepTo(t0, 2*time.Minute)
			stop()
			assertCancelled(t, controlLog(d.allOps()), cancelAt)
		})
	})
	t.Run("hold read in flight", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			d.latency = time.Second
			t0 := time.Now()
			ctl := newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour)))
			var cancelAt time.Time
			d.onRead = func(addr, count uint16) {
				if addr == stream.AddrControlPoint && count == 2 && cancelAt.IsZero() && time.Since(t0) > 30*time.Second {
					cancelAt = time.Now()
					ctl.set(noPlan)
				}
			}
			opts, _ := ctlOptions(d, ctl)
			opts.FastInterval = 10 * time.Second
			_, stop := start(t, d, opts)
			sleepTo(t0, 2*time.Minute)
			stop()
			log := controlLog(d.allOps())
			if n := countDesc(log, "heartbeat"); n == 0 {
				t.Fatalf("never held before the cancel: %v", descs(log))
			}
			assertCancelled(t, log, cancelAt)
		})
	})
}

// assertCancelled checks that nothing takes or heartbeats after cancelAt
// and that the next control request after it is a read.
func assertCancelled(t *testing.T, log []ctlRec, cancelAt time.Time) {
	t.Helper()
	if cancelAt.IsZero() {
		t.Fatalf("the cancel never happened: %v", descs(log))
	}
	rest := after(log, cancelAt)
	if len(rest) == 0 || rest[0].desc != "read" {
		t.Errorf("after the cancel: %v, want a read first", descs(rest))
	}
	for _, r := range rest {
		if r.desc == "point 1" || r.desc == "heartbeat" {
			t.Errorf("%s at %v after the cancel at %v", r.desc, r.at, cancelAt)
		}
	}
}

func TestControlQuietChangeDropsQueuedHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		ctl := newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour)))
		opts, _ := ctlOptions(d, ctl)
		opts.Pace = time.Second
		opts.FastInterval = 10 * time.Second
		_, stop := start(t, d, opts)

		var quietAt time.Time
		for range 3000 {
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			ops := d.allOps()
			if len(ops) == 0 {
				continue
			}
			last := ops[len(ops)-1]
			if time.Since(t0) > 30*time.Second && isControlRead(last) && slices.Equal(last.words, []uint16{1, 200}) &&
				time.Now().Before(last.at.Add(d.latency+opts.Pace)) {
				quietAt = time.Now()
				ctl.setQuiet(noPlan)
				break
			}
		}
		if quietAt.IsZero() {
			t.Fatal("never caught a hold read's pace gap")
		}
		sleepTo(t0, 3*time.Minute)
		stop()

		rest := after(controlLog(d.allOps()), quietAt)
		if len(rest) == 0 || rest[0].desc != "read" {
			t.Errorf("after the quiet change: %v, want a read first", descs(rest))
		}
		if n := countDesc(rest, "heartbeat"); n != 0 {
			t.Errorf("%d heartbeats after the quiet change, want none", n)
		}
	})
}

func TestControlReconnectResumesOrReleases(t *testing.T) {
	t.Run("match resumes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			f := window(0x101, 200, t0, t0.Add(time.Hour))
			opts, _ := ctlOptions(d, newPlanCtl(f))
			_, stop := start(t, d, opts)
			sleepTo(t0, time.Minute)
			d.set(func(d *fakeDevice) { d.script[fastStarts[0]] = []outcome{{eof: true}} })
			sleepTo(t0, 2*time.Minute)
			end := time.Now()
			stop()

			var second []opRec
			for _, o := range before(d.allOps(), end) {
				if o.conn == 2 {
					second = append(second, o)
				}
			}
			if len(second) == 0 || !isControlRead(second[0]) {
				t.Fatalf("second connection's first request is not the control read")
			}
			log := controlLog(second)
			if w := slices.IndexFunc(log, func(r ctlRec) bool { return r.desc != "read" }); w < 0 || log[w].desc != "heartbeat" {
				t.Errorf("second connection's control requests = %v, want the heartbeat as the first write", descs(log))
			}
			if n := countDesc(log, "point 0") + countDesc(log, "point 1"); n != 0 {
				t.Errorf("%d control point writes after a matching reconnect, want none", n)
			}
			assertControlInvariants(t, d.allOps(), wantOf(f))
		})
	})
	t.Run("mismatch releases", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			f := window(0x101, 200, t0, t0.Add(time.Hour))
			opts, buf := ctlOptions(d, newPlanCtl(f))
			_, stop := start(t, d, opts)
			sleepTo(t0, time.Minute)
			dropWhileTargetChanges(t, d, -150)
			sleepTo(t0, 2*time.Minute)
			rels := buf.lines("control release")
			end := time.Now()
			stop()

			var log []ctlRec
			for _, r := range controlLog(before(d.allOps(), end)) {
				if r.conn == 2 {
					log = append(log, r)
				}
			}
			want := slices.Concat([]string{"read", "point 0"}, takeSeq(200)[:5])
			got := descs(log)
			if !hasPrefix(got, want) {
				t.Errorf("second connection's control requests = %v, want them to start %v", got, want)
			}
			if i := slices.Index(got, "heartbeat"); i < len(want) {
				t.Errorf("second connection's first heartbeat at %d in %v, want it only after the take", i, got)
			}
			if len(rels) != 1 || !strings.Contains(rels[0], "reason=stale_override") {
				t.Errorf("control release lines = %q", rels)
			}
			assertControlInvariants(t, d.allOps(), wantOf(f))
		})
	})
}

func TestControlIdleSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		ctl := newPlanCtl(noPlan)
		opts, _ := ctlOptions(d, ctl)
		_, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Hour)
		stop()

		if got := descs(controlLog(d.allOps())); !slices.Equal(got, []string{"read"}) {
			t.Errorf("control requests in 2 h idle = %v, want only the start-up read", got)
		}
		if n := ctl.wantCalls(); n < 20 {
			t.Errorf("Want called %d times, want the 5-minute wakes (at least 20)", n)
		}
	})
}

func TestControlWallClockStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		ctl := newPlanCtl(window(0x101, 200, t0.Add(time.Hour), t0.Add(2*time.Hour)))
		opts, _ := ctlOptions(d, ctl)
		_, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Minute)
		ctl.setQuiet(window(0x102, 200, t0, t0.Add(2*time.Hour)))
		sleepTo(t0, 8*time.Minute)
		stop()

		log := controlLog(d.allOps())
		i := firstIndex(log, "target 200")
		if i < 0 {
			t.Fatalf("no take after the clock step: %v", descs(log))
		}
		if at := log[i].at; at.Before(t0.Add(2*time.Minute)) || at.After(t0.Add(7*time.Minute)) {
			t.Errorf("take began at t0+%v, want by t0+2m+5m", at.Sub(t0))
		}
	})
}

func TestControlPreemptsAtBlockBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.latency = time.Second
		t0 := time.Now()
		ctl := newPlanCtl(noPlan)
		var changedAt time.Time
		mid := slowStarts[len(slowStarts)/2]
		d.onRead = func(addr, _ uint16) {
			if addr == mid && changedAt.IsZero() {
				changedAt = time.Now()
				ctl.set(window(0x101, 200, t0, t0.Add(time.Hour)))
			}
		}
		opts, _ := ctlOptions(d, ctl)
		opts.FastInterval = 10 * time.Second
		_, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Minute)
		stop()

		if changedAt.IsZero() {
			t.Fatal("the slow block never began")
		}
		ops := d.allOps()
		i := slices.IndexFunc(ops, func(o opRec) bool { return o.at.After(changedAt) })
		if i < 0 {
			t.Fatal("no request after the change")
		}
		if !isControlRead(ops[i]) {
			t.Errorf("first request after the change = %+v, want the control read", ops[i])
		}
	})
}

func TestControlOffNoControlReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 2*time.Hour)
		stop()

		slow := 0
		for _, o := range d.allOps() {
			switch {
			case o.kind == "write":
				t.Errorf("write %d=%d with control off", o.addr, o.value)
			case o.addr == stream.AddrControlPoint:
				t.Errorf("read at %d with control off", o.addr)
			case o.addr == 45633 && o.count == 21:
				slow++
			}
		}
		if slow == 0 {
			t.Error("the slow tier never read 45633x21")
		}
		if c := p.Snapshot().Control; c != (telemetry.Control{}) {
			t.Errorf("Control = %+v, want zero with control off", c)
		}
	})
}

func TestControlConnectionCannotWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		opts.Dial = func(ctx context.Context) (Conn, error) {
			c, err := d.dial(ctx)
			if err != nil {
				return nil, err
			}
			return struct{ Conn }{c}, nil
		}
		d.script[fastStarts[0]] = []outcome{{eof: true}, {}, {eof: true}}
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		stop()

		s := p.Snapshot()
		if c := s.Control; !c.Enabled || c.State != telemetry.ControlOff || c.Reason != "connection cannot write" {
			t.Errorf("Control = %+v, want enabled, off, \"connection cannot write\"", c)
		}
		if s.Link.Reconnects() < 2 {
			t.Errorf("Reconnects = %d, want at least 2", s.Link.Reconnects())
		}
		if lines := buf.lines("control connection cannot write"); len(lines) != 1 || !strings.Contains(lines[0], "level=ERROR") {
			t.Errorf("cannot-write lines = %q, want one at Error", lines)
		}
		if s.Link.Reads == 0 {
			t.Error("no reads; they must continue")
		}
		if log := controlLog(d.allOps()); len(log) != 0 {
			t.Errorf("control requests = %v, want none", descs(log))
		}
	})
}

func TestControlSnapshotStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		from, until := t0.Add(10*time.Second), t0.Add(2*time.Minute)
		opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, from, until)))

		before, err := New(opts)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if c := before.Snapshot().Control; !c.Enabled || c.State != telemetry.ControlReleasing || !c.Since.Equal(t0) {
			t.Errorf("before Run: %+v, want enabled, releasing since construction", c)
		}

		p, stop := start(t, d, opts)
		sleepTo(t0, 30*time.Second)
		c := p.Snapshot().Control
		if c.State != telemetry.ControlHolding || c.PointRead != 1 || c.TargetRead != 200 || c.ReadAt.IsZero() ||
			!c.WantHold || c.WantTargetW != 200 || !c.Until.Equal(until) || c.Heartbeats < 1 || c.Writes < 2 ||
			c.LastHeartbeat.IsZero() || c.LastReleaseReason != telemetry.ReleaseReason("") {
			t.Errorf("after the take: %+v", c)
		}
		sleepTo(t0, 3*time.Minute)
		stop()
		c = p.Snapshot().Control
		if c.State != telemetry.ControlIdle || c.LastReleaseReason != telemetry.ReleaseWindowEnded || c.LastReleaseAt.IsZero() ||
			c.WantHold || c.PointRead != 0 {
			t.Errorf("after the release: %+v", c)
		}
	})
}

func TestControlReleaseReasonsRecorded(t *testing.T) {
	tests := []struct {
		name  string
		words map[uint16]uint16
		run   func(t *testing.T, d *fakeDevice, ctl *planCtl, t0 time.Time)
		want  telemetry.ReleaseReason
	}{
		{name: "window_ended", want: telemetry.ReleaseWindowEnded,
			run: func(t *testing.T, d *fakeDevice, ctl *planCtl, t0 time.Time) {
				ctl.set(window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Minute)))
			}},
		{name: "plan_changed", want: telemetry.ReleasePlanChanged,
			run: func(t *testing.T, d *fakeDevice, ctl *planCtl, t0 time.Time) {
				ctl.set(window(0x101, 200, t0, t0.Add(time.Hour)))
				sleepTo(t0, 30*time.Second)
				ctl.set(noPlan)
			}},
		{name: "start_up", words: stoppedWords(1, 300), want: telemetry.ReleaseStartUp,
			run: func(*testing.T, *fakeDevice, *planCtl, time.Time) {}},
		{name: "stale_override", want: telemetry.ReleaseStaleOverride,
			run: func(t *testing.T, d *fakeDevice, ctl *planCtl, t0 time.Time) {
				ctl.set(window(0x101, 200, t0, t0.Add(time.Hour)))
				sleepTo(t0, 30*time.Second)
				dropWhileTargetChanges(t, d, -150)
			}},
		{name: "none", want: "",
			run: func(*testing.T, *fakeDevice, *planCtl, time.Time) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				words := tt.words
				if words == nil {
					words = mockdevice.Synthetic()
				}
				d := newFake(t).withSim(words)
				t0 := time.Now()
				ctl := newPlanCtl(noPlan)
				opts, buf := ctlOptions(d, ctl)
				p, stop := start(t, d, opts)
				tt.run(t, d, ctl, t0)
				sleepTo(t0, 3*time.Minute)
				c := p.Snapshot().Control
				rels := buf.lines("control release")
				stop()

				if tt.want == "" {
					if c.LastReleaseReason != "" || !c.LastReleaseAt.IsZero() || len(rels) != 0 {
						t.Errorf("last release %q at %v, lines %q; want none", c.LastReleaseReason, c.LastReleaseAt, rels)
					}
					return
				}
				if c.LastReleaseReason != tt.want || c.LastReleaseAt.IsZero() {
					t.Errorf("last release = %q at %v, want %q with a time", c.LastReleaseReason, c.LastReleaseAt, tt.want)
				}
				if len(rels) == 0 || !strings.Contains(rels[len(rels)-1], "reason="+string(tt.want)) {
					t.Errorf("control release lines = %q, want the last with reason=%s", rels, tt.want)
				}
			})
		})
	}
}
