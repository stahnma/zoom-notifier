package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/didip/tollbooth/v7"
)

func remoteAddrSeen(t *testing.T, header string, req *http.Request) string {
	t.Helper()
	var seen string
	h := ClientIP(header)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.RemoteAddr
	}))
	h.ServeHTTP(httptest.NewRecorder(), req)
	return seen
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		name        string
		header      string // configured header name
		headerValue string // value sent on the request ("" = not sent)
		want        string
	}{
		{"disabled keeps peer address", "", "203.0.113.7", "10.0.0.1:5555"},
		{"ipv4 from header", "CF-Connecting-IP", "203.0.113.7", "203.0.113.7:0"},
		{"ipv6 from header", "CF-Connecting-IP", "2001:db8::1", "[2001:db8::1]:0"},
		{"surrounding whitespace trimmed", "Fly-Client-IP", " 203.0.113.7 ", "203.0.113.7:0"},
		{"missing header keeps peer address", "CF-Connecting-IP", "", "10.0.0.1:5555"},
		{"invalid value keeps peer address", "CF-Connecting-IP", "not-an-ip", "10.0.0.1:5555"},
		{"list value rejected", "CF-Connecting-IP", "203.0.113.7, 198.51.100.1", "10.0.0.1:5555"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/webhook/zoom", nil)
			req.RemoteAddr = "10.0.0.1:5555"
			if tt.headerValue != "" {
				req.Header.Set("CF-Connecting-IP", tt.headerValue)
				req.Header.Set("Fly-Client-IP", tt.headerValue)
			}
			if got := remoteAddrSeen(t, tt.header, req); got != tt.want {
				t.Errorf("RemoteAddr = %q, want %q", got, tt.want)
			}
		})
	}
}

// Behind a proxy every request shares the proxy's peer address; with a client
// IP header configured, distinct clients get distinct rate-limit buckets.
func TestClientIP_SeparatesRateLimitBuckets(t *testing.T) {
	lmt := tollbooth.NewLimiter(1, nil)
	handler := ClientIP("CF-Connecting-IP")(RateLimit(lmt, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	for _, ip := range []string{"203.0.113.7", "198.51.100.1"} {
		req := httptest.NewRequest(http.MethodPost, "/webhook/zoom", nil)
		req.RemoteAddr = "172.16.0.1:443" // the proxy
		req.Header.Set("CF-Connecting-IP", ip)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("client %s: expected 200, got %d", ip, w.Code)
		}
	}
}
