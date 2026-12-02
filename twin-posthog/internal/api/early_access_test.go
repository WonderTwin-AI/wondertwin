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

	t.Run("lists seeded features in the shape posthog-js reads, in id order", func(t *testing.T) {
		srv, ms := rcSetupWithStore(t)
		ms.SetEarlyAccessFeature(store.EarlyAccessFeature{ID: "b", Name: "Second", Stage: "beta", FlagKey: "other"})
		ms.SetEarlyAccessFeature(store.EarlyAccessFeature{
			ID: "a", Name: "New UI", Description: "try it", Stage: "alpha",
			DocumentationURL: "https://example.test/docs", FlagKey: "new-ui",
			Payload: map[string]any{"cta": "go"},
		})
		_, m := rcGet(t, srv.URL+"/api/early_access_features?token=phc_x")
		list := m["earlyAccessFeatures"].([]any)
		if len(list) != 2 {
			t.Fatalf("got %d features, want 2", len(list))
		}
		first := list[0].(map[string]any)
		if first["name"] != "New UI" || first["description"] != "try it" || first["stage"] != "alpha" ||
			first["documentationUrl"] != "https://example.test/docs" || first["flagKey"] != "new-ui" {
			t.Errorf("first feature = %v", first)
		}
		if first["payload"].(map[string]any)["cta"] != "go" {
			t.Errorf("payload = %v, want the seeded payload", first["payload"])
		}
		second := list[1].(map[string]any)
		if second["documentationUrl"] != nil || second["imageUrl"] != nil || second["flagKey"] != "other" {
			t.Errorf("second feature = %v, want null documentationUrl and imageUrl", second)
		}
	})

	t.Run("lists concept, alpha and beta by default and honours stage=", func(t *testing.T) {
		srv, ms := rcSetupWithStore(t)
		for _, st := range []string{"draft", "concept", "alpha", "beta", "general-availability", "archived"} {
			ms.SetEarlyAccessFeature(store.EarlyAccessFeature{ID: st, Name: st, Stage: st, FlagKey: "k"})
		}
		names := func(query string) []string {
			_, m := rcGet(t, srv.URL+"/api/early_access_features/?token=phc_x"+query)
			var got []string
			for _, f := range m["earlyAccessFeatures"].([]any) {
				got = append(got, f.(map[string]any)["name"].(string))
			}
			return got
		}
		if got := names(""); len(got) != 3 || got[0] != "alpha" || got[1] != "beta" || got[2] != "concept" {
			t.Errorf("default = %v, want alpha beta concept", got)
		}
		if got := names("&stage=general-availability"); len(got) != 1 || got[0] != "general-availability" {
			t.Errorf("stage=general-availability = %v, want only that feature", got)
		}
		if got := names("&stage=draft&stage=archived"); len(got) != 0 {
			t.Errorf("draft and archived = %v, want none: they are never listed", got)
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
