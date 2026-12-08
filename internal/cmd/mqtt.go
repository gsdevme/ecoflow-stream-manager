// The MQTT bridge is serve's publishing side. Once the device ID is known it
// publishes the Home Assistant discovery configs, availability and state
// through a broker client in live mode with MQTT_BROKER_URL set, or into a
// discarding (or a test's hooked) publisher in mock mode; live mode without
// a broker URL has no bridge at all. Its teardown publishes device and bridge
// offline before serve stops the poller.

package cmd

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/mqtt"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/server"
)

// mqttTeardownTimeout bounds each MQTT teardown step.
const mqttTeardownTimeout = 5 * time.Second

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
// returned, publishes offline and disconnects. mu guards state, svc and
// client, which run stores and teardown (and the status page) read; it is
// never held across I/O or a wait.
type mqttBridge struct {
	cfg       *config.Config
	mode      string
	log       *slog.Logger
	src       publisher.SnapshotSource
	mockPub   publisher.Publisher
	newClient func(mqtt.Options) (mqttClient, error)

	mu     sync.Mutex
	state  string
	svc    *publisher.Service
	client mqttClient
}

// newMQTTBridge returns the bridge for mode, or nil when mode is "off". In
// mock mode the service publishes into hooks.MQTTPublisher when set, else
// into a [publisher.Discard] logging to log.
func newMQTTBridge(cfg *config.Config, mode string, log *slog.Logger, src publisher.SnapshotSource, hooks Hooks) *mqttBridge {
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
// for the connection-up hook, then the loop. With a broker it builds the
// client with the republish pass as its connection-up hook, builds the
// service on it, stores both, connects (which does not wait for the broker)
// and runs the loop. A device with no serial number turns MQTT off with a
// warning; a client that cannot be built or started is logged and leaves
// the bridge idle, shown as disconnected. It returns when ctx ends.
func (b *mqttBridge) run(ctx context.Context) {
	id, err := publisher.AwaitDeviceID(ctx, b.src, b.cfg.PollFastInterval)
	if errors.Is(err, publisher.ErrNoSerial) {
		b.log.WarnContext(ctx, "mqtt off: device reported no serial number")
		b.mu.Lock()
		b.state = mqttStateNoSerial
		b.mu.Unlock()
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
	}

	if b.mode == publisher.ModeMock {
		svc := publisher.NewService(publisher.Options{
			Publisher: b.mockPub, Config: ha, Source: b.src, Log: b.log, Mode: publisher.ModeMock,
		})
		b.store(svc, nil)
		svc.Republish(ctx)
		svc.Run(ctx, b.cfg.PollFastInterval)
		return
	}

	var svc *publisher.Service
	client, err := b.newClient(mqtt.Options{
		BrokerURL:      b.cfg.MQTTBrokerURL,
		Username:       b.cfg.MQTTUsername,
		Password:       b.cfg.MQTTPassword,
		ClientID:       b.cfg.MQTTClientID,
		WillTopic:      ha.AvailabilityTopic(),
		Log:            b.log,
		OnConnectionUp: func(ctx context.Context) { svc.Republish(ctx) },
	})
	if err != nil {
		b.log.WarnContext(ctx, "mqtt client failed", "err", err)
		b.mu.Lock()
		b.state = mqttStateDisconnected
		b.mu.Unlock()
		return
	}
	svc = publisher.NewService(publisher.Options{
		Publisher: client, Config: ha, Source: b.src, Log: b.log,
		Mode: publisher.ModeBroker, Connected: client.Connected,
	})
	b.store(svc, client)
	if err := client.Connect(ctx); err != nil {
		b.log.WarnContext(ctx, "mqtt client failed", "err", err)
		return
	}
	svc.Run(ctx, b.cfg.PollFastInterval)
}

// store records the service and the client (nil in mock mode) under mu.
func (b *mqttBridge) store(svc *publisher.Service, client mqttClient) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.svc, b.client = svc, client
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

// teardown runs once run has returned. It stops the client's connection-up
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
