// Package server is the read-only HTTP surface of the daemon: a status page
// at /, a liveness probe at /healthz and a readiness probe at /readyz.
//
// It follows one route table ([addRoutes]) wrapped in one middleware that
// sets the security headers on every response, 404 and 405 included. There
// are no request bodies and no JSON. Every request takes one snapshot from
// its [SnapshotSource], so a page or a probe always renders one consistent
// moment. Sensitive values are masked upstream, when the snapshot is built,
// so nothing here can leak them; device text reaches the page only as
// escaped text nodes. The package renders [telemetry.Snapshot] and never
// imports the poller or the Modbus client.
//
// The page also shows the MQTT bridge's status, supplied by a function in
// [Options] as a plain [MQTTStatus], so the package imports neither the
// publisher nor the broker client. /readyz ignores MQTT.
package server

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// SnapshotSource supplies the current snapshot; *poller.Poller satisfies
// it. Snapshot must never return nil.
type SnapshotSource interface {
	Snapshot() *telemetry.Snapshot
}

// Options configures the server.
type Options struct {
	// Mode is shown on the status page, such as "mock" or "live".
	Mode string
	// Version is the build's version, shown on the status page; empty shows
	// a dash.
	Version string
	// Started is the process start time, from which uptime is shown.
	Started time.Time
	// Now is the clock; nil means [time.Now].
	Now func() time.Time
	// MQTT supplies the MQTT section of the status page, called once per
	// render; nil shows MQTT as off.
	MQTT func() MQTTStatus
}

// MQTTStatus is the MQTT bridge's status as the status page shows it: a
// plain value the caller adapts from its publisher, so this package imports
// neither the publisher nor the broker client. State is one of the bridge's
// states, such as "connected"; empty strings and zero times mean none yet.
type MQTTStatus struct {
	State, DeviceID, LastError string
	LastPublish, LastErrorAt   time.Time
	Failures                   int
}

// NewServer returns the handler for every route, logging render failures to
// log and reading telemetry from src.
func NewServer(log *slog.Logger, src SnapshotSource, opts Options) http.Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	mux := http.NewServeMux()
	addRoutes(mux, log, src, opts)
	return securityHeaders(mux)
}
