// Package telemetrytest builds [telemetry.Snapshot] values for tests from the
// mock device's synthetic installation. It is imported by tests only; no
// production package depends on it.
package telemetrytest

import (
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// Serial is the synthetic installation's made-up serial number; its device
// ID is telemetry.DeviceID(Serial).
const Serial = "ES22SYNTH0000001"

// Fast and slow tier intervals of every snapshot built here.
const (
	fastInterval = 5 * time.Second
	slowInterval = time.Minute
)

// Snapshot returns a ready snapshot of the synthetic installation with every
// block read at at: overrides replace register values by name before the
// words are decoded, each taking its register's type. The link is connected
// and every tier has completed one pass at at. Any failure ends the test.
func Snapshot(t testing.TB, at time.Time, overrides map[string]stream.Value) *telemetry.Snapshot {
	t.Helper()
	words := mockdevice.Synthetic()
	for name, v := range overrides {
		reg, ok := stream.ByName(name)
		if !ok {
			t.Fatalf("telemetrytest: no register %q", name)
		}
		v.Type = reg.Type
		encoded, err := stream.Encode(reg, v)
		if err != nil {
			t.Fatalf("telemetrytest: encode %s: %v", name, err)
		}
		for i, w := range encoded {
			words[stream.WireAddress(reg)+uint16(i)] = w
		}
	}
	plan := pollPlan(t)
	tbl := telemetry.NewTable(plan)
	for _, b := range plan {
		span := make([]uint16, b.Span.Count)
		for i := range span {
			span[i] = words[b.Span.Start+uint16(i)]
		}
		fields, err := stream.DecodeSpan(b.Span, span)
		if err != nil {
			t.Fatalf("telemetrytest: decode %v: %v", b.Span, err)
		}
		tbl.Update(fields, at)
	}
	rows := tbl.Rows()
	return &telemetry.Snapshot{
		At:           at,
		Rows:         rows,
		Reading:      telemetry.Build(rows),
		DeviceID:     tbl.DeviceID(),
		Tiers:        tiers(at, 1),
		IdentityRead: true,
		Link:         telemetry.Link{State: telemetry.LinkConnected, Since: at, Connections: 1},
	}
}

// NeverRead returns the snapshot of a poller that has read nothing yet:
// every row never read, an empty typed core, no device ID, no completed
// tier pass and the link still connecting.
func NeverRead(t testing.TB) *telemetry.Snapshot {
	t.Helper()
	rows := telemetry.NewTable(pollPlan(t)).Rows()
	return &telemetry.Snapshot{
		Rows:    rows,
		Reading: telemetry.Build(rows),
		Tiers:   tiers(time.Time{}, 0),
		Link:    telemetry.Link{State: telemetry.LinkConnecting},
	}
}

// pollPlan returns the stream poll plan, ending the test on error.
func pollPlan(t testing.TB) []stream.PollBlock {
	t.Helper()
	plan, err := stream.PollPlan()
	if err != nil {
		t.Fatalf("telemetrytest: poll plan: %v", err)
	}
	return plan
}

// tiers returns the identity, fast and slow tier statuses, each last
// completed at last after passes passes.
func tiers(last time.Time, passes int) []telemetry.TierStatus {
	return []telemetry.TierStatus{
		{Tier: stream.TierIdentity, LastComplete: last, Passes: passes},
		{Tier: stream.TierFast, Interval: fastInterval, LastComplete: last, Passes: passes},
		{Tier: stream.TierSlow, Interval: slowInterval, LastComplete: last, Passes: passes},
	}
}
