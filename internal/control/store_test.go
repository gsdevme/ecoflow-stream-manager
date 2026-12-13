package control

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func signalled(s *Store) bool {
	select {
	case <-s.Changed():
		return true
	default:
		return false
	}
}

func mustCommand(t *testing.T, s *Store, payload string, now time.Time) (accepted, changed bool) {
	t.Helper()
	accepted, changed, err := s.Command([]byte(payload), now)
	if err != nil {
		t.Fatalf("Command(%s) error = %v", payload, err)
	}
	return accepted, changed
}

func TestStoreCommandAcceptsAndReplaces(t *testing.T) {
	s := NewStore(testLimits())
	if w := s.Want(testNow); w != (Want{}) {
		t.Errorf("Want before recovery closes = %+v, want zero", w)
	}

	two := plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0)))
	if accepted, changed := mustCommand(t, s, two, testNow); !accepted || !changed {
		t.Errorf("Command = (%v, %v), want (true, true)", accepted, changed)
	}
	v := s.View(testNow)
	if !s.RecoveryClosed() || v.Recovery != RecoveryNone || v.Plan.Source != SourceCommand || v.Plan.Revision != 1 {
		t.Errorf("after command: closed %v, recovery %q, source %q, revision %d; want true, none, command, 1",
			s.RecoveryClosed(), v.Recovery, v.Plan.Source, v.Plan.Revision)
	}
	if !v.Plan.AcceptedAt.Equal(testNow) {
		t.Errorf("AcceptedAt = %v, want %v", v.Plan.AcceptedAt, testNow)
	}
	if len(v.Plan.Windows) != 2 || v.Plan.Windows[0].ID != 1<<8|1 || v.Plan.Windows[1].ID != 1<<8|2 {
		t.Errorf("windows = %+v, want IDs %d and %d", v.Plan.Windows, 1<<8|1, 1<<8|2)
	}

	mustCommand(t, s, plan(win("charge", "300", "", t13)), testNow)
	if rev := s.View(testNow).Plan.Revision; rev != 2 {
		t.Errorf("revision after a different command = %d, want 2", rev)
	}

	later := testNow.Add(time.Minute)
	accepted, changed, err := s.Command([]byte(plan(win("idle", "200", "", t13))), later)
	if accepted || changed {
		t.Errorf("rejected Command = (%v, %v), want (false, false)", accepted, changed)
	}
	if _, ok := errors.AsType[*Rejection](err); !ok {
		t.Fatalf("rejected Command error = %v (%T), want *Rejection", err, err)
	}
	v = s.View(later)
	if v.Plan.Revision != 2 {
		t.Errorf("revision after a rejection = %d, want 2", v.Plan.Revision)
	}
	if v.Rejected == nil || !v.Rejected.At.Equal(later) || v.Rejected.Reason != `window 1: mode "idle" is not charge or discharge` {
		t.Errorf("Rejected = %+v, want the rejection at %v", v.Rejected, later)
	}

	mustCommand(t, s, plan(win("charge", "500", "", t13)), later)
	if v := s.View(later); v.Rejected == nil {
		t.Error("a later accepted plan cleared Rejected")
	}
}

func TestStoreIdenticalResendKeepsRevision(t *testing.T) {
	s := NewStore(testLimits())
	payload := plan(win("charge", "200", "", t13))
	mustCommand(t, s, payload, testNow)
	before := s.View(testNow).Plan
	signalled(s)

	accepted, changed := mustCommand(t, s, payload, at(12, 10, 0))
	if !accepted || changed {
		t.Errorf("identical re-send = (%v, %v), want (true, false)", accepted, changed)
	}
	after := s.View(at(12, 10, 0)).Plan
	if after.Revision != before.Revision || after.Windows[0].ID != before.Windows[0].ID || !after.AcceptedAt.Equal(before.AcceptedAt) {
		t.Errorf("plan after re-send = %+v, want %+v", after, before)
	}
	if signalled(s) {
		t.Error("an identical re-send signalled Changed")
	}
}

func TestFractionalUntilSurvivesRecovery(t *testing.T) {
	payload := plan(win("charge", "200", "", "2026-12-13T13:00:00.5Z"), win("discharge", "400", "2026-12-13T15:00:00.25Z", "2026-12-13T16:00:00.75Z"))
	first := NewStore(testLimits())
	mustCommand(t, first, payload, testNow)
	doc, err := Document(first.View(testNow), Runtime{State: "idle", Since: testNow})
	if err != nil {
		t.Fatal(err)
	}

	restarted := NewStore(testLimits())
	later := at(12, 5, 0)
	if err := restarted.Recover(doc, later); err != nil {
		t.Fatalf("Recover error = %v", err)
	}
	before := restarted.View(later).Plan
	accepted, changed := mustCommand(t, restarted, payload, later)
	if !accepted || changed {
		t.Errorf("identical re-send after recovery = (%v, %v), want (true, false)", accepted, changed)
	}
	if after := restarted.View(later).Plan; after.Revision != before.Revision {
		t.Errorf("revision after the re-send = %d, want %d", after.Revision, before.Revision)
	}
}

func TestStoreResendInLastMinute(t *testing.T) {
	payload := plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0)))
	late := at(12, 59, 30)
	for _, tc := range []struct {
		name    string
		resend  string
		changed bool
		hold    bool
		windows int // windows in the plan after the command
	}{
		{"identical re-send", payload, false, true, 2},
		{"active window omitted", plan(win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0))), true, false, 1},
		{"active window changed", plan(win("charge", "300", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0))), true, false, 1},
		{"other window changed", plan(win("charge", "200", "", t13), win("discharge", "300", stamp(15, 0, 0), stamp(16, 0, 0))), true, true, 2},
		{"window added", plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0)), win("charge", "100", stamp(17, 0, 0), stamp(18, 0, 0))), true, true, 3},
		{"new window overlaps the active one", plan(win("charge", "200", "", t13), win("discharge", "400", stamp(12, 59, 45), stamp(16, 0, 0))), true, false, 1},
		{"cancel", plan(), true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore(testLimits())
			mustCommand(t, s, payload, testNow)
			signalled(s)
			before := s.View(late).Plan
			accepted, changed := mustCommand(t, s, tc.resend, late)
			if !accepted || changed != tc.changed {
				t.Errorf("Command at 12:59:30 = (%v, %v), want (true, %v)", accepted, changed, tc.changed)
			}
			want := s.Want(late)
			if want.Hold != tc.hold {
				t.Errorf("Want(12:59:30).Hold = %v, want %v", want.Hold, tc.hold)
			}
			if tc.hold && (want.TargetW != 200 || !want.Until.Equal(at(13, 0, 0))) {
				t.Errorf("Want(12:59:30) = %+v, want charge 200 W until 13:00:00", want)
			}
			after := s.View(late).Plan
			if len(after.Windows) != tc.windows {
				t.Errorf("plan windows = %+v, want %d", after.Windows, tc.windows)
			}
			if !tc.changed && (after.Revision != before.Revision || after.Windows[0].ID != before.Windows[0].ID || signalled(s)) {
				t.Errorf("plan after an identical re-send = %+v, want %+v unchanged and no signal", after, before)
			}
			if tc.changed && after.Revision != before.Revision+1 {
				t.Errorf("revision = %d, want %d", after.Revision, before.Revision+1)
			}
			if tc.changed && tc.hold && want.Window != after.Revision<<8|1 {
				t.Errorf("Want.Window = %d, want the carried window's new ID %d", want.Window, after.Revision<<8|1)
			}
		})
	}
}

// TestStoreCarriedWindowRunsToItsEnd follows the scenario of a changed plan
// accepted in an active window's last minute that re-sends it: the window
// holds to its until, then hands over to the gap, then to the new window.
func TestStoreCarriedWindowRunsToItsEnd(t *testing.T) {
	s := NewStore(testLimits())
	mustCommand(t, s, plan(win("charge", "200", "", t13)), testNow)
	mustCommand(t, s, plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0))), at(12, 59, 30))

	if w := s.Want(at(12, 59, 59)); !w.Hold || w.TargetW != 200 || !w.Next.Equal(at(13, 0, 0)) {
		t.Errorf("Want(12:59:59) = %+v, want charge 200 W until 13:00:00", w)
	}
	if w := s.Want(at(13, 0, 0)); w.Hold || !w.Next.Equal(at(15, 0, 0)) {
		t.Errorf("Want(13:00:00) = %+v, want no hold, next 15:00:00", w)
	}
	if w := s.Want(at(15, 0, 0)); !w.Hold || w.TargetW != -400 {
		t.Errorf("Want(15:00:00) = %+v, want discharge 400 W", w)
	}
	if v := s.View(at(12, 59, 30)); v.Active == nil || !v.Active.From.Equal(at(12, 59, 30)) || len(v.Windows) != 2 {
		t.Errorf("View(12:59:30) active %+v, windows %+v; want the carried window from 12:59:30 and two windows", v.Active, v.Windows)
	}
}

func TestStoreCancel(t *testing.T) {
	s := NewStore(testLimits())
	mustCommand(t, s, plan(win("charge", "200", "", t13)), testNow)
	signalled(s)

	if accepted, changed := mustCommand(t, s, `{"windows":[]}`, at(12, 5, 0)); !accepted || !changed {
		t.Errorf("cancel = (%v, %v), want (true, true)", accepted, changed)
	}
	v := s.View(at(12, 5, 0))
	if v.Plan.Revision != 2 || len(v.Plan.Windows) != 0 || len(v.Windows) != 0 {
		t.Errorf("after cancel: revision %d, windows %+v; want 2 and none", v.Plan.Revision, v.Plan.Windows)
	}
	if s.Want(at(12, 5, 0)).Hold {
		t.Error("Want holds after a cancel")
	}
	if !signalled(s) {
		t.Error("a cancel did not signal Changed")
	}
}

func TestStoreRecovery(t *testing.T) {
	valid := []byte(plan(win("charge", "200", "", t13)))
	other := []byte(plan(win("discharge", "400", "", t13)))
	overCap := []byte(plan(win("charge", "1020", "", t13)))
	ended := []byte(plan(win("charge", "200", "", stamp(11, 0, 0))))
	rejected := []byte(plan(win("idle", "200", "", t13)))

	tests := []struct {
		name     string
		events   func(t *testing.T, s *Store)
		recovery Recovery
		closed   bool
		source   Source
		revision uint64
	}{
		{"recovered", func(t *testing.T, s *Store) {
			if err := s.Recover(valid, testNow); err != nil {
				t.Fatalf("Recover error = %v", err)
			}
			if err := s.Recover(other, testNow); err != nil {
				t.Errorf("second Recover error = %v, want nil", err)
			}
		}, RecoveryRecovered, true, SourceRecovered, 1},
		{"command wins", func(t *testing.T, s *Store) {
			mustCommand(t, s, string(valid), testNow)
			if err := s.Recover(other, testNow); err != nil {
				t.Errorf("Recover after a command error = %v, want nil", err)
			}
		}, RecoveryNone, true, SourceCommand, 1},
		{"subscribed then timer", func(t *testing.T, s *Store) {
			s.Subscribed(testNow)
			if !s.CloseRecovery(testNow) {
				t.Error("first CloseRecovery = false, want true")
			}
			if s.CloseRecovery(testNow) {
				t.Error("second CloseRecovery = true, want false")
			}
		}, RecoveryNone, true, SourceNone, 0},
		{"unavailable then timer", func(_ *testing.T, s *Store) {
			s.Unavailable(testNow)
			s.CloseRecovery(testNow)
		}, RecoveryNone, true, SourceNone, 0},
		{"unavailable then granted", func(_ *testing.T, s *Store) {
			s.Unavailable(testNow)
			s.Subscribed(testNow)
		}, RecoveryPending, false, SourceNone, 0},
		{"unavailable then command", func(t *testing.T, s *Store) {
			s.Unavailable(testNow)
			mustCommand(t, s, string(valid), testNow)
		}, RecoveryNone, true, SourceCommand, 1},
		{"unavailable then retained plan", func(t *testing.T, s *Store) {
			s.Unavailable(testNow)
			if err := s.Recover(valid, testNow); err != nil {
				t.Fatalf("Recover error = %v", err)
			}
		}, RecoveryRecovered, true, SourceRecovered, 1},
		{"discarded", func(t *testing.T, s *Store) {
			if _, ok := errors.AsType[*Rejection](s.Recover(overCap, testNow)); !ok {
				t.Error("Recover(over cap) did not return a *Rejection")
			}
			if s.View(testNow).Rejected == nil {
				t.Error("discarded recovery not recorded as the rejection")
			}
			if w := s.Want(at(12, 30, 0)); w != (Want{}) {
				t.Errorf("Want after a discarded recovery = %+v, want zero", w)
			}
		}, RecoveryDiscarded, true, SourceNone, 0},
		{"only ended windows", func(t *testing.T, s *Store) {
			if err := s.Recover(ended, testNow); err != nil {
				t.Fatalf("Recover error = %v", err)
			}
		}, RecoveryRecovered, true, SourceNone, 0},
		{"rejected command while pending", func(_ *testing.T, s *Store) {
			_, _, _ = s.Command(rejected, testNow)
		}, RecoveryPending, false, SourceNone, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore(testLimits())
			tc.events(t, s)
			v := s.View(testNow)
			if v.Recovery != tc.recovery || s.RecoveryClosed() != tc.closed || v.Plan.Source != tc.source || v.Plan.Revision != tc.revision {
				t.Errorf("recovery %q, closed %v, source %q, revision %d; want %q, %v, %q, %d",
					v.Recovery, s.RecoveryClosed(), v.Plan.Source, v.Plan.Revision,
					tc.recovery, tc.closed, tc.source, tc.revision)
			}
		})
	}
}

func TestStoreWant(t *testing.T) {
	s := NewStore(testLimits())
	mustCommand(t, s, plan(
		win("charge", "200", "", t13),
		win("discharge", "400", t13, stamp(14, 0, 0)),
		win("charge", "0", stamp(15, 0, 0), stamp(16, 0, 0)),
	), testNow)
	id1, id2, id3 := uint64(1<<8|1), uint64(1<<8|2), uint64(1<<8|3)

	tests := []struct {
		now  time.Time
		want Want
	}{
		{at(12, 30, 0), Want{Hold: true, TargetW: 200, Window: id1, Until: at(13, 0, 0), Next: at(13, 0, 0)}},
		{at(13, 0, 0), Want{Hold: true, TargetW: -400, Window: id2, Until: at(14, 0, 0), Next: at(14, 0, 0)}},
		{at(14, 30, 0), Want{Next: at(15, 0, 0)}},
		{at(15, 30, 0), Want{Hold: true, TargetW: 0, Window: id3, Until: at(16, 0, 0), Next: at(16, 0, 0)}},
		{at(16, 0, 0), Want{}},
	}
	for _, tc := range tests {
		got := s.Want(tc.now)
		if got.Hold != tc.want.Hold || got.TargetW != tc.want.TargetW || got.Window != tc.want.Window ||
			!got.Until.Equal(tc.want.Until) || !got.Next.Equal(tc.want.Next) {
			t.Errorf("Want(%s) = %+v, want %+v", tc.now.Format(time.TimeOnly), got, tc.want)
		}
	}
}

func TestStoreChangedNonBlocking(t *testing.T) {
	s := NewStore(testLimits())
	mustCommand(t, s, plan(win("charge", "200", "", t13)), testNow)
	mustCommand(t, s, plan(win("charge", "300", "", t13)), testNow)
	mustCommand(t, s, `{"windows":[]}`, testNow)
	if !signalled(s) {
		t.Error("no Changed signal after three changes")
	}
	if signalled(s) {
		t.Error("a second Changed signal was buffered, want one")
	}
}

func TestStoreConcurrentUse(t *testing.T) {
	plans := [2]string{
		plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0))),
		plan(win("discharge", "300", "", stamp(12, 30, 0)), win("charge", "100", t13, stamp(14, 0, 0)), win("charge", "50", stamp(14, 0, 0), stamp(15, 0, 0))),
	}
	var wants [2][]Window
	for i, p := range plans {
		wants[i] = mustParse(t, p)
	}

	s := NewStore(testLimits())
	mustCommand(t, s, plans[0], testNow)

	const iterations = 1000
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range iterations {
			if _, _, err := s.Command([]byte(plans[i%2]), testNow); err != nil {
				t.Errorf("Command error = %v", err)
				return
			}
		}
	})
	wg.Go(func() {
		for range iterations {
			s.Want(at(12, 15, 0))
		}
	})
	wg.Go(func() {
		for range iterations {
			ws := s.View(testNow).Windows
			if !sameWindows(ws, wants[0]) && !sameWindows(ws, wants[1]) {
				t.Errorf("View windows %+v are neither plan whole", ws)
				return
			}
		}
	})
	wg.Go(func() {
		for range iterations {
			signalled(s)
		}
	})
	wg.Wait()
}
