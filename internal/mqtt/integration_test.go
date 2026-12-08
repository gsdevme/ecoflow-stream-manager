// The TestBroker… tests run the client against a real MQTT broker, which
// is the only way to observe the Last Will, a reconnect and retained
// delivery. They skip unless MQTT_TEST_BROKER_URL names a throwaway broker
// on loopback (make test-mqtt; the CI mqtt job runs Mosquitto). Each test
// uses its own topics under ecoflow-stream-test/<id>/ and clears what it
// retained, so runs against the same broker stay independent.

package mqtt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
)

// brokerURL returns MQTT_TEST_BROKER_URL, skipping the test when it is
// unset and failing it when its host is not loopback, so no test can reach
// a real broker.
func brokerURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("MQTT_TEST_BROKER_URL")
	if raw == "" {
		t.Skip("MQTT_TEST_BROKER_URL is not set; see make test-mqtt")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("MQTT_TEST_BROKER_URL is not a URL")
	}
	if h := u.Hostname(); h != "localhost" {
		if ip, err := netip.ParseAddr(h); err != nil || !ip.IsLoopback() {
			t.Fatal("MQTT_TEST_BROKER_URL must point at a broker on loopback")
		}
	}
	return raw
}

// testID returns "esm-it-" plus 8 random hex digits: a client ID, and a
// topic segment that keeps each test's topics apart from every other run's.
func testID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "esm-it-" + hex.EncodeToString(b)
}

// topics returns a fresh state topic and Will topic under
// ecoflow-stream-test/<id>/.
func topics(t *testing.T) (state, will string) {
	t.Helper()
	base := "ecoflow-stream-test/" + testID(t)
	return base + "/state", base + "/availability"
}

// newClient builds a Client for broker with will as its Will topic, a
// discarding logger and hook as its connection-up hook, and registers a
// cleanup that disconnects it within 5 s. It does not connect.
func newClient(t *testing.T, broker, will string, hook func(context.Context)) *Client {
	t.Helper()
	c, err := New(Options{
		BrokerURL: broker, ClientID: testID(t), WillTopic: will,
		Log: slog.New(slog.DiscardHandler), OnConnectionUp: hook,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.Disconnect(ctx)
	})
	return c
}

// waitConnected polls c every 50 ms until it reports a connection, failing
// the test after 10 s.
func waitConnected(t *testing.T, c *Client) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !c.Connected() {
		if time.Now().After(deadline) {
			t.Fatal("client not connected within 10s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// connect builds a Client as newClient does, connects it under t.Context()
// and waits up to 10 s for the connection.
func connect(t *testing.T, broker, will string, hook func(context.Context)) *Client {
	t.Helper()
	c := newClient(t, broker, will, hook)
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitConnected(t, c)
	return c
}

// publish publishes payload retained to topic through c, failing the test
// unless the broker acknowledges it within 5 s.
func publish(t *testing.T, c *Client, topic, payload string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Publish(ctx, topic, []byte(payload), true); err != nil {
		t.Fatalf("publish %s: %v", topic, err)
	}
}

// dial opens a plain autopaho connection to broker with its own client ID
// and no Will, passing every received message's payload to onMessage (nil
// for none), and waits up to 10 s for it to come up. It takes no context
// from t, since clearRetained dials during cleanup, after t.Context() has
// ended. The caller disconnects it.
func dial(broker, clientID string, onMessage func(string)) (*autopaho.ConnectionManager, error) {
	u, err := url.Parse(broker)
	if err != nil {
		return nil, err
	}
	cfg := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{u},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: true,
		ClientConfig:                  paho.ClientConfig{ClientID: clientID},
	}
	if onMessage != nil {
		cfg.OnPublishReceived = []func(paho.PublishReceived) (bool, error){
			func(pr paho.PublishReceived) (bool, error) {
				onMessage(string(pr.Packet.Payload))
				return true, nil
			},
		}
	}
	cm, err := autopaho.NewConnection(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cm.AwaitConnection(ctx); err != nil {
		disconnect(cm)
		return nil, err
	}
	return cm, nil
}

// disconnect ends cm with a normal DISCONNECT, waiting up to 5 s.
func disconnect(cm *autopaho.ConnectionManager) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = cm.Disconnect(ctx)
}

// watch subscribes a second connection to topic at QoS 1 and returns the
// payloads it receives, retained ones first. The subscription is
// acknowledged before watch returns, so nothing published afterwards is
// missed; the connection is disconnected at cleanup.
func watch(t *testing.T, broker, topic string) <-chan string {
	t.Helper()
	ch := make(chan string, 16)
	cm, err := dial(broker, testID(t), func(p string) {
		select {
		case ch <- p:
		default:
		}
	})
	if err != nil {
		t.Fatalf("watching client not connected: %v", err)
	}
	t.Cleanup(func() { disconnect(cm) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := cm.Subscribe(ctx, &paho.Subscribe{
		Subscriptions: []paho.SubscribeOptions{{Topic: topic, QoS: 1}},
	}); err != nil {
		t.Fatalf("subscribe %s: %v", topic, err)
	}
	return ch
}

// clearRetained registers a cleanup that publishes an empty retained
// payload to each topic from a fresh connection, deleting what the test
// retained there. Registered first, it runs last, after every client of the
// test has disconnected, so no Will can follow it.
func clearRetained(t *testing.T, broker string, topics ...string) {
	t.Helper()
	id := testID(t)
	t.Cleanup(func() {
		cm, err := dial(broker, id, nil)
		if err != nil {
			t.Errorf("clear retained: client not connected: %v", err)
			return
		}
		defer disconnect(cm)
		for _, topic := range topics {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := cm.Publish(ctx, &paho.Publish{QoS: 1, Topic: topic, Retain: true})
			cancel()
			if err != nil {
				t.Errorf("clear retained %s: %v", topic, err)
			}
		}
	})
}

// expect waits up to within for want on ch, skipping other payloads, and
// fails the test if it does not arrive.
func expect(t *testing.T, ch <-chan string, want string, within time.Duration) {
	t.Helper()
	timeout := time.After(within)
	for {
		select {
		case got := <-ch:
			if got == want {
				return
			}
		case <-timeout:
			t.Fatalf("did not receive %q within %v", want, within)
		}
	}
}

// expectNone watches ch for within and fails the test if unwanted arrives;
// other payloads are ignored.
func expectNone(t *testing.T, ch <-chan string, unwanted string, within time.Duration) {
	t.Helper()
	timeout := time.After(within)
	for {
		select {
		case got := <-ch:
			if got == unwanted {
				t.Fatalf("received %q", unwanted)
			}
		case <-timeout:
			return
		}
	}
}

func TestBrokerRetainedPublishReadBack(t *testing.T) {
	broker := brokerURL(t)
	state, will := topics(t)
	clearRetained(t, broker, state, will)
	c := connect(t, broker, will, nil)
	publish(t, c, state, `{"a":1}`)
	expect(t, watch(t, broker, state), `{"a":1}`, 5*time.Second)
}

func TestBrokerWillOnDroppedConnection(t *testing.T) {
	broker := brokerURL(t)
	_, will := topics(t)
	clearRetained(t, broker, will)
	c := connect(t, broker, will, nil)
	publish(t, c, will, "online")
	w := watch(t, broker, will)
	expect(t, w, "online", 5*time.Second)
	c.cm.Load().TerminateConnectionForTest()
	expect(t, w, "offline", 5*time.Second)
}

func TestBrokerNoWillAfterDisconnect(t *testing.T) {
	broker := brokerURL(t)
	_, will := topics(t)
	clearRetained(t, broker, will)
	c := connect(t, broker, will, nil)
	publish(t, c, will, "online")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Disconnect(ctx); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	w := watch(t, broker, will)
	expect(t, w, "online", 5*time.Second)
	expectNone(t, w, "offline", 2*time.Second)
}

func TestBrokerConnectContextCancelDoesNotDisconnect(t *testing.T) {
	broker := brokerURL(t)
	state, will := topics(t)
	clearRetained(t, broker, state, will)
	c := newClient(t, broker, will, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	waitConnected(t, c)
	publish(t, c, will, "online")
	w := watch(t, broker, will)
	expect(t, w, "online", 5*time.Second)
	cancel()
	expectNone(t, w, "offline", 2*time.Second)
	if !c.Connected() {
		t.Error("Connected false after the Connect context was cancelled")
	}
	publish(t, c, state, `{"a":2}`)
}

func TestBrokerHookRunsAgainAfterReconnect(t *testing.T) {
	broker := brokerURL(t)
	_, will := topics(t)
	clearRetained(t, broker, will)
	runs := make(chan struct{}, 4)
	c := connect(t, broker, will, func(context.Context) {
		select {
		case runs <- struct{}{}:
		default:
		}
	})
	select {
	case <-runs:
	case <-time.After(10 * time.Second):
		t.Fatal("hook did not run within 10s of connecting")
	}
	c.cm.Load().TerminateConnectionForTest()
	select {
	case <-runs:
	case <-time.After(15 * time.Second):
		t.Fatal("hook did not run again within 15s of the dropped connection")
	}
	if !c.Connected() {
		t.Error("Connected false after the reconnect")
	}
}
