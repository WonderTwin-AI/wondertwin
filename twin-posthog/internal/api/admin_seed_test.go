package api_test

import (
	"net/http"
	"testing"
)

// TestAdminSeed holds POST /admin/seed, the emulator's own set-up call (no
// vendor equivalent). One body seeds full flag records and early access
// features; what it seeds is what evaluation and the public list then read.
func TestAdminSeed(t *testing.T) {
	t.Run("seeds a full flag that /flags then evaluates", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/admin/seed", map[string]any{
			"feature_flags": []map[string]any{{
				"key": "beta-ui", "enabled": true,
				"filters": map[string]any{
					"groups":       []map[string]any{{"properties": []any{}, "rollout_percentage": 100}},
					"multivariate": map[string]any{"variants": []map[string]any{{"key": "only", "rollout_percentage": 100}}},
				},
			}},
		}).AssertStatus(200)

		resp := tc.Post("/flags/?v=2", map[string]any{"api_key": "phc_k", "distinct_id": "u1"})
		resp.AssertStatus(200)
		beta, _ := resp.JSONMap()["flags"].(map[string]any)["beta-ui"].(map[string]any)
		if beta["enabled"] != true || beta["variant"] != "only" {
			t.Errorf("beta-ui = %v, want enabled with variant only from the seeded filters", beta)
		}
	})

	t.Run("seeds early access features the public list returns", func(t *testing.T) {
		_, tc := setupPostHog(t)
		resp := tc.Post("/admin/seed", map[string]any{
			"feature_flags": []map[string]any{{"key": "new-nav", "enabled": true}},
			"early_access_features": []map[string]any{
				{"name": "New nav", "stage": "beta", "flag_key": "new-nav", "description": "try it"},
				{"id": "custom", "name": "Dark mode", "stage": "alpha", "flag_key": "new-nav"},
			},
		})
		resp.AssertStatus(200)
		if m := resp.JSONMap(); m["early_access_features"] != float64(2) || m["feature_flags"] != float64(1) {
			t.Fatalf("seed answer = %v, want 2 features and 1 flag", m)
		}
		list := tc.Get("/api/early_access_features/?token=phc_k").JSONMap()["earlyAccessFeatures"].([]any)
		if len(list) != 2 {
			t.Fatalf("public list has %d features, want 2", len(list))
		}
		if first := list[0].(map[string]any); first["name"] != "Dark mode" || first["stage"] != "alpha" {
			t.Errorf("first feature = %v, want Dark mode (id order: custom before eaf_000001)", first)
		}
		if second := list[1].(map[string]any); second["name"] != "New nav" || second["flagKey"] != "new-nav" {
			t.Errorf("second feature = %v, want New nav attached to new-nav", second)
		}
		state := tc.Get("/admin/state").JSONMap()["early_access_features"].(map[string]any)
		generated, ok := state["eaf_000001"].(map[string]any)
		if !ok || generated["created_at"] == "" {
			t.Errorf("state = %v, want eaf_000001 with a created_at from the clock", state)
		}
	})

	t.Run("a key left out leaves that state alone, a key present replaces it", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/admin/seed", map[string]any{
			"feature_flags":         []map[string]any{{"key": "a", "enabled": true}},
			"early_access_features": []map[string]any{{"name": "N", "stage": "beta", "flag_key": "a"}},
		}).AssertStatus(200)
		resp := tc.Post("/admin/seed", map[string]any{"feature_flags": []map[string]any{{"key": "b", "enabled": true}}})
		resp.AssertStatus(200)
		if m := resp.JSONMap(); m["feature_flags"] != float64(1) || m["early_access_features"] != float64(1) {
			t.Errorf("seed answer = %v, want flags replaced (1) and features untouched (1)", m)
		}
		flags := tc.Get("/admin/feature-flags").JSONMap()
		if _, ok := flags["a"]; ok {
			t.Errorf("flag a survived a replacement: %v", flags)
		}
		tc.Post("/admin/seed", map[string]any{"early_access_features": []map[string]any{}}).AssertStatus(200)
		list := tc.Get("/api/early_access_features/?token=phc_k").JSONMap()["earlyAccessFeatures"].([]any)
		if len(list) != 0 {
			t.Errorf("empty features array left %d features", len(list))
		}
	})

	t.Run("a bad record is refused and seeds nothing", func(t *testing.T) {
		_, tc := setupPostHog(t)
		good := []map[string]any{{"key": "should-not-land", "enabled": true}}
		for name, body := range map[string]map[string]any{
			"flag without key": {"feature_flags": []map[string]any{{"enabled": true}}},
			"feature without name": {"feature_flags": good, "early_access_features": []map[string]any{
				{"stage": "beta", "flag_key": "a"}}},
			"feature without flag_key": {"feature_flags": good, "early_access_features": []map[string]any{
				{"name": "N", "stage": "beta"}}},
			"feature with unknown stage": {"feature_flags": good, "early_access_features": []map[string]any{
				{"name": "N", "stage": "ga", "flag_key": "a"}}},
			"duplicate flag key": {"feature_flags": []map[string]any{
				{"key": "a", "enabled": true}, {"key": "a", "enabled": false}}},
			"duplicate flag id": {"feature_flags": []map[string]any{
				{"key": "a", "id": 5, "enabled": true}, {"key": "b", "id": 5, "enabled": true}}},
			"duplicate feature id": {"feature_flags": good, "early_access_features": []map[string]any{
				{"id": "x", "name": "N", "stage": "beta", "flag_key": "a"},
				{"id": "x", "name": "M", "stage": "beta", "flag_key": "a"}}},
		} {
			t.Run(name, func(t *testing.T) {
				tc.Post("/admin/seed", body).AssertStatus(http.StatusBadRequest)
			})
		}
		if flags := tc.Get("/admin/feature-flags").JSONMap(); len(flags) != 0 {
			t.Errorf("a refused seed stored flags: %v", flags)
		}
	})

	t.Run("generated ids skip ids the caller supplied", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/admin/seed", map[string]any{
			"feature_flags": []map[string]any{
				{"key": "a", "enabled": true}, {"key": "b", "id": 1, "enabled": true}},
			"early_access_features": []map[string]any{
				{"name": "A", "stage": "beta", "flag_key": "a"},
				{"id": "eaf_000001", "name": "B", "stage": "beta", "flag_key": "a"}},
		}).AssertStatus(200)
		flags := tc.Get("/admin/feature-flags").JSONMap()
		a, _ := flags["a"].(map[string]any)
		b, _ := flags["b"].(map[string]any)
		if b["id"] != float64(1) || a["id"] == nil || a["id"] == b["id"] {
			t.Errorf("flag ids a=%v b=%v, want b=1 and a a different id", a["id"], b["id"])
		}
		stored := tc.Get("/admin/state").JSONMap()["early_access_features"].(map[string]any)
		if len(stored) != 2 || stored["eaf_000001"] == nil || stored["eaf_000002"] == nil {
			t.Errorf("feature ids = %v, want eaf_000001 (supplied) and eaf_000002 (generated)", stored)
		}
	})

	t.Run("reset clears what was seeded", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/admin/seed", map[string]any{
			"feature_flags":         []map[string]any{{"key": "a", "enabled": true}},
			"early_access_features": []map[string]any{{"name": "N", "stage": "beta", "flag_key": "a"}},
		}).AssertStatus(200)
		tc.Post("/admin/reset", nil).AssertStatus(200)
		if list := tc.Get("/api/early_access_features/?token=phc_k").JSONMap()["earlyAccessFeatures"].([]any); len(list) != 0 {
			t.Errorf("reset left features: %v", list)
		}
	})
}
