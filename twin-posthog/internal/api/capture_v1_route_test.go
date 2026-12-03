package api_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	routeUUID1 = "0190a7c5-aaaa-7bbb-8ccc-0123456789ab"
	routeUUID2 = "0190a7c5-aaaa-7bbb-8ccc-0123456789ac"
	routeTime  = "2026-11-17T10:00:00Z"
)

func v1Event(uuid, event string) string {
	return `{"event":"` + event + `","uuid":"` + uuid + `","distinct_id":"u1","timestamp":"` + routeTime + `","options":{},"properties":{"plan":"pro"}}`
}

// postV1 sends a capture v1 request with a complete header set; mut edits the
// headers before it is sent.
func postV1(t *testing.T, base, body string, mut func(http.Header)) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/i/v1/analytics/events", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer phc_any")
	req.Header.Set("PostHog-Sdk-Info", "posthog-go/1.44.1")
	req.Header.Set("PostHog-Attempt", "1")
	req.Header.Set("PostHog-Request-Id", routeUUID1)
	req.Header.Set("PostHog-Request-Timestamp", routeTime)
	req.Header.Set("Content-Type", "application/json")
	if mut != nil {
		mut(req.Header)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	return resp
}

func storedEventCount(t *testing.T, base string) int {
	t.Helper()
	resp, err := http.Get(base + "/admin/events")
	if err != nil {
		t.Fatalf("get events: %v", err)
	}
	var out struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal([]byte(bodyOf(t, resp)), &out); err != nil {
		t.Fatalf("decode events: %v", err)
	}
	return len(out.Events)
}

// TestCaptureV1 holds the capture v1 route (D5) against the vendor's answers
// observed on 2026-11-16 (ph-br-001, ph-br-002, ph-br-003):
// 200 with one {result: ok} per event keyed by uuid, the events stored and
// readable through /admin, a rejected request storing nothing, and an
// all-zeros uuid accepted.
func TestCaptureV1(t *testing.T) {
	t.Run("valid batch answers one ok per uuid and stores the events", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		body := `{"created_at":"` + routeTime + `","batch":[` + v1Event(routeUUID1, "pv") + `,` + v1Event(routeUUID2, "click") + `]}`
		resp := postV1(t, srv.URL, body, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200: %s", resp.StatusCode, bodyOf(t, resp))
		}
		var got struct {
			Results map[string]map[string]string `json:"results"`
		}
		if err := json.Unmarshal([]byte(bodyOf(t, resp)), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got.Results) != 2 || got.Results[routeUUID1]["result"] != "ok" || got.Results[routeUUID2]["result"] != "ok" {
			t.Errorf("results = %v, want ok for both uuids", got.Results)
		}
		if n := storedEventCount(t, srv.URL); n != 2 {
			t.Errorf("%d events stored, want 2", n)
		}
	})

	t.Run("stored event keeps its uuid, token and properties", func(t *testing.T) {
		srv, tc := setupPostHog(t)
		resp := postV1(t, srv.URL, `{"created_at":"`+routeTime+`","batch":[`+v1Event(routeUUID1, "pv")+`]}`, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		r := tc.Get("/admin/events")
		r.AssertStatus(200)
		evts := r.JSONMap()["events"].([]any)
		if len(evts) != 1 {
			t.Fatalf("%d events, want 1", len(evts))
		}
		e := evts[0].(map[string]any)
		if e["uuid"] != routeUUID1 || e["event"] != "pv" || e["distinct_id"] != "u1" || e["token"] != "phc_any" {
			t.Errorf("event = %v", e)
		}
		if props, _ := e["properties"].(map[string]any); props["plan"] != "pro" {
			t.Errorf("properties = %v", e["properties"])
		}
	})

	t.Run("an event without options and without properties is stored (ph-br-015)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		ev := `{"event":"pv","uuid":"` + routeUUID1 + `","distinct_id":"u1","timestamp":"` + routeTime + `"}`
		resp := postV1(t, srv.URL, `{"created_at":"`+routeTime+`","batch":[`+ev+`]}`, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(bodyOf(t, resp), routeUUID1) {
			t.Fatalf("status %d, want 200 with the uuid", resp.StatusCode)
		}
		if n := storedEventCount(t, srv.URL); n != 1 {
			t.Errorf("%d events stored, want 1", n)
		}
	})

	t.Run("an all-zeros uuid is accepted ok (ph-br-003)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		zero := "00000000-0000-0000-0000-000000000000"
		resp := postV1(t, srv.URL, `{"created_at":"`+routeTime+`","batch":[`+v1Event(zero, "pv")+`]}`, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(bodyOf(t, resp), zero) {
			t.Errorf("all-zeros uuid not accepted, status %d", resp.StatusCode)
		}
	})

	t.Run("a gzip body is read", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write([]byte(`{"created_at":"` + routeTime + `","batch":[` + v1Event(routeUUID1, "pv") + `]}`))
		_ = gz.Close()
		resp := postV1(t, srv.URL, buf.String(), func(h http.Header) { h.Set("Content-Encoding", "gzip") })
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %s", resp.StatusCode, bodyOf(t, resp))
		}
		if n := storedEventCount(t, srv.URL); n != 1 {
			t.Errorf("%d events stored, want 1", n)
		}
	})

	t.Run("the route answers the vendor's JSON errors and stores nothing", func(t *testing.T) {
		cases := []struct {
			name   string
			body   string
			mut    func(http.Header)
			status int
			code   string
		}{
			{"no authorization", `{}`, func(h http.Header) { h.Del("Authorization") }, 401, "missing_authorization"},
			{"missing headers", `{}`, func(h http.Header) { h.Del("PostHog-Attempt") }, 400, "missing_required_headers"},
			{"text/plain", `{}`, func(h http.Header) { h.Set("Content-Type", "text/plain") }, 415, "unsupported_content_type"},
			{"empty batch", `{"created_at":"` + routeTime + `","batch":[]}`, nil, 400, "empty_batch"},
			{"one event without a name rejects the request", `{"created_at":"` + routeTime + `","batch":[` + v1Event(routeUUID1, "pv") +
				`,{"uuid":"` + routeUUID2 + `","distinct_id":"u1","timestamp":"` + routeTime + `","options":{},"properties":{}}]}`, nil, 400, "request_parsing_error"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv, _ := setupPostHog(t)
				resp := postV1(t, srv.URL, tc.body, tc.mut)
				if resp.StatusCode != tc.status {
					t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
				}
				var got map[string]string
				if err := json.Unmarshal([]byte(bodyOf(t, resp)), &got); err != nil {
					t.Fatalf("error body is not JSON: %v", err)
				}
				if got["error"] != tc.code || got["error_uri"] != "https://posthog.com/docs/api" || got["error_description"] == "" {
					t.Errorf("error body = %v, want code %s", got, tc.code)
				}
				if n := storedEventCount(t, srv.URL); n != 0 {
					t.Errorf("%d events stored from a rejected request, want 0", n)
				}
			})
		}
	})

	t.Run("the trailing-slash path serves the same route", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		resp := postRaw(t, srv.URL, "/i/v1/analytics/events/", "application/json", []byte(`{}`))
		if resp.StatusCode == http.StatusNotFound {
			t.Errorf("trailing-slash path is 404")
		}
	})
}
