package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientIP returns middleware that replaces r.RemoteAddr with the client IP
// from the named header, so rate limiting and request logs see the real client
// instead of a reverse proxy. An empty header name disables it.
//
// Only name a header your proxy sets and overwrites (CF-Connecting-IP behind
// Cloudflare, Fly-Client-IP on Fly.io): a client reaching the app directly can
// send any value. Missing or unparseable values leave RemoteAddr unchanged.
func ClientIP(header string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if header == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(header))); err == nil {
				r.RemoteAddr = net.JoinHostPort(addr.String(), "0")
			}
			next.ServeHTTP(w, r)
		})
	}
}
