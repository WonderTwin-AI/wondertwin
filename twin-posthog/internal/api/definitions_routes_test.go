package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func getDefinitions(t *testing.T, url string, header map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

// TestDefinitionsRoutes holds GET /flags/definitions and the older GET
// /api/feature_flag/local_evaluation (D2, route half; ph-br-008, observed
// 2026-11-16). The credential is a bearer: a personal key with ?token=, or a
// phs_ project secret key alone. The 400 text and the 401 code are observed;
// the 401 detail wording and the absence of a project registry (any bearer and
// token are admitted) are INFERENCE and a declared divergence.
func TestDefinitionsRoutes(t *testing.T) {
	seed := func(t *testing.T) string {
		srv, _ := setupPostHog(t)
		for _, body := range []string{
			`{"key":"live","filters":{"groups":[{"properties":[],"rollout_percentage":100}]}}`,
			`{"key":"gone"}`,
			`{"key":"survey-targeting-77"}`,
		} {
			if resp, _ := postFlag(t, srv.URL, body); resp.StatusCode != http.StatusCreated {
				t.Fatalf("seed %s: status %d", body, resp.StatusCode)
			}
		}
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"2/", `{"deleted":true}`)
		return srv.URL
	}
	personal := map[string]string{"Authorization": "Bearer phx_personal"}

	for _, path := range []string{"/flags/definitions", "/flags/definitions/", "/api/feature_flag/local_evaluation", "/api/feature_flag/local_evaluation/"} {
		t.Run("a personal key with the token answers the definitions on "+path, func(t *testing.T) {
			base := seed(t)
			resp, raw := getDefinitions(t, base+path+"?token=phc_x", personal)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d: %s", resp.StatusCode, raw)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				t.Fatal(err)
			}
			flags, _ := m["flags"].([]any)
			if len(flags) != 1 || flags[0].(map[string]any)["key"] != "live" {
				t.Errorf("flags = %v, want only live (no deleted or survey-targeting flag)", m["flags"])
			}
			for _, k := range []string{"cohorts", "group_type_mapping", "minimal_flag_called_events", "property_matching_version"} {
				if _, ok := m[k]; !ok {
					t.Errorf("missing %s", k)
				}
			}
		})
	}

	t.Run("a phs_ secret key needs no token", func(t *testing.T) {
		base := seed(t)
		resp, _ := getDefinitions(t, base+"/flags/definitions", map[string]string{"Authorization": "Bearer phs_secret"})
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status %d, want 200", resp.StatusCode)
		}
	})

	t.Run("a personal key without the token answers 400 in plain text", func(t *testing.T) {
		base := seed(t)
		resp, raw := getDefinitions(t, base+"/flags/definitions", personal)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status %d, want 400", resp.StatusCode)
		}
		want := "The 'token' query parameter is required unless authenticating with a phs_-prefixed token"
		if raw != want || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			t.Errorf("body %q (%s), want %q as text/plain", raw, resp.Header.Get("Content-Type"), want)
		}
	})

	t.Run("no credential answers 401 not_authenticated", func(t *testing.T) {
		base := seed(t)
		for _, url := range []string{base + "/flags/definitions", base + "/flags/definitions?token=phc_x"} {
			resp, raw := getDefinitions(t, url, nil)
			if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(raw, `"code":"not_authenticated"`) {
				t.Errorf("%s: status %d body %s, want 401 not_authenticated", url, resp.StatusCode, raw)
			}
		}
	})

	t.Run("carries a weak ETag and answers 304 for it", func(t *testing.T) {
		base := seed(t)
		resp, _ := getDefinitions(t, base+"/flags/definitions?token=phc_x", personal)
		etag := resp.Header.Get("ETag")
		if !strings.HasPrefix(etag, `W/"`) {
			t.Fatalf("ETag = %q, want a weak validator", etag)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "private, must-revalidate" {
			t.Errorf("Cache-Control = %q", cc)
		}
		again, raw := getDefinitions(t, base+"/flags/definitions?token=phc_x", map[string]string{
			"Authorization": "Bearer phx_personal", "If-None-Match": etag,
		})
		if again.StatusCode != http.StatusNotModified || raw != "" {
			t.Errorf("If-None-Match: status %d body %q, want 304 and no body", again.StatusCode, raw)
		}
	})

	t.Run("the ETag changes when a flag changes", func(t *testing.T) {
		base := seed(t)
		first, _ := getDefinitions(t, base+"/flags/definitions?token=phc_x", personal)
		sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"active":false}`)
		second, _ := getDefinitions(t, base+"/flags/definitions?token=phc_x", personal)
		if first.Header.Get("ETag") == second.Header.Get("ETag") {
			t.Errorf("ETag %q did not change after the flag was deactivated", first.Header.Get("ETag"))
		}
	})
}
