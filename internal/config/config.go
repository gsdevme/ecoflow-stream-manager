// Package config loads and validates the daemon's configuration from
// environment variables, the set documented in .env.dist. Load and LoadServe
// take a lookup function rather than reading the process environment, so
// callers decide where values come from and tests never touch .env.
//
// The device host never leaves the environment: a Config logs and formats it
// as REDACTED, and no validation error quotes it.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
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
}

// Load reads the configuration every command uses through getenv, applying a
// default for every unset or empty variable. It neither reads nor validates
// the serve-only variables (POLL_FAST_INTERVAL, POLL_SLOW_INTERVAL,
// POLL_PACE, HTTP_ADDR), whose fields keep their defaults, so a command that
// does not use them is not refused over them. It reports every problem at
// once, joined with errors.Join, and returns a nil Config if there is any.
func Load(getenv func(string) string) (*Config, error) {
	cfg, errs := load(getenv)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadServe reads what [Load] reads and also the serve-only variables, with
// the same defaults and rules in every mode. It reports every problem, of
// either set, at once, joined with errors.Join, and returns a nil Config if
// there is any.
func LoadServe(getenv func(string) string) (*Config, error) {
	cfg, errs := load(getenv)
	errs = append(errs, cfg.loadPolling(getenv)...)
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

// DeviceAddr returns the device's host:port dial address, bracketing an IPv6
// host.
func (c *Config) DeviceAddr() string {
	return net.JoinHostPort(c.DeviceHost, strconv.Itoa(c.DevicePort))
}

// LogValue implements slog.LogValuer. It logs every field as a group, with
// device_host always REDACTED; http_addr is the daemon's own listen address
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
	)
}

// String formats the same fields as LogValue as space-separated key=value
// pairs, with the device host REDACTED.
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
