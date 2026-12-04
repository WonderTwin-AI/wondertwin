package api

import (
	"fmt"
	"regexp"
)

// flagKeyChars is the set a flag key may use: letters, numbers, hyphens and
// underscores (ph-br-020, observed 2026-12-02).
var flagKeyChars = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// flagProblem is a refusal of a flag create: the vendor's validation_error
// {code, detail, attr}.
type flagProblem struct {
	Code, Detail, Attr string
}

// createFlagProblem checks a flag create against the validation the vendor
// applies (ph-br-020, observed 2026-12-02), in this order, and returns the
// first refusal or nil. The order is INFERENCE: each was probed alone.
//
//   - A key with characters other than letters, numbers, hyphens and
//     underscores: 400 invalid_key, attr key.
//   - filters.groups that is not a list: 400 invalid_input, "groups must be a
//     list, got str", attr filters. The type name follows Python's (str, int,
//     float, bool, dict); only str was observed, the rest is INFERENCE.
//   - A cohort property for a cohort that does not exist: 400
//     cohort_does_not_exist. The emulator holds no cohorts, so every cohort
//     reference is refused (plan decision 1, Tela's choice of the default).
//   - A flag dependency on a flag id that does not exist: 400 invalid_input.
//     A soft-deleted flag counts as not existing (INFERENCE).
//
// Create only: PUT and PATCH validation was not observed.
func (h *Handler) createFlagProblem(key string, filters map[string]any) *flagProblem {
	if !flagKeyChars.MatchString(key) {
		return &flagProblem{"invalid_key", "Only letters, numbers, hyphens (-) & underscores (_) are allowed.", "key"}
	}
	raw, has := filters["groups"]
	if !has || raw == nil {
		return nil
	}
	groups, ok := raw.([]any)
	if !ok {
		return &flagProblem{"invalid_input", fmt.Sprintf("groups must be a list, got %s", pyTypeName(raw)), "filters"}
	}
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		props, _ := gm["properties"].([]any)
		for _, p := range props {
			pm, _ := p.(map[string]any)
			switch pm["type"] {
			case "cohort":
				return &flagProblem{"cohort_does_not_exist", fmt.Sprintf("Cohort with id %s does not exist", idText(pm["value"])), "filters"}
			case "flag":
				id, ok := flagID(pm["key"])
				if f, found := h.store.FlagByID(id); !ok || !found || f.Deleted {
					return &flagProblem{"invalid_input", fmt.Sprintf("Flag dependency references non-existent flag with ID %s", idText(pm["key"])), "filters"}
				}
			}
		}
	}
	return nil
}

// pyTypeName names a decoded JSON value the way Python does, which is how the
// vendor's message names it.
func pyTypeName(v any) string {
	switch t := v.(type) {
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		if t == float64(int64(t)) {
			return "int"
		}
		return "float"
	case map[string]any:
		return "dict"
	case nil:
		return "NoneType"
	}
	return fmt.Sprintf("%T", v)
}

// idText renders an id from a property as the vendor does: a whole number
// without a decimal point.
func idText(v any) string {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprint(v)
}
