// Package config loads and validates the daemon's configuration from
// environment variables, the set documented in .env.dist. Load and LoadServe
// take a lookup function rather than reading the process environment, so
// callers decide where values come from and tests never touch .env.
//
// The device host, the MQTT broker's host and the MQTT password never leave
// the environment: a Config logs and formats each as REDACTED, and no
// validation error quotes any of them.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mode selects whether the daemon talks to the loopback mock device or the
// real one.
type Mode string

// The accepted values of MODE.
const (
	ModeMock Mode = "mock"
	ModeLive Mode = "live"
)

const (
	defaultDevicePort    = 502
	defaultDeviceUnitID  = 1
	defaultDeviceTimeout = 5 * time.Second
	defaultLogFormat     = "text"
	redacted             = "REDACTED"

	defaultPollFastInterval = 5 * time.Second
	defaultPollSlowInterval = time.Minute
	defaultPollPace         = 100 * time.Millisecond
	defaultHTTPAddr         = ":8080"

	defaultMQTTClientID      = "ecoflow-stream-manager"
	defaultMQTTTopicPrefix   = "ecoflow-stream"
	defaultHADiscoveryPrefix = "homeassistant"
	defaultHAObjectIDPrefix  = "ecoflow_stream"
	maxMQTTClientIDLen       = 23

	defaultControlMaxChargeW    = 1000
	defaultControlMaxDischargeW = 800
	minControlPowerW            = 50
	maxControlPowerW            = 2500
	controlPowerStepW           = 50
	maxControlDeviceTimeout     = 10 * time.Second

	minPollFastInterval = 2 * time.Second
	maxPollFastInterval = time.Minute
	maxPollSlowInterval = time.Hour
	maxPollPace         = time.Second
)

// Config is the validated configuration. DEVICE_* values are read only in
// ModeLive; in ModeMock the device fields hold their defaults and DeviceHost
// is empty. The POLL_* intervals and pace, and HTTP_ADDR, the status page's
// listen address, are used only by serve: [LoadServe] reads them in every
// mode, and [Load] leaves their defaults in place.
//
// The MQTT and Home Assistant fields are serve-only as well. [LoadServe]
// reads the broker fields (MQTT_BROKER_URL, MQTT_USERNAME, MQTT_PASSWORD and
// MQTT_CLIENT_ID) only in ModeLive, so in ModeMock they hold their defaults
// and MQTTBrokerURL is empty; it reads the three prefixes in every mode.
//
// The CONTROL_* fields are serve-only too, read by [LoadServe] in every mode
// so mock mode and tests can turn control on; [Load] leaves their defaults
// (control off, caps 1000 W and 800 W). ControlEnabledVar is the variable as
// set; [Config.ControlEnabled] says whether control actually runs.
type Config struct {
	Mode          Mode
	DeviceHost    string
	DevicePort    int
	DeviceUnitID  uint8
	DeviceTimeout time.Duration
	LogLevel      slog.Level
	LogFormat     string

	PollFastInterval time.Duration
	PollSlowInterval time.Duration
	PollPace         time.Duration
	HTTPAddr         string

	MQTTBrokerURL     string
	MQTTUsername      string
	MQTTPassword      string
	MQTTClientID      string
	MQTTTopicPrefix   string
	HADiscoveryPrefix string
	HAObjectIDPrefix  string

	ControlEnabledVar    bool
	ControlMaxChargeW    int
	ControlMaxDischargeW int
}

// Load reads the configuration every command uses through getenv, applying a
// default for every unset or empty variable. It neither reads nor validates
// the serve-only variables (POLL_FAST_INTERVAL, POLL_SLOW_INTERVAL,
// POLL_PACE, HTTP_ADDR and the MQTT_*, HA_* and CONTROL_* variables), whose fields keep
// their defaults, so a command that does not use them is not refused over
// them. It reports every problem at once, joined with errors.Join, and
// returns a nil Config if there is any.
func Load(getenv func(string) string) (*Config, error) {
	cfg, errs := load(getenv)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadServe reads what [Load] reads and also the serve-only variables: the
// polling and HTTP variables, the MQTT prefixes and the CONTROL_* variables
// in every mode, the MQTT broker variables in ModeLive only. With
// CONTROL_ENABLED=true it also refuses live mode without MQTT_BROKER_URL and
// a DEVICE_TIMEOUT above 10s. It reports every problem, of either set, at
// once, joined with errors.Join, and returns a nil Config if there is any.
func LoadServe(getenv func(string) string) (*Config, error) {
	cfg, errs := load(getenv)
	errs = append(errs, cfg.loadPolling(getenv)...)
	errs = append(errs, cfg.loadMQTT(getenv)...)
	errs = append(errs, cfg.loadControl(getenv)...)
	errs = append(errs, cfg.checkControl(getenv)...)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return cfg, nil
}

// load reads the variables every command uses into a Config holding every
// default, and returns it with one error per invalid variable.
func load(getenv func(string) string) (*Config, []error) {
	cfg := &Config{
		Mode:          ModeMock,
		DevicePort:    defaultDevicePort,
		DeviceUnitID:  defaultDeviceUnitID,
		DeviceTimeout: defaultDeviceTimeout,
		LogLevel:      slog.LevelInfo,
		LogFormat:     defaultLogFormat,

		PollFastInterval: defaultPollFastInterval,
		PollSlowInterval: defaultPollSlowInterval,
		PollPace:         defaultPollPace,
		HTTPAddr:         defaultHTTPAddr,

		MQTTClientID:      defaultMQTTClientID,
		MQTTTopicPrefix:   defaultMQTTTopicPrefix,
		HADiscoveryPrefix: defaultHADiscoveryPrefix,
		HAObjectIDPrefix:  defaultHAObjectIDPrefix,

		ControlMaxChargeW:    defaultControlMaxChargeW,
		ControlMaxDischargeW: defaultControlMaxDischargeW,
	}
	var errs []error

	if v := getenv("MODE"); v != "" {
		switch m := Mode(v); m {
		case ModeMock, ModeLive:
			cfg.Mode = m
		default:
			errs = append(errs, fmt.Errorf("MODE %q: want mock or live", v))
		}
	}
	if cfg.Mode == ModeLive {
		errs = append(errs, cfg.loadDevice(getenv)...)
	}
	if v := getenv("LOG_LEVEL"); v != "" {
		if lvl, ok := parseLevel(v); ok {
			cfg.LogLevel = lvl
		} else {
			errs = append(errs, fmt.Errorf("LOG_LEVEL %q: want debug, info, warn or error", v))
		}
	}
	if v := getenv("LOG_FORMAT"); v != "" {
		if v == "text" || v == "json" {
			cfg.LogFormat = v
		} else {
			errs = append(errs, fmt.Errorf("LOG_FORMAT %q: want text or json", v))
		}
	}
	return cfg, errs
}

// loadDevice reads the DEVICE_* variables into c and returns one error per
// invalid variable. Errors about DEVICE_HOST never include its value.
func (c *Config) loadDevice(getenv func(string) string) []error {
	var errs []error

	switch host := getenv("DEVICE_HOST"); {
	case host == "":
		errs = append(errs, errors.New("DEVICE_HOST: required when MODE=live"))
	case strings.Contains(host, ":") && !isIP(host):
		errs = append(errs, errors.New("DEVICE_HOST: want a bare IP address or hostname; set the port in DEVICE_PORT"))
	default:
		c.DeviceHost = host
	}
	if v := getenv("DEVICE_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			c.DevicePort = p
		} else {
			errs = append(errs, fmt.Errorf("DEVICE_PORT %q: want an integer from 1 to 65535", v))
		}
	}
	if v := getenv("DEVICE_UNIT_ID"); v != "" {
		if id, err := strconv.ParseUint(v, 10, 8); err == nil {
			c.DeviceUnitID = uint8(id)
		} else {
			errs = append(errs, fmt.Errorf("DEVICE_UNIT_ID %q: want an integer from 0 to 255", v))
		}
	}
	if v := getenv("DEVICE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.DeviceTimeout = d
		} else {
			errs = append(errs, fmt.Errorf("DEVICE_TIMEOUT %q: want a positive Go duration such as 5s or 500ms", v))
		}
	}
	return errs
}

// loadPolling reads the POLL_* variables and HTTP_ADDR into c and returns one
// error per invalid variable. POLL_SLOW_INTERVAL is bounded below by the
// effective fast interval: the parsed POLL_FAST_INTERVAL, or its default when
// that is unset or invalid.
func (c *Config) loadPolling(getenv func(string) string) []error {
	var errs []error

	if v := getenv("POLL_FAST_INTERVAL"); v != "" {
		if d, ok := parseDurationIn(v, minPollFastInterval, maxPollFastInterval); ok {
			c.PollFastInterval = d
		} else {
			errs = append(errs, fmt.Errorf("POLL_FAST_INTERVAL %q: want a Go duration from 2s to 1m0s", v))
		}
	}
	if v := getenv("POLL_SLOW_INTERVAL"); v != "" {
		if d, ok := parseDurationIn(v, c.PollFastInterval, maxPollSlowInterval); ok {
			c.PollSlowInterval = d
		} else {
			errs = append(errs, fmt.Errorf("POLL_SLOW_INTERVAL %q: want a Go duration from POLL_FAST_INTERVAL to 1h0m0s", v))
		}
	}
	if v := getenv("POLL_PACE"); v != "" {
		if d, ok := parseDurationIn(v, 0, maxPollPace); ok {
			c.PollPace = d
		} else {
			errs = append(errs, fmt.Errorf("POLL_PACE %q: want a Go duration from 0s to 1s", v))
		}
	}
	if v := getenv("HTTP_ADDR"); v != "" {
		if isListenAddr(v) {
			c.HTTPAddr = v
		} else {
			errs = append(errs, fmt.Errorf("HTTP_ADDR %q: want host:port, such as :8080 or 127.0.0.1:8080", v))
		}
	}
	return errs
}

// loadMQTT reads the MQTT and Home Assistant variables into c and returns one
// error per invalid variable. The three prefixes are read in every mode; the
// broker URL, user name, password and client ID only in ModeLive. Errors
// about MQTT_BROKER_URL never include its value, and MQTT_PASSWORD is never
// validated or quoted.
func (c *Config) loadMQTT(getenv func(string) string) []error {
	var errs []error

	if c.Mode == ModeLive {
		if v := getenv("MQTT_BROKER_URL"); v != "" {
			if err := checkBrokerURL(v); err != nil {
				errs = append(errs, err)
			} else {
				c.MQTTBrokerURL = v
			}
		}
		c.MQTTUsername = getenv("MQTT_USERNAME")
		c.MQTTPassword = getenv("MQTT_PASSWORD")
		if v := getenv("MQTT_CLIENT_ID"); v != "" {
			if validClientID(v) {
				c.MQTTClientID = v
			} else {
				errs = append(errs, fmt.Errorf("MQTT_CLIENT_ID %q: want 1 to 23 characters of 0-9, A-Z, a-z, _ and -", v))
			}
		}
	}
	if v := getenv("MQTT_TOPIC_PREFIX"); v != "" {
		if validTopicPrefix(v) {
			c.MQTTTopicPrefix = v
		} else {
			errs = append(errs, fmt.Errorf("MQTT_TOPIC_PREFIX %q: want a topic without +, #, NUL or a leading or trailing /", v))
		}
	}
	if v := getenv("HA_DISCOVERY_PREFIX"); v != "" {
		if validTopicPrefix(v) {
			c.HADiscoveryPrefix = v
		} else {
			errs = append(errs, fmt.Errorf("HA_DISCOVERY_PREFIX %q: want a topic without +, #, NUL or a leading or trailing /", v))
		}
	}
	if v := getenv("HA_OBJECT_ID_PREFIX"); v != "" {
		if validObjectIDPrefix(v) {
			c.HAObjectIDPrefix = v
		} else {
			errs = append(errs, fmt.Errorf("HA_OBJECT_ID_PREFIX %q: want lower-case letters, digits and underscores only", v))
		}
	}
	return errs
}

// loadControl reads the CONTROL_* variables into c and returns one error per
// invalid variable: CONTROL_ENABLED is empty, false or true, and each power
// cap is whole watts from 50 to 2500 in steps of 50.
func (c *Config) loadControl(getenv func(string) string) []error {
	var errs []error

	switch v := getenv("CONTROL_ENABLED"); v {
	case "", "false":
	case "true":
		c.ControlEnabledVar = true
	default:
		errs = append(errs, fmt.Errorf("CONTROL_ENABLED %q: want true or false", v))
	}
	for _, v := range []struct {
		key string
		dst *int
	}{
		{"CONTROL_MAX_CHARGE_POWER", &c.ControlMaxChargeW},
		{"CONTROL_MAX_DISCHARGE_POWER", &c.ControlMaxDischargeW},
	} {
		raw := getenv(v.key)
		if raw == "" {
			continue
		}
		if w, ok := parsePowerCap(raw); ok {
			*v.dst = w
		} else {
			errs = append(errs, fmt.Errorf("%s %q: want whole watts from 50 to 2500 in steps of 50", v.key, raw))
		}
	}
	return errs
}

// checkControl returns the cross-checks of CONTROL_ENABLED=true against the
// rest of c: live mode needs MQTT_BROKER_URL set, since a plan arrives only
// over MQTT, and DEVICE_TIMEOUT must be at most 10s, since it bounds both the
// shutdown release and the heartbeat margin. It reads the variable from
// getenv rather than c, so a URL that is set but invalid is reported once, by
// loadMQTT, not again here as missing.
func (c *Config) checkControl(getenv func(string) string) []error {
	if !c.ControlEnabledVar {
		return nil
	}
	var errs []error
	if c.Mode == ModeLive && getenv("MQTT_BROKER_URL") == "" {
		errs = append(errs, errors.New("CONTROL_ENABLED: needs MQTT_BROKER_URL in live mode"))
	}
	if c.DeviceTimeout > maxControlDeviceTimeout {
		errs = append(errs, errors.New("DEVICE_TIMEOUT: at most 10s when CONTROL_ENABLED=true"))
	}
	return errs
}

// parsePowerCap parses s as a power cap: a decimal integer of watts from 50
// to 2500 that is a multiple of 50.
func parsePowerCap(s string) (int, bool) {
	w, err := strconv.Atoi(s)
	if err != nil || w < minControlPowerW || w > maxControlPowerW || w%controlPowerStepW != 0 {
		return 0, false
	}
	return w, true
}

// brokerSchemes are the MQTT_BROKER_URL schemes autopaho dials.
var brokerSchemes = []string{"mqtt", "tcp", "mqtts", "ssl", "tls", "ws", "wss"}

// checkBrokerURL reports whether raw is a broker URL the MQTT client can
// dial: it parses, carries no user information, has one of the schemes
// autopaho dials and names a host, checked in that order. Each error is a
// fixed message naming only the variable; it never wraps url.Parse's error,
// whose text quotes the whole input, credentials included.
func checkBrokerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("MQTT_BROKER_URL: not a valid URL")
	}
	if u.User != nil {
		return errors.New("MQTT_BROKER_URL: must not contain a user name or password; use MQTT_USERNAME and MQTT_PASSWORD")
	}
	if !slices.Contains(brokerSchemes, u.Scheme) {
		return errors.New("MQTT_BROKER_URL: scheme must be one of mqtt, tcp, mqtts, ssl, tls, ws, wss")
	}
	if u.Hostname() == "" {
		return errors.New("MQTT_BROKER_URL: missing host")
	}
	return nil
}

// validTopicPrefix reports whether s can start an MQTT topic name: non-empty,
// free of the wildcards + and #, free of NUL, and without a leading or
// trailing / that would add an empty level.
func validTopicPrefix(s string) bool {
	return s != "" && !strings.ContainsAny(s, "+#\x00") &&
		!strings.HasPrefix(s, "/") && !strings.HasSuffix(s, "/")
}

// validClientID reports whether s is 1 to 23 characters of [0-9A-Za-z_-],
// the client identifiers every MQTT 3.1.1 broker must accept.
func validClientID(s string) bool {
	if s == "" || len(s) > maxMQTTClientIDLen {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validObjectIDPrefix reports whether s matches ^[a-z0-9_]+$, the slug Home
// Assistant accepts in an entity ID.
func validObjectIDPrefix(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r == '_':
		default:
			return false
		}
	}
	return true
}

// redactBrokerURL returns raw with its host replaced by REDACTED: "" for an
// empty URL, otherwise <scheme>://REDACTED, plus :<port> when the URL has
// one. The path and query are dropped. A URL that does not parse or has a
// scheme outside brokerSchemes, possible only in a Config built by hand, is
// reduced to REDACTED, since url.Parse reads a bare host:port as a scheme.
func redactBrokerURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !slices.Contains(brokerSchemes, u.Scheme) {
		return redacted
	}
	s := u.Scheme + "://" + redacted
	if p := u.Port(); p != "" {
		s += ":" + p
	}
	return s
}

// redactSecret returns REDACTED for a set secret and "" for an unset one, so
// the log shows whether it is set without showing it.
func redactSecret(s string) string {
	if s == "" {
		return ""
	}
	return redacted
}

// parseDurationIn parses s as a Go duration and reports whether it parsed and
// lies within [lo, hi].
func parseDurationIn(s string, lo, hi time.Duration) (time.Duration, bool) {
	d, err := time.ParseDuration(s)
	if err != nil || d < lo || d > hi {
		return 0, false
	}
	return d, true
}

// isListenAddr reports whether s is a host:port listen address whose port is
// a decimal number from 0 to 65535. An empty host means all interfaces.
func isListenAddr(s string) bool {
	_, port, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err == nil
}

// isIP reports whether s is a literal IPv4 or IPv6 address, zone included.
func isIP(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}

// parseLevel maps the LOG_LEVEL names to slog levels.
func parseLevel(s string) (slog.Level, bool) {
	switch s {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	}
	return 0, false
}

// MQTTEnabled reports whether serve publishes to an MQTT broker: only in
// ModeLive with MQTT_BROKER_URL set. Mock mode never dials a broker.
func (c *Config) MQTTEnabled() bool {
	return c.Mode == ModeLive && c.MQTTBrokerURL != ""
}

// ControlEnabled reports whether serve runs device control: CONTROL_ENABLED
// is true and either the mode is mock or MQTT is enabled.
func (c *Config) ControlEnabled() bool {
	return c.ControlEnabledVar && (c.Mode == ModeMock || c.MQTTEnabled())
}

// DeviceAddr returns the device's host:port dial address, bracketing an IPv6
// host.
func (c *Config) DeviceAddr() string {
	return net.JoinHostPort(c.DeviceHost, strconv.Itoa(c.DevicePort))
}

// LogValue implements slog.LogValuer. It logs every field as a group, with
// device_host always REDACTED, mqtt_broker_url with its host replaced by
// REDACTED (scheme and port kept for an accepted scheme; a URL that does not
// parse or has another scheme is REDACTED whole) and mqtt_password REDACTED
// when set and empty when not; http_addr is the daemon's own listen address
// and is logged as is. The serve-only fields are logged even from [Load],
// where they hold their defaults. Its value receiver keeps a copied Config
// redacted as well as a *Config.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("mode", string(c.Mode)),
		slog.String("device_host", redacted),
		slog.Int("device_port", c.DevicePort),
		slog.Int("device_unit_id", int(c.DeviceUnitID)),
		slog.Duration("device_timeout", c.DeviceTimeout),
		slog.String("log_level", c.LogLevel.String()),
		slog.String("log_format", c.LogFormat),
		slog.Duration("poll_fast_interval", c.PollFastInterval),
		slog.Duration("poll_slow_interval", c.PollSlowInterval),
		slog.Duration("poll_pace", c.PollPace),
		slog.String("http_addr", c.HTTPAddr),
		slog.String("mqtt_broker_url", redactBrokerURL(c.MQTTBrokerURL)),
		slog.String("mqtt_username", c.MQTTUsername),
		slog.String("mqtt_password", redactSecret(c.MQTTPassword)),
		slog.String("mqtt_client_id", c.MQTTClientID),
		slog.String("mqtt_topic_prefix", c.MQTTTopicPrefix),
		slog.String("ha_discovery_prefix", c.HADiscoveryPrefix),
		slog.String("ha_object_id_prefix", c.HAObjectIDPrefix),
		slog.Bool("control_enabled", c.ControlEnabledVar),
		slog.Int("control_max_charge_power", c.ControlMaxChargeW),
		slog.Int("control_max_discharge_power", c.ControlMaxDischargeW),
	)
}

// String formats the same fields as LogValue as space-separated key=value
// pairs, with the device host, the broker host and the password REDACTED.
func (c Config) String() string {
	var b strings.Builder
	for i, a := range c.LogValue().Group() {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s=%s", a.Key, a.Value)
	}
	return b.String()
}

// GoString implements fmt.GoStringer so that %#v prints the redacted String
// form instead of the raw fields.
func (c Config) GoString() string {
	return c.String()
}
