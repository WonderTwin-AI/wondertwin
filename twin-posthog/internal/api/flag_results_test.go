package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// asJSON round-trips a value through JSON, so a test sees what a client
// would: numbers as float64, nil as null.
func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return m
}

func newFlag(key string, filters string) store.FeatureFlag {
	f := store.FeatureFlag{Key: key, Name: key + " name", Enabled: true, ID: 7, Version: 3}
	if filters != "" {
		if err := json.Unmarshal([]byte(filters), &f.Filters); err != nil {
			panic(err)
		}
	}
	return f
}

// idWithVariantHash finds a distinct id whose variant-salted hash for a flag lands in
// [lo, hi), so a variant test does not depend on a hard-coded id.
func idWithVariantHash(t *testing.T, key string, lo, hi float64) string {
	t.Helper()
	for i := 0; i < 5000; i++ {
		id := "user-" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26))
		if h := flagHash(key, id, variantSalt); h >= lo && h < hi {
			return id
		}
	}
	t.Fatalf("no id with hash in [%v, %v)", lo, hi)
	return ""
}

// TestEvaluationResults holds the answer shapes built from one evaluation
// (D1, result half). The v2 entry {key, enabled, variant, reason, metadata},
// the v4 entry {key, value, reason, metadata with config_version and
// variant_key} and the reasons condition_match and no_condition_match were
// observed on 2026-11-16 (ph-br-005, ph-br-010). The config_version value, has_experiment, and the legacy map's coverage are
// INFERENCE.
func TestEvaluationResults(t *testing.T) {
	all := `{"groups":[{"properties":[],"rollout_percentage":100}]}`

	t.Run("a boolean flag the user is in", func(t *testing.T) {
		r := evaluateFlag(newFlag("beta", all), "u1", nil)
		got := asJSON(t, r.v2())
		want := map[string]any{
			"key": "beta", "enabled": true, "variant": nil,
			"reason":   map[string]any{"code": "condition_match", "condition_index": float64(0), "description": "Matched condition set 1"},
			"metadata": map[string]any{"id": float64(7), "version": float64(3), "description": nil, "payload": nil, "has_experiment": false},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("v2 entry\n got %v\nwant %v", got, want)
		}
		v4 := asJSON(t, r.v4())
		if v4["value"] != true {
			t.Errorf("v4 value = %v, want true", v4["value"])
		}
		meta := v4["metadata"].(map[string]any)
		if meta["config_version"] != float64(1) {
			t.Errorf("config_version = %v, want 1", meta["config_version"])
		}
		if _, ok := meta["variant_key"]; ok {
			t.Errorf("a boolean flag has no variant_key: %v", meta)
		}
		if _, ok := v4["enabled"]; ok {
			t.Errorf("v4 entry has no enabled field: %v", v4)
		}
	})

	t.Run("a miss answers no_condition_match with the last set's index (ph-br-023)", func(t *testing.T) {
		f := newFlag("pro-only", `{"groups":[{"properties":[{"key":"plan","value":"pro","operator":"exact","type":"person"}],"rollout_percentage":100}]}`)
		r := evaluateFlag(f, "u1", map[string]any{"plan": "free"})
		got := asJSON(t, r.v2())
		if got["enabled"] != false || got["variant"] != nil {
			t.Errorf("enabled=%v variant=%v, want false and null", got["enabled"], got["variant"])
		}
		reason := got["reason"].(map[string]any)
		if reason["code"] != "no_condition_match" || reason["condition_index"] != float64(0) || reason["description"] != "No matching condition set" {
			t.Errorf("reason = %v", reason)
		}
		if v := asJSON(t, r.v4())["value"]; v != false {
			t.Errorf("v4 value = %v, want false", v)
		}
	})

	t.Run("the condition index names the set that matched", func(t *testing.T) {
		f := newFlag("two-sets", `{"groups":[{"properties":[{"key":"plan","value":"pro","operator":"exact","type":"person"}],"rollout_percentage":100},{"properties":[],"rollout_percentage":100}]}`)
		reason := asJSON(t, evaluateFlag(f, "u1", map[string]any{"plan": "free"}).v2())["reason"].(map[string]any)
		if reason["condition_index"] != float64(1) || reason["description"] != "Matched condition set 2" {
			t.Errorf("reason = %v, want set 2 at index 1", reason)
		}
	})

	t.Run("a multivariate flag serves the variant the hash picks", func(t *testing.T) {
		filters := `{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"control","rollout_percentage":50},{"key":"test","rollout_percentage":50}]}}`
		for _, c := range []struct {
			lo, hi float64
			want   string
		}{{0, 0.5, "control"}, {0.5, 1.0000001, "test"}} {
			id := idWithVariantHash(t, "exp", c.lo, c.hi)
			r := evaluateFlag(newFlag("exp", filters), id, nil)
			v2 := asJSON(t, r.v2())
			if v2["enabled"] != true || v2["variant"] != c.want {
				t.Errorf("id %s: enabled=%v variant=%v, want true and %s", id, v2["enabled"], v2["variant"], c.want)
			}
			v4 := asJSON(t, r.v4())
			if v4["value"] != c.want || v4["metadata"].(map[string]any)["variant_key"] != c.want {
				t.Errorf("id %s: v4 value=%v variant_key=%v, want %s", id, v4["value"], v4["metadata"], c.want)
			}
		}
	})

	t.Run("a condition set's variant override wins when the flag has that variant", func(t *testing.T) {
		filters := `{"groups":[{"properties":[],"rollout_percentage":100,"variant":"test"}],"multivariate":{"variants":[{"key":"control","rollout_percentage":100},{"key":"test","rollout_percentage":0}]}}`
		if v := asJSON(t, evaluateFlag(newFlag("exp", filters), "anyone", nil).v2())["variant"]; v != "test" {
			t.Errorf("variant = %v, want the override test", v)
		}
		unknown := `{"groups":[{"properties":[],"rollout_percentage":100,"variant":"nope"}],"multivariate":{"variants":[{"key":"control","rollout_percentage":100}]}}`
		if v := asJSON(t, evaluateFlag(newFlag("exp", unknown), "anyone", nil).v2())["variant"]; v != "control" {
			t.Errorf("variant = %v, want control when the override names no variant", v)
		}
	})

	t.Run("payloads come back as JSON strings keyed by the value served", func(t *testing.T) {
		boolean := newFlag("cfg", `{"groups":[{"properties":[],"rollout_percentage":100}],"payloads":{"true":{"limit":5}}}`)
		if p := asJSON(t, evaluateFlag(boolean, "u", nil).v2())["metadata"].(map[string]any)["payload"]; p != `{"limit":5}` {
			t.Errorf("object payload = %v, want the JSON string", p)
		}
		multi := newFlag("cfg", `{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]},"payloads":{"only":"{\"x\":1}","other":"unused"}}`)
		if p := asJSON(t, evaluateFlag(multi, "u", nil).v2())["metadata"].(map[string]any)["payload"]; p != `{"x":1}` {
			t.Errorf("string payload = %v, want it passed through", p)
		}
		miss := newFlag("cfg", `{"groups":[{"properties":[{"key":"a","value":"b","operator":"exact","type":"person"}],"rollout_percentage":100}],"payloads":{"true":"x"}}`)
		if p := asJSON(t, evaluateFlag(miss, "u", nil).v2())["metadata"].(map[string]any)["payload"]; p != nil {
			t.Errorf("a miss carries payload %v, want null", p)
		}
	})

	t.Run("an inactive flag is left out of the answer (ph-br-023)", func(t *testing.T) {
		f := newFlag("off", all)
		f.Enabled = false
		on := newFlag("on", all)
		results := evaluateFlags(map[string]store.FeatureFlag{"off": f, "on": on}, nil, "u", nil)
		if len(results) != 1 || results[0].Key != "on" {
			t.Fatalf("results = %+v, want only the active flag", results)
		}
		if _, listed := flagsV2(results)["off"]; listed {
			t.Errorf("an inactive flag is in the v2 map")
		}
		if _, listed := flagsV4(results)["off"]; listed {
			t.Errorf("an inactive flag is in the v4 map")
		}
		if legacy, _ := legacyFlags(results); legacy["off"] != nil {
			t.Errorf("an inactive flag is in the legacy map: %v", legacy)
		}
	})

	t.Run("metadata.description is null even for a named flag (ph-br-023)", func(t *testing.T) {
		f := newFlag("named", all)
		f.Name = "a human name"
		r := evaluateFlag(f, "u", nil)
		for shape, m := range map[string]map[string]any{"v2": asJSON(t, r.v2()), "v4": asJSON(t, r.v4())} {
			if d, has := m["metadata"].(map[string]any)["description"]; !has || d != nil {
				t.Errorf("%s description = %v, want null", shape, d)
			}
		}
	})

	t.Run("a flag seeded through the admin plane evaluates to its switch, variant and payload", func(t *testing.T) {
		f := store.FeatureFlag{Key: "seeded", Enabled: true, Variant: "blue", Payload: `{"c":1}`}
		got := asJSON(t, evaluateFlag(f, "u", nil).v2())
		if got["enabled"] != true || got["variant"] != "blue" || got["metadata"].(map[string]any)["payload"] != `{"c":1}` {
			t.Errorf("entry = %v", got)
		}
	})

	t.Run("a flag created with empty filters matches no one, before and after a state round trip", func(t *testing.T) {
		s := store.New()
		twin := twincore.New(&twincore.Config{Name: "twin-posthog-test"})
		NewHandler(s, twin.Middleware()).Routes(twin.Router)
		srv := httptest.NewServer(twin.Router)
		defer srv.Close()
		resp, err := http.Post(srv.URL+"/api/projects/1/feature_flags/", "application/json", strings.NewReader(`{"key":"empty","filters":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create status %d, want 201", resp.StatusCode)
		}
		check := func(stage string, s *store.MemoryStore) {
			f, ok := s.FlagByID(1)
			if !ok {
				t.Fatalf("%s: flag 1 missing", stage)
			}
			got := asJSON(t, evaluateFlag(f, "u", nil).v2())
			if got["enabled"] != false || got["reason"].(map[string]any)["code"] != "no_group_type" {
				t.Errorf("%s: entry = %v, want disabled with no_group_type", stage, got)
			}
		}
		check("created", s)
		raw, err := json.Marshal(s.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		loaded := store.New()
		if err := loaded.LoadState(raw); err != nil {
			t.Fatal(err)
		}
		check("reloaded", loaded)
	})

	t.Run("a seeded flag keeps its seeded evaluation after a state round trip", func(t *testing.T) {
		s := store.New()
		if err := s.LoadState([]byte(`{"feature_flags":{"seeded":{"key":"seeded","enabled":true,"variant":"blue"}}}`)); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(s.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		loaded := store.New()
		if err := loaded.LoadState(raw); err != nil {
			t.Fatal(err)
		}
		got := asJSON(t, evaluateFlag(loaded.GetFeatureFlags()["seeded"], "u", nil).v2())
		if got["enabled"] != true || got["variant"] != "blue" {
			t.Errorf("entry = %v, want enabled with variant blue", got)
		}
	})

	t.Run("the three shapes come from one evaluation and skip deleted flags", func(t *testing.T) {
		flags := map[string]store.FeatureFlag{
			"b-on":  newFlag("b-on", all),
			"a-off": {Key: "a-off", Enabled: false},
			"gone":  {Key: "gone", Enabled: true, Deleted: true},
			"c-var": {Key: "c-var", Enabled: true, Variant: "blue", Payload: "p"},
		}
		results := evaluateFlags(flags, nil, "u", nil)
		var order []string
		for _, r := range results {
			order = append(order, r.Key)
		}
		if !reflect.DeepEqual(order, []string{"b-on", "c-var"}) {
			t.Errorf("order = %v, want key order without the deleted and the inactive flag", order)
		}
		if got := len(flagsV2(results)); got != 2 {
			t.Errorf("v2 map has %d entries, want 2", got)
		}
		v4 := flagsV4(results)
		if entry := asJSON(t, v4["c-var"].(map[string]any)); entry["value"] != "blue" {
			t.Errorf("v4 c-var value = %v, want blue", entry["value"])
		}
		legacy, payloads := legacyFlags(results)
		if !reflect.DeepEqual(legacy, map[string]any{"b-on": true, "c-var": "blue"}) {
			t.Errorf("legacy featureFlags = %v", legacy)
		}
		if !reflect.DeepEqual(payloads, map[string]any{"c-var": "p"}) {
			t.Errorf("legacy featureFlagPayloads = %v, want only flags with a payload the user is in", payloads)
		}
	})
}
