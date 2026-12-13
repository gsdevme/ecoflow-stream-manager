package mqtt

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
)

const (
	// warnEvery is how long a connect-error outage waits between Warn
	// reminders; the attempts between them are logged at Debug.
	warnEvery = 5 * time.Minute
	// subscribeTimeout bounds one SUBSCRIBE's wait for its SUBACK.
	subscribeTimeout = 5 * time.Second
	// resubscribeEvery is how long a connection waits after a failed
	// subscribe before sending the SUBSCRIBE again.
	resubscribeEvery = 5 * time.Minute
	// maxPacketSize is the Maximum Packet Size advertised on CONNECT, so the
	// broker drops an oversized inbound publish rather than the client
	// reading it whole before the plan's 16384-byte payload limit applies.
	maxPacketSize uint32 = 64 * 1024
)

// defaultPorts maps each broker URL scheme to the port used when the URL
// names none.
var defaultPorts = map[string]string{
	"mqtt": "1883", "tcp": "1883",
	"mqtts": "8883", "ssl": "8883", "tls": "8883",
	"ws": "80", "wss": "443",
}

// Options configures a Client.
type Options struct {
	BrokerURL, Username, Password, ClientID string
	// WillTopic receives the retained "offline" Last Will.
	WillTopic string
	// Log receives the connection logs; nil discards them.
	Log *slog.Logger
	// OnConnectionUp runs in a goroutine on every (re)connect, under a
	// context that StopHooks cancels. With Subscriptions it runs only once
	// that connection's subscribe step has finished.
	OnConnectionUp func(ctx context.Context)
	// Subscriptions are subscribed on every connection, in one SUBSCRIBE at
	// QoS 1 with NoLocal off, before OnConnectionUp. Each Handle runs on
	// paho's routing goroutine, so it must not block or publish. None means
	// the client subscribes to nothing and installs no inbound handler.
	Subscriptions []Subscription
	// OnSubscribed, when set, is told the outcome of each subscribe step of
	// the current connection: true when the broker granted every
	// subscription, false when it refused any, the SUBSCRIBE failed or no
	// SUBACK came within 5 s. It runs before Connected turns true and
	// before OnConnectionUp, and again after each retry.
	OnSubscribed func(granted bool)
	// OnConnectionDown, when set, runs on autopaho's goroutine each time an
	// established connection is lost, after Connected has turned false and
	// the connection's generation has ended, and never alongside
	// OnSubscribed; it must not block. It does not run on Disconnect.
	OnConnectionDown func()
}

// Message is one inbound publish, copied off paho's packet.
type Message struct {
	Topic    string
	Payload  []byte
	Retained bool
}

// Subscription is one topic to subscribe to on every connection, with the
// handler its messages are dispatched to by exact topic.
type Subscription struct {
	Topic string
	// RetainHandling is MQTT 5's retain handling option: 0 sends retained
	// messages on subscribe, 2 never does.
	RetainHandling byte
	Handle         func(Message)
}

// Client is an MQTT 5 client over an autopaho connection manager that
// publishes at QoS 1 and subscribes to its Subscriptions on every
// connection. Build it with New, then call Connect once; it satisfies
// publisher.Publisher.
type Client struct {
	cfg autopaho.ClientConfig
	log *slog.Logger
	// serverURL is the broker URL as autopaho prints it, scheme its scheme,
	// and hostPort and host its address; scrub removes all of them.
	serverURL string
	scheme    string
	hostPort  string
	host      string

	cm        atomic.Pointer[autopaho.ConnectionManager]
	connected atomic.Bool
	// gen counts connection changes; a subscribe step acts only while the
	// generation it started under is current. It changes under mu, together
	// with genEnded, the channel closed when the current generation ends.
	gen      atomic.Uint64
	genEnded chan struct{}

	subs         []Subscription
	handlers     map[string]func(Message)
	onSubscribed func(granted bool)
	onDown       func()
	// reportMu orders OnSubscribed calls with their generation check, so a
	// stale connection's report never follows a newer one's or the
	// OnConnectionDown call that ended it.
	reportMu sync.Mutex
	// subscribe sends a SUBSCRIBE and waits for its SUBACK; it is the
	// current connection manager's Subscribe, replaced in tests.
	subscribe func(ctx context.Context, s *paho.Subscribe) (*paho.Suback, error)

	onUp        func(ctx context.Context)
	hookCtx     context.Context
	cancelHooks context.CancelFunc
	hooks       sync.WaitGroup

	mu       sync.Mutex
	closing  bool
	outage   bool
	lastWarn time.Time
}

// New parses and validates opts and builds the client's autopaho
// configuration; it does no I/O. A broker URL with no port gets its
// scheme's default port. The CONNECT advertises a Maximum Packet Size of
// 64 KiB. A URL carrying credentials is refused: they
// belong in Username and Password, since autopaho prints the URL in its
// connect errors. The errors for a bad URL are fixed text that neither
// wraps the parse error nor quotes the URL, since either could carry the
// password. With Subscriptions it installs one inbound message handler,
// which autopaho carries over to every connection.
func New(opts Options) (*Client, error) {
	u, err := url.Parse(opts.BrokerURL)
	if err != nil {
		return nil, errors.New("mqtt: invalid broker URL")
	}
	if u.User != nil {
		return nil, errors.New("mqtt: broker URL must not contain credentials")
	}
	if port, ok := defaultPorts[u.Scheme]; ok && u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), port)
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Client{
		log: log, serverURL: u.String(), scheme: u.Scheme, hostPort: u.Host, host: u.Hostname(),
		onUp: opts.OnConnectionUp, subs: opts.Subscriptions, onSubscribed: opts.OnSubscribed,
		onDown: opts.OnConnectionDown,
	}
	c.subscribe = c.managerSubscribe
	c.hookCtx, c.cancelHooks = context.WithCancel(context.Background())
	c.cfg = autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{u},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: true,
		SessionExpiryInterval:         0,
		ConnectUsername:               opts.Username,
		ConnectPassword:               []byte(opts.Password),
		WillMessage: &paho.WillMessage{
			Topic:   opts.WillTopic,
			Payload: []byte("offline"),
			QoS:     1,
			Retain:  true,
		},
		OnConnectionUp:   c.onConnectionUp,
		OnConnectionDown: c.onConnectionDown,
		OnConnectError:   c.onConnectError,
		ClientConfig:     paho.ClientConfig{ClientID: opts.ClientID},
		ConnectPacketBuilder: func(cp *paho.Connect, _ *url.URL) (*paho.Connect, error) {
			if cp.Properties == nil {
				cp.Properties = &paho.ConnectProperties{}
			}
			size := maxPacketSize
			cp.Properties.MaximumPacketSize = &size
			return cp, nil
		},
	}
	if len(c.subs) > 0 {
		c.handlers = make(map[string]func(Message), len(c.subs))
		for _, s := range c.subs {
			c.handlers[s.Topic] = s.Handle
		}
		c.cfg.OnPublishReceived = []func(paho.PublishReceived) (bool, error){c.onPublishReceived}
	}
	return c, nil
}

// Connect starts the connection manager and returns without waiting for
// the broker; autopaho connects and reconnects in the background. The
// manager runs under context.WithoutCancel(ctx): cancelling the manager's
// context sends a normal DISCONNECT, which discards the Will, so a
// cancelled caller context would end the session before teardown could
// publish "offline". Only Disconnect ends the manager. Call Connect once.
func (c *Client) Connect(ctx context.Context) error {
	cm, err := autopaho.NewConnection(context.WithoutCancel(ctx), c.cfg)
	if err != nil {
		return fmt.Errorf("mqtt: connect: %w", c.scrub(err))
	}
	c.cm.Store(cm)
	return nil
}

// Publish sends payload to topic at QoS 1 and waits for the broker's
// acknowledgement or the end of ctx. It fails at once while Connect has
// not been called or the connection is down.
func (c *Client) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	cm := c.cm.Load()
	if cm == nil {
		return errors.New("mqtt: not connected")
	}
	_, err := cm.Publish(ctx, &paho.Publish{QoS: 1, Topic: topic, Payload: payload, Retain: retain})
	if err != nil {
		return fmt.Errorf("mqtt: publish %s: %w", topic, c.scrub(err))
	}
	return nil
}

// Connected reports whether the broker connection is up and ready to
// publish on, as last told by autopaho's connection-up and connection-down
// callbacks; Disconnect clears it. Without Subscriptions it turns true on
// connect. With them it turns true only once the current connection's
// subscribe step has finished (granted, refused or timed out) and only if
// that connection is still the current one, so nothing gated on it, such as
// bridge online, is published before the subscriptions exist.
func (c *Client) Connected() bool { return c.connected.Load() }

// StopHooks stops new connection-up hooks, cancels running ones and waits
// for them, bounded by ctx. Idempotent.
func (c *Client) StopHooks(ctx context.Context) {
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	c.cancelHooks()
	done := make(chan struct{})
	go func() {
		c.hooks.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Disconnect calls StopHooks, then ends the connection manager with a
// normal DISCONNECT, bounded by ctx, after which Connected reports false:
// autopaho does not call its connection-down callback when told to stop.
// It returns nil when Connect was never called.
func (c *Client) Disconnect(ctx context.Context) error {
	c.StopHooks(ctx)
	cm := c.cm.Load()
	if cm == nil {
		return nil
	}
	err := cm.Disconnect(ctx)
	c.connectionChanged()
	if err != nil {
		return fmt.Errorf("mqtt: disconnect: %w", c.scrub(err))
	}
	return nil
}

// onConnectionUp is autopaho's OnConnectionUp. It stores cm before starting
// the hook, since autopaho can call it before NewConnection has returned
// to Connect, and starts a new connection generation. Without
// subscriptions it marks the client connected and starts the hook; with
// them it leaves Connected false and starts the subscribe step (see
// subscribeThenUp), which ends by running the hook. Either goroutine starts
// only while the client is not closing.
func (c *Client) onConnectionUp(cm *autopaho.ConnectionManager, _ *paho.Connack) {
	if cm != nil {
		c.cm.Store(cm)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	g, ended := c.nextGen()
	if len(c.subs) == 0 {
		c.connected.Store(true)
	}
	c.outage = false
	c.log.Info("mqtt connected")
	switch {
	case c.closing:
	case len(c.subs) > 0:
		c.hooks.Go(func() { c.subscribeThenUp(g, ended) })
	case c.onUp != nil:
		c.hooks.Go(func() { c.onUp(c.hookCtx) })
	}
}

// onConnectionDown is autopaho's OnConnectionDown. It ends the connection's
// generation, so a subscribe step still running for it changes nothing,
// runs OnConnectionDown under reportMu, so it follows any OnSubscribed
// report of the ended connection, and returns true so that autopaho keeps
// reconnecting.
func (c *Client) onConnectionDown() bool {
	c.connectionChanged()
	c.log.Warn("mqtt connection lost")
	if c.onDown != nil {
		c.reportMu.Lock()
		c.onDown()
		c.reportMu.Unlock()
	}
	return true
}

// connectionChanged starts a new generation and clears Connected, under mu
// so no subscribe step can mark a connection connected after it has gone.
func (c *Client) connectionChanged() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextGen()
	c.connected.Store(false)
}

// nextGen starts a new connection generation, closing the channel of the
// one it ends, and returns the new generation with the channel that is
// closed when it ends. The caller holds mu.
func (c *Client) nextGen() (uint64, <-chan struct{}) {
	if c.genEnded != nil {
		close(c.genEnded)
	}
	c.genEnded = make(chan struct{})
	return c.gen.Add(1), c.genEnded
}

// subscribeThenUp is the connection-up goroutine of generation g with
// subscriptions; ended is closed when g ends. It subscribes once and
// reports the outcome; then, if g is still current, it marks the client
// connected and, unless closing, runs the hook. A failed subscribe is
// retried every resubscribeEvery, each outcome reported, until one is
// granted, g ends or StopHooks cancels the hook context; the wait between
// tries returns as soon as either of the last two happens. A subscribe cut
// short by StopHooks is not reported.
func (c *Client) subscribeThenUp(g uint64, ended <-chan struct{}) {
	ok := c.subscribeOnce()
	retryAt := time.Now().Add(resubscribeEvery)
	if c.hookCtx.Err() != nil || !c.report(g, ok) {
		return
	}
	c.mu.Lock()
	current := c.gen.Load() == g
	if current {
		c.connected.Store(true)
	}
	runHook := current && !c.closing && c.onUp != nil
	c.mu.Unlock()
	if runHook {
		c.onUp(c.hookCtx)
	}
	for !ok {
		timer := time.NewTimer(time.Until(retryAt))
		select {
		case <-c.hookCtx.Done():
			timer.Stop()
			return
		case <-ended:
			timer.Stop()
			return
		case <-timer.C:
		}
		if c.gen.Load() != g {
			return
		}
		ok = c.subscribeOnce()
		retryAt = time.Now().Add(resubscribeEvery)
		if c.hookCtx.Err() != nil || !c.report(g, ok) {
			return
		}
	}
}

// report passes ok to OnSubscribed if generation g is still current and
// reports whether it was.
func (c *Client) report(g uint64, ok bool) bool {
	c.reportMu.Lock()
	defer c.reportMu.Unlock()
	if c.gen.Load() != g {
		return false
	}
	if c.onSubscribed != nil {
		c.onSubscribed(ok)
	}
	return true
}

// subscribeOnce sends one SUBSCRIBE for every subscription, at QoS 1 with
// NoLocal off, bounded by subscribeTimeout under the hook context, and
// reports whether the broker granted all of them. Every reason code of
// 0x80 or above is logged as mqtt subscribe refused with its topic; a
// SUBSCRIBE that got no SUBACK is logged as mqtt subscribe failed with the
// scrubbed error, unless StopHooks cut it short. paho returns the SUBACK
// together with an error when it carries a refusal, so the SUBACK's codes
// are read whenever it is present.
func (c *Client) subscribeOnce() bool {
	ctx, cancel := context.WithTimeout(c.hookCtx, subscribeTimeout)
	defer cancel()
	opts := make([]paho.SubscribeOptions, len(c.subs))
	for i, s := range c.subs {
		opts[i] = paho.SubscribeOptions{Topic: s.Topic, QoS: 1, RetainHandling: s.RetainHandling}
	}
	sa, err := c.subscribe(ctx, &paho.Subscribe{Subscriptions: opts})
	if sa == nil {
		if c.hookCtx.Err() == nil {
			c.log.Warn("mqtt subscribe failed", "err", c.scrub(err))
		}
		return false
	}
	ok := err == nil && len(sa.Reasons) == len(opts)
	for i, code := range sa.Reasons {
		if code >= 0x80 {
			ok = false
			topic := ""
			if i < len(opts) {
				topic = opts[i].Topic
			}
			c.log.Warn("mqtt subscribe refused", "topic", topic, "reason_code", int(code))
		}
	}
	return ok
}

// managerSubscribe is the default subscribe: the current connection
// manager's Subscribe.
func (c *Client) managerSubscribe(ctx context.Context, s *paho.Subscribe) (*paho.Suback, error) {
	cm := c.cm.Load()
	if cm == nil {
		return nil, errors.New("mqtt: not connected")
	}
	return cm.Subscribe(ctx, s)
}

// onPublishReceived is the inbound message handler, run on paho's routing
// goroutine. It copies the message's topic, payload and retain flag, hands
// the copy to the subscription with that exact topic, if any, and returns.
func (c *Client) onPublishReceived(pr paho.PublishReceived) (bool, error) {
	p := pr.Packet
	if p == nil {
		return true, nil
	}
	if h := c.handlers[p.Topic]; h != nil {
		h(Message{Topic: p.Topic, Payload: bytes.Clone(p.Payload), Retained: p.Retain})
	}
	return true, nil
}

// onConnectError is autopaho's OnConnectError. It logs at Warn on the
// first failure of an outage and again once warnEvery has passed since the
// last Warn, and at Debug otherwise.
func (c *Client) onConnectError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if !c.outage || now.Sub(c.lastWarn) >= warnEvery {
		c.outage = true
		c.lastWarn = now
		c.log.Warn("mqtt connection attempt failed", "err", c.scrub(err))
		return
	}
	c.log.Debug("mqtt connection attempt failed", "err", c.scrub(err))
}

// scrubbedError carries an error's text cleared of network addresses while
// keeping the original error for errors.Is and errors.As.
type scrubbedError struct {
	msg string
	err error
}

// Error returns the scrubbed text, never the original error's.
func (e *scrubbedError) Error() string { return e.msg }

// Unwrap returns the original error, so errors.Is and errors.As still see
// the whole chain.
func (e *scrubbedError) Unwrap() error { return e.err }

// scrub returns err with its text cleared of network addresses and
// certificate names, nil for nil. In order: the broker URL as autopaho
// prints it, which can carry a path or query, becomes scheme://REDACTED; a
// *net.DNSError's text is reduced to a fixed reason (see dnsReason),
// dropping the resolver's address; a *net.OpError's text is reduced to its
// operation and cause, dropping the local and remote addresses; a
// certificate verification error's text is reduced to a fixed reason (see
// certReason), dropping the certificate's names, the wanted host and any
// candidate CA's name; then the broker's host:port and bare host are
// replaced with REDACTED.
func (c *Client) scrub(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if c.serverURL != "" {
		msg = strings.ReplaceAll(msg, c.serverURL, c.scheme+"://REDACTED")
	}
	var dnsFrom, dnsTo string
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		dnsFrom, dnsTo = dns.Error(), "lookup REDACTED: "+dnsReason(dns)
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Err != nil {
		cause := op.Err.Error()
		if dnsFrom != "" {
			cause = strings.ReplaceAll(cause, dnsFrom, dnsTo)
		}
		msg = strings.ReplaceAll(msg, op.Error(), op.Op+": "+cause)
	}
	if dnsFrom != "" {
		msg = strings.ReplaceAll(msg, dnsFrom, dnsTo)
	}
	msg = scrubCertificate(msg, err)
	for _, s := range []string{c.hostPort, c.host} {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "REDACTED")
		}
	}
	return &scrubbedError{msg: msg, err: err}
}

// scrubCertificate replaces, in msg, the text of a certificate verification
// error in err's chain with a fixed reason. A *tls.CertificateVerificationError
// is replaced whole, which also covers the x509 error it wraps and any
// platform verifier's text; an x509 error found outside one is replaced on
// its own.
func scrubCertificate(msg string, err error) string {
	if cv, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		msg = strings.ReplaceAll(msg, cv.Error(), "tls: failed to verify certificate: "+certReason(cv.Err))
	}
	var x509Errs []error
	if e, ok := errors.AsType[x509.HostnameError](err); ok {
		x509Errs = append(x509Errs, e)
	}
	if e, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		x509Errs = append(x509Errs, e)
	}
	if e, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		x509Errs = append(x509Errs, e)
	}
	for _, e := range x509Errs {
		msg = strings.ReplaceAll(msg, e.Error(), certReason(e))
	}
	return msg
}

// certReason returns a fixed description of a certificate verification
// failure taken from its type. The error's own text is never used: an
// x509.HostnameError names the certificate's hosts and the wanted host, an
// x509.UnknownAuthorityError can name a candidate CA, and an
// x509.CertificateInvalidError's detail can carry names.
func certReason(err error) string {
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return "x509: certificate not valid for REDACTED"
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return "x509: certificate signed by unknown authority"
	}
	if e, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		if e.Reason == x509.Expired {
			return "x509: certificate has expired or is not yet valid"
		}
		return "x509: certificate invalid"
	}
	return "certificate verification failed"
}

// dnsReason returns a fixed description of a failed lookup taken from its
// flags. The error's own Err text is never used: the resolver can fill it
// with a socket error naming the DNS server and the local address.
func dnsReason(dns *net.DNSError) string {
	switch {
	case dns.IsNotFound:
		return "no such host"
	case dns.IsTimeout:
		return "i/o timeout"
	}
	return "lookup failed"
}
