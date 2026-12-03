package api

import (
	"strconv"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// flagEnv holds the flags one evaluation can see, by id, so a flag-type
// property (a flag dependency) can evaluate the flag it names. cyclic holds
// the flags whose dependencies lead into a cycle: a dependency on one of them
// does not match, so every flag on a cycle fails whichever flag is evaluated
// first and whatever value it asks for.
type flagEnv struct {
	byID   map[int]store.FeatureFlag
	cyclic map[int]bool
}

// newFlagEnv indexes the flags that are not soft-deleted by id and marks the
// ones that reach a cycle through their flag-type properties.
func newFlagEnv(flags map[string]store.FeatureFlag) *flagEnv {
	env := &flagEnv{byID: make(map[int]store.FeatureFlag, len(flags)), cyclic: map[int]bool{}}
	for _, f := range flags {
		if !f.Deleted {
			env.byID[f.ID] = f
		}
	}
	visiting, done := map[int]bool{}, map[int]bool{}
	for id := range env.byID {
		env.reachesCycle(id, visiting, done)
	}
	return env
}

// reachesCycle is a depth-first walk of the dependency edges: a flag reached
// again while it is still being walked is on a cycle, and so is every flag
// that leads to one.
func (env *flagEnv) reachesCycle(id int, visiting, done map[int]bool) bool {
	if visiting[id] {
		return true
	}
	if done[id] {
		return env.cyclic[id]
	}
	visiting[id] = true
	for _, dep := range flagDependencies(env.byID[id]) {
		if _, ok := env.byID[dep]; ok && env.reachesCycle(dep, visiting, done) {
			env.cyclic[id] = true
		}
	}
	delete(visiting, id)
	done[id] = true
	return env.cyclic[id]
}

// flagDependencies lists the flag ids a flag's flag-type properties name.
func flagDependencies(f store.FeatureFlag) []int {
	if f.Filters == nil {
		return nil
	}
	var ids []int
	for _, g := range decodeFilters(f.Filters).Groups {
		for _, p := range g.Properties {
			if t, _ := p["type"].(string); t != "flag" {
				continue
			}
			if id, ok := flagID(p["key"]); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// matchFlagDependency evaluates a flag-type property {type: "flag", key: the
// dependency's flag id, operator: "flag_evaluates_to", value}. Observed on
// 2026-12-02 (ph-br-024): a dependency on a flag that evaluates true is true
// (condition_match, index 0), and a dependency that does not is
// no_condition_match.
//
// INFERENCE, not observed, each declared in divergences.json: value true
// matches a dependency that serves a boolean true or any variant; value false
// matches one that does not match; a string value matches that variant
// exactly; an inactive dependency evaluates false; a dependency that is
// soft-deleted or not found never matches; a chain is evaluated through; a
// dependency on a flag that is on or leads into a cycle does not match.
func (env *flagEnv) matchFlagDependency(prop map[string]any, bucketingID string, person map[string]any) bool {
	if env == nil {
		return false
	}
	if op, _ := prop["operator"].(string); op != "flag_evaluates_to" {
		return false
	}
	id, ok := flagID(prop["key"])
	if !ok {
		return false
	}
	dep, found := env.byID[id]
	if !found || env.cyclic[id] {
		return false
	}
	res := env.evaluateFlag(dep, bucketingID, person)

	switch want := prop["value"].(type) {
	case bool:
		return res.Enabled == want
	case string:
		return res.Variant != nil && *res.Variant == want
	}
	return false
}

// flagID reads a flag id from a property key, which PostHog sends as a string
// ("1173825", observed). INFERENCE: a number is accepted too, because a seeded
// flag may carry the id as one.
func flagID(v any) (int, bool) {
	switch t := v.(type) {
	case string:
		n, err := strconv.Atoi(t)
		return n, err == nil
	case float64:
		return int(t), t == float64(int(t))
	case int:
		return t, true
	}
	return 0, false
}
