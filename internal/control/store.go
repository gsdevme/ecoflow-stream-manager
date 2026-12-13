// The store: the current plan swapped atomically, the last rejection, the
// once-per-process recovery state, and Want(now) for the poller.

package control

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Want is what the plan asks of the device at an instant.
type Want struct {
	Hold    bool
	TargetW int16
	Window  uint64 // the active window's ID, 0 for none
	Until   time.Time
	Next    time.Time // the next instant Want changes, zero for none
}

// Recovery is the state of recovering the retained plan.
type Recovery string

// The recovery states. Recovered, none and discarded are closed.
const (
	RecoveryPending     Recovery = "pending"
	RecoveryRecovered   Recovery = "recovered"
	RecoveryNone        Recovery = "none"
	RecoveryDiscarded   Recovery = "discarded"
	RecoveryUnavailable Recovery = "unavailable"
)

// View is a copy of the store's state at an instant.
type View struct {
	Plan     Plan
	Windows  []Window // not yet ended at now
	Active   *Window
	Rejected *Rejection
	Recovery Recovery
	Limits   Limits
}

// Store holds the current plan, swapped atomically, the last rejection and
// the recovery state. Safe for concurrent use: Want reads only atomics, and
// every change happens under the mutex. Changed receives one value after any
// change that can change Want: a plan swap or recovery closing.
type Store struct {
	limits  Limits
	plan    atomic.Pointer[Plan]
	closed  atomic.Bool
	changed chan struct{}

	mu       sync.Mutex
	rejected *Rejection
	recovery Recovery
}

// NewStore returns a store with the empty plan (revision 0, source none) and
// recovery pending.
func NewStore(l Limits) *Store {
	s := &Store{limits: l, changed: make(chan struct{}, 1), recovery: RecoveryPending}
	s.plan.Store(&Plan{Source: SourceNone, Windows: []Window{}})
	return s
}

// Command applies a plan command. A rejection keeps the current plan and is
// recorded; an accepted plan replaces it unless identical (changed false) and
// closes an open recovery with RecoveryNone. err is a *Rejection.
func (s *Store) Command(payload []byte, now time.Time) (accepted, changed bool, err error) {
	windows, ending, r := parseCommand(payload, now, s.limits)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r != nil {
		s.rejected = r
		return false, false, r
	}
	changed = s.swap(windows, ending, SourceCommand, now)
	if s.closeAs(RecoveryNone) || changed {
		s.signal()
	}
	return true, changed, nil
}

// Recover applies the retained plan document while recovery is open and
// closes it, whatever the outcome; once closed it is a no-op returning nil.
// A failing plan is discarded and recorded as the rejection, which is
// returned as a *Rejection.
func (s *Store) Recover(payload []byte, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return nil
	}
	windows, ending, r := parseRecovered(payload, now, s.limits)
	if r != nil {
		s.rejected = r
		s.closeAs(RecoveryDiscarded)
		s.signal()
		return r
	}
	s.swap(windows, ending, SourceRecovered, now)
	s.closeAs(RecoveryRecovered)
	s.signal()
	return nil
}

// Subscribed records a fully granted subscribe: an unavailable recovery is
// pending again.
func (s *Store) Subscribed(_ time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery == RecoveryUnavailable {
		s.recovery = RecoveryPending
	}
}

// Unavailable records a refused subscribe while recovery is open.
func (s *Store) Unavailable(_ time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed.Load() {
		s.recovery = RecoveryUnavailable
	}
}

// CloseRecovery closes an open or unavailable recovery with no plan and
// reports whether it did; the bridge calls it from its 5 s timer.
func (s *Store) CloseRecovery(_ time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closeAs(RecoveryNone) {
		return false
	}
	s.signal()
	return true
}

// RecoveryClosed reports whether recovery has closed.
func (s *Store) RecoveryClosed() bool { return s.closed.Load() }

// Want reports the window containing now, if recovery has closed; windows
// hold from From inclusive to Until exclusive.
func (s *Store) Want(now time.Time) Want {
	if !s.closed.Load() {
		return Want{}
	}
	for _, w := range s.plan.Load().Windows {
		if w.From.After(now) {
			return Want{Next: w.From}
		}
		if now.Before(w.Until) {
			return Want{Hold: true, TargetW: w.TargetW(), Window: w.ID, Until: w.Until, Next: w.Until}
		}
	}
	return Want{}
}

// Changed returns the 1-buffered channel signalled after a change.
func (s *Store) Changed() <-chan struct{} { return s.changed }

// View returns a copy of the state at now.
func (s *Store) View(now time.Time) View {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := *s.plan.Load()
	p.Windows = slices.Clone(p.Windows)
	v := View{Plan: p, Windows: []Window{}, Recovery: s.recovery, Limits: s.limits}
	for _, w := range p.Windows {
		if !now.Before(w.Until) {
			continue
		}
		v.Windows = append(v.Windows, w)
		if !w.From.After(now) {
			active := w
			v.Active = &active
		}
	}
	if s.rejected != nil {
		r := *s.rejected
		v.Rejected = &r
	}
	return v
}

// swap installs windows as a new revision unless they, with the windows
// the command dropped for ending soon, are identical to the current plan at
// now, and reports whether it did. The new revision starts with the current
// windows carried over from the dropped ones, so a changed plan that
// re-sends a window in its last minute leaves it running to its end. The
// caller holds mu.
func (s *Store) swap(windows, ending []Window, src Source, now time.Time) bool {
	cur := s.plan.Load()
	if identical(cur.Windows, windows, ending, now, s.limits.MinWindow) {
		return false
	}
	rev := cur.Revision + 1
	ws := slices.Concat(carried(cur.Windows, windows, ending, now, s.limits.MinWindow), windows)
	for i := range ws {
		ws[i].ID = rev<<8 | uint64(i+1)
	}
	s.plan.Store(&Plan{Revision: rev, AcceptedAt: now.UTC(), Source: src, Windows: ws})
	return true
}

// closeAs closes recovery as r if it is open and reports whether it did. The
// caller holds mu.
func (s *Store) closeAs(r Recovery) bool {
	if s.closed.Load() {
		return false
	}
	s.recovery = r
	s.closed.Store(true)
	return true
}

// signal sends on changed without blocking; one pending value is enough.
func (s *Store) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// identical reports whether the current windows not yet ended at now, each
// with From clamped to now, equal the new windows (already clamped). A
// current window ending within minWindow of now, which the command's
// validation drops rather than keeps, is matched against ending instead:
// re-sent, it is ignored, so an identical re-send in a window's last minute
// keeps the plan and the window runs to its end; left out, the plans
// differ, so a cancel or a plan without it still replaces.
func identical(cur, next, ending []Window, now time.Time, minWindow time.Duration) bool {
	live, closing := split(cur, now, minWindow)
	for _, w := range closing {
		if !resent(w, ending) {
			return false
		}
	}
	return slices.EqualFunc(live, next, sameWindow)
}

// carried returns the current windows ending within minWindow of now, From
// clamped to now, that the command re-sent unchanged (they match an entry of
// ending) and that end by the first new window's From, so carrying them
// over adds no overlap. A window the command left out or changed, or that a
// new window overlaps, is not carried: the new plan replaces it.
func carried(cur, next, ending []Window, now time.Time, minWindow time.Duration) []Window {
	_, closing := split(cur, now, minWindow)
	var out []Window
	for _, w := range closing {
		if len(next) > 0 && w.Until.After(next[0].From) {
			continue
		}
		if resent(w, ending) {
			out = append(out, w)
		}
	}
	return out
}

// split returns cur's windows not yet ended at now, each with From clamped
// to now, divided into those ending more than minWindow after now and those
// ending within it, which a command's validation drops.
func split(cur []Window, now time.Time, minWindow time.Duration) (live, closing []Window) {
	live = make([]Window, 0, len(cur))
	for _, w := range cur {
		if !now.Before(w.Until) {
			continue
		}
		w.From = maxTime(w.From, now.UTC())
		if w.Until.After(now.Add(minWindow)) {
			live = append(live, w)
		} else {
			closing = append(closing, w)
		}
	}
	return live, closing
}

// resent reports whether ending holds a window the same as w.
func resent(w Window, ending []Window) bool {
	return slices.ContainsFunc(ending, func(e Window) bool { return sameWindow(w, e) })
}

// sameWindow reports whether a and b have the same mode, power, from and
// until, ignoring their IDs.
func sameWindow(a, b Window) bool {
	return a.Mode == b.Mode && a.PowerW == b.PowerW && a.From.Equal(b.From) && a.Until.Equal(b.Until)
}
