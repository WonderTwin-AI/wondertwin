package api

import (
	"encoding/json"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

func mustMap(raw string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		panic(err)
	}
	return m
}

func depProp(id string, value any) string {
	v := "true"
	switch t := value.(type) {
	case bool:
		if !t {
			v = "false"
		}
	case string:
		v = `"` + t + `"`
	}
	return `{"key":"` + id + `","type":"flag","operator":"flag_evaluates_to","value":` + v + `}`
}

func flagWith(id int, key string, enabled bool, filters string, deleted bool) store.FeatureFlag {
	f := store.FeatureFlag{ID: id, Key: key, Enabled: enabled, Deleted: deleted}
	if filters != "" {
		f.Filters = mustMap(filters)
	}
	return f
}

// TestFlagDependencies holds flag_evaluates_to against the vendor's answer
// (ph-br-024, observed 2026-12-02): a condition on a flag id that evaluates
// true is true with condition_match and index 0, and a miss is
// no_condition_match. The value false, a variant value, an inactive
// dependency, a chain and a cycle are INFERENCE.
func TestFlagDependencies(t *testing.T) {
	on := `{"groups":[{"properties":[],"rollout_percentage":100}]}`
	off := `{"groups":[{"properties":[],"rollout_percentage":0}]}`
	variant := `{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]}}`
	dependsOn := func(id string, value any) string {
		return `{"groups":[{"properties":[` + depProp(id, value) + `],"rollout_percentage":100}]}`
	}
	eval := func(flags ...store.FeatureFlag) map[string]flagResult {
		m := map[string]store.FeatureFlag{}
		for _, f := range flags {
			m[f.Key] = f
		}
		out := map[string]flagResult{}
		for _, r := range evaluateFlags(m, nil, "u", nil) {
			out[r.Key] = r
		}
		return out
	}

	t.Run("a dependency on a flag that is on matches with condition_match 0", func(t *testing.T) {
		got := eval(flagWith(1, "base", true, on, false), flagWith(2, "child", true, dependsOn("1", true), false))["child"]
		if !got.Enabled || got.Reason.Code != "condition_match" || got.Reason.ConditionIndex == nil || *got.Reason.ConditionIndex != 0 {
			t.Errorf("child = %+v", got)
		}
	})

	t.Run("a dependency on a flag that is off is no_condition_match", func(t *testing.T) {
		got := eval(flagWith(1, "base", true, off, false), flagWith(2, "child", true, dependsOn("1", true), false))["child"]
		if got.Enabled || got.Reason.Code != "no_condition_match" {
			t.Errorf("child = %+v", got)
		}
	})

	t.Run("the dependency is read by id, and a number key works", func(t *testing.T) {
		child := flagWith(2, "child", true, `{"groups":[{"properties":[{"key":1,"type":"flag","operator":"flag_evaluates_to","value":true}],"rollout_percentage":100}]}`, false)
		if got := eval(flagWith(1, "base", true, on, false), child)["child"]; !got.Enabled {
			t.Errorf("numeric key: %+v", got)
		}
	})

	t.Run("true matches a variant, a string matches that variant, false matches off (inference)", func(t *testing.T) {
		base := flagWith(1, "base", true, variant, false)
		for name, c := range map[string]struct {
			value any
			want  bool
		}{
			"true on a variant":      {true, true},
			"the variant key":        {"only", true},
			"a different variant":    {"other", false},
			"the variant in caps":    {"ONLY", false},
			"false against a served": {false, false},
		} {
			got := eval(base, flagWith(2, "child", true, dependsOn("1", c.value), false))["child"]
			if got.Enabled != c.want {
				t.Errorf("%s: child enabled = %v, want %v", name, got.Enabled, c.want)
			}
		}
		if got := eval(flagWith(1, "base", true, off, false), flagWith(2, "child", true, dependsOn("1", false), false))["child"]; !got.Enabled {
			t.Errorf("false against an off flag should match, got %+v", got)
		}
	})

	t.Run("an inactive, soft-deleted or unknown dependency does not match true (inference)", func(t *testing.T) {
		for name, dep := range map[string]store.FeatureFlag{
			"inactive":     flagWith(1, "base", false, on, false),
			"soft-deleted": flagWith(1, "base", true, on, true),
		} {
			if got := eval(dep, flagWith(2, "child", true, dependsOn("1", true), false))["child"]; got.Enabled {
				t.Errorf("%s dependency matched: %+v", name, got)
			}
		}
		if got := eval(flagWith(2, "child", true, dependsOn("99", true), false))["child"]; got.Enabled {
			t.Errorf("unknown dependency matched: %+v", got)
		}
	})

	t.Run("a chain is evaluated through (inference)", func(t *testing.T) {
		got := eval(
			flagWith(1, "a", true, on, false),
			flagWith(2, "b", true, dependsOn("1", true), false),
			flagWith(3, "c", true, dependsOn("2", true), false),
		)
		if !got["c"].Enabled {
			t.Errorf("c = %+v", got["c"])
		}
	})

	t.Run("a cycle terminates and does not match (inference)", func(t *testing.T) {
		got := eval(
			flagWith(1, "a", true, dependsOn("2", true), false),
			flagWith(2, "b", true, dependsOn("1", true), false),
			flagWith(3, "self", true, dependsOn("3", true), false),
		)
		for _, k := range []string{"a", "b", "self"} {
			if got[k].Enabled {
				t.Errorf("%s matched through a cycle: %+v", k, got[k])
			}
		}
	})

	t.Run("every flag on a false-valued cycle fails, whichever is evaluated first (inference)", func(t *testing.T) {
		got := eval(
			flagWith(1, "a", true, dependsOn("2", false), false),
			flagWith(2, "b", true, dependsOn("1", false), false),
			flagWith(3, "self", true, dependsOn("3", false), false),
			flagWith(4, "into", true, dependsOn("1", false), false),
		)
		for _, k := range []string{"a", "b", "self", "into"} {
			if got[k].Enabled {
				t.Errorf("%s matched through a cycle: %+v", k, got[k])
			}
		}
	})

	t.Run("a dependency without the flag_evaluates_to operator does not match", func(t *testing.T) {
		child := flagWith(2, "child", true, `{"groups":[{"properties":[{"key":"1","type":"flag","value":true}],"rollout_percentage":100}]}`, false)
		if got := eval(flagWith(1, "base", true, on, false), child)["child"]; got.Enabled {
			t.Errorf("missing operator matched: %+v", got)
		}
	})

	t.Run("a flag-type property evaluated with no flags never matches", func(t *testing.T) {
		if matchAllProperties([]map[string]any{mustMap(depProp("1", true))}, nil) {
			t.Errorf("a dependency matched with no flag set")
		}
	})
}
