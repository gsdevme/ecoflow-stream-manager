// Reconcile: with a [Controller] the poller applies the plan to the device
// from inside its poll loop, over its one connection, writing only the three
// allowlisted control registers.
//
// A control cycle reads the control point and battery target (45649x2), then
// [decide] chooses at most one write from that read, what the plan wants now
// and the poller's [memory]. Every target or control point write is followed
// by a verify read, which runs the decision again; the heartbeat goes out
// only after a read in the same cycle shows the wanted hold. Control
// operations wait in their own queue ahead of identity, fast and slow, so
// they pre-empt other work at the next block boundary, behind the same pace
// gate as every read. Immediately before any write the session evaluates
// Want(now) again and drops the queue for a fresh read if the wanted window
// or target moved. A cycle starts at every session start, on a Changed
// signal, when the control timer finds something owed, and when a write that
// leaves nothing queued finds the plan has moved while it was in flight.
//
// Writes are bounded: a target write and a take each at most once per
// MinChange, counted from acknowledged writes, while a release never waits.
// A failed write is retried after 5 s, then 10 s, each retry reading first;
// the third consecutive failure, or a third drop of a held control point in
// one window, releases and enters a fault that takes nothing until the
// wanted window changes. A target the device does not keep is rewritten at
// most twice per window, then the window is given up. When the
// context ends, the session releases the control point before the
// connection closes.

package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

const (
	// DefaultHeartbeat is the heartbeat interval while holding, used when
	// Options.Heartbeat is zero.
	DefaultHeartbeat = 20 * time.Second
	// DefaultMinChange is the floor between two target writes and between
	// two takes, used when Options.MinChange is zero.
	DefaultMinChange = 30 * time.Second
	// ShutdownRelease bounds the shutdown release: the read of the control
	// point and, if it is non-zero, the write of 0, together.
	ShutdownRelease = 3 * time.Second
	// maxControlWake caps the control timer while control is on, bounding how
	// late a wall-clock step can make a window boundary.
	maxControlWake = 5 * time.Minute
	// controlRetry is how long a control read that got an exception waits
	// before the cycle is tried again.
	controlRetry = 5 * time.Second
	// faultStreak is the number of consecutive failed writes that enters a
	// fault.
	faultStreak = 3
	// maxRewrites is how many times per window the poller rewrites a target
	// the device changed before it gives up on the window.
	maxRewrites = 2
	// maxRetakes is how many times per window the poller takes the control
	// point again after the device dropped it while held; the next drop
	// enters the fault.
	maxRetakes = 2
)

var (
	// controlSpan is the control cycle's read: the control point and the
	// battery target.
	controlSpan = stream.Span{Start: stream.AddrControlPoint, Count: 2}
	// controlBlock names controlSpan in the table, the logs and the counters.
	controlBlock = stream.PollBlock{Span: controlSpan, Tier: stream.TierSlow}
)

// RegisterWriter is a connection that can write one holding register with
// function 06. The poller asserts it on each connection only when control
// is on. A write refused before anything is sent returns an error wrapping
// [ErrWriteRefused]; the poller counts it as a failed write and keeps the
// connection, as for a Modbus exception.
type RegisterWriter interface {
	WriteRegister(ctx context.Context, addr, value uint16) error
}

// ErrWriteRefused marks a write a [RegisterWriter] refused without sending
// it, such as the control adapter's refusal of a value it does not allow.
var ErrWriteRefused = errors.New("poller: write refused before sending")

// Controller is the plan as the poller sees it.
type Controller interface {
	// Want reports what the plan wants at now.
	Want(now time.Time) Want
	// Changed receives a value, without blocking the sender, whenever the
	// plan changes; it is 1-buffered.
	Changed() <-chan struct{}
}

// Want is what the plan wants at one instant.
type Want struct {
	// Hold is true when a window contains the instant.
	Hold bool
	// TargetW is the battery target in watts: + charge, − discharge.
	TargetW int16
	// Window is the active window's ID, 0 for none.
	Window uint64
	// Until is the active window's end.
	Until time.Time
	// Next is the next instant at which Want changes; zero when none.
	Next time.Time
}

// readback is the control point and battery target a control read returned.
type readback struct {
	point  uint16
	target int16
}

// opKind is the kind of a control operation.
type opKind uint8

const (
	// opRead reads controlSpan.
	opRead opKind = iota + 1
	// opTarget writes the battery target.
	opTarget
	// opPoint writes the control point.
	opPoint
	// opHeartbeat writes the heartbeat.
	opHeartbeat
)

// register returns the address a write of kind k goes to, and 0 for a read.
func (k opKind) register() uint16 {
	switch k {
	case opTarget:
		return stream.AddrBatteryTargetPower
	case opPoint:
		return stream.AddrControlPoint
	case opHeartbeat:
		return stream.AddrHeartbeat
	}
	return 0
}

// ctlOp is one queued control operation, carrying the Want it was decided
// for so the session can tell when the plan has moved on.
type ctlOp struct {
	kind    opKind
	value   uint16                  // the word written; unused for opRead
	window  uint64                  // Want.Window the op was decided for
	targetW int16                   // Want.TargetW the op was decided for
	reason  telemetry.ReleaseReason // opPoint with value 0 only
	changed bool                    // decided because the device changed the target the daemon wrote
}

// sameWrite reports whether a and b write the same value to the same
// register for the same window.
func sameWrite(a, b ctlOp) bool {
	return a.kind == b.kind && a.value == b.value && a.window == b.window
}

// memory is the reconcile state that survives reconnects. Only the Run
// goroutine touches it. The session sets lastHeartbeat, lastTargetWrite,
// lastTake and firstTakeDone after the device acknowledged a write,
// lastWrittenTarget and targetWindow after an acknowledged target write or a
// read confirming the wanted target while holding, and counts failures and
// drops; [decide] never does.
type memory struct {
	releaseOwed       bool                    // true at process start and set by a fault; any read showing point 0 clears it
	owedReason        telemetry.ReleaseReason // why the owed release is owed
	started           bool                    // the process's first cycle has been decided
	reconnected       bool                    // set at every session start after the first decided cycle; cleared by that session's first decision
	pointUnknown      bool                    // a write's outcome is unknown (lost connection); any read showing point 0 clears it, else the reconnect rule settles it
	acted             Want                    // what the last decision acted on
	lastHeartbeat     time.Time
	lastWrittenTarget int16                   // the target the daemon owns: written and acknowledged, or read as wanted while holding
	targetWindow      uint64                  // the window lastWrittenTarget belongs to
	lastTargetWrite   time.Time               // the last acknowledged target write; the target floor counts from it
	lastTake          time.Time               // the last acknowledged point write 1; the take floor counts from it
	firstTakeDone     bool                    // the take floor does not apply to the first take of the process
	streak            int                     // consecutive failed writes; a verified write resets it
	streakWrites      bool                    // the streak holds a target or control point failure, which a heartbeat cannot reset
	inFault           bool                    // three consecutive failures; no take while Want.Window equals faultWindow
	faultWindow       uint64                  // the window the fault belongs to
	faultErr          string                  // the error of the failure that entered the fault
	rewrites          map[uint64]int          // device-changed target rewrites, for the current window only
	changedNote       bool                    // decide acted on a device-changed target; the session logs it and clears it
	drops             map[uint64]int          // drops of a held control point, for the current window only
	relReason         telemetry.ReleaseReason // the reason of the release under way, kept for its retries
	gaveUp            uint64                  // the window given up on (target_not_held); 0 for none
	retryAt           time.Time               // the failed write is not re-sent before this; cleared once due
	failed            ctlOp                   // the write that failed, for retryAt's scope (same kind, value and window)
	retrying          bool                    // failed is owed a floor-exempt retry; cleared once a send of it is acknowledged
	retries           int                     // consecutive failures of failed, for the retry schedule
	heldUntil         time.Time               // a write held back by a floor is due again at this instant
	verify            ctlOp                   // the acknowledged target or point write its verify read checks
	held              bool                    // the last read showed point 1 while holding with nothing owed
	heartbeat         time.Duration
	minChange         time.Duration
}

// heartbeatEvery returns the heartbeat interval, [DefaultHeartbeat] when
// unset.
func (m *memory) heartbeatEvery() time.Duration {
	if m.heartbeat <= 0 {
		return DefaultHeartbeat
	}
	return m.heartbeat
}

// minChangeEvery returns the floor between target writes and between takes,
// [DefaultMinChange] when unset.
func (m *memory) minChangeEvery() time.Duration {
	if m.minChange <= 0 {
		return DefaultMinChange
	}
	return m.minChange
}

// faulted reports whether w's window is in fault.
func (m *memory) faulted(w Want) bool {
	return m.inFault && m.faultWindow == w.Window
}

// givenUp reports whether the poller gave up on w's window's target.
func (m *memory) givenUp(w Want) bool {
	return m.gaveUp != 0 && m.gaveUp == w.Window
}

// blocked reports whether w's window may not be taken or held: it is in
// fault or given up on.
func (m *memory) blocked(w Want) bool {
	return m.faulted(w) || m.givenUp(w)
}

// holding reports whether the poller means to hold for w: a hold is wanted
// and the window is not blocked.
func (m *memory) holding(w Want) bool {
	return w.Hold && !m.blocked(w)
}

// due reports whether the instant t is set and not after now.
func due(t, now time.Time) bool {
	return !t.IsZero() && !now.Before(t)
}

// retryDelay returns how long the n-th consecutive failure of the same write
// waits before its retry: 5 s, 10 s, 20 s, then 30 s. A write other than a
// release reaches the fault on its third failure, so only a release sees
// the 20 s and 30 s steps.
func retryDelay(n int) time.Duration {
	switch {
	case n <= 1:
		return 5 * time.Second
	case n == 2:
		return 10 * time.Second
	case n == 3:
		return 20 * time.Second
	}
	return 30 * time.Second
}

// nextWake returns when the control timer should next fire for w at now:
// the earliest of the cap, w.Next, a pending retry, a floor's expiry that
// holds back a write and, while holding, the next heartbeat due; only
// instants after now count.
func (m *memory) nextWake(w Want, now time.Time) time.Time {
	wake := now.Add(maxControlWake)
	consider := func(t time.Time) {
		if t.After(now) && t.Before(wake) {
			wake = t
		}
	}
	consider(w.Next)
	consider(m.retryAt)
	consider(m.heldUntil)
	if m.holding(w) && !m.lastHeartbeat.IsZero() {
		consider(m.lastHeartbeat.Add(m.heartbeatEvery()))
	}
	return wake
}

// moved reports whether the wanted hold, window or target in w differs from
// what the last decision acted on.
func (m *memory) moved(w Want) bool {
	return w.Hold != m.acted.Hold || w.Window != m.acted.Window || w.TargetW != m.acted.TargetW
}

// wakeDue reports whether a control wake at now with w owes a read: the
// plan [memory.moved], a heartbeat is due while holding, or a retry or a
// write held back by a floor is due.
func (m *memory) wakeDue(w Want, now time.Time) bool {
	switch {
	case m.moved(w):
		return true
	case m.holding(w) && (m.lastHeartbeat.IsZero() || !now.Before(m.lastHeartbeat.Add(m.heartbeatEvery()))):
		return true
	}
	return due(m.retryAt, now) || due(m.heldUntil, now)
}

// releaseReason returns why a release decided at now for w is due: the
// owed release's reason (start_up when unset, stale_override when the
// reconnect rule owed it, fault after a fault), even after a reconnect;
// stale_override in the first cycle after a reconnect; target_not_held for
// a window given up on; else window_ended when the window the last decision
// acted on has ended and plan_changed otherwise.
func (m *memory) releaseReason(now time.Time, w Want) telemetry.ReleaseReason {
	switch {
	case m.releaseOwed && m.owedReason != "":
		return m.owedReason
	case m.releaseOwed:
		return telemetry.ReleaseStartUp
	case m.reconnected:
		return telemetry.ReleaseStaleOverride
	case m.givenUp(w):
		return telemetry.ReleaseTargetNotHeld
	case m.acted.Window != 0 && !m.acted.Until.After(now):
		return telemetry.ReleaseWindowEnded
	}
	return telemetry.ReleasePlanChanged
}

// release returns the reason of the release under way, setting it to
// reason when none is: a release keeps the reason it was first decided
// with across its retries.
func (m *memory) release(reason telemetry.ReleaseReason) telemetry.ReleaseReason {
	if m.relReason == "" {
		m.relReason = reason
	}
	return m.relReason
}

// bump adds one to the count of window id in *counts, dropping the counts of
// every other window, and returns the new count.
func bump(counts *map[uint64]int, id uint64) int {
	if *counts == nil {
		*counts = make(map[uint64]int)
	}
	for k := range *counts {
		if k != id {
			delete(*counts, k)
		}
	}
	(*counts)[id]++
	return (*counts)[id]
}

// failure counts a failed write op at now with error err and reports
// whether it entered the fault. With retry (a Modbus exception or a control
// point that did not stick) it schedules the retry of op by [retryDelay];
// a lost write is settled by the reconnect instead. The failure that makes
// the streak three, or any failure with force (a third drop of a held
// control point in the window), enters the fault for op's window, owing a
// release; a failure while in fault cannot enter a second one.
func (m *memory) failure(op ctlOp, now time.Time, retry, force bool, err string) bool {
	m.streak++
	if op.kind != opHeartbeat {
		m.streakWrites = true
	}
	if retry {
		if sameWrite(op, m.failed) {
			m.retries++
		} else {
			m.retries = 1
		}
		m.failed, m.retryAt, m.retrying = op, now.Add(retryDelay(m.retries)), true
	}
	if m.inFault || (m.streak < faultStreak && !force) {
		return false
	}
	m.inFault, m.faultWindow, m.faultErr = true, op.window, err
	m.releaseOwed, m.owedReason = true, telemetry.ReleaseFault
	return true
}

// succeeded records a verified write: the streak and the retry state reset.
func (m *memory) succeeded() {
	m.streak, m.streakWrites, m.retries, m.failed, m.retryAt, m.retrying = 0, false, 0, ctlOp{}, time.Time{}, false
}

// acknowledged ends the retry of op once a send of it is acknowledged: the
// write is no longer owed, so a later send of it is a new write, subject to
// the floors and the rewrite cap. The streak and the retry count wait for
// the verify read, so a point that then does not stick keeps its schedule.
func (m *memory) acknowledged(op ctlOp) {
	if m.retrying && sameWrite(op, m.failed) {
		m.retrying, m.retryAt = false, time.Time{}
	}
}

// heartbeatAck records an acknowledged heartbeat, which cannot be read back:
// it resets a streak made only of heartbeat failures, never one holding a
// target or control point failure, which only a verified write resets.
func (m *memory) heartbeatAck() {
	if !m.streakWrites {
		m.succeeded()
	}
}

// decide chooses the control operations for the read rb, the plan's w and
// the memory m at now, updating m, and returns when the control timer should
// next fire. It returns at most one write: a target or control point write
// followed by its verify read, or a heartbeat alone. The write comes from
// [memory.choose]; [memory.bound] then holds it back while its retry is not
// due or a floor applies.
//
// Any read showing point 0 clears releaseOwed and pointUnknown. The first
// decision after a reconnect (or with a write's outcome unknown) resumes only
// when the read shows point 1 and the target wanted now; otherwise it owes a
// release with stale_override, unless a release is already owed, which keeps
// its reason. A fault ends, with its streak and retry state, as soon as
// Want.Window differs from the window it belongs to. A decision that does
// not release ends the release under way, so the next one gets its own
// reason.
func decide(rb readback, w Want, m *memory, now time.Time) (ops []ctlOp, wake time.Time) {
	if rb.point == 0 {
		m.releaseOwed, m.owedReason, m.pointUnknown = false, "", false
	}
	if (m.reconnected || m.pointUnknown) && rb.point != 0 {
		m.pointUnknown = false
		if !m.releaseOwed && (!w.Hold || rb.point != 1 || rb.target != w.TargetW) {
			m.releaseOwed, m.owedReason = true, telemetry.ReleaseStaleOverride
		}
	}
	if m.inFault && w.Window != m.faultWindow {
		m.inFault, m.faultErr = false, ""
		m.succeeded()
	}
	if due(m.retryAt, now) {
		m.retryAt = time.Time{}
	}
	m.heldUntil = time.Time{}

	op := m.choose(rb, w, now)
	if op.kind != opPoint || op.value != 0 {
		m.relReason = ""
	}
	m.started, m.reconnected, m.acted = true, false, w
	held := op.kind == 0 || !m.bound(&op, now)
	wake = m.nextWake(w, now)
	switch {
	case held:
		return nil, wake
	case op.kind == opHeartbeat:
		if due := now.Add(m.heartbeatEvery()); due.Before(wake) {
			wake = due
		}
		return []ctlOp{op}, wake
	}
	return []ctlOp{op, {kind: opRead}}, wake
}

// choose returns the write the rules ask for, before any retry wait or
// floor, in priority order, or the zero op for none:
//
//  1. Release: point ≠ 0 and no hold wanted, the window in fault or given
//     up on, or a release owed → point 0, with the reason of the release
//     under way if any.
//  2. Nothing while not holding: no hold wanted or the window blocked.
//  3. Target not kept: whatever the point reads, a target the daemon owns
//     for this window that reads otherwise is rewritten (changed set) at
//     most maxRewrites times; the next time the window is given up
//     (changedNote set), released with target_not_held if the point is
//     non-zero.
//  4. Take or repair: the target read differs from w.TargetW → write the
//     target; else point ≠ 1 → point 1, so point 1 is only written once a
//     read shows the wanted target.
//  5. Heartbeat: point 1 and the wanted target, with Heartbeat elapsed since
//     the last one (or none sent).
func (m *memory) choose(rb readback, w Want, now time.Time) ctlOp {
	op := ctlOp{window: w.Window, targetW: w.TargetW}
	switch {
	case rb.point != 0 && (!w.Hold || m.blocked(w) || m.releaseOwed):
		op.kind, op.reason = opPoint, m.release(m.releaseReason(now, w))
	case !w.Hold || m.blocked(w):
		return ctlOp{}
	case rb.target != w.TargetW && m.lastWrittenTarget == w.TargetW && m.targetWindow == w.Window:
		op.changed = true
		if m.rewrites[w.Window] >= maxRewrites {
			m.gaveUp, m.changedNote = w.Window, true
			if rb.point == 0 {
				return ctlOp{}
			}
			op.kind, op.reason = opPoint, m.release(telemetry.ReleaseTargetNotHeld)
			break
		}
		op.kind, op.value = opTarget, uint16(w.TargetW)
	case rb.target != w.TargetW:
		op.kind, op.value = opTarget, uint16(w.TargetW)
	case rb.point != 1:
		op.kind, op.value = opPoint, 1
	case m.lastHeartbeat.IsZero() || !now.Before(m.lastHeartbeat.Add(m.heartbeatEvery())):
		op.kind, op.value = opHeartbeat, 1
	default:
		return ctlOp{}
	}
	return op
}

// bound reports whether op may go out at now. A retry of the write that
// failed, while that retry is still owed (no send of it acknowledged since),
// waits for retryAt and no floor; it is bounded by the fault instead.
// Otherwise a target write waits MinChange from the last acknowledged target
// write, and a take MinChange from the last acknowledged take (not the
// first take of the process), setting heldUntil for the floor's expiry. A
// release never waits for a floor. A device-changed rewrite that may go out
// is counted against the window and noted for the log; a retry of one is
// not counted again.
func (m *memory) bound(op *ctlOp, now time.Time) bool {
	floored := func(last time.Time) bool {
		if last.IsZero() || !now.Before(last.Add(m.minChangeEvery())) {
			return false
		}
		m.heldUntil = last.Add(m.minChangeEvery())
		return true
	}
	retry := m.retrying && sameWrite(*op, m.failed)
	switch {
	case retry && now.Before(m.retryAt):
		return false
	case retry:
		op.changed = false
		return true
	case op.kind == opTarget && floored(m.lastTargetWrite):
		return false
	case op.kind == opPoint && op.value == 1 && m.firstTakeDone && floored(m.lastTake):
		return false
	}
	if op.changed && op.kind == opTarget {
		bump(&m.rewrites, op.window)
		m.changedNote = true
	}
	return true
}

// outdated reports whether op, decided for some Want, no longer matches w,
// evaluated at now: the window or target differs, or the window has ended.
func outdated(op ctlOp, w Want, now time.Time) bool {
	return op.window != w.Window || op.targetW != w.TargetW || (w.Window != 0 && !now.Before(w.Until))
}

// startControl prepares control for a new session. With control on and a
// connection that can write, it starts the control timer and the Changed
// channel, marks a reconnect once the process has decided a cycle, forgets
// any verify owed by the previous connection, and queues a control read
// ahead of identity. A connection that cannot write leaves control off with
// an Error log once per process; reads continue.
func (s *session) startControl() {
	p := s.p
	if p.ctl == nil {
		return
	}
	w, ok := s.conn.(RegisterWriter)
	if !ok {
		if !p.cannotWriteLogged {
			p.cannotWriteLogged = true
			p.log.Error("control connection cannot write")
		}
		p.setControlState(telemetry.ControlOff, "connection cannot write")
		p.publish()
		return
	}
	s.writer = w
	s.ctlT = time.NewTimer(maxControlWake)
	s.ctlC = s.ctlT.C
	s.changed = p.ctl.Changed()
	p.mem.reconnected = p.mem.started
	p.mem.verify, p.mem.held = ctlOp{}, false
	s.ctl = []ctlOp{{kind: opRead}}
}

// stopControl stops the session's control timer, if any.
func (s *session) stopControl() {
	if s.ctlT != nil {
		s.ctlT.Stop()
	}
}

// arm sets the control timer to fire at t.
func (s *session) arm(t time.Time) {
	s.ctlT.Reset(time.Until(t))
}

// onChanged starts a fresh control cycle after a plan change, replacing
// anything queued with a read.
func (s *session) onChanged() {
	s.ctl = []ctlOp{{kind: opRead}}
}

// onControlWake handles the control timer. While a cycle is queued it does
// nothing, since that cycle re-arms the timer. Otherwise it queues a read
// only when something is owed ([memory.wakeDue], or a control read to try
// again), and else re-arms the timer, so wakes while idle send nothing.
func (s *session) onControlWake() {
	p := s.p
	if len(s.ctl) > 0 {
		return
	}
	now := time.Now()
	w := p.ctl.Want(now)
	if s.reread || p.mem.wakeDue(w, now) {
		s.reread = false
		s.ctl = []ctlOp{{kind: opRead}}
		return
	}
	s.arm(p.mem.nextWake(w, now))
}

// rearm sets the control timer after a write that leaves the queue empty.
// The write may have outlasted a wake the timer was armed for, such as the
// window's end, and re-arming from the Want it was decided for would drop
// that wake, so rearm evaluates Want(now) afresh: when the plan has
// [memory.moved] it queues a read at once, else it arms the timer for
// [memory.nextWake] of the fresh Want.
func (s *session) rearm() {
	now := time.Now()
	w := s.p.ctl.Want(now)
	if s.p.mem.moved(w) {
		s.ctl = []ctlOp{{kind: opRead}}
		return
	}
	s.arm(s.p.mem.nextWake(w, now))
}

// runControl runs the head of the control queue. Before a write it
// evaluates Want(now) and, if the write is outdated, drops the whole queue
// and queues a read instead, sending nothing. It reports false when the
// session must end.
func (s *session) runControl(ctx context.Context) bool {
	op := s.ctl[0]
	if op.kind != opRead {
		now := time.Now()
		if outdated(op, s.p.ctl.Want(now), now) {
			s.ctl = []ctlOp{{kind: opRead}}
			return true
		}
	}
	s.ctl = s.ctl[1:]
	if op.kind == opRead {
		return s.controlRead(ctx)
	}
	return s.controlWrite(ctx, op)
}

// controlRead reads controlSpan under [context.WithoutCancel], records it
// like any read, checks it with [session.observe], runs [decide] on it and
// queues the result, replacing the queue. It logs a fault that ended and a
// target the device did not keep. A Modbus exception keeps the connection,
// fails the two rows and tries the cycle again after controlRetry; any
// other error or an undecodable response loses the connection. It reports
// false when the session must end; the loop checks ctx after it.
func (s *session) controlRead(ctx context.Context) bool {
	p := s.p
	start := time.Now()
	words, err := s.conn.ReadHolding(context.WithoutCancel(ctx), controlSpan.Start, controlSpan.Count)
	s.lastEnd = time.Now()
	if _, exception := stream.ExceptionCode(err); exception {
		p.table.Fail(controlSpan, err.Error())
		p.link.Exceptions++
		p.noteException(controlBlock, err)
		s.reread = true
		s.arm(s.lastEnd.Add(controlRetry))
		p.publish()
		return true
	}
	var fields []stream.Field
	if err == nil {
		fields, err = stream.DecodeSpan(controlSpan, words)
	}
	if err != nil {
		p.noteLoss(controlBlock, start, s.lastEnd, err)
		s.lose(controlBlock, err)
		return false
	}
	p.table.Update(fields, s.lastEnd)
	p.link.Reads++
	p.noteRead(controlBlock, fields, start, s.lastEnd)

	rb := readback{point: words[0], target: int16(words[1])}
	s.point, s.pointKnown = rb.point, true
	now := time.Now()
	w := p.ctl.Want(now)
	s.observe(rb, w)
	wasFault := p.mem.inFault
	ops, wake := decide(rb, w, &p.mem, now)
	if wasFault && !p.mem.inFault {
		p.log.Info("control fault cleared")
	}
	if p.mem.changedNote {
		p.mem.changedNote = false
		p.log.Warn("control target changed by device", slog.Int("want_w", int(w.TargetW)), slog.Int("got_w", int(rb.target)),
			slog.Int("rewrites", p.mem.rewrites[w.Window]))
	}
	s.ctl = ops
	s.arm(wake)
	p.noteDecision(rb, w, s.lastEnd)
	p.publish()
	return true
}

// observe checks the read rb against the memory before deciding for w. A
// control point that does not read back as the acknowledged write set it is
// a failed write ("will not stick"); a write that failed set no verify, so
// its verify read adds no failure. A target or control point that reads
// back as written is a verified write and resets the streak. While holding
// with nothing owed, a read of point 1 marks the point held, and a later
// read of anything else is a drop: a failed write counted against the
// window, whose third occurrence enters the fault. A read showing the
// wanted target while holding makes that target the daemon's, so a later
// change by the device counts against the rewrite cap.
func (s *session) observe(rb readback, w Want) {
	m := &s.p.mem
	v := m.verify
	m.verify = ctlOp{}
	settled := m.holding(w) && !m.releaseOwed && !m.reconnected && !m.pointUnknown
	switch {
	case v.kind == opPoint && rb.point != v.value:
		s.failed(v, fmt.Errorf("control point reads %d after writing %d", rb.point, v.value), true, false)
	case v.kind == opPoint:
		m.succeeded()
	case m.held && rb.point != 1 && settled:
		n := bump(&m.drops, w.Window)
		op := ctlOp{kind: opPoint, value: 1, window: w.Window, targetW: w.TargetW}
		s.failed(op, fmt.Errorf("control point reads %d while holding (drop %d in this window)", rb.point, n), true, n > maxRetakes)
	case v.kind == opTarget && rb.target == int16(v.value):
		m.succeeded()
	}
	m.held = rb.point == 1 && settled && !m.inFault
	if m.holding(w) && rb.target == w.TargetW {
		m.lastWrittenTarget, m.targetWindow = rb.target, w.Window
	}
	s.p.control.Streak = m.streak
}

// controlWrite sends op under [context.WithoutCancel] and records the
// outcome. An acknowledged write updates the memory (the floors count from
// it), leaves a target or control point write for its verify read, and logs
// the take, target, release or heartbeat; an acknowledged heartbeat, which
// cannot be read back, resets a streak of heartbeat failures only
// ([memory.heartbeatAck]) and ends the cycle with [session.rearm]. A failed
// write goes to
// [session.writeFailed]. A write whose register is off the allowlist is never
// sent. It reports false when the session must end; the loop checks ctx
// after it.
func (s *session) controlWrite(ctx context.Context, op ctlOp) bool {
	p := s.p
	addr := op.kind.register()
	if !stream.ControlWritable(addr) {
		return true
	}
	start := time.Now()
	err := s.writer.WriteRegister(context.WithoutCancel(ctx), addr, op.value)
	s.lastEnd = time.Now()
	c := &p.control
	c.Writes++
	if err != nil {
		return s.writeFailed(op, addr, start, err)
	}
	m := &p.mem
	m.acknowledged(op)
	switch op.kind {
	case opTarget:
		m.lastWrittenTarget, m.targetWindow, m.lastTargetWrite = int16(op.value), op.window, s.lastEnd
		m.verify = op
		if c.PointRead == 1 {
			p.log.Info("control target", slog.Int("target_w", int(op.targetW)))
		}
	case opPoint:
		m.verify = op
		s.point, s.pointKnown = op.value, true
		if op.value == 1 {
			m.lastTake, m.firstTakeDone = s.lastEnd, true
			p.log.Info("control take", slog.Int("target_w", int(op.targetW)), slog.Time("until", m.acted.Until))
			break
		}
		m.held = false
		c.LastReleaseReason, c.LastReleaseAt = op.reason, s.lastEnd
		p.log.Info("control release", slog.String("reason", string(op.reason)))
	case opHeartbeat:
		m.lastHeartbeat = s.lastEnd
		m.heartbeatAck()
		c.Streak = m.streak
		c.LastHeartbeat = s.lastEnd
		c.Heartbeats++
		p.log.Debug("control heartbeat")
		s.rearm()
	}
	p.publish()
	return true
}

// writeFailed records the failed write op to addr, sent at start, and
// reports whether the session continues. After a Modbus exception or a
// refusal before sending ([ErrWriteRefused]) it continues: the write is
// retried by [retryDelay], a fault queues a read so the release goes at
// once, and otherwise an empty queue ends the cycle with [session.rearm].
// Any other error goes through the loss path with the point unknown,
// for the reconnect to settle.
func (s *session) writeFailed(op ctlOp, addr uint16, start time.Time, err error) bool {
	p := s.p
	_, exception := stream.ExceptionCode(err)
	keep := exception || errors.Is(err, ErrWriteRefused)
	fault := s.failed(op, err, keep, false)
	if keep {
		switch {
		case fault:
			s.ctl = []ctlOp{{kind: opRead}}
		case len(s.ctl) == 0:
			s.rearm()
		}
		p.publish()
		return true
	}
	p.mem.pointUnknown = true
	s.pointKnown = false
	block := stream.PollBlock{Span: stream.Span{Start: addr, Count: 1}, Tier: stream.TierSlow}
	p.noteLoss(block, start, s.lastEnd, err)
	s.lose(block, err)
	return false
}

// failed counts the failed write op with err at the last response's end,
// logs it, and when it enters the fault (the third consecutive failure, or
// any with force) logs the fault and moves the status to fault. retry
// schedules op's retry ([memory.failure]). It reports whether the failure
// entered the fault.
func (s *session) failed(op ctlOp, err error, retry, force bool) bool {
	p := s.p
	c := &p.control
	fault := p.mem.failure(op, s.lastEnd, retry, force, err.Error())
	c.WriteFailures++
	c.Streak = p.mem.streak
	c.LastError, c.LastErrorAt = err.Error(), s.lastEnd
	name := ""
	if r, ok := stream.ByAddress(op.kind.register()); ok {
		name = r.Name
	}
	p.log.Warn("control write failed", slog.String("register", name), slog.Int("streak", c.Streak), slog.String("err", err.Error()))
	if fault {
		p.log.Error("control fault", slog.Int("streak", c.Streak), slog.String("err", err.Error()))
		p.setControlState(telemetry.ControlFault, err.Error())
	}
	return fault
}

// shutdownRelease releases the control point when ctx has ended on a
// controlling session that was not lost, unless the last read or write left
// the point known to be 0. It reads controlSpan and, if the point is
// non-zero, writes 0 with reason shutdown, both bounded together by
// ShutdownRelease on a context that ctx's cancellation does not reach, with
// no pace wait and no re-check of Want. A failure logs a Warn; there is no
// redial.
func (s *session) shutdownRelease(ctx context.Context) {
	p := s.p
	if s.writer == nil || s.lost || ctx.Err() == nil || (s.pointKnown && s.point == 0) {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownRelease)
	defer cancel()
	failed := func(err error) {
		p.log.Warn("control shutdown release failed; device reverts within about 65 s", slog.String("err", err.Error()))
		p.publish()
	}
	start := time.Now()
	words, err := s.conn.ReadHolding(rctx, controlSpan.Start, controlSpan.Count)
	s.lastEnd = time.Now()
	var fields []stream.Field
	if err == nil {
		fields, err = stream.DecodeSpan(controlSpan, words)
	}
	if err != nil {
		failed(err)
		return
	}
	p.table.Update(fields, s.lastEnd)
	p.link.Reads++
	p.noteRead(controlBlock, fields, start, s.lastEnd)
	c := &p.control
	c.PointRead, c.TargetRead, c.ReadAt = int64(words[0]), int64(int16(words[1])), s.lastEnd
	if words[0] == 0 {
		p.publish()
		return
	}
	p.setControlState(telemetry.ControlReleasing, "")
	err = s.writer.WriteRegister(rctx, stream.AddrControlPoint, 0)
	s.lastEnd = time.Now()
	c.Writes++
	if err != nil {
		c.WriteFailures++
		c.LastError, c.LastErrorAt = err.Error(), s.lastEnd
		failed(err)
		return
	}
	c.LastReleaseReason, c.LastReleaseAt = telemetry.ReleaseShutdown, s.lastEnd
	p.log.Info("control release", slog.String("reason", string(telemetry.ReleaseShutdown)))
	p.publish()
}

// noteDecision records a control read rb taken at at and the Want w it was
// decided against in the reconcile status, and derives the state: fault
// while w's window is in fault (with the fault's error as the reason);
// releasing while the point reads non-zero with no hold wanted, the window
// given up on or a release owed; idle with reason "target not held" for a
// window given up on; holding while a hold is wanted; idle otherwise.
func (p *Poller) noteDecision(rb readback, w Want, at time.Time) {
	c := &p.control
	m := &p.mem
	c.PointRead, c.TargetRead, c.ReadAt = int64(rb.point), int64(rb.target), at
	c.WantHold, c.WantTargetW, c.Until = w.Hold, int64(w.TargetW), w.Until
	c.Streak = m.streak
	state, reason := telemetry.ControlIdle, ""
	switch {
	case m.faulted(w):
		state, reason = telemetry.ControlFault, m.faultErr
	case rb.point != 0 && (!w.Hold || m.givenUp(w) || m.releaseOwed):
		state = telemetry.ControlReleasing
	case m.givenUp(w):
		reason = "target not held"
	case w.Hold:
		state = telemetry.ControlHolding
	}
	p.setControlState(state, reason)
}

// setControlState moves the reconcile status to state with reason, setting
// Since when either changes.
func (p *Poller) setControlState(state, reason string) {
	c := &p.control
	if c.State != state || c.Reason != reason {
		c.State, c.Reason, c.Since = state, reason, time.Now()
	}
}
