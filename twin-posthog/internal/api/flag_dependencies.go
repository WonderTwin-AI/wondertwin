package api

import (
	"strconv"
	"strings"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// flagEnv holds the flags one evaluation can see, by id, so a flag-type
// property (a flag dependency) can evaluate the flag it names. visiting holds
// the flags being evaluated up the chain: a dependency that leads back to one
// of them is a cycle and does not match.
type flagEnv struct {
	byID     map[int]store.FeatureFlag
	visiting map[int]bool
}

// newFlagEnv indexes the flags that are not soft-deleted by id.
func newFlagEnv(flags map[string]store.FeatureFlag) *flagEnv {
	env := &flagEnv{byID: make(map[int]store.FeatureFlag, len(flags)), visiting: map[int]bool{}}
	for _, f := range flags {
		if !f.Deleted {
			env.byID[f.ID] = f
		}
	}
	return env
}

// matchFlagDependency evaluates a flag-type property {type: "flag", key: the
// dependency's flag id, operator: "flag_evaluates_to", value}. Observed on
// 2026-12-02 (ph-br-024): a dependency on a flag that evaluates true is true
// (condition_match, index 0), and a dependency that does not is
// no_condition_match.
//
// INFERENCE, not observed, each declared in divergences.json: value true
// matches a dependency that serves a boolean true or any variant; value false
// matches one that does not match; a string value matches that variant; an
// inactive dependency evaluates false; a dependency that is soft-deleted or
// not found never matches; a chain is evaluated through; a cycle does not
// match.
func (env *flagEnv) matchFlagDependency(prop map[string]any, bucketingID string, person map[string]any) bool {
	if env == nil {
		return false
	}
	if op, _ := prop["operator"].(string); op != "" && op != "flag_evaluates_to" {
		return false
	}
	id, ok := flagID(prop["key"])
	if !ok {
		return false
	}
	dep, found := env.byID[id]
	if !found || env.visiting[id] {
		return false
	}
	res := env.evaluateFlag(dep, bucketingID, person)

	switch want := prop["value"].(type) {
	case bool:
		return res.Enabled == want
	case string:
		return res.Variant != nil && strings.EqualFold(*res.Variant, want)
	}
	return false
}

// flagID reads a flag id from a property key, which PostHog sends as a string
// ("1173825") and a seeded flag may carry as a number.
func flagID(v any) (int, bool) {
	switch t := v.(type) {
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	case float64:
		return int(t), t == float64(int(t))
	case int:
		return t, true
	}
	return 0, false
}
