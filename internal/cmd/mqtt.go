// The MQTT bridge is serve's publishing side. Once the device ID is known it
// publishes the Home Assistant discovery configs, availability and state
// through a broker client in live mode with MQTT_BROKER_URL set, or into a
// discarding (or a test's hooked) publisher in mock mode; live mode without
// a broker URL has no bridge at all. Its teardown publishes device and bridge
// offline before serve stops the poller.
//
// With device control on, the bridge is also control's input: with a broker
// it subscribes to the plan command and the retained plan, runs a fresh 5 s
// recovery grace after each granted subscribe, stops it when the connection
// is lost and marks recovery unavailable after a refused one; in mock mode
// it hands Hooks.OnInbound a dispatcher to the same two handlers. The
// handlers only parse, validate, swap the plan and log; they never block or
// publish. The service publishes the plan document, and with control off
// removes the control entities.

package cmd

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/control"
	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mqtt"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
)

// mqttTeardownTimeout bounds each MQTT teardown step.
const mqttTeardownTimeout = 5 * time.Second

// recoveryGrace is how long after a granted subscribe the bridge waits for
// the broker's retained plan before closing recovery with no plan.
const recoveryGrace = 5 * time.Second

// Retain handling of the plan subscriptions: the retained command is never
// replayed, the retained plan document is.
const (
	retainHandlingSend  byte = 0
	retainHandlingNever byte = 2
)

// mqttModeOff is the MQTT mode of live mode without MQTT_BROKER_URL; the
// other modes are [publisher.ModeMock] and [publisher.ModeBroker].
const mqttModeOff = "off"

// Bridge states the status page shows. Waiting and no-serial are stored
// while there is no service; the rest are derived from the service's
// status, except that a broker client that could not be built is stored as
// disconnected.
const (
	mqttStateWaiting      = "waiting for device identity"
	mqttStateNoSerial     = "off: device reported no serial number"
	mqttStateMock         = "mock (discarding)"
	mqttStateConnected    = "connected"
	mqttStateDisconnected = "disconnected"
)

// mqttModeOf returns serve's MQTT mode: "mock" in mock mode, whatever the
// broker variables say; "broker" in live mode with MQTT_BROKER_URL set; and
// "off" in live mode without it.
func mqttModeOf(cfg *config.Config) string {
	switch {
	case cfg.Mode == config.ModeMock:
		return publisher.ModeMock
	case cfg.MQTTEnabled():
		return publisher.ModeBroker
	default:
		return mqttModeOff
	}
}

// mqttClient is the broker client as serve uses it; *mqtt.Client satisfies
// it.
type mqttClient interface {
	publisher.Publisher
	Connected() bool
	Connect(ctx context.Context) error
	StopHooks(ctx context.Context)
	Disconnect(ctx context.Context) error
}

// mqttBridge runs one publisher service for serve. run waits for the device
// ID, then builds and runs the service; teardown, called once run has
// returned, publishes offline and disconnects. mu guards state, svc,
// client, ha and the recovery fields, which run, the handlers and the timer
// store and teardown (and the status page) read; it is never held across
// I/O or a wait.
//
// plans is the plan store, nil with control off; onInbound is
// Hooks.OnInbound.
type mqttBridge struct {
	cfg       *config.Config
	mode      string
	log       *slog.Logger
	src       publisher.SnapshotSource
	mockPub   publisher.Publisher
	newClient func(mqtt.Options) (mqttClient, error)
	plans     *control.Store
	onInbound func(deliver func(topic string, payload []byte, retained bool))

	mu     sync.Mutex
	state  string
	svc    *publisher.Service
	client mqttClient
	ha     homeassistant.Config
	// recoveryTimer is the pending or fired recovery grace, nil before the
	// first granted subscribe and after a refusal or a lost connection
	// stopped it. graceSeq counts graces started and stopped, so a timer
	// function that fires after its grace was stopped does nothing.
	recoveryTimer *time.Timer
	graceSeq      uint64
	// unavailable is set while a subscribe failure streak lasts, so the
	// streak is logged once.
	unavailable bool
	// stopped is set by teardown, after which no grace starts.
	stopped bool
}

// newMQTTBridge returns the bridge for mode, or nil when mode is "off". In
// mock mode the service publishes into hooks.MQTTPublisher when set, else
// into a [publisher.Discard] logging to log. store is the plan store with
// control on and nil with control off.
func newMQTTBridge(cfg *config.Config, mode string, log *slog.Logger, src publisher.SnapshotSource, hooks Hooks, store *control.Store) *mqttBridge {
	if mode == mqttModeOff {
		return nil
	}
	mockPub := hooks.MQTTPublisher
	if mockPub == nil {
		mockPub = publisher.Discard{Log: log}
	}
	return &mqttBridge{
		cfg:       cfg,
		mode:      mode,
		log:       log,
		src:       src,
		mockPub:   mockPub,
		newClient: newBrokerClient,
		plans:     store,
		onInbound: hooks.OnInbound,
		state:     mqttStateWaiting,
	}
}

// newBrokerClient is mqttBridge.newClient in production: [mqtt.New], with a
// nil interface rather than a typed nil on error.
func newBrokerClient(opts mqtt.Options) (mqttClient, error) {
	c, err := mqtt.New(opts)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// run waits for the device ID, logs it, then publishes until ctx ends. In
// mock mode it runs one republish pass into the mock publisher, standing in
// for the connection-up hook, then the loop; with control on it first hands
// Hooks.OnInbound the dispatcher, once the service is stored. With a broker
// it builds the client with the republish pass as its connection-up hook
// and, with control on, the two plan subscriptions, onSubscribed and
// onConnectionDown, builds the service on it, stores both, connects (which
// does not wait for the broker) and runs the loop. With control on the
// service also gets the plan document; with control off it removes the
// control entities. A device with no serial number turns MQTT off with a
// warning; a client that cannot be built or started is logged and leaves
// the bridge idle, shown as disconnected. Either way, with control on,
// recovery is marked unavailable. It returns when ctx ends.
func (b *mqttBridge) run(ctx context.Context) {
	id, err := publisher.AwaitDeviceID(ctx, b.src, b.cfg.PollFastInterval)
	if errors.Is(err, publisher.ErrNoSerial) {
		b.log.WarnContext(ctx, "mqtt off: device reported no serial number")
		b.mu.Lock()
		b.state = mqttStateNoSerial
		b.mu.Unlock()
		b.recoveryUnavailable()
		return
	}
	if err != nil {
		return
	}
	b.log.InfoContext(ctx, "device id", "id", id)
	ha := homeassistant.Config{
		DiscoveryPrefix: b.cfg.HADiscoveryPrefix,
		TopicPrefix:     b.cfg.MQTTTopicPrefix,
		DeviceID:        id,
		ObjectIDPrefix:  b.cfg.HAObjectIDPrefix,
		Control:         b.plans != nil,
	}
	b.mu.Lock()
	b.ha = ha
	b.mu.Unlock()
	var plan func(time.Time) ([]byte, bool)
	if b.plans != nil {
		plan = planDocument(b.plans, b.src)
	}

	if b.mode == publisher.ModeMock {
		svc := publisher.NewService(publisher.Options{
			Publisher: b.mockPub, Config: ha, Source: b.src, Log: b.log, Mode: publisher.ModeMock, Plan: plan,
		})
		b.store(svc, nil)
		if b.plans != nil && b.onInbound != nil {
			b.onInbound(b.deliver)
		}
		svc.Republish(ctx)
		svc.Run(ctx, b.cfg.PollFastInterval)
		return
	}

	var svc *publisher.Service
	opts := mqtt.Options{
		BrokerURL:      b.cfg.MQTTBrokerURL,
		Username:       b.cfg.MQTTUsername,
		Password:       b.cfg.MQTTPassword,
		ClientID:       b.cfg.MQTTClientID,
		WillTopic:      ha.AvailabilityTopic(),
		Log:            b.log,
		OnConnectionUp: func(ctx context.Context) { svc.Republish(ctx) },
	}
	if b.plans != nil {
		opts.Subscriptions = []mqtt.Subscription{
			{Topic: ha.PlanCommandTopic(), RetainHandling: retainHandlingNever, Handle: b.onPlanCommand},
			{Topic: ha.PlanTopic(), RetainHandling: retainHandlingSend, Handle: b.onPlanRetained},
		}
		opts.OnSubscribed = b.onSubscribed
		opts.OnConnectionDown = b.onConnectionDown
	}
	client, err := b.newClient(opts)
	if err != nil {
		b.log.WarnContext(ctx, "mqtt client failed", "err", err)
		b.mu.Lock()
		b.state = mqttStateDisconnected
		b.mu.Unlock()
		b.recoveryUnavailable()
		return
	}
	svc = publisher.NewService(publisher.Options{
		Publisher: client, Config: ha, Source: b.src, Log: b.log,
		Mode: publisher.ModeBroker, Connected: client.Connected, Plan: plan,
	})
	b.store(svc, client)
	if err := client.Connect(ctx); err != nil {
		b.log.WarnContext(ctx, "mqtt client failed", "err", err)
		b.recoveryUnavailable()
		return
	}
	svc.Run(ctx, b.cfg.PollFastInterval)
}

// recoveryUnavailable marks an open recovery unavailable when control is on
// and the bridge goes idle without ever subscribing, so the plan state and
// the status page say the plan cannot be read instead of staying pending;
// nothing is held, as while any recovery is open.
func (b *mqttBridge) recoveryUnavailable() {
	if b.plans != nil {
		b.plans.Unavailable(time.Now())
	}
}

// store records the service and the client (nil in mock mode) under mu.
func (b *mqttBridge) store(svc *publisher.Service, client mqttClient) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.svc, b.client = svc, client
}

// deliver is the dispatcher Hooks.OnInbound receives in mock mode: it hands
// a message on the plan command topic to onPlanCommand and one on the plan
// topic to onPlanRetained, as the broker client's subscriptions would, and
// ignores any other topic.
func (b *mqttBridge) deliver(topic string, payload []byte, retained bool) {
	b.mu.Lock()
	ha := b.ha
	b.mu.Unlock()
	m := mqtt.Message{Topic: topic, Payload: payload, Retained: retained}
	switch topic {
	case ha.PlanCommandTopic():
		b.onPlanCommand(m)
	case ha.PlanTopic():
		b.onPlanRetained(m)
	}
}

// onPlanCommand handles a message on the plan command topic. A retained
// command is ignored with a warning, since a command is never replayed;
// otherwise the store takes it and the outcome is logged: accepted with the
// new revision, unchanged for an identical re-send, or rejected with the
// reason and the payload's size, never the payload.
func (b *mqttBridge) onPlanCommand(m mqtt.Message) {
	if m.Retained {
		b.log.Warn("control plan command retained; ignored")
		return
	}
	now := time.Now()
	_, changed, err := b.plans.Command(m.Payload, now)
	if err != nil {
		b.log.Warn("control plan rejected", slog.String("reason", err.Error()), slog.Int("bytes", len(m.Payload)))
		return
	}
	v := b.plans.View(now)
	if !changed {
		b.log.Debug("control plan unchanged", slog.Uint64("revision", v.Plan.Revision))
		return
	}
	b.log.Info("control plan accepted", slog.Uint64("revision", v.Plan.Revision),
		slog.Int("windows", len(v.Windows)), slog.Bool("active", v.Active != nil))
}

// onPlanRetained handles a message on the plan topic. Only a retained
// message while recovery is open counts: the store recovers it, logged as
// recovered or discarded with the reason. A live message (the daemon's own
// publish echoed back) and anything after recovery has closed are ignored.
func (b *mqttBridge) onPlanRetained(m mqtt.Message) {
	if !m.Retained || b.plans.RecoveryClosed() {
		return
	}
	now := time.Now()
	if err := b.plans.Recover(m.Payload, now); err != nil {
		b.log.Warn("control plan recovery discarded", slog.String("reason", err.Error()))
		return
	}
	v := b.plans.View(now)
	b.log.Info("control plan recovered", slog.Uint64("revision", v.Plan.Revision), slog.Int("windows", len(v.Windows)))
}

// onSubscribed is the broker client's OnSubscribed with control on; it does
// nothing once recovery has closed. A granted subscribe makes an unavailable
// recovery pending again and, unless the bridge is torn down, starts a
// fresh recovery grace in place of any pending one. A refused one makes
// recovery unavailable, stops a pending grace (so only a granted subscribe
// can close recovery with no plan) and is logged at Error once per failure
// streak.
func (b *mqttBridge) onSubscribed(granted bool) {
	if b.plans.RecoveryClosed() {
		return
	}
	now := time.Now()
	b.mu.Lock()
	if granted {
		b.unavailable = false
		b.plans.Subscribed(now)
		b.stopGrace()
		if !b.stopped {
			seq := b.graceSeq
			b.recoveryTimer = time.AfterFunc(recoveryGrace, func() { b.closeRecovery(seq) })
		}
		b.mu.Unlock()
		return
	}
	b.plans.Unavailable(now)
	b.stopGrace()
	first := !b.unavailable
	b.unavailable = true
	topic := b.ha.PlanTopic()
	b.mu.Unlock()
	if first {
		b.log.Error("control plan recovery unavailable", slog.String("topic", topic))
	}
}

// onConnectionDown is the broker client's OnConnectionDown with control
// on. It stops a pending recovery grace, so the grace cannot close recovery
// while the bridge is offline and the retained plan that arrives after the
// next granted subscribe is still recovered.
func (b *mqttBridge) onConnectionDown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopGrace()
}

// stopGrace stops the pending recovery grace, if any, and ends its
// sequence number, so its timer function does nothing if it has already
// fired. The caller holds mu.
func (b *mqttBridge) stopGrace() {
	if b.recoveryTimer != nil {
		b.recoveryTimer.Stop()
		b.recoveryTimer = nil
	}
	b.graceSeq++
}

// closeRecovery is the timer function of the recovery grace numbered seq:
// it closes recovery with no plan and logs that, unless that grace has been
// stopped or replaced, recovery had already closed or the bridge has been
// torn down. It closes recovery under mu, so a lost connection cannot stop
// the grace between the check and the close; mu is taken before the
// store's lock here as in onSubscribed, and the store never calls back.
func (b *mqttBridge) closeRecovery(seq uint64) {
	b.mu.Lock()
	closed := !b.stopped && b.graceSeq == seq && b.plans.CloseRecovery(time.Now())
	b.mu.Unlock()
	if closed {
		b.log.Info("control plan recovery: none")
	}
}

// status adapts the bridge for the status page's MQTT section. With no
// service it reports only the stored state; otherwise the service's status,
// with the state mock (discarding) in mock mode, whatever publisher a test
// hooked in, else connected or disconnected. It holds mu only to copy the
// fields, never across [publisher.Service.Status].
func (b *mqttBridge) status() server.MQTTStatus {
	b.mu.Lock()
	state, svc := b.state, b.svc
	b.mu.Unlock()
	if svc == nil {
		return server.MQTTStatus{State: state}
	}
	st := svc.Status()
	switch {
	case st.Mode == publisher.ModeMock:
		state = mqttStateMock
	case st.Connected:
		state = mqttStateConnected
	default:
		state = mqttStateDisconnected
	}
	return server.MQTTStatus{
		State:       state,
		DeviceID:    st.DeviceID,
		LastPublish: st.LastPublish,
		Failures:    st.Failures,
		LastError:   st.LastError,
		LastErrorAt: st.LastErrorAt,
	}
}

// teardown runs once run has returned. It stops the recovery grace, so no
// grace starts or fires afterwards, then stops the client's connection-up
// hooks, cancelling a running republish pass and waiting for it, then
// publishes device and bridge offline, then disconnects, each step bounded
// by [mqttTeardownTimeout] from a context derived from ctx without its
// cancellation, since ctx has usually ended. Steps for a client or service
// that was never built are skipped. Failures are logged at Warn and never
// change serve's result.
//
// The order is what keeps online from being the last retained availability
// message: run has stopped the loop, so no tick follows. StopHooks's wait
// is bounded, so a pass can outlive it, but its context is already
// cancelled: it checks that context before every message, and Offline
// cannot take the publish slot while the pass holds it, so a stalled pass
// can make Offline time out but cannot publish online after it.
func (b *mqttBridge) teardown(ctx context.Context) {
	b.mu.Lock()
	svc, client := b.svc, b.client
	b.stopped = true
	if b.recoveryTimer != nil {
		b.recoveryTimer.Stop()
	}
	b.mu.Unlock()
	base := context.WithoutCancel(ctx)

	if client != nil {
		sctx, cancel := context.WithTimeout(base, mqttTeardownTimeout)
		client.StopHooks(sctx)
		cancel()
	}
	if svc != nil {
		octx, cancel := context.WithTimeout(base, mqttTeardownTimeout)
		if err := svc.Offline(octx); err != nil {
			b.log.WarnContext(ctx, "mqtt offline failed", "err", err)
		}
		cancel()
	}
	if client != nil {
		dctx, cancel := context.WithTimeout(base, mqttTeardownTimeout)
		if err := client.Disconnect(dctx); err != nil {
			b.log.WarnContext(ctx, "mqtt disconnect failed", "err", err)
		}
		cancel()
	}
}
