package api_test

import (
	"encoding/json"
	"fmt"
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

	t.Run("a flag created without filters holds {groups: []} (ph-br-020)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := postFlag(t, srv.URL, `{"key":"plain"}`)
		filters, _ := m["filters"].(map[string]any)
		groups, isList := filters["groups"].([]any)
		if len(filters) != 1 || !isList || len(groups) != 0 {
			t.Errorf("default filters = %v, want {groups: []}", m["filters"])
		}
	})

	t.Run("the record carries the vendor's defaults on create (ph-br-020)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := postFlag(t, srv.URL, `{"key":"plain"}`)
		if m["status"] != "ACTIVE" || m["bucketing_identifier"] != "distinct_id" || m["evaluation_runtime"] != "all" ||
			m["is_eligible_for_experiment"] != false {
			t.Errorf("record = status %v bucketing %v runtime %v eligible %v", m["status"], m["bucketing_identifier"], m["evaluation_runtime"], m["is_eligible_for_experiment"])
		}
		for _, k := range []string{"features", "surveys"} {
			if l, ok := m[k].([]any); !ok || len(l) != 0 {
				t.Errorf("%s = %#v, want an empty list", k, m[k])
			}
		}
		for _, k := range []string{"created_by", "last_modified_by"} {
			if u, _ := m[k].(map[string]any); u["type"] != "human" {
				t.Errorf("%s = %v, want type human", k, m[k])
			}
		}
	})

	t.Run("filters with groups gain aggregation_group_type_index null (ph-br-020)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := postFlag(t, srv.URL, `{"key":"g","filters":{"groups":[{"properties":[],"rollout_percentage":100},{"properties":[],"aggregation_group_type_index":1}]}}`)
		f := m["filters"].(map[string]any)
		if v, has := f["aggregation_group_type_index"]; !has || v != nil {
			t.Errorf("filters aggregation_group_type_index = %v (present %v), want null", v, has)
		}
		g := f["groups"].([]any)
		if v, has := g[0].(map[string]any)["aggregation_group_type_index"]; !has || v != nil {
			t.Errorf("group 0 aggregation_group_type_index = %v (present %v), want null", v, has)
		}
		if g[1].(map[string]any)["aggregation_group_type_index"] != float64(1) {
			t.Errorf("a group's own index is kept: %v", g[1])
		}
	})

	t.Run("active false answers status ACTIVE and the default is active (ph-br-020)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, off := postFlag(t, srv.URL, `{"key":"off","active":false}`)
		if off["active"] != false || off["status"] != "ACTIVE" {
			t.Errorf("active=%v status=%v, want false ACTIVE", off["active"], off["status"])
		}
		_, on := postFlag(t, srv.URL, `{"key":"on"}`)
		if on["active"] != true {
			t.Errorf("active defaults to %v, want true", on["active"])
		}
	})

	t.Run("create refuses what the vendor refuses (ph-br-020)", func(t *testing.T) {
		const group = `{"properties":[%s],"rollout_percentage":100}`
		cases := []struct {
			name, body, code, detail, attr string
		}{
			{"a key with other characters", `{"key":"bad key!"}`, "invalid_key",
				"Only letters, numbers, hyphens (-) & underscores (_) are allowed.", "key"},
			{"groups that is a string", `{"key":"g","filters":{"groups":"x"}}`, "invalid_input",
				"groups must be a list, got str", "filters"},
			{"groups that is a number (type name inferred)", `{"key":"g","filters":{"groups":3}}`, "invalid_input",
				"groups must be a list, got int", "filters"},
			{"groups that is an object (type name inferred)", `{"key":"g","filters":{"groups":{}}}`, "invalid_input",
				"groups must be a list, got dict", "filters"},
			{"a cohort that does not exist", `{"key":"g","filters":{"groups":[` +
				strings.Replace(group, "%s", `{"key":"id","type":"cohort","value":999999999}`, 1) + `]}}`,
				"cohort_does_not_exist", "Cohort with id 999999999 does not exist", "filters"},
			{"a flag dependency on a flag that does not exist", `{"key":"g","filters":{"groups":[` +
				strings.Replace(group, "%s", `{"key":"999999999","type":"flag","operator":"flag_evaluates_to","value":true}`, 1) + `]}}`,
				"invalid_input", "Flag dependency references non-existent flag with ID 999999999", "filters"},
		}
		for _, tc := range cases {
			srv, _ := setupPostHog(t)
			resp, m := postFlag(t, srv.URL, tc.body)
			if resp.StatusCode != http.StatusBadRequest || m["type"] != "validation_error" || m["code"] != tc.code ||
				m["detail"] != tc.detail || m["attr"] != tc.attr {
				t.Errorf("%s: status %d body %v", tc.name, resp.StatusCode, m)
			}
			if n := storedFlagCount(t, srv.URL); n != 0 {
				t.Errorf("%s: %d flags stored, want none", tc.name, n)
			}
		}
	})

	t.Run("a flag dependency on a flag that exists is accepted, a deleted one is not", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, base := postFlag(t, srv.URL, `{"key":"base"}`)
		id := int(base["id"].(float64))
		dep := fmt.Sprintf(`{"key":"%%s","filters":{"groups":[{"properties":[{"key":"%d","type":"flag","operator":"flag_evaluates_to","value":true}]}]}}`, id)
		if resp, m := postFlag(t, srv.URL, fmt.Sprintf(dep, "child")); resp.StatusCode != http.StatusCreated {
			t.Fatalf("dependency on a live flag: status %d %v", resp.StatusCode, m)
		}
		sendFlag(t, http.MethodPatch, srv.URL+flagsPath+fmt.Sprint(id)+"/", `{"deleted":true}`)
		if resp, _ := postFlag(t, srv.URL, fmt.Sprintf(dep, "orphan")); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("dependency on a deleted flag: status %d, want 400 (inferred)", resp.StatusCode)
		}
	})

	t.Run("keys with letters, numbers, hyphens and underscores are accepted", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		for _, k := range []string{"a", "A-b_9", "multi-word_key-2"} {
			if resp, _ := postFlag(t, srv.URL, `{"key":"`+k+`"}`); resp.StatusCode != http.StatusCreated {
				t.Errorf("key %q: status %d, want 201", k, resp.StatusCode)
			}
		}
	})

	t.Run("update does not apply the create validation (not observed)", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"a"}`)
		resp, _, _ := sendFlag(t, http.MethodPatch, srv.URL+flagsPath+"1/", `{"key":"has space"}`)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("PATCH with a key with a space: status %d, want 200 (validation is create only)", resp.StatusCode)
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

func storedFlagCount(t *testing.T, base string) int {
	t.Helper()
	resp, err := http.Get(base + flagsPath)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var m struct {
		Results []any `json:"results"`
	}
	_ = json.Unmarshal([]byte(bodyOf(t, resp)), &m)
	return len(m.Results)
}
