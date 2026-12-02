package api

import (
	"sort"
	"strings"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// surveyTargetingPrefix marks the flags the vendor's product creates for
// surveys. The vendor evaluates them but leaves them out of the local
// evaluation set, so the routes disagree about which flags exist (ph-ee-017,
// ph-br-007, observed 2026-11-16).
const surveyTargetingPrefix = "survey-targeting-"

// buildFlagDefinitions is the payload of GET /flags/definitions and the
// legacy GET /api/feature_flag/local_evaluation: {flags, cohorts,
// group_type_mapping, minimal_flag_called_events, property_matching_version}
// (record-type-catalog.json FlagDefinition, ph-br-008, observed). It lists the
// flag store's flags in id order and leaves out soft-deleted flags and the
// vendor's survey-targeting flags.
//
// Each definition carries filters an SDK can evaluate on its own, and local
// evaluation must agree with /flags for the same flag and distinct id, so a
// flag seeded without filters (only a switch, a variant and a payload, which
// evaluateFlag serves as a match of condition set 1) is written out as the
// equivalent filters. The values of team_id, bucketing_identifier,
// evaluation_runtime, evaluation_contexts, cohorts, group_type_mapping,
// minimal_flag_called_events and property_matching_version are INFERENCE: the
// probe saw the field names, not these values for a real flag.
func buildFlagDefinitions(flags map[string]store.FeatureFlag) map[string]any {
	list := make([]store.FeatureFlag, 0, len(flags))
	for _, f := range flags {
		if f.Deleted || strings.HasPrefix(f.Key, surveyTargetingPrefix) {
			continue
		}
		list = append(list, f)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ID != list[j].ID {
			return list[i].ID < list[j].ID
		}
		return list[i].Key < list[j].Key
	})

	defs := make([]map[string]any, 0, len(list))
	for _, f := range list {
		defs = append(defs, flagDefinition(f))
	}
	return map[string]any{
		"flags":                      defs,
		"cohorts":                    map[string]any{},
		"group_type_mapping":         map[string]any{},
		"minimal_flag_called_events": false,
		"property_matching_version":  2,
	}
}

// flagDefinition is one entry of the definitions list: the flag as the
// vendor's local evaluation reads it.
func flagDefinition(f store.FeatureFlag) map[string]any {
	return map[string]any{
		"id":                           f.ID,
		"team_id":                      1,
		"key":                          f.Key,
		"name":                         f.Name,
		"active":                       f.Enabled,
		"deleted":                      false,
		"filters":                      definitionFilters(f),
		"version":                      f.Version,
		"bucketing_identifier":         nil,
		"ensure_experience_continuity": false,
		"evaluation_runtime":           "all",
		"evaluation_contexts":          []string{},
		"has_experiment":               false,
	}
}

// definitionFilters is the filters a local evaluator reads. A flag with
// filters returns them as stored. A flag without any (seeded through the admin
// plane) returns the filters that evaluate to what evaluateFlag serves for it:
// one condition set at 100 percent, its variant when it has one and its
// payload under the value served.
func definitionFilters(f store.FeatureFlag) map[string]any {
	if f.Filters != nil {
		return f.Filters
	}
	filters := map[string]any{
		"groups": []any{
			map[string]any{"properties": []any{}, "rollout_percentage": 100},
		},
	}
	served := "true"
	if f.Variant != "" {
		served = f.Variant
		filters["multivariate"] = map[string]any{
			"variants": []any{
				map[string]any{"key": f.Variant, "rollout_percentage": 100},
			},
		}
	}
	if f.Payload != "" {
		filters["payloads"] = map[string]any{served: f.Payload}
	}
	return filters
}
