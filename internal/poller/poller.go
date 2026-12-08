// Package poller runs the single poll loop that reads the device's poll plan
// tier by tier and publishes an immutable [telemetry.Snapshot] after every
// read and every change of link state, carrying the raw table's device ID.
//
// One goroutine owns the one connection: it dials, reads the identity, fast
// and slow blocks with a minimum pace between requests, and on a lost
// connection closes it before redialling with backoff, so the poller never
// holds two connections. It sees the device only through [Conn] and
// [DialFunc] and never imports the Modbus client; it recognises a Modbus
// exception through [stream.ExceptionCode]. Time comes from the
// time package directly, which testing/synctest fakes in tests.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/stream"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// Conn is one open connection to the device.
type Conn interface {
	// ReadHolding reads count holding registers from addr with function 03.
	ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
	// Close closes the connection.
	Close() error
}

// DialFunc opens a connection to the device. On error it should return a nil
// Conn; a Conn returned alongside an error is closed and not used.
type DialFunc func(ctx context.Context) (Conn, error)

// Options configures a [Poller].
type Options struct {
	// Dial opens each connection; required.
	Dial DialFunc
	// FastInterval and SlowInterval are the tier poll intervals; FastInterval
	// must be positive and SlowInterval at least FastInterval.
	FastInterval, SlowInterval time.Duration
	// Pace is the minimum gap between the end of one response and the next
	// request; zero means none. Pace times the number of fast blocks must
	// not exceed FastInterval, or the fast pass could never fit its interval.
	Pace time.Duration
	// Log receives the poller's log lines; nil discards them.
	Log *slog.Logger
}

// tierCount is the number of tiers the poller schedules.
const tierCount = 3

// tierOrder is the tiers in scheduling priority; a tier's position here is
// its [tierIndex] and its position in a snapshot's Tiers.
var tierOrder = [tierCount]stream.Tier{stream.TierIdentity, stream.TierFast, stream.TierSlow}

// tierIndex returns the array index of tier t, and false for a tier the
// poller does not schedule. [New] rejects a poll plan holding such a tier,
// so after construction every block's tier has an index.
func tierIndex(t stream.Tier) (int, bool) {
	switch t {
	case stream.TierIdentity:
		return 0, true
	case stream.TierFast:
		return 1, true
	case stream.TierSlow:
		return 2, true
	}
	return 0, false
}

// index returns the array index of tier t, which [New] has checked.
func index(t stream.Tier) int {
	i, _ := tierIndex(t)
	return i
}

// tierInterval returns the poll interval of tier t: none for identity,
// which is read once per connection, and fast or slow otherwise. It reports
// false for a tier the poller does not schedule.
func tierInterval(t stream.Tier, fast, slow time.Duration) (time.Duration, bool) {
	switch t {
	case stream.TierIdentity:
		return 0, true
	case stream.TierFast:
		return fast, true
	case stream.TierSlow:
		return slow, true
	}
	return 0, false
}

// Poller polls the device and publishes snapshots. Build it with [New], run
// it once with [Poller.Run] and read it from any goroutine with
// [Poller.Snapshot].
type Poller struct {
	dial       DialFunc
	fast, slow time.Duration
	pace       time.Duration
	log        *slog.Logger

	byTier [tierCount][]stream.PollBlock

	table      *telemetry.Table
	tiers      [tierCount]telemetry.TierStatus
	link       telemetry.Link
	identityOK map[uint16]bool
	lastEnd    time.Time
	attempts   int
	obs        observer

	snap atomic.Pointer[telemetry.Snapshot]
}

// New validates opts, builds the poll plan and the raw table, and publishes
// an initial snapshot: every row never read and the link connecting. An
// error names the invalid option, wraps the poll plan's error, or names a
// plan block whose tier the poller does not schedule. A Pace too long for
// the fast pass to fit its interval is refused with the shortest workable
// FastInterval; the error also names POLL_PACE and POLL_FAST_INTERVAL, the
// variables those options come from in serve.
func New(opts Options) (*Poller, error) {
	switch {
	case opts.Dial == nil:
		return nil, errors.New("poller: Dial is nil")
	case opts.FastInterval <= 0:
		return nil, fmt.Errorf("poller: FastInterval %v is not positive", opts.FastInterval)
	case opts.SlowInterval < opts.FastInterval:
		return nil, fmt.Errorf("poller: SlowInterval %v is below FastInterval %v", opts.SlowInterval, opts.FastInterval)
	case opts.Pace < 0:
		return nil, fmt.Errorf("poller: Pace %v is negative", opts.Pace)
	}
	plan, err := stream.PollPlan()
	if err != nil {
		return nil, fmt.Errorf("poller: %w", err)
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p := &Poller{
		dial:       opts.Dial,
		fast:       opts.FastInterval,
		slow:       opts.SlowInterval,
		pace:       opts.Pace,
		log:        log,
		table:      telemetry.NewTable(plan),
		identityOK: make(map[uint16]bool),
		obs:        newObserver(),
		link:       telemetry.Link{State: telemetry.LinkConnecting, Since: time.Now()},
	}
	for _, b := range plan {
		i, ok := tierIndex(b.Tier)
		if !ok {
			return nil, fmt.Errorf("poller: block %v has unscheduled tier %v", b.Span, b.Tier)
		}
		p.byTier[i] = append(p.byTier[i], b)
	}
	for i, tier := range tierOrder {
		interval, ok := tierInterval(tier, p.fast, p.slow)
		if !ok {
			return nil, fmt.Errorf("poller: tier %v has no interval", tier)
		}
		p.tiers[i] = telemetry.TierStatus{Tier: tier, Interval: interval}
	}
	fastBlocks := len(p.byTier[index(stream.TierFast)])
	if need := time.Duration(fastBlocks) * p.pace; need > p.fast {
		return nil, fmt.Errorf("poller: Pace (POLL_PACE) %v for %d fast blocks needs %v, above FastInterval (POLL_FAST_INTERVAL) %v; use a FastInterval of at least %v or a shorter Pace",
			p.pace, fastBlocks, need, p.fast, need)
	}
	p.publish()
	return p, nil
}

// Run polls until ctx ends, then returns after closing the connection. Call
// it once. The hourly log summary counts from the moment Run starts.
func (p *Poller) Run(ctx context.Context) {
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	p.startObserving(hour.C)
	for {
		conn := p.connect(ctx)
		if conn == nil {
			return
		}
		p.session(ctx, conn)
		if ctx.Err() != nil {
			return
		}
	}
}

// Snapshot returns the latest published snapshot. It is never nil and must
// not be modified.
func (p *Poller) Snapshot() *telemetry.Snapshot {
	return p.snap.Load()
}

// publish stores a new snapshot built from the poller's state. Nothing in it
// is shared with that state.
func (p *Poller) publish() {
	rows := p.table.Rows()
	p.snap.Store(&telemetry.Snapshot{
		At:           time.Now(),
		Rows:         rows,
		Reading:      telemetry.Build(rows),
		Tiers:        slices.Clone(p.tiers[:]),
		IdentityRead: p.identityRead(),
		DeviceID:     p.table.DeviceID(),
		Link:         p.link,
		Minutes:      p.obs.minutes,
		Oddities:     p.obs.odd.Recent(),
	})
}

// identityRead reports whether every identity block has read successfully
// at least once since the poller was built.
func (p *Poller) identityRead() bool {
	for _, b := range p.byTier[index(stream.TierIdentity)] {
		if !p.identityOK[b.Span.Start] {
			return false
		}
	}
	return true
}
