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
			mem:  memory{started: true, retryAt: now.Add(5 * time.Second), failed: failedTarget},
			wake: now.Add(5 * time.Second)},
		{name: "retry scope", rb: readback{1, 0},
			mem: memory{started: true, acted: w1, retryAt: now.Add(5 * time.Second), failed: failedTarget},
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
