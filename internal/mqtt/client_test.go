package mqtt

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/packets"
)

func TestClientConfig(t *testing.T) {
	c, err := New(Options{
		BrokerURL: "mqtt://broker.example:1883", Username: "esm", Password: "hunter2secret",
		ClientID: "esm_1", WillTopic: "ecoflow-stream/0123456789ab/availability",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.cfg
	if len(cfg.ServerUrls) != 1 || cfg.ServerUrls[0].String() != "mqtt://broker.example:1883" {
		t.Errorf("ServerUrls = %v", cfg.ServerUrls)
	}
	if cfg.KeepAlive != 20 || !cfg.CleanStartOnInitialConnection || cfg.SessionExpiryInterval != 0 {
		t.Errorf("KeepAlive %d, CleanStart %v, SessionExpiry %d; want 20, true, 0",
			cfg.KeepAlive, cfg.CleanStartOnInitialConnection, cfg.SessionExpiryInterval)
	}
	if cfg.ConnectUsername != "esm" || string(cfg.ConnectPassword) != "hunter2secret" || cfg.ClientID != "esm_1" {
		t.Errorf("credentials or client ID not passed through")
	}
	w := cfg.WillMessage
	if w == nil || w.Topic != "ecoflow-stream/0123456789ab/availability" || string(w.Payload) != "offline" || w.QoS != 1 || !w.Retain {
		t.Errorf("WillMessage = %+v, want retained QoS 1 offline on the bridge topic", w)
	}
	if cfg.WillProperties != nil {
		t.Errorf("WillProperties = %+v, want none (no Will delay)", cfg.WillProperties)
	}
	if len(cfg.OnPublishReceived) != 0 {
		t.Error("an inbound message handler is set without subscriptions")
	}

	sub, err := New(Options{
		BrokerURL: "mqtt://broker.example:1883", ClientID: "esm_1",
		Subscriptions: []Subscription{{Topic: "ecoflow-stream/0123456789ab/plan", Handle: func(Message) {}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(sub.cfg.OnPublishReceived); n != 1 {
		t.Errorf("%d inbound message handlers with subscriptions, want exactly 1", n)
	}
}

func TestConnectAdvertisesMaximumPacketSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan *packets.ControlPacket, 1)
		c.cfg.AttemptConnection = func(context.Context, autopaho.ClientConfig, *url.URL) (net.Conn, error) {
			client, broker := net.Pipe()
			go func() {
				defer func() { _ = broker.Close() }()
				if cp, err := packets.ReadPacket(broker); err == nil {
					select {
					case got <- cp:
					default:
					}
				}
			}()
			return client, nil
		}
		if err := c.Connect(t.Context()); err != nil {
			t.Fatal(err)
		}
		cp := <-got
		if err := c.Disconnect(t.Context()); err != nil {
			t.Fatalf("Disconnect = %v", err)
		}
		connect, ok := cp.Content.(*packets.Connect)
		if !ok {
			t.Fatalf("first packet is %s, want CONNECT", cp.PacketType())
		}
		if p := connect.Properties; p == nil || p.MaximumPacketSize == nil || *p.MaximumPacketSize != 65536 {
			t.Errorf("CONNECT properties = %+v, want Maximum Packet Size 65536", p)
		}
	})
}

func TestOnConnectionDownKeepsReconnecting(t *testing.T) {
	var downs int
	var c *Client
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm", OnConnectionDown: func() {
		downs++
		if c.Connected() {
			t.Error("Connected true inside OnConnectionDown")
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.OnConnectionUp(nil, nil)
	if !c.Connected() {
		t.Fatal("Connected false after OnConnectionUp")
	}
	if !c.cfg.OnConnectionDown() {
		t.Error("OnConnectionDown returned false; autopaho would stop reconnecting")
	}
	if c.Connected() {
		t.Error("Connected true after OnConnectionDown")
	}
	if downs != 1 {
		t.Errorf("OnConnectionDown ran %d times, want 1", downs)
	}
}

func TestScrubBrokerAddress(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	op := &net.OpError{Op: "dial", Net: "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 1883},
		Err:  errors.New("connect: connection refused")}
	err = c.scrub(fmt.Errorf("failed to connect to %s: %w", "mqtt://broker.example:1883", op))
	for _, leak := range []string{"broker.example", "192.0.2.9", "1883"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("scrubbed error %q contains %q", err, leak)
		}
	}
	var got *net.OpError
	if !errors.As(err, &got) {
		t.Error("scrubbed error lost the *net.OpError in its chain")
	}
}

func TestScrubDNSFailure(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	dns := &net.DNSError{Err: "no such host", Name: "broker.example", Server: "192.0.2.53:53", IsNotFound: true}
	err = c.scrub(fmt.Errorf("failed to connect to %s: %w", "mqtt://broker.example:1883",
		&net.OpError{Op: "dial", Net: "tcp", Addr: nil, Err: dns}))
	for _, leak := range []string{"broker.example", "192.0.2.53"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("scrubbed error %q contains %q", err, leak)
		}
	}
	var got *net.DNSError
	if !errors.As(err, &got) {
		t.Error("scrubbed error lost the *net.DNSError in its chain")
	}
}

func TestScrubDropsLocalAddress(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	err = c.scrub(&net.OpError{Op: "write", Net: "tcp",
		Source: &net.TCPAddr{IP: net.ParseIP("192.0.2.5"), Port: 50000},
		Addr:   &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 1883},
		Err:    errors.New("broken pipe")})
	for _, leak := range []string{"192.0.2.5", "50000", "192.0.2.9"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("scrubbed error %q contains %q", err, leak)
		}
	}
}

// unknownAuthority returns the error a real certificate verification gives
// for a leaf whose issuer's name matches a trusted root, "Candidate Root",
// whose key did not sign it: an [x509.UnknownAuthorityError] whose text
// quotes the candidate's common name.
func unknownAuthority(t *testing.T) error {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	rootKey, otherKey := newKey(), newKey()
	name := pkix.Name{CommonName: "Candidate Root"}
	start := time.Now().Add(-time.Hour)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: name, NotBefore: start,
		NotAfter: start.Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	impostor := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: name, NotBefore: start,
		NotAfter: start.Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(3), DNSNames: []string{"broker.example"},
		NotBefore: start, NotAfter: start.Add(48 * time.Hour)}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, impostor, &otherKey.PublicKey, otherKey)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(rootCert)
	_, err = leafCert.Verify(x509.VerifyOptions{Roots: roots, DNSName: "broker.example"})
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); !ok {
		t.Fatalf("Verify error = %v, want an x509.UnknownAuthorityError", err)
	}
	if !strings.Contains(err.Error(), "Candidate Root") {
		t.Fatalf("Verify error %q does not name the candidate root", err)
	}
	return err
}

func TestScrubCertificateErrors(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtts://broker.example:8883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	hostname := x509.HostnameError{
		Certificate: &x509.Certificate{DNSNames: []string{"other.example"}}, Host: "broker.example"}
	authority := unknownAuthority(t)
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"hostname", &tls.CertificateVerificationError{Err: hostname},
			"failed to connect to mqtts://REDACTED: tls: failed to verify certificate: x509: certificate not valid for REDACTED"},
		{"bare hostname", hostname,
			"failed to connect to mqtts://REDACTED: x509: certificate not valid for REDACTED"},
		{"unknown authority", &tls.CertificateVerificationError{Err: authority},
			"failed to connect to mqtts://REDACTED: tls: failed to verify certificate: x509: certificate signed by unknown authority"},
		{"other verification failure", &tls.CertificateVerificationError{Err: errors.New("“other.example” certificate is not trusted")},
			"failed to connect to mqtts://REDACTED: tls: failed to verify certificate: certificate verification failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := c.scrub(fmt.Errorf("failed to connect to %s: %w", c.cfg.ServerUrls[0], tc.err))
			if got.Error() != tc.want {
				t.Errorf("scrubbed error = %q, want %q", got, tc.want)
			}
			if !errors.Is(got, tc.err) {
				t.Error("scrubbed error lost the certificate error in its chain")
			}
		})
	}
}

func TestScrubServerURL(t *testing.T) {
	c, err := New(Options{BrokerURL: "wss://broker.example/mqtt?token=t0ps3cret", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	got := c.scrub(fmt.Errorf("failed to connect to %s: %w", c.cfg.ServerUrls[0],
		errors.New("websocket connection failed: websocket: bad handshake")))
	want := "failed to connect to wss://REDACTED: websocket connection failed: websocket: bad handshake"
	if got.Error() != want {
		t.Errorf("scrubbed error = %q, want %q", got, want)
	}
}

func TestNewRejectsCredentials(t *testing.T) {
	for _, raw := range []string{
		"mqtt://user:hunter2secret@broker.example:1883",
		"mqtt://user@broker.example",
		"mqtt://:hunter2secret@broker.example",
	} {
		_, err := New(Options{BrokerURL: raw, ClientID: "esm"})
		if err == nil || err.Error() != "mqtt: broker URL must not contain credentials" {
			t.Errorf("New error = %v, want exactly %q", err, "mqtt: broker URL must not contain credentials")
		}
	}
}

func TestOnConnectionUpStoresManager(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	cm := &autopaho.ConnectionManager{}
	c.onConnectionUp(cm, nil)
	if got := c.cm.Load(); got != cm {
		t.Errorf("stored manager = %p, want %p", got, cm)
	}
}

func TestDisconnectClearsConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
		if err != nil {
			t.Fatal(err)
		}
		c.cfg.AttemptConnection = func(context.Context, autopaho.ClientConfig, *url.URL) (net.Conn, error) {
			return nil, errors.New("connection refused")
		}
		if err := c.Connect(t.Context()); err != nil {
			t.Fatal(err)
		}
		c.cfg.OnConnectionUp(nil, nil)
		if !c.Connected() {
			t.Fatal("Connected false after OnConnectionUp")
		}
		if err := c.Disconnect(t.Context()); err != nil {
			t.Fatalf("Disconnect = %v", err)
		}
		if c.Connected() {
			t.Error("Connected true after Disconnect")
		}
	})
}

func TestScrubNil(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.scrub(nil); err != nil {
		t.Errorf("scrub(nil) = %v, want nil", err)
	}
}

func TestNewAddsDefaultPort(t *testing.T) {
	for _, tc := range []struct{ url, host string }{
		{"mqtt://broker.example", "broker.example:1883"},
		{"tcp://broker.example", "broker.example:1883"},
		{"mqtts://broker.example", "broker.example:8883"},
		{"ssl://broker.example", "broker.example:8883"},
		{"tls://broker.example", "broker.example:8883"},
		{"ws://broker.example", "broker.example:80"},
		{"wss://broker.example", "broker.example:443"},
		{"mqtt://broker.example:1884", "broker.example:1884"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			c, err := New(Options{BrokerURL: tc.url, ClientID: "esm"})
			if err != nil {
				t.Fatal(err)
			}
			if got := c.cfg.ServerUrls[0].Host; got != tc.host {
				t.Errorf("Host = %q, want %q", got, tc.host)
			}
		})
	}
}

func TestNewRejectsBadURL(t *testing.T) {
	_, err := New(Options{BrokerURL: "mqtt://user:hunter2secret@[::1"})
	if err == nil || err.Error() != "mqtt: invalid broker URL" {
		t.Errorf("New error = %v, want exactly %q", err, "mqtt: invalid broker URL")
	}
}

func TestPublishBeforeConnect(t *testing.T) {
	c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm"})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Publish(t.Context(), "ecoflow-stream/0123456789ab/state", []byte("{}"), true)
	if err == nil || err.Error() != "mqtt: not connected" {
		t.Errorf("Publish error = %v, want %q", err, "mqtt: not connected")
	}
}

// logLine is one decoded JSON log record.
type logLine struct {
	Level string `json:"level"`
	Msg   string `json:"msg"`
	Err   string `json:"err"`
}

// drain decodes and clears every JSON log record in buf.
func drain(t *testing.T, buf *bytes.Buffer) []logLine {
	t.Helper()
	var lines []logLine
	for raw := range strings.Lines(buf.String()) {
		var l logLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("decode log line %q: %v", raw, err)
		}
		lines = append(lines, l)
	}
	buf.Reset()
	return lines
}

// wantLog fails unless lines is exactly one record with msg at level.
func wantLog(t *testing.T, lines []logLine, level, msg string) {
	t.Helper()
	if len(lines) != 1 || lines[0].Level != level || lines[0].Msg != msg {
		t.Errorf("logs = %+v, want one %s %q", lines, level, msg)
	}
}

func TestConnectErrorLoggedByTransition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm", Log: log})
		if err != nil {
			t.Fatal(err)
		}
		dialErr := fmt.Errorf("failed to connect to %s: %w", "mqtt://broker.example:1883",
			&net.OpError{Op: "dial", Net: "tcp",
				Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 1883},
				Err:  errors.New("connect: connection refused")})

		for range 3 {
			c.cfg.OnConnectError(dialErr)
		}
		lines := drain(t, &buf)
		var levels []string
		for _, l := range lines {
			if l.Msg != "mqtt connection attempt failed" {
				t.Errorf("unexpected log %+v", l)
			}
			if l.Err == "" || strings.Contains(l.Err, "broker.example") || strings.Contains(l.Err, "192.0.2.9") {
				t.Errorf("err %q missing or names the broker", l.Err)
			}
			levels = append(levels, l.Level)
		}
		if strings.Join(levels, ",") != "WARN,DEBUG,DEBUG" {
			t.Errorf("levels = %v, want WARN,DEBUG,DEBUG", levels)
		}

		time.Sleep(5 * time.Minute)
		c.cfg.OnConnectError(dialErr)
		wantLog(t, drain(t, &buf), "WARN", "mqtt connection attempt failed")

		c.cfg.OnConnectionUp(nil, nil)
		wantLog(t, drain(t, &buf), "INFO", "mqtt connected")

		c.cfg.OnConnectionDown()
		wantLog(t, drain(t, &buf), "WARN", "mqtt connection lost")

		c.cfg.OnConnectError(dialErr)
		wantLog(t, drain(t, &buf), "WARN", "mqtt connection attempt failed")
	})
}
