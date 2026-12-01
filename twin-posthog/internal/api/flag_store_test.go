package api_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

func pct(v float64) *float64 { return &v }

// TestFlagStore holds the flag record store (D9, store half) at the level the
// handlers will use it: ids rise from 1, filters round-trip through the state
// export, a soft-deleted flag is kept, survey-targeting flags are stored but
// hidden from the list (ph-br-007), and the flag store joins reset and state.
func TestFlagStore(t *testing.T) {
	filters := map[string]any{
		"groups": []any{
			map[string]any{
				"properties":         []any{map[string]any{"key": "email", "operator": "icontains", "value": "@acme.com", "type": "person"}},
				"rollout_percentage": 50.0,
			},
			map[string]any{"properties": []any{}, "rollout_percentage": 100.0, "variant": "b"},
		},
		"multivariate": map[string]any{"variants": []any{
			map[string]any{"key": "a", "rollout_percentage": 70.0},
			map[string]any{"key": "b", "name": "Beta", "rollout_percentage": 30.0},
		}},
		"payloads":     map[string]any{"b": `{"theme":"dark"}`},
		"super_groups": []any{},
	}

	t.Run("create assigns increasing ids, version 1 and clock times", func(t *testing.T) {
		s := store.New()
		a, err := s.CreateFlag(store.FeatureFlag{Key: "a", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := s.CreateFlag(store.FeatureFlag{Key: "b"})
		c, _ := s.CreateFlag(store.FeatureFlag{Key: "c"})
		if a.ID != 1 || b.ID != 2 || c.ID != 3 {
			t.Errorf("ids = %d, %d, %d, want 1, 2, 3", a.ID, b.ID, c.ID)
		}
		if a.Version != 1 || a.CreatedAt == "" || a.CreatedAt != a.UpdatedAt {
			t.Errorf("version %d, created %q, updated %q", a.Version, a.CreatedAt, a.UpdatedAt)
		}
		got, ok := s.FlagByID(2)
		if !ok || got.Key != "b" {
			t.Errorf("FlagByID(2) = %+v, %v", got, ok)
		}
	})

	t.Run("a duplicate key is refused while the flag is live", func(t *testing.T) {
		s := store.New()
		if _, err := s.CreateFlag(store.FeatureFlag{Key: "dup"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateFlag(store.FeatureFlag{Key: "dup"}); !errors.Is(err, store.ErrFlagKeyTaken) {
			t.Errorf("err = %v, want ErrFlagKeyTaken", err)
		}
	})

	t.Run("filters round-trip through the state export", func(t *testing.T) {
		s := store.New()
		if _, err := s.CreateFlag(store.FeatureFlag{Key: "rich", Enabled: true, Filters: filters}); err != nil {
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
		got, ok := loaded.FlagByID(1)
		if !ok {
			t.Fatal("flag 1 missing after load")
		}
		want, _ := json.Marshal(filters)
		have, _ := json.Marshal(got.Filters)
		if string(want) != string(have) {
			t.Errorf("filters changed:\n got %s\nwant %s", have, want)
		}
	})

	t.Run("typed filters decode the stored object for evaluation", func(t *testing.T) {
		typed, err := store.FeatureFlag{Key: "rich", Filters: filters}.TypedFilters()
		if err != nil {
			t.Fatal(err)
		}
		if len(typed.Groups) != 2 || *typed.Groups[0].RolloutPercentage != *pct(50) || typed.Groups[1].Variant != "b" {
			t.Errorf("groups = %+v", typed.Groups)
		}
		if typed.Multivariate == nil || len(typed.Multivariate.Variants) != 2 || typed.Payloads["b"] != `{"theme":"dark"}` {
			t.Errorf("multivariate or payloads lost: %+v", typed)
		}
		obj, err := store.FeatureFlag{Filters: map[string]any{"payloads": map[string]any{"true": map[string]any{"a": 1.0}}}}.TypedFilters()
		if err != nil || obj.Payloads["true"].(map[string]any)["a"] != 1.0 {
			t.Errorf("object payload = %+v, %v", obj, err)
		}
		if none, err := (store.FeatureFlag{}).TypedFilters(); none != nil || err != nil {
			t.Errorf("no filters = %+v, %v", none, err)
		}
	})

	t.Run("a soft-deleted flag is kept but not listed", func(t *testing.T) {
		s := store.New()
		a, _ := s.CreateFlag(store.FeatureFlag{Key: "keep"})
		_, _ = s.CreateFlag(store.FeatureFlag{Key: "stay"})
		if _, ok := s.SoftDeleteFlag(a.ID); !ok {
			t.Fatal("SoftDeleteFlag found no flag")
		}
		got, ok := s.FlagByID(a.ID)
		if !ok || !got.Deleted {
			t.Errorf("deleted flag = %+v, %v; want kept with Deleted", got, ok)
		}
		if _, held := s.GetFeatureFlags()["keep"]; !held {
			t.Error("GetFeatureFlags dropped the soft-deleted flag")
		}
		list := s.ListFlags()
		if len(list) != 1 || list[0].Key != "stay" {
			t.Errorf("list = %+v, want only stay", list)
		}
		if _, ok := s.SoftDeleteFlag(99); ok {
			t.Error("SoftDeleteFlag(99) reported a flag")
		}
	})

	t.Run("a key held by a deleted flag can be created again with a new id", func(t *testing.T) {
		s := store.New()
		old, _ := s.CreateFlag(store.FeatureFlag{Key: "again"})
		s.SoftDeleteFlag(old.ID)
		fresh, err := s.CreateFlag(store.FeatureFlag{Key: "again"})
		if err != nil || fresh.ID == old.ID || fresh.Deleted {
			t.Errorf("fresh = %+v, %v", fresh, err)
		}
	})

	t.Run("survey-targeting flags are stored and hidden from the list (ph-br-007)", func(t *testing.T) {
		s := store.New()
		_, _ = s.CreateFlag(store.FeatureFlag{Key: "visible"})
		sv, _ := s.CreateFlag(store.FeatureFlag{Key: "survey-targeting-abc", Enabled: true})
		if _, ok := s.FlagByID(sv.ID); !ok {
			t.Error("survey flag not stored")
		}
		if _, ok := s.GetFeatureFlags()["survey-targeting-abc"]; !ok {
			t.Error("evaluation view lost the survey flag")
		}
		for _, f := range s.ListFlags() {
			if f.Key == "survey-targeting-abc" {
				t.Error("survey flag is in the list")
			}
		}
	})

	t.Run("flags seeded in the legacy shape get ids", func(t *testing.T) {
		s := store.New()
		s.SetFeatureFlag(store.FeatureFlag{Key: "legacy", Enabled: true})
		s.SetFeatureFlags([]store.FeatureFlag{{Key: "x"}, {Key: "y"}})
		ids := map[int]bool{}
		for _, f := range s.GetFeatureFlags() {
			if f.ID == 0 || ids[f.ID] {
				t.Errorf("flag %s has id %d (duplicate or zero)", f.Key, f.ID)
			}
			ids[f.ID] = true
		}
		next, _ := s.CreateFlag(store.FeatureFlag{Key: "z"})
		if ids[next.ID] {
			t.Errorf("created flag reused id %d", next.ID)
		}
	})

	t.Run("flags loaded without ids get distinct ids in key order", func(t *testing.T) {
		s := store.New()
		seed := `{"feature_flags":{"b":{"key":"b"},"a":{"key":"a","enabled":true},"c":{"key":"c","id":5}}}`
		if err := s.LoadState([]byte(seed)); err != nil {
			t.Fatal(err)
		}
		flags := s.GetFeatureFlags()
		if flags["a"].ID != 6 || flags["b"].ID != 7 || flags["c"].ID != 5 {
			t.Errorf("ids a=%d b=%d c=%d, want 6, 7, 5", flags["a"].ID, flags["b"].ID, flags["c"].ID)
		}
		if got, ok := s.FlagByID(6); !ok || got.Key != "a" {
			t.Errorf("FlagByID(6) = %+v, %v", got, ok)
		}
		next, _ := s.CreateFlag(store.FeatureFlag{Key: "d"})
		if next.ID != 8 {
			t.Errorf("created flag id = %d, want 8", next.ID)
		}
	})

	t.Run("flags and the id counter join reset and state", func(t *testing.T) {
		s := store.New()
		_, _ = s.CreateFlag(store.FeatureFlag{Key: "one"})
		_, _ = s.CreateFlag(store.FeatureFlag{Key: "two"})
		raw, _ := json.Marshal(s.Snapshot())

		restored := store.New()
		if err := restored.LoadState(raw); err != nil {
			t.Fatal(err)
		}
		three, _ := restored.CreateFlag(store.FeatureFlag{Key: "three"})
		if three.ID != 3 {
			t.Errorf("id after load = %d, want 3 (counter survives state)", three.ID)
		}

		restored.Reset()
		if n := len(restored.GetFeatureFlags()); n != 0 {
			t.Errorf("%d flags after reset", n)
		}
		first, _ := restored.CreateFlag(store.FeatureFlag{Key: "again"})
		if first.ID != 1 {
			t.Errorf("id after reset = %d, want 1", first.ID)
		}
	})

	t.Run("the legacy JSON shape reads back unchanged", func(t *testing.T) {
		raw, _ := json.Marshal(store.FeatureFlag{Key: "k", Enabled: true, Variant: "v", Payload: "{}"})
		if string(raw) != `{"key":"k","enabled":true,"variant":"v","payload":"{}"}` {
			t.Errorf("legacy flag marshals as %s", raw)
		}
	})
}
