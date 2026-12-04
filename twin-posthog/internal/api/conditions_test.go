package api

import (
	"encoding/json"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

func prop(key, op string, value any) map[string]any {
	return map[string]any{"key": key, "operator": op, "value": value, "type": "person"}
}

func filtersFrom(t *testing.T, raw string) store.FeatureFlagFilters {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("bad filters json: %v", err)
	}
	return decodeFilters(m)
}

// TestConditions holds flag condition matching (D9, condition half) against
// the operators the posthog-go source (read at v1.12.5; the build now targets v1.44.1) implements and the
// per-flag reason the vendor answers (ph-br-010, observed 2026-11-16:
// condition_match "Matched condition set N", no_condition_match "No matching
// condition set"). Case handling of exact and is_not on an absent property
// were observed on 2026-12-02 (ph-br-024), and so were the reason on a miss,
// out_of_rollout_bound and no_group_type (ph-br-023), and a follow-up probe
// the same day showed out_of_rollout_bound outranking a later set's
// no_condition_match; numeric strings, is_not_set on an absent key and the
// index reported when several sets are out of rollout are INFERENCE.
func TestConditions(t *testing.T) {
	t.Run("operators", func(t *testing.T) {
		person := map[string]any{
			"email": "Ada@Example.com",
			"plan":  "pro",
			"age":   float64(30),
			"score": "7.5",
			"empty": nil,
			"obj":   map[string]any{"a": float64(1)},
			"tags":  []any{"x"},
		}
		for _, tc := range []struct {
			name string
			p    map[string]any
			want bool
		}{
			{"exact equal", prop("plan", "exact", "pro"), true},
			{"exact differs", prop("plan", "exact", "free"), false},
			{"exact ignores case (ph-br-024)", prop("plan", "exact", "Pro"), true},
			{"exact ignores case in the user's value", prop("email", "exact", "ada@example.com"), true},
			{"exact list ignores case (ph-br-024)", prop("plan", "exact", []any{"free", "PRO"}), true},
			{"exact still needs the same text", prop("plan", "exact", "pr"), false},
			{"exact list matches any member", prop("plan", "exact", []any{"free", "pro"}), true},
			{"exact list with no member", prop("plan", "exact", []any{"free", "team"}), false},
			{"exact is the default operator", map[string]any{"key": "plan", "value": "pro"}, true},
			{"is_not differs", prop("plan", "is_not", "free"), true},
			{"is_not equal", prop("plan", "is_not", "pro"), false},
			{"is_not mirrors exact on case (inference)", prop("plan", "is_not", "PRO"), false},
			{"is_not list holding the value", prop("plan", "is_not", []any{"pro"}), false},
			{"is_set on a present key", prop("plan", "is_set", nil), true},
			{"is_set on an absent key", prop("missing", "is_set", nil), false},
			{"is_not_set on an absent key", prop("missing", "is_not_set", nil), true},
			{"is_not_set on a present key", prop("plan", "is_not_set", nil), false},
			{"icontains ignores case", prop("email", "icontains", "EXAMPLE"), true},
			{"icontains miss", prop("email", "icontains", "other"), false},
			{"not_icontains miss", prop("email", "not_icontains", "other"), true},
			{"not_icontains hit", prop("email", "not_icontains", "example"), false},
			{"regex hit", prop("email", "regex", `@Example\.com$`), true},
			{"regex is case sensitive", prop("email", "regex", `@example\.com$`), false},
			{"regex miss", prop("email", "regex", `^zzz`), false},
			{"invalid regex never matches", prop("email", "regex", `(`), false},
			{"not_regex miss is a match", prop("email", "not_regex", `^zzz`), true},
			{"not_regex hit is not", prop("email", "not_regex", `Example`), false},
			{"gt true", prop("age", "gt", float64(18)), true},
			{"gt equal is false", prop("age", "gt", float64(30)), false},
			{"gte equal", prop("age", "gte", float64(30)), true},
			{"lt true", prop("age", "lt", float64(40)), true},
			{"lte equal", prop("age", "lte", float64(30)), true},
			{"lte over", prop("age", "lte", float64(29)), false},
			{"numeric string actual compares as a number", prop("score", "gt", float64(7)), true},
			{"numeric string wanted compares as a number", prop("age", "gt", "18"), true},
			{"non-numeric string does not order", prop("plan", "gt", float64(1)), false},
			{"absent key never matches exact", prop("missing", "exact", "x"), false},
			{"absent key matches is_not (ph-br-024)", prop("missing", "is_not", "x"), true},
			{"absent key never matches not_icontains (inference)", prop("missing", "not_icontains", "x"), false},
			{"absent key never matches not_regex (inference)", prop("missing", "not_regex", "x"), false},
			{"unknown operator never matches", prop("plan", "semver_gt", "1.0.0"), false},
			{"exact object against object never matches", prop("obj", "exact", map[string]any{"a": float64(1)}), false},
			{"exact nested list against list never matches", prop("tags", "exact", []any{[]any{"x"}}), false},
			{"is_not object against object is a match", prop("obj", "is_not", map[string]any{"a": float64(1)}), true},
			{"cohort property is not matched", map[string]any{"key": "id", "type": "cohort", "value": 1}, false},
			{"flag property is not matched", map[string]any{"key": "other", "type": "flag", "value": true}, false},
		} {
			if got := matchProperty(tc.p, person); got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("a set with no properties and no rollout matches everyone", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[{"properties":[]}]}`)
		out := evaluateConditions("flag", f, "anyone", nil)
		if !out.Matched || out.Reason.Code != "condition_match" || out.Reason.Description != "Matched condition set 1" {
			t.Fatalf("outcome %+v", out)
		}
		if out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 0 {
			t.Errorf("condition_index = %v, want 0", out.Reason.ConditionIndex)
		}
	})

	t.Run("sets are OR-ed in order and the first match wins", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[
			{"properties":[{"key":"plan","operator":"exact","value":"team","type":"person"}]},
			{"properties":[{"key":"plan","operator":"exact","value":"pro","type":"person"}]},
			{"properties":[]}]}`)
		out := evaluateConditions("flag", f, "u", map[string]any{"plan": "pro"})
		if !out.Matched || *out.Reason.ConditionIndex != 1 || out.Reason.Description != "Matched condition set 2" {
			t.Errorf("second set should win: %+v", out.Reason)
		}
		out = evaluateConditions("flag", f, "u", map[string]any{"plan": "free"})
		if !out.Matched || *out.Reason.ConditionIndex != 2 {
			t.Errorf("catch-all third set should win: %+v", out.Reason)
		}
	})

	t.Run("all properties in a set must match", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[{"properties":[
			{"key":"plan","operator":"exact","value":"pro","type":"person"},
			{"key":"age","operator":"gte","value":18,"type":"person"}]}]}`)
		if out := evaluateConditions("flag", f, "u", map[string]any{"plan": "pro", "age": float64(20)}); !out.Matched {
			t.Errorf("both properties match, got %+v", out.Reason)
		}
		out := evaluateConditions("flag", f, "u", map[string]any{"plan": "pro", "age": float64(10)})
		if out.Matched || out.Reason.Code != "no_condition_match" || out.Reason.Description != "No matching condition set" {
			t.Errorf("one property fails, got %+v", out)
		}
		if out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 0 {
			t.Errorf("a one-set miss carries condition_index 0, got %v", out.Reason.ConditionIndex)
		}
	})

	t.Run("rollout uses the bucketing hash", func(t *testing.T) {
		// holdout-/some_distinct_id hashes to 0.0866...; test-identifier to 0.7496...
		f := filtersFrom(t, `{"groups":[{"properties":[],"rollout_percentage":10}]}`)
		if !evaluateConditions("holdout-", f, "some_distinct_id", nil).Matched {
			t.Errorf("hash 0.0866 is inside a 10%% rollout")
		}
		if evaluateConditions("holdout-", f, "test-identifier", nil).Matched {
			t.Errorf("hash 0.7496 is outside a 10%% rollout")
		}
		zero := filtersFrom(t, `{"groups":[{"properties":[],"rollout_percentage":0}]}`)
		if evaluateConditions("holdout-", zero, "some_distinct_id", nil).Matched {
			t.Errorf("a 0%% rollout matches nobody")
		}
	})

	t.Run("a miss reports the set whose way of missing ranks highest (ph-br-023)", func(t *testing.T) {
		pro := `{"properties":[{"key":"plan","operator":"exact","value":"pro","type":"person"}]`
		two := filtersFrom(t, `{"groups":[`+pro+`},`+pro+`,"rollout_percentage":100}]}`)
		out := evaluateConditions("f", two, "u", map[string]any{"plan": "free"})
		if out.Matched || out.Reason.Code != "no_condition_match" || out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 1 {
			t.Errorf("two sets, both miss on properties: %+v", out.Reason)
		}
		// A match on properties that the rollout excludes is out_of_rollout_bound.
		zero := filtersFrom(t, `{"groups":[`+pro+`,"rollout_percentage":0}]}`)
		out = evaluateConditions("f", zero, "u", map[string]any{"plan": "pro"})
		if out.Matched || out.Reason.Code != "out_of_rollout_bound" || out.Reason.Description != "Out of rollout bound" ||
			out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 0 {
			t.Errorf("0 percent rollout: %+v", out.Reason)
		}
		// Properties that miss are no_condition_match whatever the rollout.
		out = evaluateConditions("f", zero, "u", map[string]any{"plan": "free"})
		if out.Reason.Code != "no_condition_match" {
			t.Errorf("properties miss: %+v", out.Reason)
		}
		// Observed (follow-up probe 2026-12-02): out_of_rollout_bound outranks a
		// later set's no_condition_match and keeps its own index.
		team := `{"properties":[{"key":"plan","operator":"exact","value":"team","type":"person"}],"rollout_percentage":100}`
		mixed := filtersFrom(t, `{"groups":[`+pro+`,"rollout_percentage":0},`+team+`]}`)
		out = evaluateConditions("f", mixed, "u", map[string]any{"plan": "pro"})
		if out.Reason.Code != "out_of_rollout_bound" || out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 0 {
			t.Errorf("mixed sets: %+v", out.Reason)
		}
		// The order of the sets does not change which way of missing wins.
		reversed := filtersFrom(t, `{"groups":[`+team+`,`+pro+`,"rollout_percentage":0}]}`)
		out = evaluateConditions("f", reversed, "u", map[string]any{"plan": "pro"})
		if out.Reason.Code != "out_of_rollout_bound" || out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 1 {
			t.Errorf("mixed sets, rollout miss last: %+v", out.Reason)
		}
		// INFERENCE: with several sets out of rollout, the later set's index is
		// reported, as it is for several no_condition_match sets.
		bothOut := filtersFrom(t, `{"groups":[`+pro+`,"rollout_percentage":0},`+pro+`,"rollout_percentage":0},`+team+`]}`)
		out = evaluateConditions("f", bothOut, "u", map[string]any{"plan": "pro"})
		if out.Reason.Code != "out_of_rollout_bound" || out.Reason.ConditionIndex == nil || *out.Reason.ConditionIndex != 1 {
			t.Errorf("two sets out of rollout: %+v", out.Reason)
		}
	})

	t.Run("a property match does not skip the rollout", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[{"properties":[{"key":"plan","operator":"exact","value":"pro","type":"person"}],"rollout_percentage":10}]}`)
		if evaluateConditions("holdout-", f, "test-identifier", map[string]any{"plan": "pro"}).Matched {
			t.Errorf("property matches but the id is outside the rollout")
		}
	})

	t.Run("no sets and an empty filters object answer no_group_type (ph-br-023)", func(t *testing.T) {
		for _, raw := range []string{`{}`, `{"groups":[]}`} {
			out := evaluateConditions("f", filtersFrom(t, raw), "u", nil)
			if out.Matched || out.Reason.Code != "no_group_type" || out.Reason.Description != "No group type" || out.Reason.ConditionIndex != nil {
				t.Errorf("%s: %+v", raw, out)
			}
		}
		if out := evaluateConditions("f", decodeFilters(nil), "u", nil); out.Matched {
			t.Errorf("nil filters matched")
		}
	})

	t.Run("group-aggregated sets are not matched", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[{"properties":[],"aggregation_group_type_index":0}]}`)
		if evaluateConditions("f", f, "u", nil).Matched {
			t.Errorf("a group-aggregated set matched a person")
		}
		f = filtersFrom(t, `{"aggregation_group_type_index":0,"groups":[{"properties":[],"rollout_percentage":100}]}`)
		if out := evaluateConditions("f", f, "u", nil); out.Matched || out.Reason.Code != "no_condition_match" {
			t.Errorf("a flag aggregated by group matched a person: %+v", out)
		}
	})

	t.Run("payloads given as objects do not break the decode", func(t *testing.T) {
		f := filtersFrom(t, `{"groups":[{"properties":[]}],"payloads":{"true":{"x":1}}}`)
		if !evaluateConditions("f", f, "u", nil).Matched {
			t.Errorf("object payloads broke the condition decode")
		}
	})
}
