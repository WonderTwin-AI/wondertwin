package api

import (
	"encoding/json"
	"sort"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// reasonDisabled is the reason of a flag that is not active. INFERENCE: the
// vendor's code and wording for an inactive flag were not observed; only the
// condition reasons in conditions.go were (ph-br-010, ph-br-023).
const reasonDisabled = "disabled"

// flagResult is the outcome of evaluating one flag for one user. It holds
// everything the three answer shapes need, so /flags v2, /flags v4 and the
// legacy /decide map are all built from one evaluation (ph-br-005).
type flagResult struct {
	Key string
	// Enabled is true when the user is in the flag. Variant is the multivariate
	// variant served, or nil for a boolean flag or a miss.
	Enabled bool
	Variant *string
	Reason  flagReason
	// Metadata fields (ph-br-010).
	ID      int
	Version int
	// Payload is the flag's payload for the value served, as a JSON string,
	// or nil when the flag has none.
	Payload *string
}

// evaluateFlag evaluates one flag for a bucketing id and the user's person
// properties. A flag whose filters are absent (nil) was seeded through the
// admin plane with only an enabled switch, a variant and a payload; it
// evaluates to that, answered as a match of condition set 1 (INFERENCE:
// emulator behaviour, not the vendor's). A flag whose filters are present but
// hold no condition sets matches no one. Otherwise the condition sets decide
// (evaluateConditions), and a matching set serves a variant when the flag is
// multivariate: the set's own variant override when the flag has that
// variant, else the variant the variant-salted hash picks (ph-br-006). The
// reasons are the observed ones; a flag that is not active answers disabled
// without evaluating (INFERENCE).
func evaluateFlag(flag store.FeatureFlag, bucketingID string, person map[string]any) flagResult {
	return (*flagEnv)(nil).evaluateFlag(flag, bucketingID, person)
}

// evaluateFlag is evaluateFlag with the flags a dependency can name.
func (env *flagEnv) evaluateFlag(flag store.FeatureFlag, bucketingID string, person map[string]any) flagResult {
	res := flagResult{
		Key:     flag.Key,
		ID:      flag.ID,
		Version: flag.Version,
	}
	if !flag.Enabled {
		// An inactive flag is not in any answer (evaluateFlags leaves it out);
		// this result is read only as a dependency, where it is simply off.
		res.Reason = flagReason{Code: reasonNoConditionMatch, Description: "No matching condition set"}
		return res
	}
	if flag.Filters == nil {
		idx := 0
		res.Enabled = true
		res.Reason = flagReason{Code: reasonConditionMatch, ConditionIndex: &idx, Description: "Matched condition set 1"}
		if flag.Variant != "" {
			v := flag.Variant
			res.Variant = &v
		}
		if flag.Payload != "" {
			p := flag.Payload
			res.Payload = &p
		}
		return res
	}

	filters := decodeFilters(flag.Filters)
	out := env.evaluateConditions(flag.Key, filters, bucketingID, person)
	res.Reason = out.Reason
	if !out.Matched {
		return res
	}
	res.Enabled = true
	if filters.Multivariate != nil {
		variant, ok := pickVariant(flag.Key, bucketingID, filters.Multivariate.Variants)
		if o := out.Group.Variant; o != "" && hasVariant(filters.Multivariate.Variants, o) {
			variant, ok = o, true
		}
		if ok {
			res.Variant = &variant
		}
	}
	res.Payload = flagPayload(flag.Filters, res.Variant)
	return res
}

func hasVariant(variants []store.FlagVariant, key string) bool {
	for _, v := range variants {
		if v.Key == key {
			return true
		}
	}
	return false
}

// flagPayload reads the payload for the value served from a flag's filters as
// stored: payloads is a map from the variant key, or "true" for a boolean
// flag, to a payload. The vendor answers the payload as a JSON string, so a
// value sent as an object is encoded and a string is passed through as sent.
func flagPayload(filters map[string]any, variant *string) *string {
	payloads, _ := filters["payloads"].(map[string]any)
	if payloads == nil {
		return nil
	}
	key := "true"
	if variant != nil {
		key = *variant
	}
	raw, ok := payloads[key]
	if !ok || raw == nil {
		return nil
	}
	if s, ok := raw.(string); ok {
		return &s
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// value is what an SDK reads for the flag: the variant when one is served,
// else whether the user is in the flag.
func (r flagResult) value() any {
	if r.Variant != nil {
		return *r.Variant
	}
	return r.Enabled
}

// reasonMap is the reason as the vendor answers it: condition_index is null
// when the reason names no condition set (a flag with no sets, or disabled).
func (r flagResult) reasonMap() map[string]any {
	var idx any
	if r.Reason.ConditionIndex != nil {
		idx = *r.Reason.ConditionIndex
	}
	return map[string]any{
		"code":            r.Reason.Code,
		"condition_index": idx,
		"description":     r.Reason.Description,
	}
}

func (r flagResult) payloadValue() any {
	if r.Payload == nil {
		return nil
	}
	return *r.Payload
}

// v2 is the entry /flags answers for ?v=2, ?v=3 and no version: key,
// enabled, variant, reason and metadata{id, version, description, payload,
// has_experiment} (ph-br-005, ph-br-010, observed). has_experiment is false:
// the emulator models no experiments.
func (r flagResult) v2() map[string]any {
	var variant any
	if r.Variant != nil {
		variant = *r.Variant
	}
	return map[string]any{
		"key":     r.Key,
		"enabled": r.Enabled,
		"variant": variant,
		"reason":  r.reasonMap(),
		"metadata": map[string]any{
			"id":             r.ID,
			"version":        r.Version,
			"description":    nil,
			"payload":        r.payloadValue(),
			"has_experiment": false,
		},
	}
}

// v4 is the entry /flags answers for exactly ?v=4: key, value, reason and
// metadata with config_version and, when a variant is served, variant_key
// (ph-br-005, observed). The value of config_version is INFERENCE: the
// emulator has one version of a flag's configuration, so it answers 1.
func (r flagResult) v4() map[string]any {
	meta := map[string]any{
		"id":             r.ID,
		"version":        r.Version,
		"config_version": 1,
		"description":    nil,
		"payload":        r.payloadValue(),
		"has_experiment": false,
	}
	if r.Variant != nil {
		meta["variant_key"] = *r.Variant
	}
	return map[string]any{
		"key":      r.Key,
		"value":    r.value(),
		"reason":   r.reasonMap(),
		"metadata": meta,
	}
}

// evaluateFlags evaluates the flags the evaluation routes see, in key order:
// every flag when only is empty, else the flags only names. A flag dependency
// sees every flag either way, inactive ones included. Soft-deleted flags are
// not evaluated, and an inactive flag is left out of the answer (ph-br-023,
// observed 2026-12-02: an inactive flag is absent from the /flags v2 and v4
// maps and from /decide). The vendor's survey-targeting flags are evaluated
// like any other (ph-br-007).
func evaluateFlags(flags map[string]store.FeatureFlag, only []string, bucketingID string, person map[string]any) []flagResult {
	wanted := make(map[string]bool, len(only))
	for _, k := range only {
		wanted[k] = true
	}
	keys := make([]string, 0, len(flags))
	for k, f := range flags {
		if !f.Deleted && f.Enabled && (len(only) == 0 || wanted[k]) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	env := newFlagEnv(flags)
	out := make([]flagResult, 0, len(keys))
	for _, k := range keys {
		out = append(out, env.evaluateFlag(flags[k], bucketingID, person))
	}
	return out
}

// flagsV2 is the flags map of the v2 answer: key to entry.
func flagsV2(results []flagResult) map[string]any {
	out := make(map[string]any, len(results))
	for _, r := range results {
		out[r.Key] = r.v2()
	}
	return out
}

// flagsV4 is the flags map of the v4 answer: key to entry. The vendor's v4
// flags field is a map, not a list (record-type-catalog FlagEvaluationResultV4,
// observed 2026-11-16).
func flagsV4(results []flagResult) map[string]any {
	out := make(map[string]any, len(results))
	for _, r := range results {
		out[r.Key] = r.v4()
	}
	return out
}

// legacyFlags is the pair /decide answers: featureFlags (key to true, false
// or the variant) and featureFlagPayloads (key to payload, only for flags
// that have one). Only a flag the user is in has a payload entry. Which flags
// the legacy shape lists, and its payload keys for flags without one, are
// INFERENCE beyond the observed decide?v=3 shape (ph-br-005).
func legacyFlags(results []flagResult) (featureFlags, payloads map[string]any) {
	featureFlags = make(map[string]any, len(results))
	payloads = make(map[string]any)
	for _, r := range results {
		featureFlags[r.Key] = r.value()
		if r.Enabled && r.Payload != nil {
			payloads[r.Key] = *r.Payload
		}
	}
	return featureFlags, payloads
}
