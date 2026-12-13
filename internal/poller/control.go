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
// signal, and when the control timer finds something owed.

package poller

import (
	"context"
	"log/slog"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

const (
	// DefaultHeartbeat is the heartbeat interval while holding, used when
	// Options.Heartbeat is zero.
	DefaultHeartbeat = 20 * time.Second
	// maxControlWake caps the control timer while control is on, bounding how
	// late a wall-clock step can make a window boundary.
	maxControlWake = 5 * time.Minute
	// controlRetry is how long a failed write waits before its retry, and a
	// control read that got an exception before the cycle is tried again.
	controlRetry = 5 * time.Second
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
// is on.
type RegisterWriter interface {
	WriteRegister(ctx context.Context, addr, value uint16) error
}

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
}

// sameWrite reports whether a and b write the same value to the same
// register for the same window.
func sameWrite(a, b ctlOp) bool {
	return a.kind == b.kind && a.value == b.value && a.window == b.window
}

// memory is the reconcile state that survives reconnects. Only the Run
// goroutine touches it. The session sets lastHeartbeat, lastWrittenTarget
// and targetWindow after the device acknowledged a write; [decide] never
// does.
type memory struct {
	releaseOwed       bool                    // true at process start; any read showing point 0 clears it
	owedReason        telemetry.ReleaseReason // why the owed release is owed
	started           bool                    // the process's first cycle has been decided
	reconnected       bool                    // set at every session start after the first decided cycle; cleared by that session's first decision
	pointUnknown      bool                    // a write's outcome is unknown (lost connection); any read showing point 0 clears it, else the reconnect rule settles it
	acted             Want                    // what the last decision acted on
	lastHeartbeat     time.Time
	lastWrittenTarget int16     // set by the session after an acknowledged target write, never by decide
	targetWindow      uint64    // the window lastWrittenTarget was written for
	retryAt           time.Time // the failed write is not re-sent before this
	failed            ctlOp     // the write that failed, for retryAt's scope
	heartbeat         time.Duration
}

// heartbeatEvery returns the heartbeat interval, [DefaultHeartbeat] when
// unset.
func (m *memory) heartbeatEvery() time.Duration {
	if m.heartbeat <= 0 {
		return DefaultHeartbeat
	}
	return m.heartbeat
}

// nextWake returns when the control timer should next fire for w at now:
// the earliest of the cap, w.Next, a pending retry and, while a hold is
// wanted, the next heartbeat due; only instants after now count.
func (m *memory) nextWake(w Want, now time.Time) time.Time {
	wake := now.Add(maxControlWake)
	consider := func(t time.Time) {
		if t.After(now) && t.Before(wake) {
			wake = t
		}
	}
	consider(w.Next)
	consider(m.retryAt)
	if w.Hold && !m.lastHeartbeat.IsZero() {
		consider(m.lastHeartbeat.Add(m.heartbeatEvery()))
	}
	return wake
}

// wakeDue reports whether a control wake at now with w owes a read: the
// wanted hold, window or target differs from the last decision, a heartbeat
// is due while a hold is wanted, or a retry is due.
func (m *memory) wakeDue(w Want, now time.Time) bool {
	switch {
	case w.Hold != m.acted.Hold, w.Window != m.acted.Window, w.TargetW != m.acted.TargetW:
		return true
	case w.Hold && (m.lastHeartbeat.IsZero() || !now.Before(m.lastHeartbeat.Add(m.heartbeatEvery()))):
		return true
	}
	return !m.retryAt.IsZero() && !now.Before(m.retryAt)
}

// releaseReason returns why a release decided at now is due: stale_override
// in the first cycle after a reconnect, the owed release's reason
// (start_up when unset), else window_ended when the window the last
// decision acted on has ended and plan_changed otherwise.
func (m *memory) releaseReason(now time.Time) telemetry.ReleaseReason {
	switch {
	case m.reconnected:
		return telemetry.ReleaseStaleOverride
	case m.releaseOwed && m.owedReason != "":
		return m.owedReason
	case m.releaseOwed:
		return telemetry.ReleaseStartUp
	case m.acted.Window != 0 && !m.acted.Until.After(now):
		return telemetry.ReleaseWindowEnded
	}
	return telemetry.ReleasePlanChanged
}

// decide chooses the control operations for the read rb, the plan's w and
// the memory m at now, updating m, and returns when the control timer should
// next fire. It returns at most one write: a target or control point write
// followed by its verify read, or a heartbeat alone. In priority order:
//
//  1. Release: point ≠ 0 and no hold wanted or a release owed → point 0.
//  2. No hold wanted and point 0 → nothing.
//  3. Take or repair: the target read differs from w.TargetW → write the
//     target; else point ≠ 1 → point 1, so point 1 is only written once a
//     read shows the wanted target.
//  4. Heartbeat: point 1 and the wanted target, with Heartbeat elapsed since
//     the last one (or none sent) → heartbeat.
//
// Any read showing point 0 clears releaseOwed and pointUnknown. The first
// decision after a reconnect (or with a write's outcome unknown) resumes only
// when the read shows point 1 and the target wanted now; otherwise it owes a
// release with stale_override. A write that matches the one that failed is
// held back until retryAt.
func decide(rb readback, w Want, m *memory, now time.Time) (ops []ctlOp, wake time.Time) {
	if rb.point == 0 {
		m.releaseOwed, m.owedReason, m.pointUnknown = false, "", false
	}
	if (m.reconnected || m.pointUnknown) && rb.point != 0 {
		m.pointUnknown = false
		if !w.Hold || rb.point != 1 || rb.target != w.TargetW {
			m.releaseOwed, m.owedReason = true, telemetry.ReleaseStaleOverride
		}
	}
	if !m.retryAt.IsZero() && !now.Before(m.retryAt) {
		m.retryAt, m.failed = time.Time{}, ctlOp{}
	}

	var op ctlOp
	beat := false
	switch {
	case rb.point != 0 && (!w.Hold || m.releaseOwed):
		op = ctlOp{kind: opPoint, value: 0, window: w.Window, targetW: w.TargetW, reason: m.releaseReason(now)}
	case !w.Hold:
	case rb.target != w.TargetW:
		op = ctlOp{kind: opTarget, value: uint16(w.TargetW), window: w.Window, targetW: w.TargetW}
	case rb.point != 1:
		op = ctlOp{kind: opPoint, value: 1, window: w.Window, targetW: w.TargetW}
	case m.lastHeartbeat.IsZero() || !now.Before(m.lastHeartbeat.Add(m.heartbeatEvery())):
		op = ctlOp{kind: opHeartbeat, value: 1, window: w.Window, targetW: w.TargetW}
		beat = true
	}
	m.started, m.reconnected, m.acted = true, false, w

	wake = m.nextWake(w, now)
	switch {
	case op.kind == 0:
		return nil, wake
	case now.Before(m.retryAt) && sameWrite(op, m.failed):
		return nil, wake
	case beat:
		if due := now.Add(m.heartbeatEvery()); due.Before(wake) {
			wake = due
		}
		return []ctlOp{op}, wake
	}
	return []ctlOp{op, {kind: opRead}}, wake
}

// outdated reports whether op, decided for some Want, no longer matches w,
// evaluated at now: the window or target differs, or the window has ended.
func outdated(op ctlOp, w Want, now time.Time) bool {
	return op.window != w.Window || op.targetW != w.TargetW || (w.Window != 0 && !now.Before(w.Until))
}

// startControl prepares control for a new session. With control on and a
// connection that can write, it starts the control timer and the Changed
// channel, marks a reconnect once the process has decided a cycle, and
// queues a control read ahead of identity. A connection that cannot write
// leaves control off with an Error log once per process; reads continue.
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

// controlRead reads controlSpan, records it like any read, runs [decide] on
// it and queues the result, replacing the queue. A Modbus exception keeps
// the connection, fails the two rows and tries the cycle again after
// controlRetry; any other error or an undecodable response loses the
// connection. It reports false when the session must end.
func (s *session) controlRead(ctx context.Context) bool {
	p := s.p
	start := time.Now()
	words, err := s.conn.ReadHolding(ctx, controlSpan.Start, controlSpan.Count)
	s.lastEnd = time.Now()
	if ctx.Err() != nil {
		return false
	}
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
	now := time.Now()
	w := p.ctl.Want(now)
	ops, wake := decide(rb, w, &p.mem, now)
	s.ctl = ops
	s.arm(wake)
	p.noteDecision(rb, w, s.lastEnd)
	p.publish()
	return true
}

// controlWrite sends op and records the outcome. An acknowledged write
// updates the memory and logs the take, target, release or heartbeat. A
// Modbus exception is a failed write: counted, the connection kept, the
// write held back for controlRetry. Any other error is a failed write that
// loses the connection and leaves the point unknown. A write whose register
// is off the allowlist is never sent. It reports false when the session
// must end.
func (s *session) controlWrite(ctx context.Context, op ctlOp) bool {
	p := s.p
	addr := op.kind.register()
	if !stream.ControlWritable(addr) {
		return true
	}
	start := time.Now()
	err := s.writer.WriteRegister(ctx, addr, op.value)
	s.lastEnd = time.Now()
	if ctx.Err() != nil {
		return false
	}
	c := &p.control
	c.Writes++
	if err != nil {
		return s.writeFailed(op, addr, start, err)
	}
	c.Streak = 0
	if sameWrite(op, p.mem.failed) {
		p.mem.retryAt, p.mem.failed = time.Time{}, ctlOp{}
	}
	switch op.kind {
	case opTarget:
		p.mem.lastWrittenTarget, p.mem.targetWindow = int16(op.value), op.window
		if c.PointRead == 1 {
			p.log.Info("control target", slog.Int("target_w", int(op.targetW)))
		}
	case opPoint:
		if op.value == 1 {
			p.log.Info("control take", slog.Int("target_w", int(op.targetW)), slog.Time("until", p.mem.acted.Until))
			break
		}
		c.LastReleaseReason, c.LastReleaseAt = op.reason, s.lastEnd
		p.log.Info("control release", slog.String("reason", string(op.reason)))
	case opHeartbeat:
		p.mem.lastHeartbeat = s.lastEnd
		c.LastHeartbeat = s.lastEnd
		c.Heartbeats++
		p.log.Debug("control heartbeat")
		s.arm(p.mem.nextWake(p.mem.acted, s.lastEnd))
	}
	p.publish()
	return true
}

// writeFailed records the failed write op to addr, sent at start, and
// reports whether the session continues. It continues after a Modbus
// exception, holding the write back until controlRetry has passed; any
// other error goes through the loss path with the point unknown.
func (s *session) writeFailed(op ctlOp, addr uint16, start time.Time, err error) bool {
	p := s.p
	c := &p.control
	c.WriteFailures++
	c.Streak++
	c.LastError, c.LastErrorAt = err.Error(), s.lastEnd
	name := ""
	if r, ok := stream.ByAddress(addr); ok {
		name = r.Name
	}
	p.log.Warn("control write failed", slog.String("register", name), slog.Int("streak", c.Streak), slog.String("err", err.Error()))
	if _, exception := stream.ExceptionCode(err); exception {
		p.mem.retryAt, p.mem.failed = s.lastEnd.Add(controlRetry), op
		if op.kind == opHeartbeat {
			s.arm(p.mem.retryAt)
		}
		p.publish()
		return true
	}
	p.mem.pointUnknown = true
	block := stream.PollBlock{Span: stream.Span{Start: addr, Count: 1}, Tier: stream.TierSlow}
	p.noteLoss(block, start, s.lastEnd, err)
	s.lose(block, err)
	return false
}

// noteDecision records a control read rb taken at at and the Want w it was
// decided against in the reconcile status, and derives the state:
// releasing while the point reads non-zero with no hold wanted or a release
// owed, holding while a hold is wanted, idle otherwise.
func (p *Poller) noteDecision(rb readback, w Want, at time.Time) {
	c := &p.control
	c.PointRead, c.TargetRead, c.ReadAt = int64(rb.point), int64(rb.target), at
	c.WantHold, c.WantTargetW, c.Until = w.Hold, int64(w.TargetW), w.Until
	state := telemetry.ControlIdle
	switch {
	case rb.point != 0 && (!w.Hold || p.mem.releaseOwed):
		state = telemetry.ControlReleasing
	case w.Hold:
		state = telemetry.ControlHolding
	}
	p.setControlState(state, "")
}

// setControlState moves the reconcile status to state with reason, setting
// Since when either changes.
func (p *Poller) setControlState(state, reason string) {
	c := &p.control
	if c.State != state || c.Reason != reason {
		c.State, c.Reason, c.Since = state, reason, time.Now()
	}
}
