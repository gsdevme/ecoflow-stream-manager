package publisher_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/publisher"
)

func TestRecordingKeepsOrderAndCopies(t *testing.T) {
	rec := publisher.NewRecording()
	ctx := t.Context()
	first := []byte("1")
	for _, m := range []struct {
		topic   string
		payload []byte
		retain  bool
	}{{"a", first, true}, {"b", []byte("2"), false}, {"a", []byte("3"), true}} {
		if err := rec.Publish(ctx, m.topic, m.payload, m.retain); err != nil {
			t.Fatalf("Publish(%s): %v", m.topic, err)
		}
	}
	first[0] = 'x'

	recs := rec.Records()
	var topics []string
	var retains []bool
	for _, r := range recs {
		topics = append(topics, r.Topic)
		retains = append(retains, r.Retain)
	}
	if want := []string{"a", "b", "a"}; !slices.Equal(topics, want) {
		t.Errorf("topics = %v, want %v", topics, want)
	}
	if want := []bool{true, false, true}; !slices.Equal(retains, want) {
		t.Errorf("retains = %v, want %v", retains, want)
	}
	if got := string(recs[0].Payload); got != "1" {
		t.Errorf("first payload = %q after mutating the caller's slice, want %q", got, "1")
	}
	last, ok := rec.Last("a")
	if !ok || string(last.Payload) != "3" {
		t.Errorf("Last(a) = %q, %v; want %q, true", last.Payload, ok, "3")
	}
	if _, ok := rec.Last("z"); ok {
		t.Error("Last(z) reported a record")
	}
}

func TestDiscardLogsAtDebug(t *testing.T) {
	var buf bytes.Buffer
	d := publisher.Discard{Log: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	if err := d.Publish(t.Context(), "t/state", []byte(`{"x":1}`), true); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("got %d log records, want 1:\n%s", len(lines), buf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal(lines[0], &rec); err != nil {
		t.Fatalf("decode log record: %v", err)
	}
	want := map[string]any{"msg": "mqtt discard", "level": "DEBUG", "topic": "t/state", "retained": true, "payload": `{"x":1}`}
	for k, v := range want {
		if rec[k] != v {
			t.Errorf("log %s = %v, want %v", k, rec[k], v)
		}
	}

	if err := (publisher.Discard{}).Publish(t.Context(), "t/state", []byte("x"), true); err != nil {
		t.Errorf("Discard{} Publish: %v", err)
	}
}
