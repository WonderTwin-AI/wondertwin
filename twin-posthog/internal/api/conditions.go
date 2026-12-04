package api

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// Reason codes the vendor answers for a flag's condition result (ph-br-010,
// observed 2026-11-16, and ph-br-023, observed 2026-12-02): condition_match
// "Matched condition set N", no_condition_match "No matching condition set",
// out_of_rollout_bound "Out of rollout bound" and no_group_type "No group
// type".
const (
	reasonConditionMatch    = "condition_match"
	reasonNoConditionMatch  = "no_condition_match"
	reasonOutOfRolloutBound = "out_of_rollout_bound"
	reasonNoGroupType       = "no_group_type"
)

// flagReason is the per-flag reason {code, condition_index, description}
// evaluation answers. ConditionIndex is the zero-based index of the condition
// set that matched, or on a miss of the set whose way of missing decides the
// reason (ph-br-023); it is nil when the flag has no condition sets.
type flagReason struct {
	Code           string `json:"code"`
	ConditionIndex *int   `json:"condition_index"`
	Description    string `json:"description"`
}

// conditionOutcome is the result of testing a flag's condition sets for one
// user.
type conditionOutcome struct {
	Matched bool
	// Group is the matching condition set, so the caller can read a variant
	// override from it. It is the zero value when nothing matched.
	Group  store.FlagConditionGroup
	Reason flagReason
}

// decodeFilters turns the filters a flag stores as sent into the typed view
// evaluation reads. A value of an unexpected type reads as absent, so a
// malformed filters object evaluates as a flag with no conditions rather than
// failing.
func decodeFilters(raw map[string]any) store.FeatureFlagFilters {
	var out store.FeatureFlagFilters
	if len(raw) == 0 {
		return out
	}
	// Payloads can be sent as objects or strings; evaluation of conditions
	// does not read them, so drop the key before the typed decode.
	trimmed := make(map[string]any, len(raw))
	for k, v := range raw {
		if k != "payloads" {
			trimmed[k] = v
		}
	}
	b, err := json.Marshal(trimmed)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

// evaluateConditions tests a flag's condition sets in order for a bucketing id
// and the user's person properties. A set matches when every property in it
// matches and the bucketing id falls inside the set's rollout percentage; the
// first matching set wins (ph-br-006, ph-br-010). A flag with no sets matches
// no one and answers no_group_type with no condition index (ph-br-023).
//
// A set misses with out_of_rollout_bound when its properties matched but the
// rollout excluded the user, else with no_condition_match. On a miss the
// highest-priority way of missing decides the reason, out_of_rollout_bound over
// no_condition_match, and among equal ones the later set's index is reported
// (ph-br-023 and a follow-up probe 2026-12-02: index 0 for a one-set flag, 1
// for a two-set flag missing on properties, and 0 for a two-set flag whose
// set 0 was out of rollout and set 1 missed on properties). INFERENCE: when
// several sets are out of rollout, the later one's index is reported; that tie
// was not observed.
//
// A flag-type property (a flag dependency) is evaluated through env
// (matchFlagDependency). Not modelled, and treated as not matching with the
// no-match reason (recorded as divergences): cohort properties, which need a
// cohort store this emulator does not have, and group-aggregated flags or
// sets (aggregation_group_type_index on the filters or on a set).
func evaluateConditions(flagKey string, filters store.FeatureFlagFilters, bucketingID string, person map[string]any) conditionOutcome {
	return (*flagEnv)(nil).evaluateConditions(flagKey, filters, bucketingID, person)
}

// evaluateConditions is evaluateConditions with the flags a flag-type property
// can depend on. A nil env has none, so a flag-type property never matches.
func (env *flagEnv) evaluateConditions(flagKey string, filters store.FeatureFlagFilters, bucketingID string, person map[string]any) conditionOutcome {
	if len(filters.Groups) == 0 {
		return conditionOutcome{Reason: flagReason{Code: reasonNoGroupType, Description: "No group type"}}
	}
	var miss flagReason
	for i, g := range filters.Groups {
		idx := i
		reason := flagReason{Code: reasonNoConditionMatch, ConditionIndex: &idx, Description: "No matching condition set"}
		switch {
		case filters.AggregationGroupTypeIndex != nil || g.AggregationGroupTypeIndex != nil:
		case !env.matchAllProperties(g.Properties, bucketingID, person):
		case !inRollout(flagKey, bucketingID, g.RolloutPercentage):
			reason = flagReason{Code: reasonOutOfRolloutBound, ConditionIndex: &idx, Description: "Out of rollout bound"}
		default:
			return conditionOutcome{
				Matched: true,
				Group:   g,
				Reason: flagReason{
					Code:           reasonConditionMatch,
					ConditionIndex: &idx,
					Description:    fmt.Sprintf("Matched condition set %d", i+1),
				},
			}
		}
		if miss.Code != reasonOutOfRolloutBound || reason.Code == reasonOutOfRolloutBound {
			miss = reason
		}
	}
	return conditionOutcome{Reason: miss}
}

// matchAllProperties is true when every property filter matches; an empty list
// matches everyone.
func matchAllProperties(props []map[string]any, person map[string]any) bool {
	return (*flagEnv)(nil).matchAllProperties(props, "", person)
}

func (env *flagEnv) matchAllProperties(props []map[string]any, bucketingID string, person map[string]any) bool {
	for _, p := range props {
		if t, _ := p["type"].(string); t == "flag" {
			if !env.matchFlagDependency(p, bucketingID, person) {
				return false
			}
			continue
		}
		if !matchProperty(p, person) {
			return false
		}
	}
	return true
}

// matchProperty tests one property filter {key, value, operator, type}
// against a user's properties. The operators are the ones the pinned
// posthog-go source implements (featureflags.go matchProperty, read at v1.12.5 when this was written; the build now targets v1.44.1): exact,
// is_not, is_set, is_not_set, icontains, not_icontains, regex, not_regex, gt,
// gte, lt and lte. A cohort or flag property, an unknown operator, a missing
// key (except for is_not_set and is_not) and an invalid regular expression
// do not match.
//
// Observed on the vendor service (ph-br-024, 2026-12-02): exact compares
// strings case-insensitively, a list value matching any member the same way,
// and is_not matches when the property is absent.
//
// INFERENCE, not observed: is_not mirrors exact, so it is case-insensitive
// too; the ordered operators accept numbers and numeric strings; is_not_set
// matches an absent key; not_icontains and not_regex on an absent key do not
// match. The date and semver operators are not modelled.
func matchProperty(prop map[string]any, person map[string]any) bool {
	if t, _ := prop["type"].(string); t == "cohort" || t == "flag" {
		return false
	}
	key, _ := prop["key"].(string)
	operator, _ := prop["operator"].(string)
	if operator == "" {
		operator = "exact"
	}
	actual, present := person[key]
	if operator == "is_not_set" {
		return !present || actual == nil
	}
	if !present {
		// is_not on an absent property matches (ph-br-024, observed
		// 2026-12-02); every other operator but is_not_set does not, which for
		// not_icontains and not_regex is INFERENCE, not observed.
		return operator == "is_not"
	}
	want := prop["value"]
	switch operator {
	case "exact":
		return equalOrIn(want, actual)
	case "is_not":
		return !equalOrIn(want, actual)
	case "is_set":
		return true
	case "icontains":
		return strings.Contains(strings.ToLower(propString(actual)), strings.ToLower(propString(want)))
	case "not_icontains":
		return !strings.Contains(strings.ToLower(propString(actual)), strings.ToLower(propString(want)))
	case "regex":
		re, err := regexp.Compile(propString(want))
		return err == nil && re.MatchString(propString(actual))
	case "not_regex":
		re, err := regexp.Compile(propString(want))
		return err == nil && !re.MatchString(propString(actual))
	case "gt", "gte", "lt", "lte":
		a, aok := propNumber(actual)
		w, wok := propNumber(want)
		if !aok || !wok {
			return false
		}
		switch operator {
		case "gt":
			return a > w
		case "gte":
			return a >= w
		case "lt":
			return a < w
		default:
			return a <= w
		}
	}
	return false
}

// equalOrIn is the vendor's exact comparison: a list value matches when any
// member equals the user's value, otherwise the two values must be equal.
// Two strings are equal when they match ignoring case (ph-br-024). Objects
// and lists never equal anything.
func equalOrIn(want, actual any) bool {
	if list, ok := want.([]any); ok {
		for _, w := range list {
			if scalarEqual(w, actual) {
				return true
			}
		}
		return false
	}
	return scalarEqual(want, actual)
}

func scalarEqual(a, b any) bool {
	if !isScalar(a) || !isScalar(b) {
		return false
	}
	if as, ok := a.(string); ok {
		if bs, ok := b.(string); ok {
			return strings.EqualFold(as, bs)
		}
	}
	return a == b
}

func isScalar(v any) bool {
	return v == nil || reflect.TypeOf(v).Comparable()
}

// propString renders a property value as the SDK does for string operators.
func propString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprint(v)
	}
}

// propNumber reads a number from a JSON number or a numeric string.
func propNumber(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}
