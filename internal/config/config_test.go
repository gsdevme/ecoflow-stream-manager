package config_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"maps"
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

		MQTTClientID:      "ecoflow-stream-manager",
		MQTTTopicPrefix:   "ecoflow-stream",
		HADiscoveryPrefix: "homeassistant",
		HAObjectIDPrefix:  "ecoflow_stream",

		ControlMaxChargeW:    1000,
		ControlMaxDischargeW: 800,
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

		MQTTClientID:      "ecoflow-stream-manager",
		MQTTTopicPrefix:   "ecoflow-stream",
		HADiscoveryPrefix: "homeassistant",
		HAObjectIDPrefix:  "ecoflow_stream",

		ControlMaxChargeW:    1000,
		ControlMaxDischargeW: 800,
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
	for name, out := range renderings(cfg) {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(out, "REDACTED") || strings.Contains(out, host) {
				t.Errorf("output does not redact the host:\n%s", out)
			}
		})
	}
}

// logText renders v as the value of a slog text-handler record.
func logText(v any) string {
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "config", v)
	return buf.String()
}

// logJSON renders v as the value of a slog JSON-handler record.
func logJSON(v any) string {
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "config", v)
	return buf.String()
}

// renderings returns every way cfg is commonly printed, keyed by a name for
// the subtest: slog text and JSON, fmt's default, %+v and %#v, each from a
// pointer and a value where both apply.
func renderings(cfg *config.Config) map[string]string {
	return map[string]string{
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

// liveMQTT is a valid live environment with MQTT on, extra applied over it.
func liveMQTT(extra map[string]string) map[string]string {
	vars := map[string]string{
		"MODE":            "live",
		"DEVICE_HOST":     "192.0.2.7",
		"MQTT_BROKER_URL": "mqtts://broker.example:8883",
		"MQTT_USERNAME":   "esm",
		"MQTT_PASSWORD":   "hunter2secret",
		"MQTT_CLIENT_ID":  "esm_1",
	}
	maps.Copy(vars, extra)
	return vars
}

func TestLoadServeMQTTLive(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(nil)))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.MQTTBrokerURL != "mqtts://broker.example:8883" || cfg.MQTTUsername != "esm" ||
		cfg.MQTTPassword != "hunter2secret" || cfg.MQTTClientID != "esm_1" || !cfg.MQTTEnabled() {
		t.Errorf("LoadServe = %v, want the MQTT values and MQTTEnabled", cfg)
	}
}

func TestLoadServeMQTTIgnoredInMock(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{
		"MQTT_BROKER_URL": "mqtt://user:pw@[::1",
		"MQTT_USERNAME":   "esm",
		"MQTT_PASSWORD":   "hunter2secret",
		"MQTT_CLIENT_ID":  "this client id is far too long",
	}))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.MQTTBrokerURL != "" || cfg.MQTTClientID != "ecoflow-stream-manager" || cfg.MQTTEnabled() {
		t.Errorf("mock LoadServe = %v, want broker variables ignored", cfg)
	}
	if cfg.MQTTUsername != "" || cfg.MQTTPassword != "" {
		t.Errorf("mock LoadServe kept MQTT_USERNAME %q or a password (set %v), want both empty",
			cfg.MQTTUsername, cfg.MQTTPassword != "")
	}
}

func TestLoadServeBrokerURLRefused(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"mqtt://user:hunter2secret@[::1", "MQTT_BROKER_URL: not a valid URL"},
		{"mqtt://user:hunter2secret@broker.example:1883", "MQTT_BROKER_URL: must not contain a user name or password; use MQTT_USERNAME and MQTT_PASSWORD"},
		{"http://broker.example:1883", "MQTT_BROKER_URL: scheme must be one of mqtt, tcp, mqtts, ssl, tls, ws, wss"},
		{"mqtt://:1883", "MQTT_BROKER_URL: missing host"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			_, err := config.LoadServe(env(liveMQTT(map[string]string{"MQTT_BROKER_URL": tc.url})))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want exactly %q", err, tc.want)
			}
			for _, secret := range []string{"hunter2secret", "broker.example", tc.url} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q quotes %q", err, secret)
				}
			}
		})
	}
}

func TestLoadServeBrokerURLSchemes(t *testing.T) {
	for _, scheme := range []string{"mqtt", "tcp", "mqtts", "ssl", "tls", "ws", "wss"} {
		t.Run(scheme, func(t *testing.T) {
			url := scheme + "://broker.example:1883"
			cfg, err := config.LoadServe(env(liveMQTT(map[string]string{"MQTT_BROKER_URL": url})))
			if err != nil {
				t.Fatalf("LoadServe: %v", err)
			}
			if cfg.MQTTBrokerURL != url {
				t.Errorf("MQTTBrokerURL = %q, want %q", cfg.MQTTBrokerURL, url)
			}
		})
	}
}

func TestLoadServeMQTTInvalid(t *testing.T) {
	type tc struct {
		key, val string
		live     bool
	}
	cases := []tc{
		{"MQTT_CLIENT_ID", "abcdefghijklmnopqrstuvwx", true},
		{"MQTT_CLIENT_ID", "bad id!", true},
		{"HA_OBJECT_ID_PREFIX", "Ecoflow", false},
		{"HA_OBJECT_ID_PREFIX", "eco-flow", false},
	}
	for _, key := range []string{"MQTT_TOPIC_PREFIX", "HA_DISCOVERY_PREFIX"} {
		for _, val := range []string{"a/+/b", "a/#", "/lead", "trail/", "a\x00b"} {
			cases = append(cases, tc{key, val, false})
		}
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s=%q", c.key, c.val), func(t *testing.T) {
			vars := map[string]string{c.key: c.val}
			if c.live {
				vars = liveMQTT(vars)
			}
			cfg, err := config.LoadServe(env(vars))
			if cfg != nil {
				t.Errorf("LoadServe returned config %v, want nil", cfg)
			}
			wantErrMentions(t, err, c.key)
		})
	}
}

func TestLoadServeMQTTValid(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(map[string]string{
		"MQTT_CLIENT_ID":      "abcdefghijklmnopqrstuvw",
		"MQTT_TOPIC_PREFIX":   "home/ecoflow",
		"HA_DISCOVERY_PREFIX": "ha",
		"HA_OBJECT_ID_PREFIX": "eco_flow_2",
	})))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if cfg.MQTTClientID != "abcdefghijklmnopqrstuvw" || cfg.MQTTTopicPrefix != "home/ecoflow" ||
		cfg.HADiscoveryPrefix != "ha" || cfg.HAObjectIDPrefix != "eco_flow_2" {
		t.Errorf("LoadServe = %v, want the set client ID and prefixes", cfg)
	}
}

func TestLoadIgnoresMQTTVariables(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"MQTT_TOPIC_PREFIX":   "a/#",
		"HA_OBJECT_ID_PREFIX": "Bad",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MQTTTopicPrefix != "ecoflow-stream" || cfg.HAObjectIDPrefix != "ecoflow_stream" {
		t.Errorf("Load = %v, want the MQTT defaults", cfg)
	}
}

func TestConfigNeverLogsMQTTSecrets(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(nil)))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	for name, out := range renderings(cfg) {
		t.Run(name, func(t *testing.T) {
			for _, secret := range []string{"hunter2secret", "broker.example"} {
				if strings.Contains(out, secret) {
					t.Errorf("output contains %q:\n%s", secret, out)
				}
			}
		})
	}

	out := logText(cfg)
	for _, want := range []string{
		"mqtt_broker_url=mqtts://REDACTED:8883",
		"mqtt_password=REDACTED",
		"mqtt_username=esm",
		"mqtt_client_id=esm_1",
		"mqtt_topic_prefix=ecoflow-stream",
		"ha_discovery_prefix=homeassistant",
		"ha_object_id_prefix=ecoflow_stream",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log output does not contain %s:\n%s", want, out)
		}
	}

	cfg, err = config.LoadServe(env(liveMQTT(map[string]string{
		"MQTT_PASSWORD":   "",
		"MQTT_BROKER_URL": "mqtt://broker.example",
	})))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	out = logText(cfg)
	for _, want := range []string{`mqtt_password=""`, "mqtt_broker_url=mqtt://REDACTED "} {
		if !strings.Contains(out, want) {
			t.Errorf("log output does not contain %s:\n%s", want, out)
		}
	}
}

func TestLogValueRedactsHandBuiltBrokerURL(t *testing.T) {
	for _, url := range []string{"broker.example:1883", "mqtt://user:pw@[::1", "http://broker.example/x"} {
		t.Run(url, func(t *testing.T) {
			out := logText(config.Config{MQTTBrokerURL: url})
			if strings.Contains(out, "broker.example") || !strings.Contains(out, "mqtt_broker_url=REDACTED ") {
				t.Errorf("log output does not reduce %q to REDACTED:\n%s", url, out)
			}
		})
	}
}

func TestLoadServeControlDefaults(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"mock": nil,
		"live": liveMQTT(nil),
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.LoadServe(env(vars))
			if err != nil {
				t.Fatalf("LoadServe: %v", err)
			}
			if cfg.ControlEnabledVar || cfg.ControlMaxChargeW != 1000 || cfg.ControlMaxDischargeW != 800 {
				t.Errorf("control = %v, %d, %d; want false, 1000, 800",
					cfg.ControlEnabledVar, cfg.ControlMaxChargeW, cfg.ControlMaxDischargeW)
			}
		})
	}
}

// controlInvalid is each invalid control value with the exact error it gives.
var controlInvalid = []struct{ key, val, want string }{
	{"CONTROL_ENABLED", "yes", `CONTROL_ENABLED "yes": want true or false`},
	{"CONTROL_ENABLED", "TRUE", `CONTROL_ENABLED "TRUE": want true or false`},
	{"CONTROL_MAX_CHARGE_POWER", "1020", `CONTROL_MAX_CHARGE_POWER "1020": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_CHARGE_POWER", "0", `CONTROL_MAX_CHARGE_POWER "0": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_CHARGE_POWER", "2550", `CONTROL_MAX_CHARGE_POWER "2550": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_CHARGE_POWER", "abc", `CONTROL_MAX_CHARGE_POWER "abc": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_DISCHARGE_POWER", "1020", `CONTROL_MAX_DISCHARGE_POWER "1020": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_DISCHARGE_POWER", "0", `CONTROL_MAX_DISCHARGE_POWER "0": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_DISCHARGE_POWER", "2550", `CONTROL_MAX_DISCHARGE_POWER "2550": want whole watts from 50 to 2500 in steps of 50`},
	{"CONTROL_MAX_DISCHARGE_POWER", "abc", `CONTROL_MAX_DISCHARGE_POWER "abc": want whole watts from 50 to 2500 in steps of 50`},
}

func TestLoadServeControlInvalid(t *testing.T) {
	for _, tc := range controlInvalid {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			cfg, err := config.LoadServe(env(map[string]string{tc.key: tc.val}))
			if cfg != nil {
				t.Errorf("LoadServe returned config %v, want nil", cfg)
			}
			if err == nil || err.Error() != tc.want {
				t.Errorf("LoadServe error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoadServeControlValid(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{
		"CONTROL_ENABLED":             "true",
		"CONTROL_MAX_CHARGE_POWER":    "2500",
		"CONTROL_MAX_DISCHARGE_POWER": "50",
	}))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	if !cfg.ControlEnabledVar || cfg.ControlMaxChargeW != 2500 || cfg.ControlMaxDischargeW != 50 {
		t.Errorf("control = %v, %d, %d; want true, 2500, 50",
			cfg.ControlEnabledVar, cfg.ControlMaxChargeW, cfg.ControlMaxDischargeW)
	}
	cfg, err = config.LoadServe(env(map[string]string{"CONTROL_ENABLED": "false"}))
	if err != nil || cfg.ControlEnabledVar {
		t.Errorf("CONTROL_ENABLED=false: cfg %v, err %v; want disabled", cfg, err)
	}
}

func TestLoadServeControlNeedsBrokerInLive(t *testing.T) {
	live := liveMQTT(map[string]string{"CONTROL_ENABLED": "true"})
	delete(live, "MQTT_BROKER_URL")
	cfg, err := config.LoadServe(env(live))
	if cfg != nil {
		t.Errorf("LoadServe returned config %v, want nil", cfg)
	}
	const want = "CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode"
	if err == nil || err.Error() != want {
		t.Errorf("LoadServe error = %v, want %q", err, want)
	}

	if _, err := config.LoadServe(env(map[string]string{"MODE": "mock", "CONTROL_ENABLED": "true"})); err != nil {
		t.Errorf("mock with control on: %v", err)
	}
}

func TestLoadServeControlInvalidBrokerReportsOnce(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(map[string]string{
		"CONTROL_ENABLED": "true",
		"MQTT_BROKER_URL": "http://broker.example",
	})))
	if cfg != nil {
		t.Errorf("LoadServe returned config %v, want nil", cfg)
	}
	const want = "MQTT_BROKER_URL: scheme must be one of mqtt, tcp, mqtts, ssl, tls, ws, wss"
	if err == nil || err.Error() != want {
		t.Errorf("LoadServe error = %v, want only %q", err, want)
	}
}

func TestLoadServeControlDeviceTimeoutCap(t *testing.T) {
	cfg, err := config.LoadServe(env(liveMQTT(map[string]string{"CONTROL_ENABLED": "true", "DEVICE_TIMEOUT": "11s"})))
	if cfg != nil {
		t.Errorf("LoadServe returned config %v, want nil", cfg)
	}
	const want = "DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true"
	if err == nil || err.Error() != want {
		t.Errorf("LoadServe error = %v, want %q", err, want)
	}

	if _, err := config.LoadServe(env(liveMQTT(map[string]string{"CONTROL_ENABLED": "true", "DEVICE_TIMEOUT": "10s"}))); err != nil {
		t.Errorf("DEVICE_TIMEOUT=10s with control on: %v", err)
	}
	if _, err := config.LoadServe(env(liveMQTT(map[string]string{"DEVICE_TIMEOUT": "11s"}))); err != nil {
		t.Errorf("DEVICE_TIMEOUT=11s with control off: %v", err)
	}
}

func TestControlEnabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want bool
	}{
		{"off", config.Config{Mode: config.ModeMock}, false},
		{"mock", config.Config{Mode: config.ModeMock, ControlEnabledVar: true}, true},
		{"live with broker", config.Config{Mode: config.ModeLive, ControlEnabledVar: true, MQTTBrokerURL: "mqtt://broker.example:1883"}, true},
		{"live without broker", config.Config{Mode: config.ModeLive, ControlEnabledVar: true}, false},
		{"live with broker, off", config.Config{Mode: config.ModeLive, MQTTBrokerURL: "mqtt://broker.example:1883"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.ControlEnabled(); got != tc.want {
				t.Errorf("ControlEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadIgnoresControlVariables(t *testing.T) {
	for _, tc := range controlInvalid {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			cfg, err := config.Load(env(map[string]string{tc.key: tc.val}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.ControlEnabledVar || cfg.ControlMaxChargeW != 1000 || cfg.ControlMaxDischargeW != 800 {
				t.Errorf("Load = %+v, want the control defaults", *cfg)
			}
		})
	}
	if _, err := config.Load(env(map[string]string{"MODE": "live", "DEVICE_HOST": "192.0.2.7", "CONTROL_ENABLED": "true", "DEVICE_TIMEOUT": "11s"})); err != nil {
		t.Errorf("Load with control on, no broker and an 11s timeout: %v", err)
	}
}

func TestLogValueIncludesControl(t *testing.T) {
	cfg, err := config.LoadServe(env(map[string]string{"CONTROL_ENABLED": "true"}))
	if err != nil {
		t.Fatalf("LoadServe: %v", err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "config", cfg)
	out := buf.String()
	for _, want := range []string{
		"control_enabled=true",
		"control_max_charge_power=1000",
		"control_max_discharge_power=800",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log output does not contain %s:\n%s", want, out)
		}
	}
}
