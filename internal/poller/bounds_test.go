package poller

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// controlAddrs are the three registers the poller may write.
var controlAddrs = []uint16{stream.AddrHeartbeat, stream.AddrControlPoint, stream.AddrBatteryTargetPower}

// refuseWrites scripts exception 4 on the next n writes to every control
// register; it runs under the fake's mutex.
func refuseWrites(n int) func(d *fakeDevice) {
	return func(d *fakeDevice) {
		for _, a := range controlAddrs {
			d.wscript[a] = slices.Repeat([]outcome{{exc: 4}}, n)
		}
	}
}

// acceptWrites clears every write script; it runs under the fake's mutex.
func acceptWrites(d *fakeDevice) {
	for _, a := range controlAddrs {
		d.wscript[a] = nil
	}
}

// runCtl builds a poller from opts and runs it until cancel; done receives
// the time Run returned.
func runCtl(t *testing.T, opts Options) (p *Poller, cancel context.CancelFunc, done <-chan time.Time) {
	t.Helper()
	p, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ch := make(chan time.Time, 1)
	go func() {
		p.Run(ctx)
		ch <- time.Now()
	}()
	return p, cancel, ch
}

// returnedBy waits for done for at most bound and gives the time Run
// returned.
func returnedBy(t *testing.T, done <-chan time.Time, bound time.Duration) time.Time {
	t.Helper()
	select {
	case at := <-done:
		return at
	case <-time.After(bound):
		t.Fatalf("Run did not return within %v", bound)
		return time.Time{}
	}
}

// before returns the ops that began before at.
func before(ops []opRec, at time.Time) []opRec {
	var out []opRec
	for _, o := range ops {
		if o.at.Before(at) {
			out = append(out, o)
		}
	}
	return out
}

// writeTimes returns when each write described as desc began.
func writeTimes(log []ctlRec, desc string) []time.Time {
	var out []time.Time
	for _, r := range log {
		if r.desc == desc {
			out = append(out, r.at)
		}
	}
	return out
}

// assertSpacing checks that consecutive times are at least min apart.
func assertSpacing(t *testing.T, what string, times []time.Time, min time.Duration) {
	t.Helper()
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < min {
			t.Errorf("%s %v apart at %v, want at least %v", what, gap, times[i], min)
		}
	}
}

// assertTakesConfirmed checks that every control point write of 1 follows a
// control read showing the target the plan wanted at the write's time.
func assertTakesConfirmed(t *testing.T, ops []opRec, f func(time.Time) Want) {
	t.Helper()
	for conn, cops := range byConn(ops) {
		for i, o := range cops {
			if o.kind != "write" || o.addr != stream.AddrControlPoint || o.value != 1 {
				continue
			}
			want := f(o.at)
			if i == 0 || len(cops[i-1].words) != 2 || int16(cops[i-1].words[1]) != want.TargetW {
				t.Errorf("conn %d: point 1 at %v not after a read showing target %d", conn, o.at, want.TargetW)
			}
		}
	}
}

// within reports whether got is in [want, want+slack].
func within(got, want, slack time.Duration) bool {
	return got >= want && got <= want+slack
}

func TestControlSpamBounded24h(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := func(now time.Time) Want {
			k := int64(now.Sub(t0) / time.Second)
			next := t0.Add(time.Duration(k+1) * time.Second)
			w := Want{Hold: true, Window: uint64(k+1)<<8 | 1, Until: next, Next: next}
			switch k % 3 {
			case 0:
				w.TargetW = 200
			case 1:
				w.TargetW = -400
			default:
				return Want{Next: next}
			}
			return w
		}
		ctl := newPlanCtl(f)
		opts := testOptions(d)
		opts.Control = ctl
		opts.FastInterval, opts.SlowInterval = time.Minute, time.Hour
		_, stop := start(t, d, opts)
		for range 24 * 3600 {
			time.Sleep(time.Second)
			ctl.set(f)
		}
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		log := controlLog(ops)
		targets := append(writeTimes(log, "target 200"), writeTimes(log, "target -400")...)
		slices.SortFunc(targets, time.Time.Compare)
		takes := writeTimes(log, "point 1")
		releases := writeTimes(log, "point 0")
		beats := writeTimes(log, "heartbeat")
		assertSpacing(t, "target writes", targets, 30*time.Second)
		assertSpacing(t, "takes", takes, 30*time.Second)
		assertSpacing(t, "heartbeats", beats, 20*time.Second)
		if len(releases) > len(takes)+1 {
			t.Errorf("%d releases for %d takes, want at most takes + 1", len(releases), len(takes))
		}
		if len(takes) < 100 || len(targets) < 100 {
			t.Errorf("%d takes and %d target writes in 24 h; the plan never got through", len(takes), len(targets))
		}
		assertControlInvariants(t, ops, wantOf(f))
		assertTakesConfirmed(t, ops, f)
	})
}

func TestControlTakeWaitsForConfirmedTarget(t *testing.T) {
	t.Run("target held back by the floor", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			from, until := t0.Add(10*time.Second), t0.Add(time.Hour)
			ctl := newPlanCtl(window(0x101, 200, from, until))
			f300 := window(0x101, 300, from, until)
			changed := false
			d.onWrite = func(addr, value uint16) {
				if addr == stream.AddrBatteryTargetPower && int16(value) == 200 && !changed {
					changed = true
					ctl.set(f300)
				}
			}
			opts, _ := ctlOptions(d, ctl)
			_, stop := start(t, d, opts)
			sleepTo(t0, 2*time.Minute)
			stop()

			ops := d.allOps()
			log := controlLog(ops)
			t200, t300, p1 := firstIndex(log, "target 200"), firstIndex(log, "target 300"), firstIndex(log, "point 1")
			if t200 < 0 || t300 < 0 || p1 < 0 {
				t.Fatalf("control requests = %v, want target 200, target 300 and a take", descs(log))
			}
			if gap := log[t300].at.Sub(log[t200].at); gap < 30*time.Second {
				t.Errorf("target 300 %v after target 200, want the 30 s floor", gap)
			}
			if p1 < t300 {
				t.Errorf("point 1 at %d before target 300 at %d: %v", p1, t300, descs(log))
			}
			assertTakesConfirmed(t, ops, f300)
			assertControlInvariants(t, ops, wantOf(f300))
		})
	})
	t.Run("target write refused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			d.wscript[stream.AddrBatteryTargetPower] = []outcome{{exc: 4}}
			t0 := time.Now()
			f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
			opts, _ := ctlOptions(d, newPlanCtl(f))
			_, stop := start(t, d, opts)
			sleepTo(t0, 2*time.Minute)
			stop()

			ops := d.allOps()
			log := controlLog(ops)
			failed, retry, p1 := firstIndex(log, "target 200 failed"), firstIndex(log, "target 200"), firstIndex(log, "point 1")
			if failed < 0 || retry < 0 || p1 < 0 {
				t.Fatalf("control requests = %v, want a failed target write, its retry and a take", descs(log))
			}
			if p1 < retry || failed > retry {
				t.Errorf("control requests = %v, want the take only after the retried target", descs(log))
			}
			if gap := log[retry].at.Sub(log[failed].at); !within(gap, 5*time.Second, time.Second) {
				t.Errorf("retry %v after the failure, want about 5 s", gap)
			}
			assertTakesConfirmed(t, ops, f)
			assertControlInvariants(t, ops, wantOf(f))
		})
	})
}

func TestControlExceptionsFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(2*time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		if !d.sim.Control().Active {
			t.Fatalf("not holding at t0+1m: %+v", d.sim.Control())
		}
		failAt := time.Now()
		d.set(refuseWrites(1000))
		sleepTo(t0, 10*time.Minute)
		snap := p.Snapshot()
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		rest := after(controlLog(ops), failAt)
		beats := writeTimes(rest, "heartbeat failed")
		if len(beats) != 3 {
			t.Fatalf("%d failed heartbeats after the refusal, want 3: %v", len(beats), descs(rest))
		}
		if gap := beats[1].Sub(beats[0]); !within(gap, 5*time.Second, time.Second) {
			t.Errorf("second failure %v after the first, want about 5 s", gap)
		}
		if gap := beats[2].Sub(beats[0]); !within(gap, 15*time.Second, 2*time.Second) {
			t.Errorf("third failure %v after the first, want about 15 s", gap)
		}
		for _, desc := range []string{"heartbeat", "point 1", "point 1 failed"} {
			if n := countDesc(rest, desc); n != 0 {
				t.Errorf("%d %q after the refusal, want none", n, desc)
			}
		}
		faults := buf.lines("control fault")
		if len(faults) != 1 || !hasAll(faults[0], "level=ERROR", "streak=3", "err=") {
			t.Errorf("control fault lines = %q, want one at Error with streak=3", faults)
		}
		if c := snap.Control; c.State != telemetry.ControlFault || c.Reason == "" || c.Streak < 3 {
			t.Errorf("Control = %+v, want fault with a reason and a streak of at least 3", c)
		}

		releases := writeTimes(rest, "point 0 failed")
		if len(releases) < 6 {
			t.Fatalf("%d release attempts, want them to continue: %v", len(releases), descs(rest))
		}
		if gap := releases[0].Sub(beats[2]); gap > time.Second {
			t.Errorf("first release %v after the fault, want at once", gap)
		}
		for i := 1; i < len(releases); i++ {
			want := retryDelay(i)
			if gap := releases[i].Sub(releases[i-1]); !within(gap, want, time.Second) {
				t.Errorf("release attempt %d %v after the previous, want about %v", i+1, gap, want)
			}
		}
		fault := after(rest, beats[2])
		release := func(j int) bool { return j >= 0 && j < len(fault) && fault[j].desc == "point 0 failed" }
		for i, r := range fault {
			if r.desc == "read" && !release(i-1) && !release(i+1) {
				t.Errorf("control read at %v in fault not next to a release attempt: wakes in fault must only retry", r.at)
			}
		}
		if n, want := len(buf.lines("control write failed")), 3+len(releases); n < want {
			t.Errorf("%d control write failed lines, want at least %d", n, want)
		}
		if c := d.sim.Control(); c.Active || !c.LastHeartbeat.Before(failAt) {
			t.Errorf("sim = %+v, want the override lapsed with no heartbeat after the refusal", c)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlRefusedWriteKeepsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(2*time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		if !d.sim.Control().Active {
			t.Fatalf("not holding at t0+1m: %+v", d.sim.Control())
		}
		refusedAt := time.Now()
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrHeartbeat] = []outcome{{refuse: true}} })
		sleepTo(t0, 3*time.Minute)
		snap := p.Snapshot()
		end := time.Now()
		stop()

		rest := after(controlLog(before(d.allOps(), end)), refusedAt)
		if n := countDesc(rest, "heartbeat failed"); n != 1 {
			t.Fatalf("%d refused heartbeats, want 1: %v", n, descs(rest))
		}
		if n := countDesc(rest, "heartbeat"); n == 0 {
			t.Errorf("no heartbeat after the refusal: %v", descs(rest))
		}
		if c := snap.Control; c.WriteFailures != 1 || c.State != telemetry.ControlHolding {
			t.Errorf("Control = %+v, want holding with 1 write failure", c)
		}
		if l := snap.Link; l.Connections != 1 {
			t.Errorf("connections = %d, want 1: a refused write keeps the connection", l.Connections)
		}
		if n := len(buf.lines("control write failed")); n != 1 {
			t.Errorf("%d control write failed lines, want 1", n)
		}
	})
}

func TestControlCancelClearsFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(2*time.Hour))
		ctl := newPlanCtl(f)
		opts, buf := ctlOptions(d, ctl)
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		d.set(refuseWrites(1000))
		sleepTo(t0, 2*time.Minute)
		if c := p.Snapshot().Control; c.State != telemetry.ControlFault {
			t.Fatalf("State = %q at t0+2m, want fault", c.State)
		}

		ctl.set(f)
		sleepTo(t0, 3*time.Minute)
		if c := p.Snapshot().Control; c.State != telemetry.ControlFault || len(buf.lines("control fault cleared")) != 0 {
			t.Errorf("after an identical plan: State %q, cleared lines %q; want the fault kept", c.State, buf.lines("control fault cleared"))
		}

		d.set(acceptWrites)
		ctl.set(noPlan)
		sleepTo(t0, 4*time.Minute)
		if lines := buf.lines("control fault cleared"); len(lines) != 1 || !strings.Contains(lines[0], "level=INFO") {
			t.Errorf("control fault cleared lines = %q, want one at Info", lines)
		}
		if c := p.Snapshot().Control; c.State != telemetry.ControlIdle || c.PointRead != 0 {
			t.Errorf("after the cancel: %+v, want idle with point 0", c)
		}

		takeAt := time.Now()
		f2 := window(0x102, 300, takeAt, t0.Add(2*time.Hour))
		ctl.set(f2)
		sleepTo(t0, 6*time.Minute)
		end := time.Now()
		stop()

		rest := after(controlLog(before(d.allOps(), end)), takeAt)
		if !hasPrefix(descs(rest), takeSeq(300)) {
			t.Errorf("after the new window: %v, want a normal take %v", descs(rest), takeSeq(300))
		}
		if n := len(buf.lines("control fault")); n != 1 {
			t.Errorf("%d control fault lines, want 1", n)
		}
	})
}

func TestControlPointWillNotStick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.pointSticks = false
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, 3*time.Minute)
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		log := controlLog(ops)
		takes := writeTimes(log, "point 1")
		if len(takes) != 3 || countDesc(log, "point 1 failed") != 0 {
			t.Fatalf("control requests = %v, want exactly three acknowledged point writes 1", descs(log))
		}
		if gap := takes[1].Sub(takes[0]); !within(gap, 5*time.Second, time.Second) {
			t.Errorf("second take %v after the first, want about 5 s (not the 30 s floor)", gap)
		}
		if gap := takes[2].Sub(takes[1]); !within(gap, 10*time.Second, time.Second) {
			t.Errorf("third take %v after the second, want about 10 s", gap)
		}
		c := p.Snapshot().Control
		if c.State != telemetry.ControlFault || c.Streak != 3 || c.WriteFailures != 3 {
			t.Errorf("Control = %+v, want fault with streak 3 and 3 write failures", c)
		}
		faults := buf.lines("control fault")
		if len(faults) != 1 || !hasAll(faults[0], "level=ERROR", "streak=3") {
			t.Errorf("control fault lines = %q, want one at Error with streak=3", faults)
		}
		if n := countDesc(log, "heartbeat"); n != 0 {
			t.Errorf("%d heartbeats, want none while the point will not stick", n)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlDeviceChangedTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		edge := t0.Add(10 * time.Minute)
		f := windows(window(0x101, 200, t0.Add(10*time.Second), edge), window(0x102, 300, edge, t0.Add(20*time.Minute)))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)

		changes := 0
		var lastSeen time.Time
		for time.Now().Before(edge.Add(-time.Minute)) {
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			var last time.Time
			for _, w := range d.writesTo(stream.AddrBatteryTargetPower) {
				if !w.failed && int16(w.value) == 200 {
					last = w.at
				}
			}
			if changes < 3 && !last.IsZero() && !last.Equal(lastSeen) && !time.Now().Before(last.Add(31*time.Second)) {
				lastSeen = last
				changes++
				if code := d.sim.Write(stream.AddrBatteryTargetPower, 100); code != 0 {
					t.Fatalf("sim.Write: exception %d", code)
				}
			}
		}
		c := p.Snapshot().Control
		sleepTo(t0, 12*time.Minute)
		rels := buf.lines("control release")
		end := time.Now()
		stop()

		if changes != 3 {
			t.Fatalf("the device changed the target %d times, want 3", changes)
		}
		log := controlLog(before(d.allOps(), end))
		first := after(log, t0)
		var inWindow []ctlRec
		for _, r := range first {
			if r.at.Before(edge) {
				inWindow = append(inWindow, r)
			}
		}
		rewrites := writeTimes(inWindow, "target 200")
		if len(rewrites) != 3 {
			t.Errorf("%d target writes 200 in the first window, want the take and 2 rewrites: %v", len(rewrites), descs(inWindow))
		}
		assertSpacing(t, "target writes", rewrites, 30*time.Second)
		changed := buf.lines("control target changed by device")
		if len(changed) < 2 {
			t.Errorf("control target changed lines = %q, want at least 2", changed)
		}
		for _, l := range changed {
			if !hasAll(l, "level=WARN", "want_w=200", "got_w=100", "rewrites=") {
				t.Errorf("control target changed line %q", l)
			}
		}
		if len(rels) == 0 || !strings.Contains(rels[len(rels)-1], "reason=target_not_held") {
			t.Errorf("control release lines = %q, want the last with reason=target_not_held", rels)
		}
		if c.State != telemetry.ControlIdle || c.Reason != "target not held" || c.LastReleaseReason != telemetry.ReleaseTargetNotHeld {
			t.Errorf("Control before the next window = %+v, want idle, \"target not held\", target_not_held", c)
		}
		if n := len(buf.lines("control fault")); n != 0 {
			t.Errorf("%d control fault lines, want none", n)
		}
		next := after(log, edge.Add(-time.Nanosecond))
		if !hasPrefix(descs(next), takeSeq(300)) {
			t.Errorf("next window: %v, want a normal take %v", descs(next), takeSeq(300))
		}
	})
}

func TestControlShutdownReleases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		p, cancel, done := runCtl(t, opts)
		sleepTo(t0, time.Minute)

		var cancelAt time.Time
		d.set(func(d *fakeDevice) {
			d.script[fastStarts[0]] = []outcome{{delay: 2 * time.Second}}
			d.onRead = func(addr, _ uint16) {
				if addr == fastStarts[0] && cancelAt.IsZero() {
					cancelAt = time.Now()
					cancel()
				}
			}
		})
		returned := returnedBy(t, done, time.Minute)
		if cancelAt.IsZero() {
			t.Fatal("the fast read never began")
		}

		ops := d.allOps()
		i := slices.IndexFunc(ops, func(o opRec) bool { return o.addr == fastStarts[0] && !o.at.Before(cancelAt) })
		if i < 0 || ops[i].failed || i+2 >= len(ops) {
			t.Fatalf("ops after the cancel = %+v, want the fast read completed and then the release", ops[max(i, 0):])
		}
		readEnd := ops[i].at.Add(2*time.Second + d.latency)
		if !isControlRead(ops[i+1]) || describe(ops[i+2]) != "point 0" || len(ops) != i+3 {
			t.Errorf("after the fast read: %v, want only the control read and point 0", descs(controlLog(ops[i+1:])))
		}
		for _, o := range ops[i+1:] {
			if o.at.Before(readEnd) || o.at.After(readEnd.Add(ShutdownRelease)) {
				t.Errorf("%s at %v, want within 3 s of the read's end at %v", describe(o), o.at, readEnd)
			}
		}
		if returned.After(readEnd.Add(ShutdownRelease)) {
			t.Errorf("Run returned %v after the read's end, want within 3 s", returned.Sub(readEnd))
		}
		if c := p.Snapshot().Control; c.LastReleaseReason != telemetry.ReleaseShutdown {
			t.Errorf("LastReleaseReason = %q, want shutdown", c.LastReleaseReason)
		}
		if rels := buf.lines("control release"); len(rels) == 0 || !strings.Contains(rels[len(rels)-1], "reason=shutdown") {
			t.Errorf("control release lines = %q, want the last with reason=shutdown", rels)
		}
		if pt := d.sim.Control().Point; pt != 0 {
			t.Errorf("sim point = %d, want 0", pt)
		}
		if n := d.openConns(); n != 0 {
			t.Errorf("%d connections open after Run returned", n)
		}
	})
}

func TestControlShutdownReleaseFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		_, cancel, done := runCtl(t, opts)
		sleepTo(t0, time.Minute)
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrControlPoint] = []outcome{{stall: 10 * time.Second}} })
		cancelAt := time.Now()
		cancel()
		returned := returnedBy(t, done, time.Minute)

		if got := returned.Sub(cancelAt); got > d.latency+ShutdownRelease {
			t.Errorf("Run returned %v after the cancel, want within latency + 3 s", got)
		}
		lines := buf.lines("control shutdown release failed; device reverts within about 65 s")
		if len(lines) != 1 || !hasAll(lines[0], "level=WARN", "err=") {
			t.Errorf("shutdown release failed lines = %q, want one at Warn with err", lines)
		}
		dials := len(d.allDials())
		time.Sleep(time.Minute)
		if n := len(d.allDials()); n != dials {
			t.Errorf("%d dials after Run returned, want none", n-dials)
		}
	})
}

func TestControlShutdownNothingToRelease(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			opts, _ := ctlOptions(d, newPlanCtl(noPlan))
			_, stop := start(t, d, opts)
			sleepTo(t0, time.Minute+2500*time.Millisecond)
			n := len(d.allOps())
			cancelAt := time.Now()
			returned := stop()
			if ops := d.allOps(); len(ops) != n {
				t.Errorf("requests after the cancel: %+v, want none", ops[n:])
			}
			if !returned.Equal(cancelAt) {
				t.Errorf("Run returned %v after the cancel, want at once", returned.Sub(cancelAt))
			}
		})
	})
	t.Run("connection lost", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
			_, cancel, done := runCtl(t, opts)
			sleepTo(t0, time.Minute)
			var cancelAt time.Time
			d.set(func(d *fakeDevice) {
				d.script[fastStarts[0]] = []outcome{{eof: true}}
				d.onRead = func(addr, _ uint16) {
					if addr == fastStarts[0] && cancelAt.IsZero() {
						cancelAt = time.Now()
						cancel()
					}
				}
			})
			returnedBy(t, done, time.Minute)
			ops := d.allOps()
			if len(ops) == 0 || ops[len(ops)-1].addr != fastStarts[0] || !ops[len(ops)-1].failed {
				t.Errorf("last request = %+v, want the lost read and nothing after it", ops[len(ops)-1])
			}
		})
	})
	t.Run("backing off", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newFake(t).withSim(mockdevice.Synthetic())
			t0 := time.Now()
			opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
			_, stop := start(t, d, opts)
			sleepTo(t0, time.Minute)
			d.set(func(d *fakeDevice) {
				d.script[fastStarts[0]] = []outcome{{eof: true}}
				d.refuse = 1 << 30
			})
			sleepTo(t0, 90*time.Second)
			if n := d.openConns(); n != 0 {
				t.Fatalf("%d connections open, want the link down", n)
			}
			n := len(d.allOps())
			cancelAt := time.Now()
			returned := stop()
			if ops := d.allOps(); len(ops) != n {
				t.Errorf("requests after the cancel: %+v, want none", ops[n:])
			}
			if !returned.Equal(cancelAt) {
				t.Errorf("Run returned %v after the cancel, want at once", returned.Sub(cancelAt))
			}
		})
	})
}

func TestControlLateResponseRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		p, cancel, done := runCtl(t, opts)
		sleepTo(t0, time.Minute)

		var cancelAt time.Time
		var atRelease *telemetry.Snapshot
		var readsBefore int
		d.set(func(d *fakeDevice) {
			d.script[fastStarts[0]] = []outcome{{delay: 2 * time.Second}}
			d.onRead = func(addr, count uint16) {
				switch {
				case addr == fastStarts[0] && cancelAt.IsZero():
					cancelAt = time.Now()
					readsBefore = p.Snapshot().Link.Reads
					cancel()
				case addr == stream.AddrControlPoint && count == 2 && !cancelAt.IsZero() && atRelease == nil:
					atRelease = p.Snapshot()
				}
			}
		})
		returnedBy(t, done, time.Minute)
		if cancelAt.IsZero() || atRelease == nil {
			t.Fatalf("cancel at %v, release read seen %v; want both", cancelAt, atRelease != nil)
		}
		if got := atRelease.Link.Reads; got != readsBefore+1 {
			t.Errorf("Link.Reads at the release = %d, want %d (the late read counted)", got, readsBefore+1)
		}
		reg, ok := stream.ByAddress(fastStarts[0])
		if !ok {
			t.Fatalf("no register at %d", fastStarts[0])
		}
		r := row(t, atRelease, reg.Name)
		if want := cancelAt.Add(2*time.Second + d.latency); !r.ReadAt.Equal(want) || r.Err != "" {
			t.Errorf("row %s: ReadAt %v, Err %q; want the late read at %v", reg.Name, r.ReadAt, r.Err, want)
		}
	})
}

func TestControlHeartbeatGapUnder60s(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.latency = 10 * time.Second
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(time.Hour))
		opts, _ := ctlOptions(d, newPlanCtl(f))
		_, stop := start(t, d, opts)
		sleepTo(t0, 30*time.Minute)
		active := d.sim.Control().Active
		end := time.Now()
		stop()

		beats := writeTimes(controlLog(before(d.allOps(), end)), "heartbeat")
		if len(beats) < 20 {
			t.Fatalf("%d heartbeats in 30 minutes, want a steady hold", len(beats))
		}
		var longest time.Duration
		for i := 1; i < len(beats); i++ {
			longest = max(longest, beats[i].Sub(beats[i-1]))
		}
		if longest >= 60*time.Second {
			t.Errorf("longest heartbeat gap %v, want under 60 s", longest)
		}
		if !active {
			t.Error("override inactive after 30 minutes of holding")
		}
	})
}

func TestControlLostConnectionMidWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrHeartbeat] = []outcome{{eof: true}} })
		sleepTo(t0, 3*time.Minute)
		s := p.Snapshot()
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		var lost, second []opRec
		for _, o := range ops {
			switch o.conn {
			case 1:
				lost = append(lost, o)
			case 2:
				second = append(second, o)
			}
		}
		if len(lost) == 0 || describe(lost[len(lost)-1]) != "heartbeat failed" {
			t.Fatalf("first connection did not end with the failed heartbeat")
		}
		if len(second) == 0 || !isControlRead(second[0]) {
			t.Fatalf("second connection's first request is not the control read")
		}
		log := controlLog(second)
		if w := slices.IndexFunc(log, func(r ctlRec) bool { return r.desc != "read" }); w < 0 || log[w].desc != "heartbeat" {
			t.Errorf("second connection's control requests = %v, want a resume heartbeat first", descs(log))
		}
		if s.Link.TransportErrors != 1 || s.Control.WriteFailures != 1 || s.Control.State != telemetry.ControlHolding {
			t.Errorf("Link %+v Control %+v, want one transport error, one write failure, holding", s.Link, s.Control)
		}
		if lines := buf.lines("control write failed"); len(lines) != 1 || !strings.Contains(lines[0], io.EOF.Error()) {
			t.Errorf("control write failed lines = %q", lines)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlShutdownPointUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
		opts.Pace = 5 * time.Second
		opts.FastInterval = 30 * time.Second
		var cancel context.CancelFunc
		dials := 0
		opts.Dial = func(ctx context.Context) (Conn, error) {
			c, err := d.dial(ctx)
			if dials++; dials == 2 {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
			return c, err
		}
		p, cancel, done := runCtl(t, opts)
		sleepTo(t0, time.Minute)
		d.set(func(d *fakeDevice) { d.script[fastStarts[0]] = []outcome{{eof: true}} })
		returnedBy(t, done, time.Minute)

		var second []string
		for _, r := range controlLog(d.allOps()) {
			if r.conn == 2 {
				second = append(second, r.desc)
			}
		}
		if !slices.Equal(second, []string{"read", "point 0"}) {
			t.Errorf("second connection's requests = %v, want only the shutdown read and point 0 (point never read on it)", second)
		}
		if c := p.Snapshot().Control; c.LastReleaseReason != telemetry.ReleaseShutdown {
			t.Errorf("LastReleaseReason = %q, want shutdown", c.LastReleaseReason)
		}
		if rels := buf.lines("control release"); len(rels) == 0 || !strings.Contains(rels[len(rels)-1], "reason=shutdown") {
			t.Errorf("control release lines = %q", rels)
		}
	})
}

func TestControlShutdownMidControlRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write bool
	}{{"heartbeat in flight", true}, {"control read in flight", false}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newFake(t).withSim(mockdevice.Synthetic())
				d.latency = time.Second
				t0 := time.Now()
				opts, _ := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(time.Hour))))
				opts.FastInterval = 10 * time.Second
				p, cancel, done := runCtl(t, opts)
				sleepTo(t0, time.Minute)
				var cancelAt time.Time
				hit := func() {
					if cancelAt.IsZero() {
						cancelAt = time.Now()
						cancel()
					}
				}
				d.set(func(d *fakeDevice) {
					if tc.write {
						d.onWrite = func(addr, _ uint16) {
							if addr == stream.AddrHeartbeat {
								hit()
							}
						}
						return
					}
					d.onRead = func(addr, count uint16) {
						if addr == stream.AddrControlPoint && count == 2 {
							hit()
						}
					}
				})
				returnedBy(t, done, time.Minute)
				if cancelAt.IsZero() {
					t.Fatal("no control request began")
				}
				rest := after(controlLog(d.allOps()), cancelAt.Add(-time.Nanosecond))
				want := []string{"heartbeat", "read", "point 0"}
				if !tc.write {
					want = []string{"read", "read", "point 0"}
				}
				if got := descs(rest); !slices.Equal(got, want) {
					t.Errorf("from the cancel: %v, want %v (the request in flight completes, then the release)", got, want)
				}
				if c := p.Snapshot().Control; c.WriteFailures != 0 || c.LastReleaseReason != telemetry.ReleaseShutdown {
					t.Errorf("Control = %+v, want no failure and a shutdown release", c)
				}
			})
		})
	}
}

func TestControlPointDroppedWhileHolding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		dropAt := time.Now()
		if code := d.sim.Write(stream.AddrControlPoint, 0); code != 0 {
			t.Fatalf("sim.Write: exception %d", code)
		}
		sleepTo(t0, 2*time.Minute)
		c := p.Snapshot().Control
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		rest := after(controlLog(ops), dropAt)
		i := firstIndex(rest, "point 1")
		if i < 1 || rest[i-1].desc != "read" {
			t.Fatalf("after the drop: %v, want a retake after a read", descs(rest))
		}
		if gap := rest[i].at.Sub(rest[0].at); !within(gap, 5*time.Second, time.Second) {
			t.Errorf("retake %v after the read that saw the drop, want about 5 s (a retry, not the floor)", gap)
		}
		lines := buf.lines("control write failed")
		if len(lines) != 1 || !hasAll(lines[0], "register=control_point", "streak=1") {
			t.Errorf("control write failed lines = %q, want one for the control point", lines)
		}
		if c.WriteFailures != 1 || c.Streak != 0 || c.State != telemetry.ControlHolding {
			t.Errorf("Control = %+v, want one failure, the streak reset by the verified retake, holding", c)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlHeldBackTakeWakesAtFloor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := windows(window(0x101, 200, t0.Add(10*time.Second), t0.Add(31*time.Second)), window(0x102, 200, t0.Add(33*time.Second), t0.Add(time.Hour)))
		opts, _ := ctlOptions(d, newPlanCtl(f))
		_, stop := start(t, d, opts)
		sleepTo(t0, 2*time.Minute)
		end := time.Now()
		stop()

		ops := before(d.allOps(), end)
		takes := writeTimes(controlLog(ops), "point 1")
		if len(takes) != 2 {
			t.Fatalf("%d takes, want 2", len(takes))
		}
		if gap := takes[1].Sub(takes[0]); !within(gap, 30*time.Second, time.Second) {
			t.Errorf("second take %v after the first, want at the 30 s floor's expiry", gap)
		}
		assertTakesConfirmed(t, ops, f)
		assertControlInvariants(t, ops, wantOf(f))
	})
}

// runHold runs a poller over d with plan f for dur and returns the ops,
// the snapshot before the stop and the log buffer.
func runHold(t *testing.T, d *fakeDevice, f func(time.Time) Want, dur time.Duration) ([]opRec, *telemetry.Snapshot, *syncBuffer) {
	t.Helper()
	t0 := time.Now()
	opts, buf := ctlOptions(d, newPlanCtl(f))
	p, stop := start(t, d, opts)
	sleepTo(t0, dur)
	snap := p.Snapshot()
	end := time.Now()
	stop()
	return before(d.allOps(), end), snap, buf
}

// assertFaultWithin checks that the hold ended in fault after at most
// maxTakes control point writes of 1, with one fault logged.
func assertFaultWithin(t *testing.T, ops []opRec, snap *telemetry.Snapshot, buf *syncBuffer, maxTakes int) {
	t.Helper()
	takes := writeTimes(controlLog(ops), "point 1")
	if len(takes) == 0 || len(takes) > maxTakes {
		t.Errorf("%d takes in 30 minutes, want 1 to %d before the fault", len(takes), maxTakes)
	}
	if c := snap.Control; c.State != telemetry.ControlFault {
		t.Errorf("Control = %+v, want fault", c)
	}
	if n := len(buf.lines("control fault")); n != 1 {
		t.Errorf("%d control fault lines, want 1", n)
	}
}

func TestControlLatePointFaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.pointSticks = false
		d.onWrite = func(addr, value uint16) {
			if addr != stream.AddrControlPoint {
				return
			}
			time.AfterFunc(time.Second, func() {
				d.sim.Write(addr, value)
				if value == 1 {
					time.AfterFunc(15*time.Second, func() { d.sim.Write(addr, 0) })
				}
			})
		}
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		ops, snap, buf := runHold(t, d, f, 30*time.Minute)
		assertFaultWithin(t, ops, snap, buf, 3)
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlRepeatedDropsFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.onWrite = func(addr, value uint16) {
			if addr == stream.AddrControlPoint && value == 1 {
				time.AfterFunc(20*time.Second, func() { d.sim.Write(addr, 0) })
			}
		}
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		ops, snap, buf := runHold(t, d, f, 30*time.Minute)
		assertFaultWithin(t, ops, snap, buf, 3)
		if n := len(writeTimes(controlLog(ops), "point 1")); n != 3 {
			t.Errorf("%d takes, want the take and two retakes", n)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

func TestControlDropAfterResumeCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		f := window(0x101, 200, t0, t0.Add(time.Hour))
		opts, buf := ctlOptions(d, newPlanCtl(f))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		d.set(func(d *fakeDevice) { d.script[fastStarts[0]] = []outcome{{eof: true}} })
		sleepTo(t0, 2*time.Minute)
		if code := d.sim.Write(stream.AddrControlPoint, 0); code != 0 {
			t.Fatalf("sim.Write: exception %d", code)
		}
		sleepTo(t0, 3*time.Minute)
		c := p.Snapshot().Control
		stop()

		lines := buf.lines("control write failed")
		if len(lines) != 1 || !strings.Contains(lines[0], "register=control_point") || c.WriteFailures != 1 {
			t.Errorf("control write failed lines = %q, WriteFailures %d; want the drop after the resume counted once", lines, c.WriteFailures)
		}
	})
}

func TestControlTargetNotKeptDuringTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.onWrite = func(addr, _ uint16) {
			if addr == stream.AddrBatteryTargetPower {
				time.AfterFunc(60*time.Millisecond, func() { d.sim.Write(addr, 0) })
			}
		}
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		ops, snap, buf := runHold(t, d, f, 30*time.Minute)

		log := controlLog(ops)
		if n := countDesc(log, "target 200"); n != 3 {
			t.Errorf("%d target writes in 30 minutes, want the first and 2 rewrites: %v", n, descs(log))
		}
		if n := countDesc(log, "point 1"); n != 0 {
			t.Errorf("%d takes, want none over an unconfirmed target", n)
		}
		changed := buf.lines("control target changed by device")
		if len(changed) != 3 {
			t.Errorf("control target changed lines = %q, want 3 (two rewrites and the give-up)", changed)
		}
		for _, l := range changed {
			if !hasAll(l, "level=WARN", "want_w=200", "got_w=0") {
				t.Errorf("control target changed line %q", l)
			}
		}
		if c := snap.Control; c.State != telemetry.ControlIdle || c.Reason != "target not held" || c.WriteFailures != 0 {
			t.Errorf("Control = %+v, want idle, \"target not held\", no failures", c)
		}
		if n := len(buf.lines("control fault")); n != 0 {
			t.Errorf("%d control fault lines, want none", n)
		}
		assertControlInvariants(t, ops, wantOf(f))
	})
}

// TestControlRetryThenTargetNotKept bounds a target that fails once, is
// acknowledged on its retry and then never reads back as written: the
// window gets at most 4 target writes (the failed one, its retry and two
// floored rewrites), then is given up without a fault.
func TestControlRetryThenTargetNotKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrBatteryTargetPower] = []outcome{{exc: 4}} })
		d.onWrite = func(addr, _ uint16) {
			if addr == stream.AddrBatteryTargetPower {
				time.AfterFunc(60*time.Millisecond, func() { d.sim.Write(addr, 0) })
			}
		}
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		ops, snap, buf := runHold(t, d, f, 30*time.Minute)

		log := controlLog(ops)
		if n := countDesc(log, "target 200 failed"); n != 1 {
			t.Fatalf("%d failed target writes, want the scripted 1: %v", n, descs(log))
		}
		acked := writeTimes(log, "target 200")
		if len(acked) != 3 {
			t.Errorf("%d acknowledged target writes in the window, want the retry and 2 rewrites (4 writes in all): %v", len(acked), descs(log))
		}
		assertSpacing(t, "acknowledged target writes", acked, 30*time.Second)
		if n := countDesc(log, "point 1"); n != 0 {
			t.Errorf("%d takes, want none over an unconfirmed target", n)
		}
		if c := snap.Control; c.State != telemetry.ControlIdle || c.Reason != "target not held" || c.WriteFailures != 1 {
			t.Errorf("Control = %+v, want idle, \"target not held\", 1 failure", c)
		}
		if n := len(buf.lines("control fault")); n != 0 {
			t.Errorf("%d control fault lines, want none", n)
		}
	})
}

func TestControlRewriteCapWhenTargetMatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(stoppedWords(0, 200))
		d.onWrite = func(addr, value uint16) {
			if (addr == stream.AddrControlPoint && value == 1) || (addr == stream.AddrBatteryTargetPower && int16(value) == 200) {
				time.AfterFunc(31*time.Second, func() { d.sim.Write(stream.AddrBatteryTargetPower, 100) })
			}
		}
		t0 := time.Now()
		f := window(0x101, 200, t0.Add(10*time.Second), t0.Add(time.Hour))
		ops, snap, buf := runHold(t, d, f, 10*time.Minute)

		log := controlLog(ops)
		if countDesc(log, "point 1") != 1 {
			t.Fatalf("control requests = %v, want one take over the matching target", descs(log))
		}
		if n := countDesc(log, "target 200"); n != 2 {
			t.Errorf("%d target writes after the take, want 2 rewrites: %v", n, descs(log))
		}
		if c := snap.Control; c.LastReleaseReason != telemetry.ReleaseTargetNotHeld || c.Reason != "target not held" {
			t.Errorf("Control = %+v, want released with target_not_held", c)
		}
		if n := len(buf.lines("control target changed by device")); n != 3 {
			t.Errorf("%d control target changed lines, want 3", n)
		}
	})
}

func TestControlReleaseReasonKeptOnRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(mockdevice.Synthetic())
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(window(0x101, 200, t0, t0.Add(2*time.Minute))))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		d.set(func(d *fakeDevice) { d.wscript[stream.AddrControlPoint] = []outcome{{exc: 4}} })
		sleepTo(t0, 3*time.Minute)
		c := p.Snapshot().Control
		stop()

		log := controlLog(d.allOps())
		if firstIndex(log, "point 0 failed") < 0 || firstIndex(log, "point 0") < 0 {
			t.Fatalf("control requests = %v, want a failed release and its retry", descs(log))
		}
		if c.LastReleaseReason != telemetry.ReleaseWindowEnded {
			t.Errorf("LastReleaseReason = %q, want window_ended", c.LastReleaseReason)
		}
		if rels := buf.lines("control release"); len(rels) != 1 || !strings.Contains(rels[0], "reason=window_ended") {
			t.Errorf("control release lines = %q, want one with reason=window_ended", rels)
		}
	})
}

func TestControlOwedReasonSurvivesReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFake(t).withSim(stoppedWords(1, -150))
		d.wscript[stream.AddrControlPoint] = []outcome{{eof: true}}
		t0 := time.Now()
		opts, buf := ctlOptions(d, newPlanCtl(noPlan))
		p, stop := start(t, d, opts)
		sleepTo(t0, time.Minute)
		c := p.Snapshot().Control
		stop()

		if c.LastReleaseReason != telemetry.ReleaseStartUp {
			t.Errorf("LastReleaseReason = %q, want start_up (owed before the reconnect)", c.LastReleaseReason)
		}
		if rels := buf.lines("control release"); len(rels) != 1 || !strings.Contains(rels[0], "reason=start_up") {
			t.Errorf("control release lines = %q, want one with reason=start_up", rels)
		}
		if s := p.Snapshot(); s.Link.Reconnects() < 1 {
			t.Errorf("Reconnects = %d, want the lost release to reconnect", s.Link.Reconnects())
		}
	})
}
