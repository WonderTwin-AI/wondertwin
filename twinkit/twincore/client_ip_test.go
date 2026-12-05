package twincore

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The server resolves the client address from X-Forwarded-For only when the
// request comes from loopback, where LocalStack's gateway proxies from. A
// remote peer's own forwarding headers are ignored.
func TestServerClientIP(t *testing.T) {
	twin := New(&Config{Name: "test"})
	twin.Router.Get("/ip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(clientIP(r)))
	})

	tests := []struct {
		name    string
		peer    string
		headers map[string]string
		want    string
	}{
		{
			name:    "forwarded by a loopback proxy",
			peer:    "127.0.0.1:5555",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.7"},
			want:    "203.0.113.7",
		},
		{
			name:    "forwarded by an IPv6 loopback proxy",
			peer:    "[::1]:5555",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.7"},
			want:    "203.0.113.7",
		},
		{
			name: "direct loopback caller",
			peer: "127.0.0.1:5555",
			want: "127.0.0.1",
		},
		{
			name:    "remote peer claiming another address",
			peer:    "198.51.100.9:4444",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.7"},
			want:    "198.51.100.9",
		},
		{
			name:    "headers RealIP used to trust",
			peer:    "198.51.100.9:4444",
			headers: map[string]string{"X-Real-IP": "203.0.113.7", "True-Client-IP": "203.0.113.8"},
			want:    "198.51.100.9",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ip", nil)
			req.RemoteAddr = tc.peer
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			twin.ServeHTTP(w, req)
			if got := w.Body.String(); got != tc.want {
				t.Errorf("client IP = %q, want %q", got, tc.want)
			}
		})
	}
}

// Requests from one address share an IP-scoped bucket whatever their source
// port, so each new connection does not start a fresh window.
func TestRateLimiterIPScopeIgnoresPort(t *testing.T) {
	rl := NewRateLimiter()
	rl.Configure(RateLimitConfig{Limit: 1, Window: 60e9, Scope: "ip"})

	a := httptest.NewRequest(http.MethodGet, "/", nil)
	a.RemoteAddr = "127.0.0.1:1111"
	b := httptest.NewRequest(http.MethodGet, "/", nil)
	b.RemoteAddr = "127.0.0.1:2222"

	if ka, kb := rl.scopeKey(a), rl.scopeKey(b); ka != kb || ka != "ip:127.0.0.1" {
		t.Errorf("scope keys = %q, %q, want both %q", ka, kb, "ip:127.0.0.1")
	}
}
