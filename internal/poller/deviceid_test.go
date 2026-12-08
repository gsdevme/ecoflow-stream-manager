package poller

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

func TestSnapshotCarriesDeviceID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		want := telemetry.DeviceID("ES22SYNTH0000001")
		d := newFake(t)
		p0, err := New(testOptions(d))
		if err != nil {
			t.Fatal(err)
		}
		if got := p0.Snapshot().DeviceID; got != "" {
			t.Fatalf("initial DeviceID = %q, want empty", got)
		}
		t0 := time.Now()
		p, stop := start(t, d, testOptions(d))
		sleepTo(t0, 2*time.Second)
		if got := p.Snapshot().DeviceID; got != want {
			t.Fatalf("DeviceID after the identity pass = %q, want %q", got, want)
		}
		d.set(func(d *fakeDevice) { d.perConn = 1 })
		sleepTo(t0, 90*time.Second)
		s := p.Snapshot()
		if s.Link.Connections < 2 || s.DeviceID != want {
			t.Errorf("after reconnects: connections %d, DeviceID %q; want ≥2 and %q", s.Link.Connections, s.DeviceID, want)
		}
		stop()
	})
}
