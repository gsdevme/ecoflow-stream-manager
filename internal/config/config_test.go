package config_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/config"
)

// env returns a getenv function backed by m; unset keys read as "".
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// wantErrMentions fails the test unless err is non-nil and its text contains
// every one of words.
func wantErrMentions(t *testing.T, err error, words ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Load: want error mentioning %v, got nil", words)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not mention %s", err, w)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		Mode:          config.ModeMock,
		DevicePort:    502,
		DeviceUnitID:  1,
		DeviceTimeout: 5 * time.Second,
		LogLevel:      slog.LevelInfo,
		LogFormat:     "text",
	}
	if *cfg != want {
		t.Errorf("Load(empty) = %+v, want %+v", *cfg, want)
	}
}

func TestLoadParsesLiveValues(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"MODE":           "live",
		"DEVICE_HOST":    "stream.local",
		"DEVICE_PORT":    "1502",
		"DEVICE_UNIT_ID": "7",
		"DEVICE_TIMEOUT": "750ms",
		"LOG_LEVEL":      "debug",
		"LOG_FORMAT":     "json",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		Mode:          config.ModeLive,
		DeviceHost:    "stream.local",
		DevicePort:    1502,
		DeviceUnitID:  7,
		DeviceTimeout: 750 * time.Millisecond,
		LogLevel:      slog.LevelDebug,
		LogFormat:     "json",
	}
	if *cfg != want {
		t.Errorf("Load = %+v, want %+v", *cfg, want)
	}
}

func TestLoadLogLevels(t *testing.T) {
	tests := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	}
	for in, want := range tests {
		t.Run(in, func(t *testing.T) {
			cfg, err := config.Load(env(map[string]string{"LOG_LEVEL": in}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.LogLevel != want {
				t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, want)
			}
		})
	}
}

func TestLoadRejectsUnknownLogLevel(t *testing.T) {
	_, err := config.Load(env(map[string]string{"LOG_LEVEL": "verbose"}))
	wantErrMentions(t, err, "LOG_LEVEL")
}

func TestLoadLiveRequiresHost(t *testing.T) {
	_, err := config.Load(env(map[string]string{"MODE": "live"}))
	wantErrMentions(t, err, "DEVICE_HOST")
}

func TestLoadMockIgnoresDevice(t *testing.T) {
	_, err := config.Load(env(map[string]string{
		"MODE":        "mock",
		"DEVICE_PORT": "notanumber",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestLoadRejectsUnknownMode(t *testing.T) {
	_, err := config.Load(env(map[string]string{"MODE": "prod"}))
	wantErrMentions(t, err, "MODE")
}

func TestLoadJoinsAllErrors(t *testing.T) {
	_, err := config.Load(env(map[string]string{
		"MODE":           "live",
		"DEVICE_PORT":    "0",
		"DEVICE_UNIT_ID": "300",
		"DEVICE_TIMEOUT": "-1s",
		"LOG_FORMAT":     "xml",
	}))
	wantErrMentions(t, err, "DEVICE_HOST", "DEVICE_PORT", "DEVICE_UNIT_ID", "DEVICE_TIMEOUT", "LOG_FORMAT")
}

func TestDeviceAddrIPv6(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"MODE":        "live",
		"DEVICE_HOST": "fe80::1",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, want := cfg.DeviceAddr(), "[fe80::1]:502"; got != want {
		t.Errorf("DeviceAddr = %q, want %q", got, want)
	}
}

func TestLoadRejectsHostWithPort(t *testing.T) {
	const host = "192.0.2.1:502"
	_, err := config.Load(env(map[string]string{
		"MODE":        "live",
		"DEVICE_HOST": host,
	}))
	wantErrMentions(t, err, "DEVICE_PORT")
	if err != nil && strings.Contains(err.Error(), host) {
		t.Errorf("error %q echoes the device host", err)
	}
}

func TestConfigNeverLogsHost(t *testing.T) {
	const host = "192.0.2.7"
	cfg, err := config.Load(env(map[string]string{
		"MODE":        "live",
		"DEVICE_HOST": host,
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	logText := func(v any) string {
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "config", v)
		return buf.String()
	}
	logJSON := func(v any) string {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "config", v)
		return buf.String()
	}
	tests := map[string]string{
		"slog text pointer":  logText(cfg),
		"slog text value":    logText(*cfg),
		"slog json pointer":  logJSON(cfg),
		"slog json value":    logJSON(*cfg),
		"fmt.Sprint pointer": fmt.Sprint(cfg),
		"fmt.Sprint value":   fmt.Sprint(*cfg),
		"%+v value":          fmt.Sprintf("%+v", *cfg),
		"%#v pointer":        fmt.Sprintf("%#v", cfg),
		"%#v value":          fmt.Sprintf("%#v", *cfg),
	}
	for name, out := range tests {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(out, "REDACTED") || strings.Contains(out, host) {
				t.Errorf("output does not redact the host:\n%s", out)
			}
		})
	}
}
