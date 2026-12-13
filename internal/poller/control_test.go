package poller

import (
	"slices"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	w1 := Want{Hold: true, TargetW: 200, Window: 0x101, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	w2 := Want{Hold: true, TargetW: -400, Window: 0x102, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	w3 := Want{Hold: true, TargetW: 400, Window: 0x102, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	ended := w1
	ended.Until = now.Add(-time.Second)
	failedTarget := ctlOp{kind: opTarget, value: 200, window: 0x101, targetW: 200}

	read := ctlOp{kind: opRead}
	target := func(w Want) ctlOp {
		return ctlOp{kind: opTarget, value: uint16(w.TargetW), window: w.Window, targetW: w.TargetW}
	}
	take := func(w Want) ctlOp {
		return ctlOp{kind: opPoint, value: 1, window: w.Window, targetW: w.TargetW}
	}
	release := func(w Want, r telemetry.ReleaseReason) ctlOp {
		return ctlOp{kind: opPoint, value: 0, window: w.Window, targetW: w.TargetW, reason: r}
	}
	beat := func(w Want) ctlOp {
		return ctlOp{kind: opHeartbeat, value: 1, window: w.Window, targetW: w.TargetW}
	}

	tests := []struct {
		name  string
		rb    readback
		w     Want
		mem   memory
		ops   []ctlOp
		wake  time.Time             // zero: not checked
		check func(m memory) string // "" when memory after is as expected
	}{
		{name: "start-up clears", rb: readback{1, -150}, mem: memory{releaseOwed: true},
			ops: []ctlOp{release(Want{}, telemetry.ReleaseStartUp), read}},
		{name: "start-up clears matching registers", rb: readback{1, 200}, w: w1, mem: memory{releaseOwed: true},
			ops: []ctlOp{release(w1, telemetry.ReleaseStartUp), read}},
		{name: "start-up point 0", rb: readback{0, 0}, mem: memory{releaseOwed: true},
			check: func(m memory) string {
				if m.releaseOwed || !m.started {
					return "want releaseOwed false and started"
				}
				return ""
			}},
		{name: "start-up point 0, window open", rb: readback{0, 0}, w: w1, mem: memory{releaseOwed: true},
			ops: []ctlOp{target(w1), read},
			check: func(m memory) string {
				if m.releaseOwed {
					return "want releaseOwed false"
				}
				return ""
			}},
		{name: "idle", rb: readback{0, 0}, w: Want{Next: now.Add(10 * time.Hour)}, mem: memory{started: true},
			wake: now.Add(maxControlWake)},
		{name: "take: target first", rb: readback{0, 0}, w: w1, mem: memory{started: true},
			ops: []ctlOp{target(w1), read},
			check: func(m memory) string {
				if m.lastWrittenTarget != 0 || m.targetWindow != 0 {
					return "decide set lastWrittenTarget; only the session may"
				}
				return ""
			}},
		{name: "retry not due", rb: readback{0, 0}, w: w1,
			mem:  memory{started: true, retryAt: now.Add(5 * time.Second), failed: failedTarget, retrying: true},
			wake: now.Add(5 * time.Second)},
		{name: "retry scope", rb: readback{1, 0},
			mem: memory{started: true, acted: w1, retryAt: now.Add(5 * time.Second), failed: failedTarget, retrying: true},
			ops: []ctlOp{release(Want{}, telemetry.ReleasePlanChanged), read}},
		{name: "take: point once target read", rb: readback{0, 200}, w: w1, mem: memory{started: true},
			ops: []ctlOp{take(w1), read}},
		{name: "hold: heartbeat due", rb: readback{1, 200}, w: w1,
			mem: memory{started: true, acted: w1, lastHeartbeat: now.Add(-20 * time.Second)},
			ops: []ctlOp{beat(w1)}, wake: now.Add(20 * time.Second)},
		{name: "hold: heartbeat not due", rb: readback{1, 200}, w: w1,
			mem:  memory{started: true, acted: w1, lastHeartbeat: now.Add(-5 * time.Second)},
			wake: now.Add(15 * time.Second)},
		{name: "hold: plan changed target", rb: readback{1, 200}, w: w2,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101},
			ops: []ctlOp{{kind: opTarget, value: 0xFE70, window: 0x102, targetW: -400}, read}},
		{name: "touching handover", rb: readback{1, 200}, w: w3,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101},
			ops: []ctlOp{target(w3), read}},
		{name: "window ended", rb: readback{1, 200}, mem: memory{started: true, acted: ended},
			ops: []ctlOp{release(Want{}, telemetry.ReleaseWindowEnded), read}},
		{name: "cancel", rb: readback{1, 200}, mem: memory{started: true, acted: w1},
			ops: []ctlOp{release(Want{}, telemetry.ReleasePlanChanged), read}},
		{name: "reconnect resume", rb: readback{1, 200}, w: w1,
			mem: memory{started: true, reconnected: true, acted: w1, lastHeartbeat: now.Add(-25 * time.Second)},
			ops: []ctlOp{beat(w1)},
			check: func(m memory) string {
				if m.reconnected {
					return "want reconnected false"
				}
				return ""
			}},
		{name: "reconnect resume, not due", rb: readback{1, 200}, w: w1,
			mem:  memory{started: true, reconnected: true, acted: w1, lastHeartbeat: now.Add(-5 * time.Second)},
			wake: now.Add(15 * time.Second)},
		{name: "reconnect mismatch", rb: readback{1, -150}, w: w1, mem: memory{started: true, reconnected: true},
			ops: []ctlOp{release(w1, telemetry.ReleaseStaleOverride), read}},
		{name: "reconnect, no plan", rb: readback{1, 200}, mem: memory{started: true, reconnected: true},
			ops: []ctlOp{release(Want{}, telemetry.ReleaseStaleOverride), read}},
		{name: "verify shows 0", rb: readback{0, 200}, mem: memory{releaseOwed: true},
			check: func(m memory) string {
				if m.releaseOwed {
					return "want releaseOwed false"
				}
				return ""
			}},
		{name: "point 0 settles unknown", rb: readback{0, 200}, mem: memory{started: true, reconnected: true, pointUnknown: true},
			check: func(m memory) string {
				if m.pointUnknown {
					return "want pointUnknown false"
				}
				return ""
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mem
			ops, wake := decide(tt.rb, tt.w, &m, now)
			if !slices.Equal(ops, tt.ops) {
				t.Errorf("ops = %+v, want %+v", ops, tt.ops)
			}
			if !tt.wake.IsZero() && !wake.Equal(tt.wake) {
				t.Errorf("wake = now%+v, want now%+v", wake.Sub(now), tt.wake.Sub(now))
			}
			if wake.After(now.Add(maxControlWake)) {
				t.Errorf("wake = now%+v, beyond the %v cap", wake.Sub(now), maxControlWake)
			}
			if tt.check != nil {
				if msg := tt.check(m); msg != "" {
					t.Errorf("memory after: %s (%+v)", msg, m)
				}
			}
		})
	}
}

func TestDecideFloors(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	w1 := Want{Hold: true, TargetW: 200, Window: 0x101, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	w1b := Want{Hold: true, TargetW: -400, Window: 0x101, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	w2 := Want{Hold: true, TargetW: -400, Window: 0x102, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	read := ctlOp{kind: opRead}
	failedTarget := ctlOp{kind: opTarget, value: 200, window: 0x101, targetW: 200}

	tests := []struct {
		name  string
		rb    readback
		w     Want
		mem   memory
		ops   []ctlOp
		wake  time.Time
		check func(m memory) string
	}{
		{name: "target floor", rb: readback{1, 200}, w: w1b,
			mem:  memory{started: true, acted: w1, lastTargetWrite: now.Add(-10 * time.Second), lastWrittenTarget: 200, targetWindow: 0x101},
			wake: now.Add(20 * time.Second)},
		{name: "take floor", rb: readback{0, 200}, w: w1,
			mem:  memory{started: true, acted: w1, firstTakeDone: true, lastTake: now.Add(-10 * time.Second)},
			wake: now.Add(20 * time.Second)},
		{name: "first take not held back", rb: readback{0, 200}, w: w1,
			mem: memory{started: true, acted: w1},
			ops: []ctlOp{{kind: opPoint, value: 1, window: 0x101, targetW: 200}, read},
			check: func(m memory) string {
				if !m.lastTake.IsZero() || m.firstTakeDone {
					return "decide set lastTake; only the session may, after an acknowledged write"
				}
				return ""
			}},
		{name: "target write not counted by decide", rb: readback{0, 0}, w: w1,
			mem: memory{started: true, acted: w1},
			ops: []ctlOp{{kind: opTarget, value: 200, window: 0x101, targetW: 200}, read},
			check: func(m memory) string {
				if !m.lastTargetWrite.IsZero() {
					return "decide set lastTargetWrite; only the session may, after an acknowledged write"
				}
				return ""
			}},
		{name: "release never waits", rb: readback{1, 200},
			mem: memory{started: true, acted: w1, firstTakeDone: true, lastTake: now.Add(-time.Second), lastTargetWrite: now.Add(-time.Second)},
			ops: []ctlOp{{kind: opPoint, value: 0, reason: telemetry.ReleasePlanChanged}, read}},
		{name: "retry waits for retryAt, not the floor", rb: readback{0, 0}, w: w1,
			mem: memory{started: true, acted: w1, lastTargetWrite: now.Add(-10 * time.Second), retryAt: now, failed: failedTarget, retries: 1, retrying: true},
			ops: []ctlOp{failedTarget, read}},
		{name: "fault holds the window", rb: readback{0, 0}, w: w1,
			mem: memory{started: true, acted: w1, inFault: true, faultWindow: 0x101, streak: 3},
			check: func(m memory) string {
				if !m.inFault {
					return "want the fault kept while the window is unchanged"
				}
				return ""
			}},
		{name: "fault releases", rb: readback{1, 200}, w: w1,
			mem: memory{started: true, acted: w1, inFault: true, faultWindow: 0x101, releaseOwed: true, owedReason: telemetry.ReleaseFault},
			ops: []ctlOp{{kind: opPoint, value: 0, window: 0x101, targetW: 200, reason: telemetry.ReleaseFault}, read}},
		{name: "window change clears the fault", rb: readback{0, 0}, w: w2,
			mem: memory{started: true, acted: w1, inFault: true, faultWindow: 0x101, streak: 3},
			ops: []ctlOp{{kind: opTarget, value: 0xFE70, window: 0x102, targetW: -400}, read},
			check: func(m memory) string {
				if m.inFault || m.streak != 0 {
					return "want the fault and streak cleared"
				}
				return ""
			}},
		{name: "device changed target: rewrite", rb: readback{1, 100}, w: w1,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101, lastTargetWrite: now.Add(-31 * time.Second)},
			ops: []ctlOp{{kind: opTarget, value: 200, window: 0x101, targetW: 200, changed: true}, read},
			check: func(m memory) string {
				if m.rewrites[0x101] != 1 {
					return "want one rewrite counted"
				}
				return ""
			}},
		{name: "device changed target: give up", rb: readback{1, 100}, w: w1,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101, rewrites: map[uint64]int{0x101: 2}},
			ops: []ctlOp{{kind: opPoint, value: 0, window: 0x101, targetW: 200, reason: telemetry.ReleaseTargetNotHeld, changed: true}, read},
			check: func(m memory) string {
				if m.gaveUp != 0x101 || m.inFault {
					return "want the window given up on, no fault"
				}
				return ""
			}},
		{name: "given up: no take", rb: readback{0, 100}, w: w1,
			mem: memory{started: true, acted: w1, gaveUp: 0x101}},
		{name: "fault cleared, release still owed", rb: readback{1, 200}, w: w2,
			mem: memory{started: true, acted: w1, inFault: true, faultWindow: 0x101, releaseOwed: true, owedReason: telemetry.ReleaseFault},
			ops: []ctlOp{{kind: opPoint, value: 0, window: 0x102, targetW: -400, reason: telemetry.ReleaseFault}, read}},
		{name: "release retry keeps its reason", rb: readback{1, 200},
			mem: memory{started: true, relReason: telemetry.ReleaseWindowEnded, retries: 1, retryAt: now,
				failed: ctlOp{kind: opPoint, value: 0, reason: telemetry.ReleaseWindowEnded}, retrying: true},
			ops: []ctlOp{{kind: opPoint, value: 0, reason: telemetry.ReleaseWindowEnded}, read}},
		{name: "owed fault release keeps its reason after a reconnect", rb: readback{1, 200}, w: w1,
			mem: memory{started: true, reconnected: true, acted: w1, releaseOwed: true, owedReason: telemetry.ReleaseFault},
			ops: []ctlOp{{kind: opPoint, value: 0, window: 0x101, targetW: 200, reason: telemetry.ReleaseFault}, read}},
		{name: "owed start-up release keeps its reason after a reconnect", rb: readback{1, -150}, w: w1,
			mem: memory{started: true, reconnected: true, releaseOwed: true, owedReason: telemetry.ReleaseStartUp},
			ops: []ctlOp{{kind: opPoint, value: 0, window: 0x101, targetW: 200, reason: telemetry.ReleaseStartUp}, read}},
		{name: "target not kept during a take: rewrite", rb: readback{0, 0}, w: w1,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101, lastTargetWrite: now.Add(-31 * time.Second)},
			ops: []ctlOp{{kind: opTarget, value: 200, window: 0x101, targetW: 200, changed: true}, read},
			check: func(m memory) string {
				if m.rewrites[0x101] != 1 || !m.changedNote {
					return "want one rewrite counted and noted"
				}
				return ""
			}},
		{name: "target not kept during a take: give up", rb: readback{0, 0}, w: w1,
			mem: memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101, rewrites: map[uint64]int{0x101: 2}},
			check: func(m memory) string {
				if m.gaveUp != 0x101 || m.inFault || !m.changedNote {
					return "want the window given up on and noted, no fault"
				}
				return ""
			}},
		{name: "device changed target: rewrite floored", rb: readback{1, 100}, w: w1,
			mem:  memory{started: true, acted: w1, lastWrittenTarget: 200, targetWindow: 0x101, lastTargetWrite: now.Add(-10 * time.Second)},
			wake: now.Add(20 * time.Second),
			check: func(m memory) string {
				if m.rewrites[0x101] != 0 {
					return "want no rewrite counted while held back"
				}
				return ""
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mem
			ops, wake := decide(tt.rb, tt.w, &m, now)
			if !slices.Equal(ops, tt.ops) {
				t.Errorf("ops = %+v, want %+v", ops, tt.ops)
			}
			if !tt.wake.IsZero() && !wake.Equal(tt.wake) {
				t.Errorf("wake = now%+v, want now%+v", wake.Sub(now), tt.wake.Sub(now))
			}
			if tt.check != nil {
				if msg := tt.check(m); msg != "" {
					t.Errorf("memory after: %s (%+v)", msg, m)
				}
			}
		})
	}
}

func TestMemoryFailure(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	beat := ctlOp{kind: opHeartbeat, value: 1, window: 0x101, targetW: 200}
	release := ctlOp{kind: opPoint, value: 0, window: 0x101, targetW: 200}
	m := memory{}
	for i, want := range []time.Duration{5 * time.Second, 10 * time.Second} {
		if m.failure(beat, now, true, false, "refused") {
			t.Fatalf("failure %d entered the fault", i+1)
		}
		if got := m.retryAt.Sub(now); got != want {
			t.Errorf("failure %d: retry in %v, want %v", i+1, got, want)
		}
	}
	if !m.failure(beat, now, true, false, "refused") {
		t.Fatal("third failure did not enter the fault")
	}
	if !m.inFault || m.faultWindow != 0x101 || m.faultErr != "refused" || !m.releaseOwed || m.owedReason != telemetry.ReleaseFault {
		t.Errorf("after the fault: %+v, want fault for 0x101 owing a fault release", m)
	}
	if m.failure(release, now, true, true, "refused") {
		t.Error("a failure in fault entered a second fault")
	}
	if got := m.retryAt.Sub(now); got != 5*time.Second || m.streak != 4 {
		t.Errorf("release failure: retry in %v, streak %d; want 5 s and 4", got, m.streak)
	}
	m.failure(ctlOp{kind: opPoint, value: 1, window: 0x101, targetW: 200}, now, false, false, "EOF")
	if m.streak != 5 || m.failed != release {
		t.Errorf("lost write: streak %d, failed %+v; want 5 and the release still owed its retry", m.streak, m.failed)
	}
}

func TestMemoryFailureForced(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	m := memory{}
	if !m.failure(ctlOp{kind: opPoint, value: 1, window: 0x101, targetW: 200}, now, true, true, "dropped") {
		t.Fatal("a forced failure did not enter the fault")
	}
	if !m.inFault || m.faultWindow != 0x101 || m.streak != 1 {
		t.Errorf("after a forced fault: %+v", m)
	}
}

func TestMemoryHeartbeatAck(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	beat := ctlOp{kind: opHeartbeat, value: 1, window: 0x101, targetW: 200}
	take := ctlOp{kind: opPoint, value: 1, window: 0x101, targetW: 200}

	m := memory{}
	m.failure(beat, now, true, false, "refused")
	m.heartbeatAck()
	if m.streak != 0 || m.failed != (ctlOp{}) {
		t.Errorf("heartbeat failure then ack: streak %d, failed %+v; want reset", m.streak, m.failed)
	}

	m = memory{}
	m.failure(take, now, true, false, "will not stick")
	m.failure(beat, now, true, false, "refused")
	m.heartbeatAck()
	if m.streak != 2 {
		t.Errorf("control point failure, heartbeat failure, ack: streak %d, want 2 (an ack resets only heartbeat failures)", m.streak)
	}
	m.succeeded()
	if m.streak != 0 {
		t.Errorf("after a verified write: streak %d, want 0", m.streak)
	}
}

func TestRetryDelay(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, d := range want {
		if got := retryDelay(i + 1); got != d {
			t.Errorf("retryDelay(%d) = %v, want %v", i+1, got, d)
		}
	}
}

// TestDecideKeepsStaleOverrideOwed checks that a release decided by the
// reconnect rule stays owed: if the release does not land, the next read
// (no longer the session's first) releases again rather than repairing the
// target and heartbeating.
func TestDecideKeepsStaleOverrideOwed(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	w1 := Want{Hold: true, TargetW: 200, Window: 0x101, Until: now.Add(time.Hour), Next: now.Add(time.Hour)}
	m := memory{started: true, reconnected: true, acted: w1}
	ops, _ := decide(readback{1, -150}, w1, &m, now)
	if len(ops) == 0 || ops[0].kind != opPoint || ops[0].value != 0 {
		t.Fatalf("first decision ops = %+v, want a release", ops)
	}
	ops, _ = decide(readback{1, -150}, w1, &m, now.Add(time.Second))
	want := []ctlOp{{kind: opPoint, value: 0, window: 0x101, targetW: 200, reason: telemetry.ReleaseStaleOverride}, {kind: opRead}}
	if !slices.Equal(ops, want) {
		t.Errorf("second decision ops = %+v, want %+v", ops, want)
	}
	ops, _ = decide(readback{0, -150}, w1, &m, now.Add(2*time.Second))
	if len(ops) == 0 || ops[0].kind != opTarget {
		t.Errorf("after the release read back as 0, ops = %+v, want a take starting with the target", ops)
	}
}
