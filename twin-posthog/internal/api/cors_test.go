package api_test

import (
	"net/http"
	"testing"
)

// TestCORS holds the preflight answer against PostHog's (ph-br-019, observed
// 2026-12-02): 200 with an empty body, the request Origin echoed with
// credentials true, and the requested headers echoed verbatim, so a header no
// list names is still allowed.
func TestCORS(t *testing.T) {
	srv, _ := setupPostHog(t)

	preflight := func(t *testing.T, path, origin, reqHeaders string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodOptions, srv.URL+path, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", reqHeaders)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	for _, path := range []string{"/e/", "/batch/", "/i/v0/e/", "/i/v1/analytics/events", "/flags/", "/decide/", "/array/phc_x/config"} {
		t.Run(path, func(t *testing.T) {
			const hdrs = "content-type,posthog-sdk-info,x-invented-header"
			resp := preflight(t, path, "http://localhost:3000", hdrs)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d, want 200", resp.StatusCode)
			}
			if resp.ContentLength > 0 {
				t.Errorf("content length %d, want an empty body", resp.ContentLength)
			}
			for k, want := range map[string]string{
				"Access-Control-Allow-Origin":      "http://localhost:3000",
				"Access-Control-Allow-Credentials": "true",
				"Access-Control-Allow-Headers":     hdrs,
			} {
				if got := resp.Header.Get(k); got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
		})
	}

	t.Run("without an origin the requested headers are still echoed", func(t *testing.T) {
		resp := preflight(t, "/flags/", "", "x-invented-header")
		if got := resp.Header.Get("Access-Control-Allow-Headers"); got != "x-invented-header" {
			t.Errorf("allow headers = %q, want the requested header", got)
		}
	})

	t.Run("an actual request echoes the origin with credentials", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/_health", nil)
		req.Header.Set("Origin", "http://localhost:3000")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3000" ||
			resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
			t.Errorf("headers = %v", resp.Header)
		}
	})
}
