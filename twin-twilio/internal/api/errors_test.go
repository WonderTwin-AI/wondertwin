package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// do sends a request with an optional Authorization header and returns the
// response with its body read.
func do(t *testing.T, method, url, auth string) (*http.Response, map[string]any, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	return resp, body, string(raw)
}

func assertEnvelope(t *testing.T, body map[string]any, status, code int) {
	t.Helper()
	if int(body["status"].(float64)) != status || int(body["code"].(float64)) != code {
		t.Fatalf("want status %d code %d, got %v", status, code, body)
	}
	if _, ok := body["message"].(string); !ok {
		t.Fatalf("message missing: %v", body)
	}
	if body["more_info"] != "https://www.twilio.com/docs/errors/"+itoa(code) {
		t.Fatalf("more_info %v for code %d", body["more_info"], code)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func assertStandardHeaders(t *testing.T, resp *http.Response) {
	t.Helper()
	for _, h := range []string{"Twilio-Request-Id", "Twilio-Request-Duration", "Twilio-Concurrent-Requests"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("header %s missing", h)
		}
	}
	if id := resp.Header.Get("Twilio-Request-Id"); len(id) != 34 || !strings.HasPrefix(id, "RQ") {
		t.Errorf("Twilio-Request-Id %q is not RQ plus 32 characters", id)
	}
}

func TestTwilioError(t *testing.T) {
	srv, _ := setupTwilio(t)

	t.Run("no credential", func(t *testing.T) {
		resp, body, _ := do(t, "GET", srv.URL+msgPath("/Messages.json"), "")
		if resp.StatusCode != 401 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		assertEnvelope(t, body, 401, 20003)
		if body["message"] != "Authentication Error - No credentials provided" {
			t.Errorf("message %v", body["message"])
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != `Basic realm="Twilio API"` {
			t.Errorf("WWW-Authenticate %q", got)
		}
		if got := resp.Header.Get("X-Twilio-Error-Code"); got != "20003" {
			t.Errorf("X-Twilio-Error-Code %q", got)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type %q", ct)
		}
		assertStandardHeaders(t, resp)
	})

	t.Run("unsupported scheme", func(t *testing.T) {
		resp, body, _ := do(t, "GET", srv.URL+msgPath("/Messages.json"), "Bearer notatoken")
		assertEnvelope(t, body, 401, 20003)
		if body["message"] != "Authenticate" || resp.StatusCode != 401 {
			t.Errorf("got %d %v", resp.StatusCode, body["message"])
		}
	})

	t.Run("handler error", func(t *testing.T) {
		resp, body, _ := do(t, "GET", srv.URL+"/v2/Services/VAmissing", basicAuthHeader)
		if resp.StatusCode != 404 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		assertEnvelope(t, body, 404, 20404)
		if got := resp.Header.Get("X-Twilio-Error-Code"); got != "20404" {
			t.Errorf("X-Twilio-Error-Code %q", got)
		}
		assertStandardHeaders(t, resp)
	})

	t.Run("messages error keeps its code and gains the envelope", func(t *testing.T) {
		resp, body, _ := do(t, "GET", srv.URL+msgPath("/Messages/SMmissing.json"), basicAuthHeader)
		if resp.StatusCode != 404 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		assertEnvelope(t, body, 404, 20404)
		assertStandardHeaders(t, resp)
	})

	t.Run("success carries the headers", func(t *testing.T) {
		resp, _, _ := do(t, "GET", srv.URL+"/v2/Services", basicAuthHeader)
		if resp.StatusCode != 200 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		assertStandardHeaders(t, resp)
		if resp.Header.Get("X-Twilio-Error-Code") != "" {
			t.Error("X-Twilio-Error-Code set on a success")
		}
	})

	t.Run("request ids differ", func(t *testing.T) {
		a, _, _ := do(t, "GET", srv.URL+"/v2/Services", basicAuthHeader)
		b, _, _ := do(t, "GET", srv.URL+"/v2/Services", basicAuthHeader)
		if a.Header.Get("Twilio-Request-Id") == b.Header.Get("Twilio-Request-Id") {
			t.Error("two requests share a Twilio-Request-Id")
		}
	})
}

func TestRouterNotFound(t *testing.T) {
	srv, _ := setupTwilio(t)

	for _, path := range []string{
		"/2010-04-01/Nothing.json",
		"/2010-04-01/Accounts/ACx/Nothing.json",
		"/v1/Nothing",
		"/v2/Services/VAx/Nothing",
		"/nothing",
	} {
		// Routing is resolved before authentication: 404 with no credential.
		resp, body, _ := do(t, "GET", srv.URL+path, "")
		if resp.StatusCode != 404 {
			t.Errorf("%s: status %d", path, resp.StatusCode)
			continue
		}
		assertEnvelope(t, body, 404, 20404)
		if want := "The requested resource " + path + " was not found"; body["message"] != want {
			t.Errorf("%s: message %v, want %v", path, body["message"], want)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s: Content-Type %q", path, ct)
		}
		assertStandardHeaders(t, resp)
	}

	// A routed path with no credential still answers 401.
	resp, _, _ := do(t, "GET", srv.URL+msgPath("/Messages.json"), "")
	if resp.StatusCode != 401 {
		t.Errorf("routed path without a credential: status %d", resp.StatusCode)
	}
}

func TestRouterMethodNotAllowed(t *testing.T) {
	srv, _ := setupTwilio(t)

	resp, body, _ := do(t, "DELETE", srv.URL+msgPath("/Messages.json"), basicAuthHeader)
	if resp.StatusCode != 405 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	assertEnvelope(t, body, 405, 20004)
	if want := "The requested resource " + msgPath("/Messages.json") + " does not support the attempted HTTP method DELETE"; body["message"] != want {
		t.Errorf("message %v, want %v", body["message"], want)
	}
	if got := resp.Header.Get("X-Twilio-Error-Code"); got != "20004" {
		t.Errorf("X-Twilio-Error-Code %q", got)
	}
	assertStandardHeaders(t, resp)
}

func TestUnknownVersion(t *testing.T) {
	srv, _ := setupTwilio(t)

	resp, body, _ := do(t, "GET", srv.URL+"/2099-01-01/Accounts.json", "")
	if resp.StatusCode != 404 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type %q", ct)
	}
	want := map[string]any{
		"type":     "https://www.twilio.com/docs/api/errors/20404",
		"title":    "Not Found",
		"status":   float64(404),
		"detail":   "The requested resource /2099-01-01/Accounts.json was not found",
		"instance": "/2099-01-01/Accounts.json",
		"code":     float64(20404),
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("%s = %v, want %v", k, body[k], v)
		}
	}
	assertStandardHeaders(t, resp)
}
