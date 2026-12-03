package api_test

import (
	"net/http"
	"testing"
)

// TestDecideLegacy holds POST /decide/ (floor; ph-br-005). The legacy shape is
// {featureFlags, featureFlagPayloads, errorsWhileComputingFlags, requestId,
// evaluatedAt}, built from the same evaluation as /flags, so a condition set,
// a rollout and a variant decide here as they do there. The vendor's full
// legacy body was not captured, only its key names; which flags it lists and
// how it answers a request with no distinct_id are INFERENCE.
func TestDecideLegacy(t *testing.T) {
	seed := func(t *testing.T) string {
		srv, _ := setupPostHog(t)
		for _, body := range []string{
			`{"key":"all","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"payloads":{"true":"{\"a\":1}"}}}`,
			`{"key":"nobody","filters":{"groups":[{"properties":[],"rollout_percentage":0}]}}`,
			`{"key":"split","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]},"payloads":{"only":"{\"v\":2}"}}}`,
			`{"key":"pro-only","filters":{"groups":[{"properties":[{"key":"plan","value":"pro","operator":"exact","type":"person"}],"rollout_percentage":100}]}}`,
			`{"key":"off","active":false}`,
			`{"key":"gone"}`,
		} {
			if resp, _ := postFlag(t, srv.URL, body); resp.StatusCode != http.StatusCreated {
				t.Fatalf("seed %s: status %d", body, resp.StatusCode)
			}
		}
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"6/", `{"deleted":true}`)
		return srv.URL
	}

	t.Run("answers the legacy shape, not the /flags one", func(t *testing.T) {
		base := seed(t)
		resp, m, raw := postFlags(t, base+"/decide/?v=3", `{"api_key":"phc_x","distinct_id":"u1"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %s", resp.StatusCode, raw)
		}
		for _, k := range []string{"featureFlags", "featureFlagPayloads", "errorsWhileComputingFlags", "requestId", "evaluatedAt"} {
			if _, ok := m[k]; !ok {
				t.Errorf("missing %s in %s", k, raw)
			}
		}
		if _, has := m["flags"]; has {
			t.Errorf("a legacy answer carries a flags map: %s", raw)
		}
		if m["errorsWhileComputingFlags"] != false {
			t.Errorf("errorsWhileComputingFlags = %v", m["errorsWhileComputingFlags"])
		}
		if id, _ := m["requestId"].(string); len(id) != 36 {
			t.Errorf("requestId = %q, want a UUID", m["requestId"])
		}
	})

	t.Run("evaluates the condition sets, rollouts and variants", func(t *testing.T) {
		base := seed(t)
		_, m, _ := postFlags(t, base+"/decide/?v=3", `{"api_key":"phc_x","distinct_id":"u1"}`)
		flags, _ := m["featureFlags"].(map[string]any)
		if flags["all"] != true || flags["nobody"] != false {
			t.Errorf("featureFlags = %v", flags)
		}
		if _, listed := flags["off"]; listed {
			t.Errorf("an inactive flag is listed (ph-br-023): %v", flags)
		}
		if flags["split"] != "only" {
			t.Errorf("a multivariate flag answers its variant, got %v", flags["split"])
		}
		if _, listed := flags["gone"]; listed {
			t.Errorf("a soft-deleted flag is listed: %v", flags)
		}
	})

	t.Run("uses the person properties the request sends", func(t *testing.T) {
		base := seed(t)
		_, miss, _ := postFlags(t, base+"/decide/", `{"api_key":"phc_x","distinct_id":"u1"}`)
		if miss["featureFlags"].(map[string]any)["pro-only"] != false {
			t.Errorf("no properties: pro-only = %v", miss["featureFlags"])
		}
		_, hit, _ := postFlags(t, base+"/decide/", `{"api_key":"phc_x","distinct_id":"u1","person_properties":{"plan":"pro"}}`)
		if hit["featureFlags"].(map[string]any)["pro-only"] != true {
			t.Errorf("plan pro: pro-only = %v", hit["featureFlags"])
		}
	})

	t.Run("lists a payload only for a flag the user is in", func(t *testing.T) {
		base := seed(t)
		_, m, _ := postFlags(t, base+"/decide/", `{"api_key":"phc_x","distinct_id":"u1"}`)
		payloads, _ := m["featureFlagPayloads"].(map[string]any)
		if payloads["all"] != `{"a":1}` || payloads["split"] != `{"v":2}` {
			t.Errorf("featureFlagPayloads = %v", payloads)
		}
		if _, has := payloads["nobody"]; has {
			t.Errorf("a flag the user is not in has a payload: %v", payloads)
		}
	})

	t.Run("agrees with /flags for the same flag and distinct id", func(t *testing.T) {
		base := seed(t)
		const req = `{"api_key":"phc_x","distinct_id":"u1"}`
		_, legacy, _ := postFlags(t, base+"/decide/", req)
		_, v4, _ := postFlags(t, base+"/flags/?v=4", req)
		lf := legacy["featureFlags"].(map[string]any)
		for key, e := range v4["flags"].(map[string]any) {
			want := e.(map[string]any)["value"]
			if lf[key] != want {
				t.Errorf("%s: /decide = %v, /flags v4 value = %v", key, lf[key], want)
			}
		}
	})

	t.Run("answers 401 without a project key", func(t *testing.T) {
		base := seed(t)
		resp, _, _ := postFlags(t, base+"/decide/", `{"distinct_id":"u1"}`)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", resp.StatusCode)
		}
	})
}
