package server

import "net/http"

// securityHeaders sets the content security policy, nosniff and no-store on
// every response before h runs, so error responses carry them too. The
// policy allows no scripts and no external resources, only inline styles.
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}
