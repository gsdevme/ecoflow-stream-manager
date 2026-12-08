package publisher

import (
	"context"
	"log/slog"
	"slices"
	"sync"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// Publisher sends one message; the transport fixes QoS at 1.
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte, retain bool) error
}

// SnapshotSource is the poller as the publisher sees it; the HTTP server
// takes the same one-method interface.
type SnapshotSource interface {
	Snapshot() *telemetry.Snapshot
}

// Discard is the mock-mode publisher: it logs each message at Debug
// (mqtt discard, with topic, retained and the payload as a string) and
// drops it. A nil Log drops silently.
type Discard struct{ Log *slog.Logger }

// Publish logs the message when d has a logger and always returns nil.
func (d Discard) Publish(ctx context.Context, topic string, payload []byte, retain bool) error {
	if d.Log != nil {
		d.Log.LogAttrs(ctx, slog.LevelDebug, "mqtt discard",
			slog.String("topic", topic),
			slog.Bool("retained", retain),
			slog.String("payload", string(payload)))
	}
	return nil
}

// Record is one message a [Recording] received.
type Record struct {
	Topic   string
	Payload []byte
	Retain  bool
}

// clone returns r with its own copy of the payload.
func (r Record) clone() Record {
	r.Payload = slices.Clone(r.Payload)
	return r
}

// Recording keeps every message in publish order, each with its own copy
// of the payload, for tests. It is safe for concurrent use.
type Recording struct {
	mu      sync.Mutex
	records []Record
}

// NewRecording returns an empty Recording.
func NewRecording() *Recording {
	return &Recording{}
}

// Publish records a copy of the message and returns nil.
func (r *Recording) Publish(_ context.Context, topic string, payload []byte, retain bool) error {
	rec := Record{Topic: topic, Payload: payload, Retain: retain}.clone()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)
	return nil
}

// Records returns a copy of every record, in publish order.
func (r *Recording) Records() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, len(r.records))
	for i, rec := range r.records {
		out[i] = rec.clone()
	}
	return out
}

// Last returns a copy of the latest record for topic, and false when topic
// has none.
func (r *Recording) Last(topic string) (Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range slices.Backward(r.records) {
		if rec.Topic == topic {
			return rec.clone(), true
		}
	}
	return Record{}, false
}
