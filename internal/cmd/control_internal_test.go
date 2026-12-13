package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/control"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mockdevice"
	"github.com/gsdevme/ecoflow-stream-manager/internal/poller"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

// write is one WriteRegister call.
type write struct{ addr, value uint16 }

// recordingWriter records every write it is given and accepts it.
type recordingWriter struct {
	mu     sync.Mutex
	writes []write
}

func (w *recordingWriter) WriteRegister(_ context.Context, addr, value uint16) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, write{addr, value})
	return nil
}

// word returns w as the register word of a signed target.
func word(w int16) uint16 { return uint16(w) }

func TestControlConnRefuses(t *testing.T) {
	over, under, limit := int16(2550), int16(-2550), int16(-2500)
	refused := []write{
		{40536, 10},
		{45651, 0},
		{stream.AddrControlPoint, 2},
		{stream.AddrHeartbeat, 0},
		{stream.AddrBatteryTargetPower, word(over)},
		{stream.AddrBatteryTargetPower, word(under)},
	}
	forwarded := []write{
		{stream.AddrControlPoint, 0},
		{stream.AddrControlPoint, 1},
		{stream.AddrHeartbeat, 1},
		{stream.AddrBatteryTargetPower, word(limit)},
	}
	rw := &recordingWriter{}
	c := controlConn{w: rw}
	for _, w := range refused {
		if err := c.WriteRegister(t.Context(), w.addr, w.value); !errors.Is(err, errNotWritable) || !errors.Is(err, poller.ErrWriteRefused) {
			t.Errorf("WriteRegister(%d, %d) = %v, want errNotWritable wrapping poller.ErrWriteRefused", w.addr, w.value, err)
		}
	}
	if len(rw.writes) != 0 {
		t.Fatalf("refused writes reached the writer: %v", rw.writes)
	}
	for _, w := range forwarded {
		if err := c.WriteRegister(t.Context(), w.addr, w.value); err != nil {
			t.Errorf("WriteRegister(%d, %d) = %v, want nil", w.addr, w.value, err)
		}
	}
	if !slices.Equal(rw.writes, forwarded) {
		t.Errorf("forwarded = %v, want %v", rw.writes, forwarded)
	}
}

func TestControlDialFuncWrites(t *testing.T) {
	mock := mockdevice.New(mockdevice.Synthetic())
	addr, err := mock.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mock.Close() })
	conn, err := controlDialFunc(addr, 1, time.Second)(t.Context())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	w, ok := conn.(poller.RegisterWriter)
	if !ok {
		t.Fatalf("controlDialFunc returned %T, which cannot write", conn)
	}
	if err := w.WriteRegister(t.Context(), stream.AddrControlPoint, 1); err != nil {
		t.Fatalf("WriteRegister: %v", err)
	}
	if got := mock.Control().Point; got != 1 {
		t.Errorf("mock control point = %d, want 1", got)
	}
	if _, err := conn.ReadHolding(t.Context(), stream.AddrControlPoint, 2); err != nil {
		t.Errorf("ReadHolding: %v", err)
	}
	if err := w.WriteRegister(t.Context(), 40536, 10); !errors.Is(err, errNotWritable) {
		t.Errorf("WriteRegister(40536) = %v, want errNotWritable", err)
	}
}

func TestControlDialFuncReturnsNilConnOnError(t *testing.T) {
	addr := closedAddr(t)
	conn, err := controlDialFunc(addr, 1, time.Second)(t.Context())
	if err == nil {
		t.Fatal("err = nil, want a dial error")
	}
	if conn != nil {
		t.Errorf("conn = %#v, want a nil poller.Conn", conn)
	}
	assertNoAddress(t, err.Error(), addr)
}

func TestStoreControllerAdapts(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	s := control.NewStore(control.DefaultLimits(1000, 800))
	s.CloseRecovery(now)
	if _, _, err := s.Command([]byte(`{"windows":[{"mode":"discharge","power":400,"until":"2026-12-13T13:00:00Z"},{"mode":"charge","power":200,"from":"2026-12-13T14:00:00Z","until":"2026-12-13T15:00:00Z"}]}`), now); err != nil {
		t.Fatalf("Command: %v", err)
	}
	var c poller.Controller = storeController{s}
	for _, at := range []time.Time{now, now.Add(90 * time.Minute), now.Add(4 * time.Hour)} {
		cw, pw := s.Want(at), c.Want(at)
		want := poller.Want{Hold: cw.Hold, TargetW: cw.TargetW, Window: cw.Window, Until: cw.Until, Next: cw.Next}
		if pw != want {
			t.Errorf("Want(%v) = %+v, want %+v", at, pw, want)
		}
	}
	if got := c.Want(now); !got.Hold || got.TargetW != -400 || got.Window == 0 || !got.Until.Equal(now.Add(time.Hour)) {
		t.Errorf("Want(now) = %+v, want a -400 W hold until 13:00", got)
	}
	if c.Changed() != s.Changed() {
		t.Error("Changed is not the store's channel")
	}
}

// snapSource serves one snapshot.
type snapSource struct{ snap *telemetry.Snapshot }

func (s snapSource) Snapshot() *telemetry.Snapshot { return s.snap }

func TestPlanDocumentWaitsForRecovery(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	snap := telemetrytest.Snapshot(t, now, nil)
	since, released := now.Add(-time.Minute), now.Add(-2*time.Minute)
	snap.Control = telemetry.Control{
		Enabled:           true,
		State:             telemetry.ControlIdle,
		Since:             since,
		LastReleaseReason: telemetry.ReleaseStartUp,
		LastReleaseAt:     released,
	}
	s := control.NewStore(control.DefaultLimits(1000, 800))
	doc := planDocument(s, snapSource{snap})
	if b, ok := doc(now); ok || b != nil {
		t.Errorf("pending: planDocument = %q, %v; want nil, false", b, ok)
	}
	s.Unavailable(now)
	if b, ok := doc(now); ok || b != nil {
		t.Errorf("unavailable: planDocument = %q, %v; want nil, false", b, ok)
	}
	if !s.CloseRecovery(now) {
		t.Fatal("CloseRecovery did not close")
	}
	b, ok := doc(now)
	if !ok {
		t.Fatal("closed: planDocument not ok")
	}
	var got struct {
		Control struct {
			State             string  `json:"state"`
			Since             string  `json:"since"`
			LastReleaseReason *string `json:"last_release_reason"`
			LastReleaseAt     *string `json:"last_release_at"`
		} `json:"control"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	c := got.Control
	if c.State != "idle" || c.Since != since.Format(time.RFC3339) {
		t.Errorf("control state, since = %q, %q; want idle, %s", c.State, c.Since, since.Format(time.RFC3339))
	}
	if c.LastReleaseReason == nil || *c.LastReleaseReason != "start_up" ||
		c.LastReleaseAt == nil || *c.LastReleaseAt != released.Format(time.RFC3339) {
		t.Errorf("last release = %v, %v; want start_up at %s", c.LastReleaseReason, c.LastReleaseAt, released.Format(time.RFC3339))
	}
	want, err := control.Document(s.View(now), runtimeOf(snap.Control))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b, want) {
		t.Errorf("planDocument = %s, want %s", b, want)
	}
}

func TestControlStatusAdapter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		time.Sleep(time.Until(now))
		s := control.NewStore(control.DefaultLimits(1000, 800))
		s.CloseRecovery(now)
		if _, _, err := s.Command([]byte(`{"windows":[{"mode":"discharge","power":400,"until":"2026-12-13T13:00:00Z"},{"mode":"charge","power":200,"from":"2026-12-13T14:00:00Z","until":"2026-12-13T15:00:00Z"}]}`), now); err != nil {
			t.Fatalf("Command: %v", err)
		}
		rejectedAt := now.Add(time.Minute)
		_, _, rej := s.Command([]byte(`{"windows":[{"mode":"idle","power":400,"until":"2026-12-13T13:00:00Z"}]}`), rejectedAt)
		if rej == nil {
			t.Fatal("Command accepted mode idle")
		}
		time.Sleep(2 * time.Minute)

		got := controlStatus(s)()
		active := server.ControlWindow{Mode: "discharge", PowerW: 400, From: now, Until: now.Add(time.Hour)}
		want := server.ControlStatus{
			Recovery:   "none",
			Revision:   s.View(now).Plan.Revision,
			Source:     "command",
			AcceptedAt: now,
			Windows: []server.ControlWindow{
				active,
				{Mode: "charge", PowerW: 200, From: now.Add(2 * time.Hour), Until: now.Add(3 * time.Hour)},
			},
			Active:          &active,
			LastRejection:   rej.Error(),
			LastRejectionAt: rejectedAt,
			MaxChargeW:      1000,
			MaxDischargeW:   800,
		}
		if want.Revision == 0 {
			t.Fatal("accepted plan has revision 0")
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("controlStatus =\n%+v\nwant\n%+v", got, want)
		}
	})
}

func TestRuntimeOf(t *testing.T) {
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	got := runtimeOf(telemetry.Control{State: telemetry.ControlHolding, Since: at, LastReleaseReason: telemetry.ReleaseFault, LastReleaseAt: at.Add(time.Second)})
	want := control.Runtime{State: "holding", Since: at, LastReleaseReason: "fault", LastReleaseAt: at.Add(time.Second)}
	if got != want {
		t.Errorf("runtimeOf = %+v, want %+v", got, want)
	}
}
