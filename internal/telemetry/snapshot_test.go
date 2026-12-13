package telemetry_test

import (
	"slices"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// threeTiers returns tier statuses with a 5 s fast and 1 min slow interval,
// the fast tier last completed at lastFast.
func threeTiers(lastFast time.Time) []telemetry.TierStatus {
	return []telemetry.TierStatus{
		{Tier: stream.TierIdentity},
		{Tier: stream.TierFast, Interval: 5 * time.Second, LastComplete: lastFast},
		{Tier: stream.TierSlow, Interval: time.Minute},
	}
}

func TestReady(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	snap := func(identity bool, lastFast time.Time) *telemetry.Snapshot {
		return &telemetry.Snapshot{
			IdentityRead: identity,
			Tiers:        threeTiers(lastFast),
			Link:         telemetry.Link{State: telemetry.LinkBackoff, Connections: 3},
		}
	}
	for _, tc := range []struct {
		name   string
		s      *telemetry.Snapshot
		now    time.Time
		ok     bool
		reason string
	}{
		{"identity not read", snap(false, t0), t0, false, "identity not read"},
		{"fast never completed", snap(true, time.Time{}), t0, false, "fast tier never completed"},
		{"fresh, link in backoff", snap(true, t0), t0.Add(15 * time.Second), true, "ready"},
		{"stale", snap(true, t0), t0.Add(42*time.Second + 300*time.Millisecond), false, "fast tier stale 42s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, reason := tc.s.Ready(tc.now)
			if ok != tc.ok || reason != tc.reason {
				t.Errorf("Ready = %v, %q; want %v, %q", ok, reason, tc.ok, tc.reason)
			}
		})
	}
}

func TestStale(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	s := &telemetry.Snapshot{Tiers: threeTiers(now)}
	for _, tc := range []struct {
		name string
		r    telemetry.Raw
		want bool
	}{
		{"never read", telemetry.Raw{Tier: stream.TierFast}, false},
		{"identity a day old", telemetry.Raw{Tier: stream.TierIdentity, ReadAt: now.Add(-24 * time.Hour)}, false},
		{"fast exactly 3x", telemetry.Raw{Tier: stream.TierFast, ReadAt: now.Add(-15 * time.Second)}, false},
		{"fast just over 3x", telemetry.Raw{Tier: stream.TierFast, ReadAt: now.Add(-15*time.Second - time.Nanosecond)}, true},
		{"slow 3m1s", telemetry.Raw{Tier: stream.TierSlow, ReadAt: now.Add(-3*time.Minute - time.Second)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := s.Stale(tc.r, now); got != tc.want {
				t.Errorf("Stale = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSnapshotTier(t *testing.T) {
	s := &telemetry.Snapshot{Tiers: threeTiers(time.Time{})}
	if got := s.Tier(stream.TierSlow); got.Tier != stream.TierSlow || got.Interval != time.Minute {
		t.Errorf("Tier(slow) = %+v, want the slow status", got)
	}
	if got := s.Tier(stream.Tier(9)); got != (telemetry.TierStatus{}) {
		t.Errorf("Tier(9) = %+v, want zero", got)
	}
}

func TestLinkStateString(t *testing.T) {
	for s, want := range map[telemetry.LinkState]string{
		telemetry.LinkConnecting: "connecting",
		telemetry.LinkConnected:  "connected",
		telemetry.LinkBackoff:    "backoff",
		telemetry.LinkState(9):   "link_state(9)",
	} {
		if got := s.String(); got != want {
			t.Errorf("LinkState(%d).String() = %q, want %q", uint8(s), got, want)
		}
	}
}

func TestReadiness(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		identity bool
		now      time.Time
		ok       bool
		text     string
	}{
		{"ready", true, t0.Add(5 * time.Second), true, "ready"},
		{"identity not read", false, t0, false, "not ready: identity not read"},
		{"stale", true, t0.Add(42 * time.Second), false, "not ready: fast tier stale 42s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &telemetry.Snapshot{IdentityRead: tc.identity, Tiers: threeTiers(t0)}
			ok, text := s.Readiness(tc.now)
			if ok != tc.ok || text != tc.text {
				t.Errorf("Readiness = %v, %q; want %v, %q", ok, text, tc.ok, tc.text)
			}
		})
	}
}

func TestLinkReconnects(t *testing.T) {
	for connections, want := range map[int]int{0: 0, 1: 0, 2: 1, 7: 6} {
		if got := (telemetry.Link{Connections: connections}).Reconnects(); got != want {
			t.Errorf("Link{Connections: %d}.Reconnects() = %d, want %d", connections, got, want)
		}
	}
}

func TestSourceRows(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	var rows []telemetry.Raw
	for i, name := range []string{"system_soc", "grid_power", "system_fault_code_1", "system_fault_code_2", "serial_number"} {
		reg, ok := stream.ByName(name)
		if !ok {
			t.Fatalf("no register %q", name)
		}
		rows = append(rows, telemetry.Raw{Register: reg, Tier: stream.TierFast, ReadAt: t0.Add(time.Duration(i) * time.Second)})
	}
	s := &telemetry.Snapshot{Rows: rows}
	names := func(rows []telemetry.Raw) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.Register.Name)
		}
		return out
	}
	if got := names(s.SourceRows(&s.Reading.Battery.SOC)); !slices.Equal(got, []string{"system_soc"}) {
		t.Errorf("SourceRows(Battery.SOC) = %v, want [system_soc]", got)
	}
	if got := names(s.SourceRows(&s.Reading.Faults.SystemFaultCodes)); !slices.Equal(got, []string{"system_fault_code_1", "system_fault_code_2"}) {
		t.Errorf("SourceRows(Faults.SystemFaultCodes) = %v, want the two code rows present", got)
	}
	if got := s.SourceRows(&s.Reading.Inverter.FrequencyHz); len(got) != 0 {
		t.Errorf("SourceRows(Inverter.FrequencyHz) = %v, want none: its row is absent", names(got))
	}
	other := &telemetry.Reading{}
	if got := s.SourceRows(&other.Battery.SOC); len(got) != 0 {
		t.Errorf("SourceRows of another Reading's field = %v, want none", names(got))
	}
	if got := s.SourceRows(new(int64)); len(got) != 0 {
		t.Errorf("SourceRows of a stray pointer = %v, want none", names(got))
	}
}

func TestReleaseReasons(t *testing.T) {
	want := []telemetry.ReleaseReason{
		"window_ended", "plan_changed", "start_up", "stale_override", "fault", "target_not_held", "shutdown",
	}
	got := telemetry.ReleaseReasons()
	if !slices.Equal(got, want) {
		t.Fatalf("ReleaseReasons() = %v, want %v", got, want)
	}
	got[0] = "changed"
	if again := telemetry.ReleaseReasons(); !slices.Equal(again, want) {
		t.Errorf("ReleaseReasons() after modifying an earlier result = %v, want a fresh %v", again, want)
	}
}
