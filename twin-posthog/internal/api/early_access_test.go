package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// TestEarlyAccess holds the public early access list (D7, ph-br-012).
// Observed 2026-11-16 (obs-007): with ?token= the route answers 200
// {"earlyAccessFeatures": []} for a project with none. The body of a
// non-empty list and the answer to a missing token are INFERENCE.
func TestEarlyAccess(t *testing.T) {
	t.Run("answers an empty list when none is seeded", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		code, m := rcGet(t, srv.URL+"/api/early_access_features/?token=phc_x")
		if code != http.StatusOK {
			t.Fatalf("status %d, want 200", code)
		}
		list, ok := m["earlyAccessFeatures"].([]any)
		if !ok || len(list) != 0 {
			t.Fatalf("earlyAccessFeatures = %v, want an empty list", m["earlyAccessFeatures"])
		}
	})

	t.Run("lists seeded features in id order with their flag", func(t *testing.T) {
		srv, ms := rcSetupWithStore(t)
		ms.SetFeatureFlag(store.FeatureFlag{Key: "new-ui", Enabled: true})
		ms.SetEarlyAccessFeature(store.EarlyAccessFeature{ID: "b", Name: "Second", Stage: "beta", FlagKey: "other"})
		ms.SetEarlyAccessFeature(store.EarlyAccessFeature{
			ID: "a", Name: "New UI", Description: "try it", Stage: "alpha",
			DocumentationURL: "https://example.test/docs", FlagKey: "new-ui",
		})
		_, m := rcGet(t, srv.URL+"/api/early_access_features?token=phc_x")
		list := m["earlyAccessFeatures"].([]any)
		if len(list) != 2 {
			t.Fatalf("got %d features, want 2", len(list))
		}
		first := list[0].(map[string]any)
		if first["id"] != "a" || first["name"] != "New UI" || first["stage"] != "alpha" ||
			first["documentation_url"] != "https://example.test/docs" {
			t.Errorf("first feature = %v", first)
		}
		flag := first["feature_flag"].(map[string]any)
		if flag["key"] != "new-ui" || flag["active"] != true {
			t.Errorf("feature_flag = %v, want the stored flag", flag)
		}
		second := list[1].(map[string]any)["feature_flag"].(map[string]any)
		if second["key"] != "other" {
			t.Errorf("flag with no stored record = %v, want its key", second)
		}
	})

	t.Run("answers the project key error without a token", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		code, m := rcGet(t, srv.URL+"/api/early_access_features/")
		if code != http.StatusUnauthorized || m["code"] != "invalid_api_key" {
			t.Fatalf("got %d %v, want 401 invalid_api_key", code, m)
		}
	})

	t.Run("survives a state save and load and a reset", func(t *testing.T) {
		ms := store.New()
		ms.SetEarlyAccessFeature(store.EarlyAccessFeature{ID: "a", Name: "N", Stage: "beta", FlagKey: "k"})
		data, err := json.Marshal(ms.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		loaded := store.New()
		if err := loaded.LoadState(data); err != nil {
			t.Fatal(err)
		}
		if got := loaded.ListEarlyAccessFeatures(); len(got) != 1 || got[0].ID != "a" {
			t.Fatalf("loaded = %v, want the feature back", got)
		}
		loaded.Reset()
		if got := loaded.ListEarlyAccessFeatures(); len(got) != 0 {
			t.Fatalf("after reset = %v, want none", got)
		}
	})
}
