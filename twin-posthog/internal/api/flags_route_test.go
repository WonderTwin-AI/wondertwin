package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func postFlags(t *testing.T, url, body string) (*http.Response, map[string]any, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp, m, string(raw)
}

// TestFlagsRoute holds POST /flags/ (D1). ?v=2, ?v=3 and no version answer
// the v2 shape and exactly ?v=4 the v4 shape (ph-br-005, observed 2026-11-16);
// a missing token is 401 and a missing distinct_id 400 (FlagsRequest). The
// plain-text wording of the 400 comes from the vendor's source, not a probe.
// requestId, evaluatedAt, quotaLimited and the flag_keys filter are INFERENCE.
func TestFlagsRoute(t *testing.T) {
	seed := func(t *testing.T) string {
		srv, _ := setupPostHog(t)
		for _, body := range []string{
			`{"key":"all","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"payloads":{"true":"{\"a\":1}"}}}`,
			`{"key":"nobody","filters":{"groups":[{"properties":[],"rollout_percentage":0}]}}`,
			`{"key":"split","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]}}}`,
			`{"key":"off","active":false}`,
			`{"key":"gone"}`,
		} {
			if resp, _ := postFlag(t, srv.URL, body); resp.StatusCode != http.StatusCreated {
				t.Fatalf("seed %s: status %d", body, resp.StatusCode)
			}
		}
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"5/", `{"deleted":true}`)
		return srv.URL
	}
	const req = `{"api_key":"phc_x","distinct_id":"u1"}`

	t.Run("v2 answers a flags map of key, enabled, variant, reason and metadata", func(t *testing.T) {
		base := seed(t)
		for _, path := range []string{"/flags/?v=2", "/flags/?v=3", "/flags/", "/flags"} {
			resp, m, _ := postFlags(t, base+path, req)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: status %d", path, resp.StatusCode)
			}
			flags, _ := m["flags"].(map[string]any)
			all, _ := flags["all"].(map[string]any)
			if all["enabled"] != true || all["variant"] != nil {
				t.Errorf("%s: all = %v, want enabled true, variant null", path, all)
			}
			if r, _ := all["reason"].(map[string]any); r["code"] != "condition_match" || r["description"] != "Matched condition set 1" {
				t.Errorf("%s: reason = %v", path, all["reason"])
			}
			if md, _ := all["metadata"].(map[string]any); md["id"] != float64(1) || md["payload"] != `{"a":1}` {
				t.Errorf("%s: metadata = %v", path, all["metadata"])
			}
			if _, has := all["value"]; has {
				t.Errorf("%s: a v2 entry carries a v4 value", path)
			}
		}
	})

	t.Run("v2 reports a miss and a variant", func(t *testing.T) {
		base := seed(t)
		_, m, _ := postFlags(t, base+"/flags/?v=2", req)
		flags := m["flags"].(map[string]any)
		nobody := flags["nobody"].(map[string]any)
		if nobody["enabled"] != false || nobody["reason"].(map[string]any)["code"] != "out_of_rollout_bound" {
			t.Errorf("nobody = %v", nobody)
		}
		if split := flags["split"].(map[string]any); split["enabled"] != true || split["variant"] != "only" {
			t.Errorf("split = %v", split)
		}
		if _, listed := flags["off"]; listed {
			t.Errorf("an inactive flag is in the answer (ph-br-023): %v", flags["off"])
		}
	})

	t.Run("v4 answers value, reason and metadata with config_version", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := postFlags(t, base+"/flags/?v=4", req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		flags := m["flags"].(map[string]any)
		if all := flags["all"].(map[string]any); all["value"] != true {
			t.Errorf("all.value = %v, want true", all["value"])
		} else if _, has := all["enabled"]; has {
			t.Errorf("a v4 entry carries a v2 enabled")
		}
		split := flags["split"].(map[string]any)
		if split["value"] != "only" {
			t.Errorf("split.value = %v, want the variant", split["value"])
		}
		if md := split["metadata"].(map[string]any); md["variant_key"] != "only" || md["config_version"] == nil {
			t.Errorf("split.metadata = %v", md)
		}
	})

	t.Run("the envelope carries requestId, evaluatedAt and no flags the store deleted", func(t *testing.T) {
		base := seed(t)
		_, m, _ := postFlags(t, base+"/flags/?v=2", req)
		if id, _ := m["requestId"].(string); len(id) != 36 || strings.Count(id, "-") != 4 {
			t.Errorf("requestId = %v, want a UUID", m["requestId"])
		}
		if m["evaluatedAt"] == nil || m["errorsWhileComputingFlags"] != false {
			t.Errorf("envelope = %v", m)
		}
		if _, has := m["flags"].(map[string]any)["gone"]; has {
			t.Error("a soft-deleted flag was evaluated")
		}
	})

	t.Run("flag_keys narrows the evaluation", func(t *testing.T) {
		base := seed(t)
		_, m, _ := postFlags(t, base+"/flags/?v=2", `{"api_key":"phc_x","distinct_id":"u1","flag_keys":["all"]}`)
		if flags := m["flags"].(map[string]any); len(flags) != 1 || flags["all"] == nil {
			t.Errorf("flags = %v, want only all", flags)
		}
	})

	t.Run("flag_keys_to_evaluate still evaluates a dependency outside the list", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, base := postFlag(t, srv.URL, `{"key":"base","filters":{"groups":[{"properties":[],"rollout_percentage":100}]}}`)
		id := strconv.Itoa(int(base["id"].(float64)))
		postFlag(t, srv.URL, `{"key":"child","filters":{"groups":[{"properties":[{"key":"`+id+`","type":"flag","operator":"flag_evaluates_to","value":true}],"rollout_percentage":100}]}}`)
		_, m, _ := postFlags(t, srv.URL+"/flags/?v=2", `{"api_key":"phc_x","distinct_id":"u1","flag_keys_to_evaluate":["child"]}`)
		flags := m["flags"].(map[string]any)
		if len(flags) != 1 {
			t.Fatalf("flags = %v, want only child", flags)
		}
		child := flags["child"].(map[string]any)
		if child["enabled"] != true || child["reason"].(map[string]any)["code"] != "condition_match" {
			t.Errorf("child = %v, want enabled with condition_match", child)
		}
	})

	t.Run("a person property decides a condition", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"pro","filters":{"groups":[{"properties":[{"key":"plan","operator":"exact","value":["pro"],"type":"person"}],"rollout_percentage":100}]}}`)
		_, m, _ := postFlags(t, srv.URL+"/flags/?v=2", `{"api_key":"phc_x","distinct_id":"u1","person_properties":{"plan":"pro"}}`)
		if pro := m["flags"].(map[string]any)["pro"].(map[string]any); pro["enabled"] != true {
			t.Errorf("pro with plan=pro = %v", pro)
		}
		_, m, _ = postFlags(t, srv.URL+"/flags/?v=2", `{"api_key":"phc_x","distinct_id":"u1","person_properties":{"plan":"free"}}`)
		if pro := m["flags"].(map[string]any)["pro"].(map[string]any); pro["enabled"] != false {
			t.Errorf("pro with plan=free = %v", pro)
		}
	})

	t.Run("a missing token is 401 and a missing distinct_id is 400", func(t *testing.T) {
		base := seed(t)
		if resp, _, _ := postFlags(t, base+"/flags/?v=2", `{"distinct_id":"u1"}`); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("no token: status %d, want 401", resp.StatusCode)
		}
		resp, _, raw := postFlags(t, base+"/flags/?v=2", `{"api_key":"phc_x"}`)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "distinct_id field is missing") {
			t.Errorf("no distinct_id: status %d body %q", resp.StatusCode, raw)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Errorf("content-type = %q, want text/plain", ct)
		}
	})

	t.Run("seeded flags with no filters still evaluate", func(t *testing.T) {
		srv, tc := setupPostHog(t)
		tc.Post("/admin/feature-flags", []map[string]any{{"key": "seeded", "enabled": true, "variant": "b", "payload": `{"c":1}`}}).AssertStatus(200)
		_, m, _ := postFlags(t, srv.URL+"/flags/?v=2", req)
		seeded := m["flags"].(map[string]any)["seeded"].(map[string]any)
		if seeded["enabled"] != true || seeded["variant"] != "b" {
			t.Errorf("seeded = %v", seeded)
		}
	})
}
