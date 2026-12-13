package publisher

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// Modes a [Service] reports in [Status].
const (
	ModeMock   = "mock"
	ModeBroker = "broker"
)

// PublishTimeout bounds each publish, on top of the caller's context.
const PublishTimeout = 5 * time.Second

// ErrNoSerial reports a device whose identity was read but whose serial
// number is empty, so it has no device ID.
var ErrNoSerial = errors.New("device reported no serial number")

// Options configures a [Service].
type Options struct {
	// Publisher receives every message, always retained.
	Publisher Publisher
	// Config names the device's topics; its DeviceID must be set.
	Config homeassistant.Config
	// Source supplies the current snapshot.
	Source SnapshotSource
	// Log receives the service's logs; nil discards them.
	Log *slog.Logger
	// Mode is [ModeMock] or [ModeBroker], reported by [Service.Status].
	Mode string
	// Connected reports the broker connection; nil means always connected
	// (mock mode).
	Connected func() bool
	// Plan returns the plan state document at now, with ok false until the
	// plan's recovery has closed; nil means control off, and no plan
	// document is published.
	Plan func(now time.Time) (payload []byte, ok bool)
}

// Status is a point-in-time view of a [Service] for the status page.
// LastPublish is the time of the last successful publish, Failures the
// total of failed publishes, and LastError and LastErrorAt the latest of
// them; zero values mean none yet.
type Status struct {
	Mode        string
	Connected   bool
	DeviceID    string
	LastPublish time.Time
	Failures    int
	LastError   string
	LastErrorAt time.Time
}

// Service publishes one device's discovery configs, availability, state
// document and, with control on, plan document through a [Publisher],
// retained; with control off its republish pass removes the control
// entities and the retained plan instead.
//
// Every publishing method ([Service.Republish], [Service.Tick],
// [Service.Offline]) first takes sem, a one-slot channel semaphore, with a
// select on the caller's context. The republish pass runs on the client's
// connection-up goroutine while the loop and the teardown run on others;
// holding the slot keeps their messages from interleaving, so discovery
// always precedes the state it describes. A channel rather than a
// sync.Mutex because acquiring it gives up when the context ends: Offline
// never blocks past its deadline behind a pass stalled on a dead broker.
// The slot also guards what was last published.
//
// [Service.Status] reads a separate mutex and never waits on the slot, so
// the status page renders while a publish is stuck.
type Service struct {
	pub       Publisher
	cfg       homeassistant.Config
	src       SnapshotSource
	log       *slog.Logger
	mode      string
	connected func() bool
	plan      func(time.Time) ([]byte, bool)
	// buildState is cfg.BuildState, replaced in tests.
	buildState func(*telemetry.Snapshot, time.Time) (homeassistant.Message, error)

	sem chan struct{}
	// Guarded by sem.
	discovered     bool
	firmware       string
	bridgeOwed     bool
	deviceKnown    bool
	deviceOnline   bool
	state          []byte
	planDoc        []byte
	failing        int
	idChangeLogged bool

	mu     sync.Mutex
	status Status
}

// NewService returns a Service publishing through opts.Publisher. Nothing
// is published until [Service.Republish] or [Service.Tick] is called.
func NewService(opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{
		pub:        opts.Publisher,
		cfg:        opts.Config,
		src:        opts.Source,
		log:        log,
		mode:       opts.Mode,
		connected:  opts.Connected,
		plan:       opts.Plan,
		buildState: opts.Config.BuildState,
		sem:        make(chan struct{}, 1),
		bridgeOwed: true,
	}
}

// Republish publishes everything for the current snapshot, in order: every
// discovery config, then, with control off ([homeassistant.Config.Control]
// false), the control removal ([homeassistant.Config.BuildControlRemoval]),
// bridge online, device availability, the state document, then the plan
// document when [Options.Plan] reports it available, each regardless of what
// was published before. It is the connection-up hook, since the broker may
// have lost what it retained. Only Republish sends the removal; no tick
// repeats it.
//
// It checks ctx before every message and returns as soon as ctx has ended,
// so a pass cancelled by shutdown never publishes online after offline. A
// failed publish is logged and the rest still go; what succeeded is
// remembered for [Service.Tick] and what failed is forgotten, so the next
// tick publishes it again. With no snapshot it publishes nothing.
func (s *Service) Republish(ctx context.Context) {
	if s.acquire(ctx) != nil {
		return
	}
	defer s.release()
	s.pass(ctx, time.Now(), true)
}

// Tick publishes what changed since the last successful publish, in the
// order [Service.Republish] uses: every discovery config again when it was
// never fully published or the snapshot's firmware differs from the one it
// was published with; bridge online when the last attempt failed or none
// was made; device availability at now when unknown or changed; the state
// document at now when its bytes differ; the plan document when available
// and its bytes differ. It never sends the control removal. A failed
// publish is retried on the next tick. While [Options.Connected] reports
// false it does nothing and counts nothing; the next connection-up pass
// catches up.
func (s *Service) Tick(ctx context.Context, now time.Time) {
	if !s.isConnected() || s.acquire(ctx) != nil {
		return
	}
	defer s.release()
	s.pass(ctx, now, false)
}

// Run calls [Service.Tick] once per interval until ctx ends. serve runs it
// at POLL_FAST_INTERVAL, so the state is published at most once per fast
// poll.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick(ctx, time.Now())
		}
	}
}

// Offline publishes device offline, then bridge offline, and forgets the
// remembered availability. It returns ctx's error if the semaphore cannot
// be taken before ctx ends, otherwise the joined publish errors. It also
// clears any owed bridge online, so a later tick does not retry that
// publish; it does not stop a later tick from publishing device
// availability again. What keeps online from following offline is the
// caller's teardown order: the loop has returned and every republish
// pass's context has been cancelled before Offline runs.
func (s *Service) Offline(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	deviceErr := s.publish(ctx, s.cfg.DeviceAvailability(false))
	bridgeErr := s.publish(ctx, s.cfg.Availability(false))
	s.deviceKnown = false
	s.bridgeOwed = false
	return errors.Join(deviceErr, bridgeErr)
}

// Status returns the service's current status without waiting on a
// publish in progress.
func (s *Service) Status() Status {
	s.mu.Lock()
	st := s.status
	s.mu.Unlock()
	st.Mode = s.mode
	st.Connected = s.isConnected()
	st.DeviceID = s.cfg.DeviceID
	return st
}

// AwaitDeviceID returns the snapshot's device ID once it is non-empty,
// checking at once and then every interval; [ErrNoSerial] once the identity
// has been read with an empty device ID; or ctx's error when ctx ends
// first. A nil snapshot counts as nothing read yet.
func AwaitDeviceID(ctx context.Context, src SnapshotSource, interval time.Duration) (string, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if snap := src.Snapshot(); snap != nil {
			if snap.DeviceID != "" {
				return snap.DeviceID, nil
			}
			if snap.IdentityRead {
				return "", ErrNoSerial
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

// acquire takes the semaphore's slot, or returns ctx's error once ctx has
// ended.
func (s *Service) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release frees the semaphore's slot.
func (s *Service) release() {
	<-s.sem
}

// isConnected reports the broker connection; true without a Connected
// function.
func (s *Service) isConnected() bool {
	return s.connected == nil || s.connected()
}

// pass publishes the current snapshot at now in discovery, removal, bridge,
// device, state, plan order: everything when force is set, otherwise only
// what changed; the removal goes only with force and control off.
// A failed publish forgets what it replaces, since the broker may no longer
// hold it, so the next tick publishes it again. A state document that cannot
// be built skips only the state step; the plan document still follows. It
// stops as soon as ctx has ended. The caller holds the semaphore.
func (s *Service) pass(ctx context.Context, now time.Time, force bool) {
	snap := s.src.Snapshot()
	if snap == nil {
		return
	}
	if snap.DeviceID != "" && snap.DeviceID != s.cfg.DeviceID && !s.idChangeLogged {
		s.idChangeLogged = true
		s.log.ErrorContext(ctx, "device id changed; restart to rediscover", "id", s.cfg.DeviceID, "new_id", snap.DeviceID)
	}

	if fw := homeassistant.Firmware(snap); force || !s.discovered || fw != s.firmware {
		s.publishDiscovery(ctx, fw)
	}
	if force && !s.cfg.Control {
		s.publishControlRemoval(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	if force || s.bridgeOwed {
		s.bridgeOwed = s.publish(ctx, s.cfg.Availability(true)) != nil
	}
	if ctx.Err() != nil {
		return
	}
	if online := homeassistant.DeviceAvailable(snap, now); force || !s.deviceKnown || online != s.deviceOnline {
		s.deviceKnown = s.publish(ctx, s.cfg.DeviceAvailability(online)) == nil
		s.deviceOnline = online
	}
	if ctx.Err() != nil {
		return
	}
	s.publishState(ctx, snap, now, force)
	s.publishPlan(ctx, now, force)
}

// publishState publishes the state document for snap at now when force is
// set or its bytes differ from the last published. A build failure is
// logged and skips the step; a publish failure forgets the last published,
// so the next tick retries. The caller holds the semaphore.
func (s *Service) publishState(ctx context.Context, snap *telemetry.Snapshot, now time.Time, force bool) {
	state, err := s.buildState(snap, now)
	if err != nil {
		s.log.ErrorContext(ctx, "mqtt build failed", "err", err)
		return
	}
	if force || !bytes.Equal(state.Payload, s.state) {
		s.state = nil
		if s.publish(ctx, state) == nil {
			s.state = state.Payload
		}
	}
}

// publishPlan publishes the plan document at now on the plan topic when
// [Options.Plan] reports it available and force is set or its bytes differ
// from the last published. A failure forgets the last published, so the
// next tick retries. The caller holds the semaphore.
func (s *Service) publishPlan(ctx context.Context, now time.Time, force bool) {
	if s.plan == nil || ctx.Err() != nil {
		return
	}
	doc, ok := s.plan(now)
	if !ok || !force && bytes.Equal(doc, s.planDoc) {
		return
	}
	s.planDoc = nil
	if s.publish(ctx, homeassistant.Message{Topic: s.cfg.PlanTopic(), Payload: doc}) == nil {
		s.planDoc = doc
	}
}

// publishControlRemoval publishes the empty retained payloads that remove
// the control entities and the retained plan document, checking ctx before
// each. Failures are counted and logged like any publish and not retried.
func (s *Service) publishControlRemoval(ctx context.Context) {
	for _, m := range s.cfg.BuildControlRemoval() {
		if ctx.Err() != nil {
			return
		}
		_ = s.publish(ctx, m)
	}
}

// publishDiscovery publishes every discovery config with firmware, checking
// ctx before each, and remembers whether all of them succeeded.
func (s *Service) publishDiscovery(ctx context.Context, firmware string) {
	msgs, err := s.cfg.BuildDiscovery(firmware)
	if err != nil {
		s.log.ErrorContext(ctx, "mqtt build failed", "err", err)
		return
	}
	all := true
	for _, m := range msgs {
		if ctx.Err() != nil {
			return
		}
		if s.publish(ctx, m) != nil {
			all = false
		}
	}
	s.discovered, s.firmware = all, firmware
}

// publish sends m retained within [PublishTimeout] and accounts for the
// result. A failure while ctx has ended is cancellation, not a broker
// fault: it is returned but neither counted nor logged. Real failures are
// counted and logged by transition: the first since the last success at
// Warn, then nothing until a success logs the recovery with the count.
// The caller holds the semaphore.
func (s *Service) publish(ctx context.Context, m homeassistant.Message) error {
	pctx, cancel := context.WithTimeout(ctx, PublishTimeout)
	defer cancel()
	err := s.pub.Publish(pctx, m.Topic, m.Payload, true)
	switch {
	case err == nil:
		s.mu.Lock()
		s.status.LastPublish = time.Now()
		s.mu.Unlock()
		if s.failing > 0 {
			s.log.InfoContext(ctx, "mqtt publish recovered", "failures", s.failing)
			s.failing = 0
		}
	case ctx.Err() == nil:
		s.mu.Lock()
		s.status.Failures++
		s.status.LastError = err.Error()
		s.status.LastErrorAt = time.Now()
		s.mu.Unlock()
		if s.failing == 0 {
			s.log.WarnContext(ctx, "mqtt publish failed", "topic", m.Topic, "err", err)
		}
		s.failing++
	}
	return err
}
