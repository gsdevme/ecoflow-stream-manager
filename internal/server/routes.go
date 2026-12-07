package server

import (
	"log/slog"
	"net/http"
)

// addRoutes is the server's only route table. GET routes also answer HEAD;
// any other method gets 405 and any other path 404.
func addRoutes(mux *http.ServeMux, log *slog.Logger, src SnapshotSource, opts Options) {
	mux.Handle("GET /{$}", handleStatus(log, src, opts))
	mux.Handle("GET /healthz", handleHealthz())
	mux.Handle("GET /readyz", handleReadyz(src, opts.Now))
}
