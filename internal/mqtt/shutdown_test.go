package mqtt

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry/telemetrytest"
)

// gate is a publisher that records what it completes and holds an "online"
// publish to hold until release is closed or the publish's context ends, as
// a broker that stops acknowledging would; "offline" passes straight
// through.
type gate struct {
	rec     *publisher.Recording
	hold    string
	release chan struct{}
}

func (g *gate) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	if topic == g.hold && string(payload) == homeassistant.Online {
		select {
		case <-g.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return g.rec.Publish(ctx, topic, payload, retain)
}

// fixed serves one snapshot.
type fixed struct{ snap *telemetry.Snapshot }

func (f fixed) Snapshot() *telemetry.Snapshot { return f.snap }

func TestShutdownNeverLeavesOnline(t *testing.T) {
	for _, when := range []string{"before StopHooks", "during StopHooks", "after StopHooks"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				snap := telemetrytest.Snapshot(t, time.Now(), nil)
				ha := homeassistant.Config{DiscoveryPrefix: "homeassistant", TopicPrefix: "ecoflow-stream",
					DeviceID: snap.DeviceID, ObjectIDPrefix: "ecoflow_stream"}
				g := &gate{rec: publisher.NewRecording(), hold: ha.AvailabilityTopic(), release: make(chan struct{})}
				svc := publisher.NewService(publisher.Options{Publisher: g, Config: ha, Source: fixed{snap},
					Mode: publisher.ModeBroker, Connected: func() bool { return true }})
				c, err := New(Options{BrokerURL: "mqtt://broker.example:1883", ClientID: "esm",
					WillTopic: ha.AvailabilityTopic(), OnConnectionUp: svc.Republish})
				if err != nil {
					t.Fatal(err)
				}
				up := func() { c.cfg.OnConnectionUp(nil, nil) }
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				switch when {
				case "before StopHooks":
					up()
					synctest.Wait()
					c.StopHooks(ctx)
				case "during StopHooks":
					up()
					synctest.Wait()
					go func() {
						for range 20 {
							up()
						}
					}()
					c.StopHooks(ctx)
					synctest.Wait()
				case "after StopHooks":
					c.StopHooks(ctx)
					up()
					synctest.Wait()
				}
				if err := svc.Offline(ctx); err != nil {
					t.Fatalf("Offline: %v", err)
				}
				close(g.release)
				synctest.Wait()
				for _, topic := range []string{ha.AvailabilityTopic(), ha.DeviceAvailabilityTopic()} {
					if last, ok := g.rec.Last(topic); !ok || string(last.Payload) != homeassistant.Offline {
						t.Errorf("last retained on %s = %q (%v), want offline", topic, last.Payload, ok)
					}
				}
			})
		})
	}
}
