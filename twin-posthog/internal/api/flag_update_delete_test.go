package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func sendFlag(t *testing.T, method, url, body string) (*http.Response, map[string]any, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp, m, string(raw)
}

// TestFlagUpdateDelete holds flag update and delete against what the vendor
// answered on 2026-11-16 (ph-br-009, ph-ee-008, obs-br-009): PATCH
// deleted:true answers 200 and soft-deletes, and DELETE answers 405 with an
// empty body. PUT, the version bump on update, the answer to an unknown id and
// restoring with deleted:false are INFERENCE.
func TestFlagUpdateDelete(t *testing.T) {
	seed := func(t *testing.T) string {
		srv, _ := setupPostHog(t)
		if resp, _ := postFlag(t, srv.URL, `{"key":"checkout","name":"Checkout","active":true,"tags":["web"]}`); resp.StatusCode != http.StatusCreated {
			t.Fatalf("seed status %d", resp.StatusCode)
		}
		return srv.URL
	}

	t.Run("PATCH changes only the fields sent and bumps the version", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"active":false,"name":"Checkout v2"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		if m["active"] != false || m["status"] != "ACTIVE" || m["name"] != "Checkout v2" {
			t.Errorf("fields not updated: active=%v status=%v name=%v", m["active"], m["status"], m["name"])
		}
		if m["key"] != "checkout" || m["id"] != float64(1) {
			t.Errorf("key or id changed: key=%v id=%v", m["key"], m["id"])
		}
		if tags, _ := m["tags"].([]any); len(tags) != 1 || tags[0] != "web" {
			t.Errorf("tags not kept: %v", m["tags"])
		}
		if m["version"] != float64(2) {
			t.Errorf("version = %v, want 2", m["version"])
		}
	})

	t.Run("PATCH accepts filters as sent", func(t *testing.T) {
		base := seed(t)
		body := `{"filters":{"groups":[{"properties":[],"rollout_percentage":25}],"holdout_groups":[{"id":1}]}}`
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		f := m["filters"].(map[string]any)
		if _, ok := f["holdout_groups"]; !ok {
			t.Errorf("filter key not kept: %v", f)
		}
		if g := f["groups"].([]any)[0].(map[string]any); g["rollout_percentage"] != float64(25) {
			t.Errorf("rollout_percentage = %v, want 25", g["rollout_percentage"])
		}
	})

	t.Run("PUT and PATCH filters with groups gain aggregation_group_type_index null (ph-br-020)", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodPut} {
			base := seed(t)
			body := `{"key":"checkout","filters":{"groups":[{"properties":[]},{"properties":[],"aggregation_group_type_index":1}]}}`
			resp, m, _ := sendFlag(t, method, base+flagsPath+"1/", body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status %d, want 200", method, resp.StatusCode)
			}
			_, got, _ := sendFlag(t, http.MethodGet, base+flagsPath+"1/", "")
			for name, rec := range map[string]map[string]any{"response": m, "read": got} {
				f := rec["filters"].(map[string]any)
				if v, has := f["aggregation_group_type_index"]; !has || v != nil {
					t.Errorf("%s %s filters aggregation_group_type_index = %v (present %v), want null", method, name, v, has)
				}
				g := f["groups"].([]any)
				if v, has := g[0].(map[string]any)["aggregation_group_type_index"]; !has || v != nil {
					t.Errorf("%s %s group 0 aggregation_group_type_index = %v (present %v), want null", method, name, v, has)
				}
				if v := g[1].(map[string]any)["aggregation_group_type_index"]; v != float64(1) {
					t.Errorf("%s %s group 1 aggregation_group_type_index = %v, want 1 as sent", method, name, v)
				}
			}
		}
	})

	t.Run("PATCH deleted true soft-deletes and the flag leaves the list", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"deleted":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		if m["deleted"] != true || m["status"] != "DELETED" {
			t.Errorf("deleted=%v status=%v, want true and DELETED", m["deleted"], m["status"])
		}
		_, list, _ := sendFlag(t, http.MethodGet, base+flagsPath, "")
		if list["count"] != float64(0) {
			t.Errorf("list count = %v, want 0 once deleted", list["count"])
		}
		if resp, g, _ := sendFlag(t, http.MethodGet, base+flagsPath+"1/", ""); resp.StatusCode != http.StatusOK || g["deleted"] != true {
			t.Errorf("deleted flag read: status %d deleted=%v", resp.StatusCode, g["deleted"])
		}
	})

	t.Run("PATCH deleted false restores a deleted flag", func(t *testing.T) {
		base := seed(t)
		sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"deleted":true}`)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"deleted":false}`)
		if resp.StatusCode != http.StatusOK || m["deleted"] != false || m["status"] != "ACTIVE" {
			t.Errorf("restore: status %d deleted=%v status=%v", resp.StatusCode, m["deleted"], m["status"])
		}
	})

	t.Run("a deleted key can be created again", func(t *testing.T) {
		base := seed(t)
		sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"deleted":true}`)
		resp, m := postFlag(t, base, `{"key":"checkout"}`)
		if resp.StatusCode != http.StatusCreated || m["id"] != float64(2) {
			t.Errorf("recreate: status %d id=%v", resp.StatusCode, m["id"])
		}
	})

	t.Run("a key change to a live flag's key answers 400 unique", func(t *testing.T) {
		base := seed(t)
		postFlag(t, base, `{"key":"other"}`)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"2/", `{"key":"checkout"}`)
		if resp.StatusCode != http.StatusBadRequest || m["code"] != "unique" || m["attr"] != "key" {
			t.Errorf("status %d code=%v attr=%v, want 400 unique key", resp.StatusCode, m["code"], m["attr"])
		}
		if _, g, _ := sendFlag(t, http.MethodGet, base+flagsPath+"2/", ""); g["key"] != "other" || g["version"] != float64(1) {
			t.Errorf("rejected update changed the record: key=%v version=%v", g["key"], g["version"])
		}
	})

	t.Run("a key change to a free key moves the flag", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"key":"checkout-2"}`)
		if resp.StatusCode != http.StatusOK || m["key"] != "checkout-2" || m["id"] != float64(1) {
			t.Errorf("rename: status %d key=%v id=%v", resp.StatusCode, m["key"], m["id"])
		}
		_, list, _ := sendFlag(t, http.MethodGet, base+flagsPath, "")
		if list["count"] != float64(1) {
			t.Errorf("list count = %v, want 1 after a rename", list["count"])
		}
	})

	t.Run("an empty key on PATCH answers 400 required", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `{"key":""}`)
		if resp.StatusCode != http.StatusBadRequest || m["code"] != "required" {
			t.Errorf("status %d code=%v, want 400 required", resp.StatusCode, m["code"])
		}
	})

	t.Run("PUT replaces the record and keeps id, creator and creation time", func(t *testing.T) {
		base := seed(t)
		_, before, _ := sendFlag(t, http.MethodGet, base+flagsPath+"1/", "")
		resp, m, _ := sendFlag(t, http.MethodPut, base+flagsPath+"1/", `{"key":"checkout","name":"Replaced"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d, want 200", resp.StatusCode)
		}
		if m["name"] != "Replaced" || m["active"] != true || m["version"] != float64(2) {
			t.Errorf("name=%v active=%v version=%v", m["name"], m["active"], m["version"])
		}
		if tags, _ := m["tags"].([]any); len(tags) != 0 {
			t.Errorf("tags not replaced by the default: %v", m["tags"])
		}
		if m["id"] != before["id"] || m["created_at"] != before["created_at"] {
			t.Errorf("id or created_at changed: %v %v", m["id"], m["created_at"])
		}
	})

	t.Run("PUT without a key answers 400 required", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPut, base+flagsPath+"1/", `{"name":"No key"}`)
		if resp.StatusCode != http.StatusBadRequest || m["code"] != "required" || m["attr"] != "key" {
			t.Errorf("status %d code=%v attr=%v", resp.StatusCode, m["code"], m["attr"])
		}
	})

	t.Run("DELETE answers 405 with an empty body and keeps the flag", func(t *testing.T) {
		base := seed(t)
		resp, _, raw := sendFlag(t, http.MethodDelete, base+flagsPath+"1/", "")
		if resp.StatusCode != http.StatusMethodNotAllowed || raw != "" {
			t.Errorf("status %d body %q, want 405 and empty", resp.StatusCode, raw)
		}
		if resp, g, _ := sendFlag(t, http.MethodGet, base+flagsPath+"1/", ""); resp.StatusCode != http.StatusOK || g["deleted"] != false {
			t.Errorf("flag changed by DELETE: status %d deleted=%v", resp.StatusCode, g["deleted"])
		}
	})

	t.Run("an unknown or non-numeric id answers 404 on PUT and PATCH", func(t *testing.T) {
		base := seed(t)
		for _, method := range []string{http.MethodPut, http.MethodPatch} {
			for _, id := range []string{"99", "checkout"} {
				resp, m, _ := sendFlag(t, method, base+flagsPath+id+"/", `{"key":"x"}`)
				if resp.StatusCode != http.StatusNotFound || m["code"] != "not_found" {
					t.Errorf("%s %s: status %d code=%v, want 404 not_found", method, id, resp.StatusCode, m["code"])
				}
			}
		}
	})

	t.Run("a body that is not JSON answers 400 parse_error", func(t *testing.T) {
		base := seed(t)
		resp, m, _ := sendFlag(t, http.MethodPatch, base+flagsPath+"1/", `not json`)
		if resp.StatusCode != http.StatusBadRequest || m["code"] != "parse_error" {
			t.Errorf("status %d code=%v", resp.StatusCode, m["code"])
		}
	})
}
