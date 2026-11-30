package api_test

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestCaptureIV0E holds POST /i/v0/e/ (D3), the capture path posthog-js
// sends to by default. It answers as /e/ does: 200 {"status":"Ok"}, plain-text
// rejections (ph-ee-007: no api_key is 401 'event submitted without an
// api_key'; ph-ee-014: no event name, no distinct_id, a malformed or an empty
// body are 400), and it takes posthog-js's wire forms: JSON, the form-encoded
// base64 'data=' body and gzip-js.
func TestCaptureIV0E(t *testing.T) {
	const path = "/i/v0/e/"
	event := `{"api_key":"phc_k","event":"$pageview","distinct_id":"js-1","properties":{"$current_url":"http://x"}}`

	t.Run("json body", func(t *testing.T) {
		srv, tc := setupPostHog(t)
		resp := postRaw(t, srv.URL, path, "application/json", []byte(event))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		if got := bodyOf(t, resp); got != `{"status":"Ok"}` {
			t.Errorf("body %q", got)
		}
		r := tc.Get("/admin/events?event=" + url.QueryEscape("$pageview"))
		r.AssertStatus(200)
		if n := len(r.JSONMap()["events"].([]any)); n != 1 {
			t.Fatalf("%d events stored, want 1", n)
		}
	})

	t.Run("form-encoded base64 data", func(t *testing.T) {
		srv, tc := setupPostHog(t)
		form := "data=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(event)))
		resp := postRaw(t, srv.URL, path+"?compression=base64&ip=0&ver=1.0", "application/x-www-form-urlencoded", []byte(form))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		resp.Body.Close()
		r := tc.Get("/admin/events?event=" + url.QueryEscape("$pageview"))
		r.AssertStatus(200)
		if n := len(r.JSONMap()["events"].([]any)); n != 1 {
			t.Fatalf("%d events stored, want 1", n)
		}
	})

	t.Run("gzip-js body", func(t *testing.T) {
		srv, tc := setupPostHog(t)
		resp := postRaw(t, srv.URL, path+"?compression=gzip-js", "text/plain", gzipBytes(t, []byte(event)))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		resp.Body.Close()
		r := tc.Get("/admin/events?event=" + url.QueryEscape("$pageview"))
		r.AssertStatus(200)
		if n := len(r.JSONMap()["events"].([]any)); n != 1 {
			t.Fatalf("%d events stored, want 1", n)
		}
	})

	rejections := []struct {
		name, body string
		status     int
		want       string
	}{
		{"no api_key", `{"event":"pv","distinct_id":"u"}`, 401, "event submitted without an api_key"},
		{"no event name", `{"api_key":"phc_k","distinct_id":"u"}`, 400, "failed to hydrate events from request: non-engage request missing event name attribute"},
		{"no distinct_id", `{"api_key":"phc_k","event":"pv"}`, 400, "event submitted without a distinct_id"},
		{"malformed body", `{`, 400, "failed to parse request: "},
		{"empty body", ``, 400, "request missing data payload"},
	}
	for _, rc := range rejections {
		rc := rc
		t.Run("rejects "+rc.name, func(t *testing.T) {
			srv, tc := setupPostHog(t)
			resp := postRaw(t, srv.URL, path, "application/json", []byte(rc.body))
			if resp.StatusCode != rc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, rc.status)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
				t.Errorf("content-type %q, want text/plain", ct)
			}
			if got := bodyOf(t, resp); !strings.HasPrefix(got, rc.want) {
				t.Errorf("body %q, want prefix %q", got, rc.want)
			}
			assertNoEvents(t, tc)
		})
	}

	t.Run("an unknown token is accepted", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		resp := postRaw(t, srv.URL, path, "application/json",
			[]byte(`{"api_key":"phc_`+strings.Repeat("x", 40)+`","event":"pv","distinct_id":"u"}`))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200: capture has no token check (ph-ee-007)", resp.StatusCode)
		}
		resp.Body.Close()
	})
}

// TestCaptureEventArray holds a JSON array of events on /i/v0/e/ and /e/, the
// body posthog-js's request queue flushes (INFERENCE from posthog-js source,
// not observed on the vendor), plain, base64-wrapped and gzip-js. Every event
// is stored; one rejected event rejects the request and stores nothing.
func TestCaptureEventArray(t *testing.T) {
	arr := `[{"event":"$pageview","distinct_id":"js-1","properties":{"$token":"phc_k"}},` +
		`{"event":"$pageleave","properties":{"$token":"phc_k","distinct_id":"js-1"}}]`
	forms := []struct {
		name, query, contentType string
		body                     []byte
	}{
		{"json", "", "application/json", []byte(arr)},
		{"base64 form", "?compression=base64", "application/x-www-form-urlencoded",
			[]byte("data=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(arr))))},
		{"gzip-js", "?compression=gzip-js", "text/plain", gzipBytes(t, []byte(arr))},
	}
	rejections := []struct {
		name, body string
		status     int
		want       string
	}{
		{"no api_key", `[{"event":"pv","distinct_id":"u"}]`, 401, "event submitted without an api_key"},
		{"empty array", `[]`, 401, "event submitted without an api_key"},
		{"one event missing distinct_id", `[{"api_key":"phc_k","event":"pv","distinct_id":"u"},{"event":"pv"}]`, 400, "event submitted without a distinct_id"},
		{"malformed array", `[{"api_key":"phc_k"`, 400, "failed to parse request: "},
	}
	for _, route := range []string{"/i/v0/e/", "/e/"} {
		for _, f := range forms {
			f := f
			t.Run(route+" "+f.name, func(t *testing.T) {
				srv, tc := setupPostHog(t)
				resp := postRaw(t, srv.URL, route+f.query, f.contentType, f.body)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status %d, want 200: %s", resp.StatusCode, bodyOf(t, resp))
				}
				resp.Body.Close()
				r := tc.Get("/admin/events?distinct_id=js-1")
				r.AssertStatus(200)
				events := r.JSONMap()["events"].([]any)
				if len(events) != 2 {
					t.Fatalf("%d events stored, want 2", len(events))
				}
				for _, e := range events {
					if tok := e.(map[string]any)["token"]; tok != "phc_k" {
						t.Errorf("event token %v, want phc_k", tok)
					}
				}
			})
		}
		for _, rc := range rejections {
			rc := rc
			t.Run(route+" rejects "+rc.name, func(t *testing.T) {
				srv, tc := setupPostHog(t)
				resp := postRaw(t, srv.URL, route, "application/json", []byte(rc.body))
				if resp.StatusCode != rc.status {
					t.Fatalf("status %d, want %d", resp.StatusCode, rc.status)
				}
				if got := bodyOf(t, resp); !strings.HasPrefix(got, rc.want) {
					t.Errorf("body %q, want prefix %q", got, rc.want)
				}
				assertNoEvents(t, tc)
			})
		}
	}
}

// TestCapturePostHogJSEnvelope holds the two bodies posthog-js 1.455.4 sends
// to /i/v0/e/ and /e/ (INFERENCE from that SDK's behaviour, not observed on the
// vendor): an uncompressed {"api_key":..,"batch":[..]} envelope whose api_key
// is the token for every event, and gzip bytes sent as text/plain with no
// ?compression= parameter and no Content-Encoding header.
func TestCapturePostHogJSEnvelope(t *testing.T) {
	env := `{"api_key":"phc_env","batch":[{"event":"$pageview","distinct_id":"js-1"},` +
		`{"event":"$pageleave","properties":{"distinct_id":"js-1"}}]}`
	arr := `[{"event":"$pageview","distinct_id":"js-1","properties":{"$token":"phc_env"}},` +
		`{"event":"$pageleave","properties":{"$token":"phc_env","distinct_id":"js-1"}}]`
	forms := []struct {
		name string
		body []byte
	}{
		{"envelope", []byte(env)},
		{"unmarked gzip envelope", gzipBytes(t, []byte(env))},
		{"unmarked gzip array", gzipBytes(t, []byte(arr))},
	}
	for _, route := range []string{"/i/v0/e/", "/e/"} {
		for _, f := range forms {
			f := f
			t.Run(route+" "+f.name, func(t *testing.T) {
				srv, tc := setupPostHog(t)
				resp := postRaw(t, srv.URL, route, "text/plain", f.body)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status %d, want 200: %s", resp.StatusCode, bodyOf(t, resp))
				}
				resp.Body.Close()
				r := tc.Get("/admin/events?distinct_id=js-1")
				r.AssertStatus(200)
				events := r.JSONMap()["events"].([]any)
				if len(events) != 2 {
					t.Fatalf("%d events stored, want 2", len(events))
				}
				for _, e := range events {
					if tok := e.(map[string]any)["token"]; tok != "phc_env" {
						t.Errorf("event token %v, want phc_env", tok)
					}
				}
			})
		}
		t.Run(route+" rejects envelope without api_key", func(t *testing.T) {
			srv, tc := setupPostHog(t)
			resp := postRaw(t, srv.URL, route, "text/plain",
				[]byte(`{"batch":[{"event":"pv","distinct_id":"u"}]}`))
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", resp.StatusCode)
			}
			resp.Body.Close()
			assertNoEvents(t, tc)
		})
	}
}
