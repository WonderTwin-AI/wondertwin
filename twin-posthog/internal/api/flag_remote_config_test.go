package api_test

import (
	"net/http"
	"testing"
)

// TestFlagRemoteConfig holds GET .../feature_flags/{id}/remote_config/ (D8).
// An ordinary flag answers 404 (ph-br-009, observed 2026-11-16). The body for
// a remote configuration flag, a flag with no payload, and the handling of
// encrypted payloads are INFERENCE: none was observed.
func TestFlagRemoteConfig(t *testing.T) {
	t.Run("an ordinary flag answers 404", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"plain","filters":{"payloads":{"true":"{\"a\":1}"}}}`)
		resp, m, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", "")
		if resp.StatusCode != http.StatusNotFound || m["code"] != "not_found" {
			t.Errorf("status %d code %v, want 404 not_found", resp.StatusCode, m["code"])
		}
	})

	t.Run("a remote configuration flag answers its payload decoded", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		body := `{"key":"cfg","is_remote_configuration":true,"filters":{"payloads":{"true":"{\"theme\":\"dark\"}"}}}`
		if resp, m := postFlag(t, srv.URL, body); resp.StatusCode != http.StatusCreated || m["is_remote_configuration"] != true {
			t.Fatalf("create: status %d, is_remote_configuration %v", resp.StatusCode, m["is_remote_configuration"])
		}
		resp, m, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", "")
		if resp.StatusCode != http.StatusOK || m["theme"] != "dark" {
			t.Errorf("status %d body %v, want 200 {theme: dark}", resp.StatusCode, m)
		}
	})

	t.Run("an encrypted-payload flag answers the payload as stored", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		body := `{"key":"enc","is_remote_configuration":true,"has_encrypted_payloads":true,"filters":{"payloads":{"true":{"k":"v"}}}}`
		_, created := postFlag(t, srv.URL, body)
		if created["has_encrypted_payloads"] != true {
			t.Errorf("has_encrypted_payloads = %v, want true", created["has_encrypted_payloads"])
		}
		_, m, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", "")
		if m["k"] != "v" {
			t.Errorf("body %v, want {k: v}", m)
		}
	})

	t.Run("a remote configuration flag with no payload answers 200 null", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"empty","is_remote_configuration":true}`)
		resp, _, raw := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", "")
		if resp.StatusCode != http.StatusOK || raw != "null\n" && raw != "null" {
			t.Errorf("status %d body %q, want 200 null", resp.StatusCode, raw)
		}
	})

	t.Run("PATCH turns remote configuration on and off", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"t","filters":{"payloads":{"true":"{\"x\":1}"}}}`)
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"1/", `{"is_remote_configuration":true}`)
		resp, m, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", "")
		if resp.StatusCode != http.StatusOK || m["x"] != float64(1) {
			t.Fatalf("on: status %d body %v", resp.StatusCode, m)
		}
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"1/", `{"is_remote_configuration":false}`)
		if resp, _, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+"1/remote_config/", ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("off: status %d, want 404", resp.StatusCode)
		}
	})

	t.Run("an unknown id, a key and a deleted flag answer 404", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"gone","is_remote_configuration":true}`)
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"1/", `{"deleted":true}`)
		for _, path := range []string{"1/", "99/", "gone/"} {
			if resp, _, _ := sendFlag(t, http.MethodGet, srv.URL+flagsPath+path+"remote_config/", ""); resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s: status %d, want 404", path, resp.StatusCode)
			}
		}
	})
}
