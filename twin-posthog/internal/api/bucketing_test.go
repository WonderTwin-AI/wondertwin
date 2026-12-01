package api

import (
	"fmt"
	"math"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// TestBucketing holds the flag bucketing hash (D9, bucketing half) against
// vectors from the pinned posthog-go v1.12.5 source (featureflags_test.go,
// TestCalculateHash), which the same function reproduces on the vendor
// (ph-br-006, observed on 20 distinct ids).
func TestBucketing(t *testing.T) {
	t.Run("hash matches the SDK's known vectors", func(t *testing.T) {
		for _, tc := range []struct {
			key, id string
			want    float64
		}{
			{"holdout-", "some_distinct_id", 0.0866397292395582},
			{"holdout-", "test-identifier", 0.7496340887209227},
			{"holdout-", "example_id", 0.8691395133214396},
			{"holdout-", "example_id2", 0.8442736553863017},
		} {
			got := flagHash(tc.key, tc.id, "")
			if math.Abs(got-tc.want) > 0.000001 {
				t.Errorf("flagHash(%q, %q) = %.16f, want %.16f", tc.key, tc.id, got, tc.want)
			}
		}
	})

	t.Run("hash is deterministic, in range, and the salt changes it", func(t *testing.T) {
		a := flagHash("flag", "user", "")
		if a != flagHash("flag", "user", "") {
			t.Errorf("same input gave two hashes")
		}
		if a < 0 || a > 1 {
			t.Errorf("hash %v out of [0, 1]", a)
		}
		if a == flagHash("flag", "user", variantSalt) {
			t.Errorf("the variant salt did not change the hash")
		}
		if a == flagHash("flag2", "user", "") || a == flagHash("flag", "user2", "") {
			t.Errorf("a different key or id gave the same hash")
		}
	})

	t.Run("rollout matches when the hash is at or below the percentage", func(t *testing.T) {
		// holdout-/some_distinct_id hashes to 0.0866...; test-identifier to 0.7496...
		pct := func(v float64) *float64 { return &v }
		for _, tc := range []struct {
			name string
			id   string
			pct  *float64
			want bool
		}{
			{"nil percentage is 100%", "test-identifier", nil, true},
			{"100% matches", "test-identifier", pct(100), true},
			{"0% matches nobody", "some_distinct_id", pct(0), false},
			{"inside 10%", "some_distinct_id", pct(10), true},
			{"outside 10%", "test-identifier", pct(10), false},
			{"inside 75%", "test-identifier", pct(75), true},
			{"just below the hash", "test-identifier", pct(74.9), false},
		} {
			if got := inRollout("holdout-", tc.id, tc.pct); got != tc.want {
				t.Errorf("%s: inRollout = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("a 50 percent rollout splits ids near half", func(t *testing.T) {
		half := 50.0
		in := 0
		for i := 0; i < 2000; i++ {
			if inRollout("split", fmt.Sprintf("user-%d", i), &half) {
				in++
			}
		}
		if in < 900 || in > 1100 {
			t.Errorf("%d of 2000 ids in a 50%% rollout, want about 1000", in)
		}
	})

	t.Run("variants follow cumulative rollout over the salted hash", func(t *testing.T) {
		variants := []store.FlagVariant{{Key: "control", RolloutPercentage: 50}, {Key: "test", RolloutPercentage: 50}}
		counts := map[string]int{}
		for i := 0; i < 2000; i++ {
			id := fmt.Sprintf("user-%d", i)
			v, ok := pickVariant("exp", id, variants)
			if !ok {
				t.Fatalf("no variant for %s with percentages summing to 100", id)
			}
			counts[v]++
			// The choice follows the hash: below 0.5 is control.
			want := "test"
			if flagHash("exp", id, variantSalt) < 0.5 {
				want = "control"
			}
			if v != want {
				t.Fatalf("%s got %s, want %s", id, v, want)
			}
		}
		if counts["control"] < 900 || counts["control"] > 1100 {
			t.Errorf("control %d of 2000, want about 1000", counts["control"])
		}
	})

	t.Run("variant edge cases", func(t *testing.T) {
		if _, ok := pickVariant("k", "u", nil); ok {
			t.Errorf("no variants must report no variant")
		}
		// percentages summing to 0 never pick a variant
		if _, ok := pickVariant("k", "u", []store.FlagVariant{{Key: "a", RolloutPercentage: 0}}); ok {
			t.Errorf("a 0%% variant must not be picked")
		}
		// a single 100% variant is always picked
		for i := 0; i < 50; i++ {
			if v, ok := pickVariant("k", fmt.Sprintf("u%d", i), []store.FlagVariant{{Key: "only", RolloutPercentage: 100}}); !ok || v != "only" {
				t.Fatalf("a 100%% variant was not picked: %q %v", v, ok)
			}
		}
	})
}
