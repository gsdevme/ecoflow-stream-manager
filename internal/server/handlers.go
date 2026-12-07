package server

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// handleHealthz answers 200 "ok" for as long as the process serves.
func handleHealthz() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
}

// handleReadyz answers 200 "ready" when the snapshot is ready at now, and
// 503 "not ready: <reason>" otherwise. The rule and the text are
// [telemetry.Snapshot.Readiness]; this handler only reports them.
func handleReadyz(src SnapshotSource, now func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		ok, text := src.Snapshot().Readiness(now())
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_, _ = io.WriteString(w, text+"\n")
	})
}

// handleStatus renders the status page from one snapshot. The page is
// rendered in full before anything is written, so a template failure is
// logged and answered with a bare 500 rather than a partial page.
func handleStatus(log *slog.Logger, src SnapshotSource, opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		v := buildStatusView(src.Snapshot(), opts, opts.Now())
		var b bytes.Buffer
		if err := statusTmpl.Execute(&b, v); err != nil {
			log.Error("status page render failed", "err", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = b.WriteTo(w)
	})
}
