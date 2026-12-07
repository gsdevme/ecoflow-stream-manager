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

		PollFastInterval: 5 * time.Second,
		PollSlowInterval: time.Minute,
		PollPace:         100 * time.Millisecond,
		HTTPAddr:         ":8080",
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

		PollFastInterval: 5 * time.Second,
		PollSlowInterval: time.Minute,
		PollPace:         100 * time.Millisecond,
		HTTPAddr:         ":8080",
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

func TestLoadServePollAndHTTP(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{
		"POLL_FAST_INTERVAL": "2s",
		"POLL_SLOW_INTERVAL": "1h",
		"POLL_PACE":          "0",
		"HTTP_ADDR":          "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.PollFastInterval != 2*time.Second {
		t.Errorf("PollFastInterval = %v, want 2s", cfg.PollFastInterval)
	}
	if cfg.PollSlowInterval != time.Hour {
		t.Errorf("PollSlowInterval = %v, want 1h", cfg.PollSlowInterval)
	}
	if cfg.PollPace != 0 {
		t.Errorf("PollPace = %v, want 0", cfg.PollPace)
	}
	if cfg.HTTPAddr != "127.0.0.1:0" {
		t.Errorf("HTTPAddr = %q, want 127.0.0.1:0", cfg.HTTPAddr)
	}
}

// pollAndHTTPInvalid is each invalid value of a serve-only variable.
var pollAndHTTPInvalid = []struct{ key, val string }{
	{"POLL_FAST_INTERVAL", "1s"},
	{"POLL_FAST_INTERVAL", "1999ms"},
	{"POLL_FAST_INTERVAL", "61s"},
	{"POLL_FAST_INTERVAL", "fast"},
	{"POLL_SLOW_INTERVAL", "4s"},
	{"POLL_SLOW_INTERVAL", "61m"},
	{"POLL_PACE", "-1ms"},
	{"POLL_PACE", "1001ms"},
	{"HTTP_ADDR", "8080"},
	{"HTTP_ADDR", ":http"},
	{"HTTP_ADDR", ":65536"},
}

func TestLoadServePollAndHTTPInvalid(t *testing.T) {
	for _, tc := range pollAndHTTPInvalid {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			cfg, err := config.LoadServe(env(map[string]string{tc.key: tc.val}))
			if cfg != nil {
				t.Errorf("LoadServe returned config %v, want nil", cfg)
			}
			wantErrMentions(t, err, tc.key)
		})
	}
}

func TestLoadIgnoresServeVariables(t *testing.T) {
	for _, tc := range pollAndHTTPInvalid {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			cfg, err := config.Load(env(map[string]string{tc.key: tc.val}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.PollFastInterval != 5*time.Second || cfg.PollSlowInterval != time.Minute ||
				cfg.PollPace != 100*time.Millisecond || cfg.HTTPAddr != ":8080" {
				t.Errorf("Load = %+v, want the serve-only defaults", *cfg)
			}
		})
	}
}

func TestLoadServeSlowBelowFast(t *testing.T) {
	_, err := config.LoadServe(env(map[string]string{
		"POLL_FAST_INTERVAL": "30s",
		"POLL_SLOW_INTERVAL": "20s",
	}))
	wantErrMentions(t, err, "POLL_SLOW_INTERVAL")
}

func TestLoadServeValidatedInMockMode(t *testing.T) {
	_, err := config.LoadServe(env(map[string]string{
		"MODE":      "mock",
		"POLL_PACE": "2s",
	}))
	wantErrMentions(t, err, "POLL_PACE")
}

func TestLoadServeJoinsAllErrors(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{
		"LOG_LEVEL": "verbose",
		"HTTP_ADDR": "8080",
		"POLL_PACE": "2s",
	}))
	if cfg != nil {
		t.Errorf("LoadServe returned config %v, want nil", cfg)
	}
	wantErrMentions(t, err, "LOG_LEVEL", "HTTP_ADDR", "POLL_PACE")
}

func TestLogValueIncludesPollAndHTTP(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "config", cfg)
	out := buf.String()
	for _, want := range []string{
		"poll_fast_interval=5s",
		"poll_slow_interval=1m0s",
		"poll_pace=100ms",
		"http_addr=:8080",
		"device_host=REDACTED",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log output does not contain %s:\n%s", want, out)
		}
	}
}
