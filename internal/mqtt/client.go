package mqtt

import (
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

// warnEvery is how long a connect-error outage waits between Warn
// reminders; the attempts between them are logged at Debug.
const warnEvery = 5 * time.Minute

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
	// context that StopHooks cancels.
	OnConnectionUp func(ctx context.Context)
}

// Client is a publish-only MQTT 5 client over an autopaho connection
// manager. Build it with New, then call Connect once; it satisfies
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
// scheme's default port. A URL carrying credentials is refused: they
// belong in Username and Password, since autopaho prints the URL in its
// connect errors. The errors for a bad URL are fixed text that neither
// wraps the parse error nor quotes the URL, since either could carry the
// password.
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
		onUp: opts.OnConnectionUp,
	}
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

// Connected reports whether the broker connection is up, as last told by
// autopaho's connection-up and connection-down callbacks; Disconnect clears
// it.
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
	c.connected.Store(false)
	if err != nil {
		return fmt.Errorf("mqtt: disconnect: %w", c.scrub(err))
	}
	return nil
}

// onConnectionUp is autopaho's OnConnectionUp. It stores cm before starting
// the hook, since autopaho can call it before NewConnection has returned
// to Connect, and starts the hook only while the client is not closing.
func (c *Client) onConnectionUp(cm *autopaho.ConnectionManager, _ *paho.Connack) {
	if cm != nil {
		c.cm.Store(cm)
	}
	c.connected.Store(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outage = false
	c.log.Info("mqtt connected")
	if c.onUp != nil && !c.closing {
		c.hooks.Go(func() { c.onUp(c.hookCtx) })
	}
}

// onConnectionDown is autopaho's OnConnectionDown. It returns true so that
// autopaho keeps reconnecting.
func (c *Client) onConnectionDown() bool {
	c.connected.Store(false)
	c.log.Warn("mqtt connection lost")
	return true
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
