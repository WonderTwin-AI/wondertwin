package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const flagsPath = "/api/projects/1/feature_flags/"

func postFlag(t *testing.T, base, body string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(base+flagsPath, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(bodyOf(t, resp)), &m)
	return resp, m
}

// TestFlagCreate holds flag creation against the vendor's answers observed
// on 2026-11-16 (ph-br-009, obs-br-009): 201 with the full record, a numeric
// id, version 1, status and filters as sent; a duplicate key answers 400
// code unique with attr key; a missing key answers 400 code required. The
// detail wording and the defaults of fields the emulator does not model are
// INFERENCE.
func TestFlagCreate(t *testing.T) {
	t.Run("boolean flag answers 201 with the full record", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		resp, m := postFlag(t, srv.URL, `{"key":"new-checkout","name":"New checkout","active":true}`)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status %d, want 201", resp.StatusCode)
		}
		if m["id"] != float64(1) || m["key"] != "new-checkout" || m["name"] != "New checkout" {
			t.Errorf("identity fields wrong: id=%v key=%v name=%v", m["id"], m["key"], m["name"])
		}
		if m["version"] != float64(1) || m["status"] != "ACTIVE" || m["active"] != true || m["deleted"] != false {
			t.Errorf("state fields wrong: version=%v status=%v active=%v deleted=%v", m["version"], m["status"], m["active"], m["deleted"])
		}
		for _, f := range []string{"created_by", "created_at", "updated_at", "last_modified_by", "filters",
			"experiment_set", "surveys", "features", "can_edit", "tags", "user_access_level", "last_called_at"} {
			if _, ok := m[f]; !ok {
				t.Errorf("record lacks field %q", f)
			}
		}
		if cb, _ := m["created_by"].(map[string]any); cb == nil || cb["id"] == nil {
			t.Errorf("created_by is not a user object: %v", m["created_by"])
		}
	})

	t.Run("filters are stored as sent", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		body := `{"key":"multi","filters":{"groups":[{"properties":[{"key":"plan","value":"pro","operator":"exact","type":"person"}],"rollout_percentage":50}],` +
			`"multivariate":{"variants":[{"key":"a","rollout_percentage":60},{"key":"b","rollout_percentage":40}]},"payloads":{"a":"{\"x\":1}"}}}`
		resp, m := postFlag(t, srv.URL, body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status %d, want 201", resp.StatusCode)
		}
		f := m["filters"].(map[string]any)
		groups := f["groups"].([]any)
		g := groups[0].(map[string]any)
		if g["rollout_percentage"] != float64(50) {
			t.Errorf("rollout_percentage = %v, want 50", g["rollout_percentage"])
		}
		props := g["properties"].([]any)
		if len(props) != 1 || props[0].(map[string]any)["operator"] != "exact" {
			t.Errorf("properties not kept as sent: %v", g["properties"])
		}
		variants := f["multivariate"].(map[string]any)["variants"].([]any)
		if len(variants) != 2 || variants[1].(map[string]any)["key"] != "b" {
			t.Errorf("variants not kept: %v", variants)
		}
		if f["payloads"].(map[string]any)["a"] != `{"x":1}` {
			t.Errorf("payloads not kept: %v", f["payloads"])
		}
	})

	t.Run("filter keys the emulator does not model are kept", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		body := `{"key":"held","filters":{"groups":[],"super_groups":[{"properties":[],"rollout_percentage":10}],"holdout_groups":[{"properties":[],"rollout_percentage":5,"variant":"holdout-1"}]}}`
		resp, m := postFlag(t, srv.URL, body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status %d, want 201", resp.StatusCode)
		}
		f := m["filters"].(map[string]any)
		if sg, _ := f["super_groups"].([]any); len(sg) != 1 {
			t.Errorf("super_groups not kept: %v", f["super_groups"])
		}
		hg, _ := f["holdout_groups"].([]any)
		if len(hg) != 1 || hg[0].(map[string]any)["variant"] != "holdout-1" {
			t.Errorf("holdout_groups not kept: %v", f["holdout_groups"])
		}
	})

	// INFERENCE: the vendor was not observed with a payload sent as a JSON
	// object; the emulator keeps it as sent rather than refusing it.
	t.Run("payloads sent as objects or strings are kept", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		resp, m := postFlag(t, srv.URL, `{"key":"pay","filters":{"payloads":{"true":{"a":1},"false":"{\"b\":2}"}}}`)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status %d, want 201", resp.StatusCode)
		}
		p := m["filters"].(map[string]any)["payloads"].(map[string]any)
		if obj, _ := p["true"].(map[string]any); obj == nil || obj["a"] != float64(1) {
			t.Errorf("object payload not kept: %v", p["true"])
		}
		if p["false"] != `{"b":2}` {
			t.Errorf("string payload not kept: %v", p["false"])
		}
	})

	t.Run("a flag created without filters targets everyone", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := postFlag(t, srv.URL, `{"key":"plain"}`)
		groups := m["filters"].(map[string]any)["groups"].([]any)
		if len(groups) != 1 || groups[0].(map[string]any)["rollout_percentage"] != nil {
			t.Errorf("default filters = %v, want one group with no rollout percentage", m["filters"])
		}
	})

	t.Run("active false reads as INACTIVE and the default is active", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, off := postFlag(t, srv.URL, `{"key":"off","active":false}`)
		if off["active"] != false || off["status"] != "INACTIVE" {
			t.Errorf("active=%v status=%v, want false INACTIVE", off["active"], off["status"])
		}
		_, on := postFlag(t, srv.URL, `{"key":"on"}`)
		if on["active"] != true {
			t.Errorf("active defaults to %v, want true", on["active"])
		}
	})

	t.Run("ids rise from 1 and the project id in the path is ignored", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, a := postFlag(t, srv.URL, `{"key":"a"}`)
		resp, err := http.Post(srv.URL+"/api/projects/999/feature_flags/", "application/json", strings.NewReader(`{"key":"b"}`))
		if err != nil {
			t.Fatal(err)
		}
		var b map[string]any
		_ = json.Unmarshal([]byte(bodyOf(t, resp)), &b)
		if resp.StatusCode != http.StatusCreated || a["id"] != float64(1) || b["id"] != float64(2) {
			t.Errorf("ids a=%v b=%v status=%d, want 1, 2, 201", a["id"], b["id"], resp.StatusCode)
		}
	})

	t.Run("a duplicate key answers 400 unique", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"dup"}`)
		resp, m := postFlag(t, srv.URL, `{"key":"dup"}`)
		if resp.StatusCode != http.StatusBadRequest || m["type"] != "validation_error" || m["code"] != "unique" || m["attr"] != "key" {
			t.Errorf("got %d %v, want 400 validation_error unique attr key", resp.StatusCode, m)
		}
	})

	for _, tc := range []struct{ name, body, code, attr string }{
		{"a missing key answers 400 required", `{"name":"x"}`, "required", "key"},
		{"an empty key answers 400 required", `{"key":""}`, "required", "key"},
		{"a key over 400 characters answers 400 max_length", `{"key":"` + strings.Repeat("k", 401) + `"}`, "max_length", "key"},
		{"a body that is not JSON answers 400", `not json`, "parse_error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupPostHog(t)
			resp, m := postFlag(t, srv.URL, tc.body)
			if resp.StatusCode != http.StatusBadRequest || m["type"] != "validation_error" || m["code"] != tc.code {
				t.Fatalf("got %d %v, want 400 validation_error %s", resp.StatusCode, m, tc.code)
			}
			if tc.attr != "" && m["attr"] != tc.attr {
				t.Errorf("attr = %v, want %s", m["attr"], tc.attr)
			}
		})
	}

	t.Run("a created flag is stored and survives in the admin state", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"seen"}`)
		resp, err := http.Get(srv.URL + "/admin/feature-flags")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(bodyOf(t, resp), `"seen"`) {
			t.Errorf("created flag is not in /admin/feature-flags")
		}
	})
}
