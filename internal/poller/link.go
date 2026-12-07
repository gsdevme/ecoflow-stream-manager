package poller

import (
	"context"
	"errors"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// backoffSteps are the waits before a dial, indexed by the dials made since
// the last reset and capped at the last step. The count resets once a
// connection completes its full first sweep: an identity, a fast and a slow
// pass.
var backoffSteps = []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}

// backoff returns the wait before a dial when n dials have been made since
// the last reset: 0, 1, 2, 4, 8, 16 s, then 30 s.
func backoff(n int) time.Duration {
	return backoffSteps[min(n, len(backoffSteps)-1)]
}

// connect dials until a connection opens, waiting [backoff] before each
// dial, and returns it with the link connected. A dial that fails but still
// returns a connection has it closed before the next dial. It returns nil
// only when ctx ends, closing any connection the dial opened.
func (p *Poller) connect(ctx context.Context) Conn {
	for {
		if d := backoff(p.attempts); d > 0 {
			now := time.Now()
			p.setLink(telemetry.LinkBackoff, now)
			p.link.NextRetry = now.Add(d)
			p.publish()
			if !p.sleep(ctx, d) {
				return nil
			}
		}
		p.setLink(telemetry.LinkConnecting, time.Now())
		p.publish()
		p.attempts++
		c, err := p.dial(ctx)
		if ctx.Err() != nil {
			if c != nil {
				_ = c.Close()
			}
			return nil
		}
		if err != nil && c != nil {
			_ = c.Close()
			c = nil
		}
		if err != nil || c == nil {
			if err == nil {
				err = errNoConn
			}
			p.link.DialFailures++
			p.noteDialFailure(err)
			continue
		}
		p.link.Connections++
		p.setLink(telemetry.LinkConnected, time.Now())
		p.noteConnected()
		p.publish()
		return c
	}
}

// setLink moves the link to state since at, clearing NextRetry.
func (p *Poller) setLink(state telemetry.LinkState, at time.Time) {
	p.link.State = state
	p.link.Since = at
	p.link.NextRetry = time.Time{}
}

// errNoConn stands in for the error of a dial that returned neither a
// connection nor an error.
var errNoConn = errors.New("poller: dial returned no connection")

// sleep waits for d unless ctx ends first, reporting whether it waited the
// whole time. An hourly summary that falls due meanwhile is logged.
func (p *Poller) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		case <-p.obs.hourC:
			p.logHourly()
		}
	}
}
