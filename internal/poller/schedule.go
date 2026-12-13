package poller

import (
	"context"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
)

// session is the scheduling state of one connection: the pending blocks of
// each tier, when each tier's pass began, which tiers have completed a pass
// on this connection, the identity blocks waiting for a retry after an
// exception, and when the last response ended, on this or an earlier
// connection.
//
// With control on and a connection that can write, it also holds the
// control queue, taken before every tier queue, the connection's
// [RegisterWriter], the control timer and the controller's Changed channel,
// whether a control read is owed after an exception, the control point as
// the last control read or acknowledged point write on this connection left
// it (unknown until the first), and whether the connection was lost. With
// control off, or a connection that cannot write, the channels are nil and
// never fire, and the control queue stays empty.
type session struct {
	p             *Poller
	conn          Conn
	queue         [tierCount][]stream.PollBlock
	passStart     [tierCount]time.Time
	passed        [tierCount]bool
	identityRetry []stream.PollBlock
	lastEnd       time.Time

	ctl        []ctlOp
	writer     RegisterWriter
	ctlT       *time.Timer
	ctlC       <-chan time.Time
	changed    <-chan struct{}
	reread     bool
	point      uint16
	pointKnown bool
	lost       bool
}

// session polls conn until the connection is lost or ctx ends, and closes it
// before returning. It queues a control read (with control on), then
// identity, fast and slow passes at once, then takes pending work one
// request at a time in control, identity, fast, slow order, so a control
// operation or a fast pass that falls due pre-empts a slow pass at the next
// block boundary. The tickers are made here, so each connection starts
// their periods afresh. The pace applies to every request, reads and writes
// alike, and carries over from the previous connection through p.lastEnd,
// so the first request after a reconnect is paced too.
//
// With control on, requests run under [context.WithoutCancel], so the one
// in flight when ctx ends completes and is recorded; the loop then sees ctx
// and, before the connection closes, [session.shutdownRelease] releases the
// control point, exempt from the pace.
func (p *Poller) session(ctx context.Context, conn Conn) {
	defer func() { _ = conn.Close() }()
	fastT := time.NewTicker(p.fast)
	defer fastT.Stop()
	slowT := time.NewTicker(p.slow)
	defer slowT.Stop()

	s := &session{p: p, conn: conn, lastEnd: p.lastEnd}
	defer func() { p.lastEnd = s.lastEnd }()
	s.startControl()
	defer s.stopControl()
	defer s.shutdownRelease(ctx)
	now := time.Now()
	for i := range s.queue {
		s.queue[i] = p.byTier[i]
		s.passStart[i] = now
		s.passed[i] = len(p.byTier[i]) == 0
	}
	for {
		if ctx.Err() != nil {
			return
		}
		s.drainTicks(fastT.C, slowT.C)
		control := len(s.ctl) > 0
		b, ok := s.next()
		if !control && !ok {
			if !s.waitTick(ctx, nil, fastT.C, slowT.C) {
				return
			}
			continue
		}
		if !s.lastEnd.IsZero() {
			if d := time.Until(s.lastEnd.Add(p.pace)); d > 0 {
				pace := time.NewTimer(d)
				waited := s.waitTick(ctx, pace.C, fastT.C, slowT.C)
				pace.Stop()
				if !waited {
					return
				}
				continue
			}
		}
		if control {
			if !s.runControl(ctx) {
				return
			}
			continue
		}
		if !s.read(ctx, b) {
			return
		}
	}
}

// drainTicks handles every tick already due without blocking, the hourly
// summary, the control timer and a plan change included.
func (s *session) drainTicks(fastC, slowC <-chan time.Time) {
	for {
		select {
		case <-s.p.obs.hourC:
			s.p.logHourly()
		case <-s.ctlC:
			s.onControlWake()
		case <-s.changed:
			s.onChanged()
		case <-fastC:
			s.onTick(stream.TierFast)
		case <-slowC:
			s.onTick(stream.TierSlow)
		default:
			return
		}
	}
}

// waitTick blocks until ctx ends, wake fires, a tier ticks, the hourly
// summary falls due, the control timer fires or the plan changes, handling
// the event. It reports false when ctx ended. A nil wake never fires.
func (s *session) waitTick(ctx context.Context, wake, fastC, slowC <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case <-wake:
	case <-s.p.obs.hourC:
		s.p.logHourly()
	case <-s.ctlC:
		s.onControlWake()
	case <-s.changed:
		s.onChanged()
	case <-fastC:
		s.onTick(stream.TierFast)
	case <-slowC:
		s.onTick(stream.TierSlow)
	}
	return true
}

// next returns the head of the first non-empty tier queue in identity,
// fast, slow order. The loop takes the control queue before it.
func (s *session) next() (stream.PollBlock, bool) {
	for _, q := range s.queue {
		if len(q) > 0 {
			return q[0], true
		}
	}
	return stream.PollBlock{}, false
}

// pop removes the head of b's tier queue, which is b.
func (s *session) pop(b stream.PollBlock) {
	i := index(b.Tier)
	s.queue[i] = s.queue[i][1:]
}

// onTick starts a pass of tier unless one is still pending, which is an
// overrun: counted and dropped. A fast tick also re-queues the identity
// blocks waiting for a retry, when no identity pass is pending.
func (s *session) onTick(tier stream.Tier) {
	p := s.p
	i := index(tier)
	if len(s.queue[i]) > 0 {
		p.tiers[i].Overruns++
		p.noteOverrun(i)
		p.publish()
		return
	}
	now := time.Now()
	s.queue[i] = p.byTier[i]
	s.passStart[i] = now
	id := index(stream.TierIdentity)
	if tier == stream.TierFast && len(s.identityRetry) > 0 && len(s.queue[id]) == 0 {
		s.queue[id] = s.identityRetry
		s.identityRetry = nil
		s.passStart[id] = now
	}
}

// read reads block b and records the outcome. It reports false when the
// session must end: with control off, ctx ended (nothing counted); or the
// connection was lost. With control on the request runs under
// [context.WithoutCancel] and its outcome is recorded even if ctx ended
// meanwhile; the loop checks ctx after it. A Modbus exception keeps the
// connection; a failed identity block then waits for a retry on the next
// fast tick.
func (s *session) read(ctx context.Context, b stream.PollBlock) bool {
	p := s.p
	ti := index(b.Tier)
	reqCtx := ctx
	if s.writer != nil {
		reqCtx = context.WithoutCancel(ctx)
	}
	start := time.Now()
	words, err := s.conn.ReadHolding(reqCtx, b.Span.Start, b.Span.Count)
	s.lastEnd = time.Now()
	if s.writer == nil && ctx.Err() != nil {
		return false
	}
	_, exception := stream.ExceptionCode(err)
	switch {
	case exception:
		p.table.Fail(b.Span, err.Error())
		p.tiers[ti].Exceptions++
		p.link.Exceptions++
		p.noteException(b, err)
		s.pop(b)
		if b.Tier == stream.TierIdentity {
			s.identityRetry = append(s.identityRetry, b)
		}
	case err != nil:
		p.noteLoss(b, start, s.lastEnd, err)
		s.lose(b, err)
		return false
	default:
		fields, err := stream.DecodeSpan(b.Span, words)
		if err != nil {
			p.noteLoss(b, start, s.lastEnd, err)
			s.lose(b, err)
			return false
		}
		p.table.Update(fields, s.lastEnd)
		p.link.Reads++
		p.noteRead(b, fields, start, s.lastEnd)
		s.pop(b)
		if b.Tier == stream.TierIdentity {
			p.identityOK[b.Span.Start] = true
		}
	}
	if len(s.queue[ti]) == 0 {
		p.tiers[ti].Passes++
		p.tiers[ti].LastComplete = s.lastEnd
		p.tiers[ti].LastDuration = s.lastEnd.Sub(s.passStart[ti])
		s.passDone(ti)
	}
	p.publish()
	return true
}

// passDone notes that a pass of the tier at index i completed on this
// connection. Once the connection has completed its full first sweep, an
// identity pass, a fast pass and a slow pass, it has proved itself and the
// dial backoff resets; a connection lost before then leaves the backoff
// growing, so a device that always drops part-way through the sweep is
// redialled on the growing schedule rather than at once. A pass completes
// when its queue drains, even if some blocks failed with an exception (an
// identity block then waits for a retry), so exceptions never hold the
// reset back.
func (s *session) passDone(i int) {
	s.passed[i] = true
	for _, passed := range s.passed {
		if !passed {
			return
		}
	}
	s.p.attempts = 0
}

// lose records a lost connection while sending the request for b: the
// block's rows get err, every tier with a pass in progress counts a partial
// pass, and every queue, the control queue included, and the identity retry
// list are cleared. A tier block that was lost is still the head of its
// tier's queue, so its tier counts as in progress; a control request's
// block heads no tier queue, and only the tiers with blocks pending count.
// A lost connection has nothing to release at shutdown.
func (s *session) lose(b stream.PollBlock, err error) {
	p := s.p
	s.lost = true
	p.table.Fail(b.Span, err.Error())
	for i := range s.queue {
		if len(s.queue[i]) > 0 {
			p.tiers[i].Partial++
		}
		s.queue[i] = nil
	}
	s.ctl = nil
	s.identityRetry = nil
	p.publish()
}
