package cmd

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
)

func TestNewLoggerFormats(t *testing.T) {
	tests := []struct {
		format string
		check  func(t *testing.T, out string)
	}{
		{"json", func(t *testing.T, out string) {
			var rec map[string]any
			if err := json.Unmarshal([]byte(out), &rec); err != nil {
				t.Fatalf("json output does not parse: %v\n%s", err, out)
			}
			if rec["msg"] != "hello" {
				t.Errorf("msg = %v, want hello", rec["msg"])
			}
		}},
		{"text", func(t *testing.T, out string) {
			if strings.HasPrefix(out, "{") {
				t.Errorf("text output looks like JSON:\n%s", out)
			}
			if !strings.Contains(out, "msg=hello") {
				t.Errorf("text output missing msg=hello:\n%s", out)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			var buf bytes.Buffer
			log := newLogger(&config.Config{LogLevel: slog.LevelInfo, LogFormat: tt.format}, &buf)
			log.Debug("below level")
			log.Info("hello")
			out := buf.String()
			if strings.Contains(out, "below level") {
				t.Errorf("debug record written at info level:\n%s", out)
			}
			tt.check(t, out)
		})
	}
}
