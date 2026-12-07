package poller

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// dialReminder is how long the dial-failure log waits after a Warn line
// before the next failure is logged at Warn again rather than Debug.
const dialReminder = 5 * time.Minute

// observer is the poller's observability state beyond the link and tier
// counters: the minute buckets, the oddity log, which blocks are failing
// with an exception, which tiers have logged an overrun, the outage and
// dial-reminder clocks, and the hourly summary's baseline. Only the Run
// goroutine touches it.
type observer struct {
	odd           *telemetry.OddityLog
	minutes       [60]telemetry.MinuteBucket
	failing       map[uint16]bool
	overrunLogged [tierCount]bool
	downSince     time.Time
	lastDialWarn  time.Time
	hourC         <-chan time.Time
	hourBase      hourCounts
	hourSlowest   time.Duration
}

// newObserver returns an observer with nothing seen.
func newObserver() observer {
	return observer{odd: telemetry.NewOddityLog(), failing: make(map[uint16]bool)}
}

// hourCounts are the cumulative counters the hourly summary reports as
// deltas.
type hourCounts struct {
	reads, slowReads, timeouts, transportErrors, exceptions, reconnects, overruns int
}

// counts returns the poller's cumulative counters now.
func (p *Poller) counts() hourCounts {
	c := hourCounts{
		reads:           p.link.Reads,
		slowReads:       p.link.SlowReads,
		timeouts:        p.link.Timeouts,
		transportErrors: p.link.TransportErrors,
		exceptions:      p.link.Exceptions,
		reconnects:      p.link.Reconnects(),
	}
	for _, ts := range p.tiers {
		c.overruns += ts.Overruns
	}
	return c
}

// startObserving begins the outage clock and the hourly summary at Run's
// start; hourC is the hourly ticker's channel.
func (p *Poller) startObserving(hourC <-chan time.Time) {
	p.obs.hourC = hourC
	p.obs.downSince = time.Now()
	p.obs.hourBase = p.counts()
	p.obs.hourSlowest = 0
}

// logHourly logs the hourly summary of the counters' change since the last
// one, then starts the next hour.
func (p *Poller) logHourly() {
	now, base := p.counts(), p.obs.hourBase
	p.log.Info("hourly summary",
		slog.Int("reads", now.reads-base.reads),
		slog.Int("slow_reads", now.slowReads-base.slowReads),
		slog.Duration("slowest", p.obs.hourSlowest),
		slog.Int("timeouts", now.timeouts-base.timeouts),
		slog.Int("transport_errors", now.transportErrors-base.transportErrors),
		slog.Int("exceptions", now.exceptions-base.exceptions),
		slog.Int("reconnects", now.reconnects-base.reconnects),
		slog.Int("overruns", now.overruns-base.overruns),
	)
	p.obs.hourBase = now
	p.obs.hourSlowest = 0
}

// noteConnected logs a successful dial with the outage it ended, and ends
// the outage for the dial-failure reminder.
func (p *Poller) noteConnected() {
	p.log.Info("connected",
		slog.Int("connection", p.link.Connections),
		slog.Int("attempts", p.attempts),
		slog.Duration("outage", time.Since(p.obs.downSince)),
	)
	p.obs.lastDialWarn = time.Time{}
}

// noteDialFailure records err as the last error and logs it: at Warn for
// the first failure of an outage and then once every [dialReminder], at
// Debug otherwise. Dial failures are not bucketed.
func (p *Poller) noteDialFailure(err error) {
	now := time.Now()
	p.link.LastError, p.link.LastErrorAt = err.Error(), now
	level := slog.LevelDebug
	if p.obs.lastDialWarn.IsZero() || now.Sub(p.obs.lastDialWarn) >= dialReminder {
		level = slog.LevelWarn
		p.obs.lastDialWarn = now
	}
	p.log.Log(context.Background(), level, "dial failed", slog.Int("attempts", p.attempts), slog.String("err", err.Error()))
}

// noteLoss classifies the error that lost the connection while reading b
// from start to end as a timeout or a transport error, counts it in the
// link and in the minute bucket of start, records it as the last error,
// starts the outage clock and logs it.
func (p *Poller) noteLoss(b stream.PollBlock, start, end time.Time, err error) {
	kind := "transport"
	if errors.Is(err, os.ErrDeadlineExceeded) {
		kind = "timeout"
		p.link.Timeouts++
	} else {
		p.link.TransportErrors++
	}
	minute := start.UTC().Minute()
	p.obs.minutes[minute].Failures++
	p.link.LastError, p.link.LastErrorAt = err.Error(), end
	p.obs.downSince = end
	p.log.Warn("connection lost",
		slog.String("kind", kind),
		slog.String("block", b.Span.String()),
		slog.String("tier", b.Tier.String()),
		slog.Duration("duration", end.Sub(start)),
		slog.Int("minute", minute),
		slog.String("err", err.Error()),
	)
}

// noteException logs b's move from ok to failing with a Modbus exception;
// a block already failing logs nothing.
func (p *Poller) noteException(b stream.PollBlock, err error) {
	if p.obs.failing[b.Span.Start] {
		return
	}
	p.obs.failing[b.Span.Start] = true
	code, _ := stream.ExceptionCode(err)
	p.log.Warn("block exception",
		slog.String("block", b.Span.String()),
		slog.String("tier", b.Tier.String()),
		slog.Int("code", int(code)),
	)
}

// noteRead observes a successful read of b from start to end that decoded
// to fields: it may become the slowest read of the process and of the hour,
// a slow read is counted, bucketed and logged, a failing block's recovery is
// logged, and the unmasked fields are checked for oddities.
func (p *Poller) noteRead(b stream.PollBlock, fields []stream.Field, start, end time.Time) {
	d := end.Sub(start)
	if d > p.link.Slowest.Duration {
		p.link.Slowest = telemetry.SlowRead{Span: b.Span, Duration: d, At: start}
	}
	p.obs.hourSlowest = max(p.obs.hourSlowest, d)
	if d >= telemetry.SlowReadThreshold {
		minute := start.UTC().Minute()
		p.link.SlowReads++
		p.obs.minutes[minute].Slow++
		p.log.Warn("slow read",
			slog.String("block", b.Span.String()),
			slog.Duration("duration", d),
			slog.Int("minute", minute),
		)
	}
	if p.obs.failing[b.Span.Start] {
		delete(p.obs.failing, b.Span.Start)
		p.log.Info("block recovered",
			slog.String("block", b.Span.String()),
			slog.String("tier", b.Tier.String()),
		)
	}
	for _, o := range p.obs.odd.Check(fields, end) {
		p.log.Warn("odd value",
			slog.String("register", o.Register),
			slog.String("kind", string(o.Kind)),
			slog.String("value", o.Value),
		)
	}
}

// noteOverrun logs the first overrun of the tier at index i in the
// process; later ones appear only in the hourly summary.
func (p *Poller) noteOverrun(i int) {
	if p.obs.overrunLogged[i] {
		return
	}
	p.obs.overrunLogged[i] = true
	p.log.Warn("tier overrun", slog.String("tier", p.tiers[i].Tier.String()))
}
