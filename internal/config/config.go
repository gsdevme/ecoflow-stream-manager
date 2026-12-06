// Package config loads and validates the daemon's configuration from
// environment variables, the set documented in .env.dist. Load takes a lookup
// function rather than reading the process environment, so callers decide
// where values come from and tests never touch .env.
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
)

// Config is the validated configuration. DEVICE_* values are read only in
// ModeLive; in ModeMock the device fields hold their defaults and DeviceHost
// is empty.
type Config struct {
	Mode          Mode
	DeviceHost    string
	DevicePort    int
	DeviceUnitID  uint8
	DeviceTimeout time.Duration
	LogLevel      slog.Level
	LogFormat     string
}

// Load reads the configuration through getenv, applying a default for every
// unset or empty variable. It reports every problem at once, joined with
// errors.Join, and returns a nil Config if there is any.
func Load(getenv func(string) string) (*Config, error) {
	cfg := &Config{
		Mode:          ModeMock,
		DevicePort:    defaultDevicePort,
		DeviceUnitID:  defaultDeviceUnitID,
		DeviceTimeout: defaultDeviceTimeout,
		LogLevel:      slog.LevelInfo,
		LogFormat:     defaultLogFormat,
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

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return cfg, nil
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
// device_host always REDACTED. Its value receiver keeps a copied Config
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
