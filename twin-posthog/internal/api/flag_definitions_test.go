package api

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// TestDefinitionsBuilder holds the local evaluation payload (D2, payload
// half; ph-br-008, ph-br-007, ph-ee-017). The one check that matters is that
// an SDK evaluating a returned definition on its own reaches the same answer
// /flags reaches for the same flag and distinct id.
func TestDefinitionsBuilder(t *testing.T) {
	flags := map[string]store.FeatureFlag{}
	add := func(f store.FeatureFlag) { flags[f.Key] = f }
	add(store.FeatureFlag{ID: 1, Key: "seeded-on", Enabled: true})
	add(store.FeatureFlag{ID: 2, Key: "seeded-variant", Enabled: true, Variant: "blue", Payload: `{"c":"blue"}`})
	add(store.FeatureFlag{ID: 3, Key: "seeded-payload", Enabled: true, Payload: `{"on":true}`})
	add(store.FeatureFlag{ID: 4, Key: "seeded-off", Enabled: false})
	add(store.FeatureFlag{ID: 5, Key: "half", Enabled: true, Filters: map[string]any{
		"groups": []any{map[string]any{"properties": []any{}, "rollout_percentage": 50}},
	}})
	add(store.FeatureFlag{ID: 6, Key: "pro", Enabled: true, Filters: map[string]any{
		"groups": []any{map[string]any{
			"properties":         []any{map[string]any{"key": "plan", "operator": "exact", "value": "pro", "type": "person"}},
			"rollout_percentage": 100,
		}},
	}})
	add(store.FeatureFlag{ID: 7, Key: "ab", Enabled: true, Filters: map[string]any{
		"groups": []any{map[string]any{"properties": []any{}, "rollout_percentage": 100}},
		"multivariate": map[string]any{"variants": []any{
			map[string]any{"key": "a", "rollout_percentage": 50},
			map[string]any{"key": "b", "rollout_percentage": 50},
		}},
		"payloads": map[string]any{"a": `{"v":"a"}`},
	}})
	add(store.FeatureFlag{ID: 8, Key: "removed", Enabled: true, Deleted: true})
	add(store.FeatureFlag{ID: 9, Key: "survey-targeting-1234", Enabled: true})
	add(store.FeatureFlag{ID: 10, Key: "survey-targeting-1234-custom", Enabled: true})

	t.Run("lists flags in id order without deleted and survey-targeting flags", func(t *testing.T) {
		out := buildFlagDefinitions(flags)
		defs := out["flags"].([]map[string]any)
		var keys []string
		for _, d := range defs {
			keys = append(keys, d["key"].(string))
		}
		want := []string{"seeded-on", "seeded-variant", "seeded-payload", "seeded-off", "half", "pro", "ab"}
		if !reflect.DeepEqual(keys, want) {
			t.Errorf("keys = %v, want %v", keys, want)
		}
	})

	t.Run("answers the observed top-level fields", func(t *testing.T) {
		out := buildFlagDefinitions(flags)
		for _, k := range []string{"flags", "cohorts", "group_type_mapping", "minimal_flag_called_events", "property_matching_version"} {
			if _, ok := out[k]; !ok {
				t.Errorf("missing %s", k)
			}
		}
		if empty := buildFlagDefinitions(nil); len(empty["flags"].([]map[string]any)) != 0 {
			t.Errorf("no flags answers %v, want an empty list", empty["flags"])
		}
	})

	t.Run("each definition carries the cataloged fields", func(t *testing.T) {
		defs := buildFlagDefinitions(flags)["flags"].([]map[string]any)
		for _, d := range defs {
			for _, k := range []string{"id", "key", "name", "active", "deleted", "filters", "team_id", "version",
				"bucketing_identifier", "ensure_experience_continuity", "evaluation_runtime", "evaluation_contexts", "has_experiment"} {
				if _, ok := d[k]; !ok {
					t.Errorf("%v: missing %s", d["key"], k)
				}
			}
		}
		if defs[3]["active"] != false {
			t.Errorf("seeded-off active = %v, want false", defs[3]["active"])
		}
	})

	t.Run("local evaluation of a definition agrees with /flags", func(t *testing.T) {
		defs := buildFlagDefinitions(flags)["flags"].([]map[string]any)
		people := map[string]map[string]any{"free": {"plan": "free"}, "pro": {"plan": "pro"}, "none": nil}
		for _, d := range defs {
			local := store.FeatureFlag{
				ID:      d["id"].(int),
				Key:     d["key"].(string),
				Name:    d["name"].(string),
				Enabled: d["active"].(bool),
				Filters: d["filters"].(map[string]any),
				Version: d["version"].(int),
			}
			remote := flags[local.Key]
			for i := 0; i < 40; i++ {
				id := fmt.Sprintf("user-%d", i)
				for label, props := range people {
					got := evaluateFlag(local, id, props)
					want := evaluateFlag(remote, id, props)
					if got.Enabled != want.Enabled || !samePtr(got.Variant, want.Variant) || !samePtr(got.Payload, want.Payload) {
						t.Fatalf("%s for %s (%s): local = %+v, /flags = %+v", local.Key, id, label, got, want)
					}
				}
			}
		}
	})
}

func samePtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
