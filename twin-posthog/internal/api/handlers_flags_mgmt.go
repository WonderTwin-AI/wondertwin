package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// ListFeatureFlags handles GET /api/projects/{project_id}/feature_flags/. It
// answers {count, next, previous, results} with the full flag record for each
// flag in id order. Deleted flags and the vendor's internal survey-targeting
// flags are not listed (ph-br-007). The vendor pages this list with limit and
// offset; the emulator answers the whole list in one page, so next and
// previous are null (INFERENCE: not observed past one page, and recorded as a
// divergence at closure).
func (h *Handler) ListFeatureFlags(w http.ResponseWriter, r *http.Request) {
	flags := h.store.ListFlags()

	results := make([]map[string]any, 0, len(flags))
	for _, flag := range flags {
		results = append(results, flagRecord(flag))
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"count":    len(results),
		"next":     nil,
		"previous": nil,
		"results":  results,
	})
}

// flagNotFound answers the vendor's not-found envelope. The type, code and
// attr follow the framework's standard not-found error; the detail wording is
// INFERENCE, as no read of a missing flag was captured.
func flagNotFound(w http.ResponseWriter) {
	twincore.JSON(w, http.StatusNotFound, map[string]any{
		"type":   "invalid_request",
		"code":   "not_found",
		"detail": "Not found.",
		"attr":   nil,
	})
}

// GetFeatureFlag handles GET /api/projects/{project_id}/feature_flags/{id}/.
// The id is the flag's numeric id, not its key (D8). An id that is not a
// number, or that no flag holds, answers 404. A soft-deleted flag is still
// read, with deleted true and status DELETED; whether the vendor hides it is
// INFERENCE and not observed.
func (h *Handler) GetFeatureFlag(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "flag_id"))
	if err != nil {
		flagNotFound(w)
		return
	}
	flag, ok := h.store.FlagByID(id)
	if !ok {
		flagNotFound(w)
		return
	}
	twincore.JSON(w, http.StatusOK, flagRecord(flag))
}

// maxFlagKeyLength is the key length the vendor's schema allows
// (record-type-catalog.json, FeatureFlag.key).
const maxFlagKeyLength = 400

// flagValidationError answers the vendor's validation envelope
// {type, code, detail, attr} (ph-br-009). The code and attr are observed for
// "unique" and "required"; the detail wording is INFERENCE from the framework
// the vendor's errors follow, not an observed string.
func flagValidationError(w http.ResponseWriter, code, detail, attr string) {
	twincore.JSON(w, http.StatusBadRequest, map[string]any{
		"type":   "validation_error",
		"code":   code,
		"detail": detail,
		"attr":   attr,
	})
}

// flagCreator is the user a created flag names as created_by and
// last_modified_by. The emulator has one project and one user, so the record
// is fixed and deterministic. The fields are INFERENCE from the vendor's user
// schema; no real user was observed.
func flagCreator() map[string]any {
	return map[string]any{
		"id":                   1,
		"uuid":                 "0190a7c5-0000-7000-8000-000000000001",
		"distinct_id":          "wt-user-1",
		"first_name":           "WonderTwin",
		"last_name":            "",
		"email":                "user@wondertwin.local",
		"is_email_verified":    false,
		"hedgehog_config":      nil,
		"role_at_organization": "admin",
	}
}

// CreateFeatureFlag handles POST /api/projects/{project_id}/feature_flags/.
// It answers 201 with the full flag record, version 1, filters as sent
// (ph-br-009). A missing key answers 400 code required, and a key held by a
// flag that is not deleted answers 400 code unique with attr key. The project
// id in the path is accepted and ignored: the emulator holds one project.
func (h *Handler) CreateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key      *string        `json:"key"`
		Name     string         `json:"name"`
		Active   *bool          `json:"active"`
		Archived bool           `json:"archived"`
		Tags     []string       `json:"tags"`
		Filters  map[string]any `json:"filters"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// INFERENCE: the vendor's answer to a body that is not a JSON object
		// was not observed.
		twincore.JSON(w, http.StatusBadRequest, map[string]any{
			"type":   "validation_error",
			"code":   "parse_error",
			"detail": "JSON parse error.",
			"attr":   nil,
		})
		return
	}
	if req.Key == nil || *req.Key == "" {
		flagValidationError(w, "required", "This field is required.", "key")
		return
	}
	if len(*req.Key) > maxFlagKeyLength {
		flagValidationError(w, "max_length",
			fmt.Sprintf("Ensure this field has no more than %d characters.", maxFlagKeyLength), "key")
		return
	}

	active := true
	if req.Active != nil {
		active = *req.Active
	}
	filters := req.Filters
	if filters == nil {
		// INFERENCE: a flag created without filters targets everyone; a nil
		// rollout percentage means 100%, as in the vendor's evaluation.
		filters = map[string]any{"groups": []any{map[string]any{"properties": []any{}}}}
	}
	if req.Tags == nil {
		req.Tags = []string{}
	}

	flag, err := h.store.CreateFlag(store.FeatureFlag{
		Key:       *req.Key,
		Name:      req.Name,
		Enabled:   active,
		Archived:  req.Archived,
		Tags:      req.Tags,
		Filters:   filters,
		CreatedBy: flagCreator(),
	})
	if err != nil {
		flagValidationError(w, "unique", "There is already a feature flag with this key.", "key")
		return
	}
	twincore.JSON(w, http.StatusCreated, flagRecord(flag))
}

// flagStatus is the record's status: ACTIVE, DELETED once soft-deleted
// (observed, ph-br-009) and INACTIVE when active is false (INFERENCE: the
// vendor's INACTIVE was not observed).
func flagStatus(flag store.FeatureFlag) string {
	switch {
	case flag.Deleted:
		return "DELETED"
	case !flag.Enabled:
		return "INACTIVE"
	default:
		return "ACTIVE"
	}
}

// flagRecord builds the vendor's flag record (record-type-catalog.json,
// FeatureFlag) from a stored flag. Fields the emulator does not model are
// fixed defaults drawn from the vendor's schema types, so a client that reads
// any field finds it present; those values are INFERENCE, not observed.
func flagRecord(flag store.FeatureFlag) map[string]any {
	filters := flag.Filters
	if filters == nil {
		filters = map[string]any{}
	}
	tags := flag.Tags
	if tags == nil {
		tags = []string{}
	}
	createdBy := flag.CreatedBy
	if createdBy == nil {
		createdBy = flagCreator()
	}
	var updatedAt any
	if flag.UpdatedAt != "" {
		updatedAt = flag.UpdatedAt
	}
	return map[string]any{
		"id":                           flag.ID,
		"name":                         flag.Name,
		"key":                          flag.Key,
		"filters":                      filters,
		"deleted":                      flag.Deleted,
		"active":                       flag.Enabled,
		"archived":                     flag.Archived,
		"created_by":                   createdBy,
		"created_at":                   flag.CreatedAt,
		"updated_at":                   updatedAt,
		"version":                      flag.Version,
		"last_modified_by":             createdBy,
		"ensure_experience_continuity": false,
		"experiment_set":               []any{},
		"experiment_set_metadata":      []any{},
		"surveys":                      map[string]any{},
		"features":                     map[string]any{},
		"can_edit":                     true,
		"tags":                         tags,
		"evaluation_contexts":          []any{},
		"usage_dashboard":              nil,
		"analytics_dashboards":         []any{},
		"has_enriched_analytics":       false,
		"user_access_level":            "manager",
		"is_remote_configuration":      false,
		"has_encrypted_payloads":       false,
		"status":                       flagStatus(flag),
		"evaluation_runtime":           nil,
		"bucketing_identifier":         nil,
		"last_called_at":               nil,
		"is_used_in_replay_settings":   false,
		"is_eligible_for_experiment":   true,
	}
}

// UpdateFeatureFlag handles PATCH /api/projects/{project_id}/feature_flags/{id}/
func (h *Handler) UpdateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "flag_id")
	flags := h.store.GetFeatureFlags()

	flag, found := flags[id]
	if !found {
		twincore.JSON(w, http.StatusNotFound, map[string]any{
			"type":   "invalid_request",
			"code":   "not_found",
			"detail": "Feature flag not found.",
		})
		return
	}

	var req struct {
		Active  *bool  `json:"active,omitempty"`
		Name    string `json:"name,omitempty"`
		Variant string `json:"variant,omitempty"`
		Payload string `json:"payload,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
		if req.Active != nil {
			flag.Enabled = *req.Active
		}
		if req.Variant != "" {
			flag.Variant = req.Variant
		}
		if req.Payload != "" {
			flag.Payload = req.Payload
		}
	}

	h.store.SetFeatureFlag(flag)
	twincore.JSON(w, http.StatusOK, flagToAPI(flag))
}

// DeleteFeatureFlag handles DELETE /api/projects/{project_id}/feature_flags/{id}/
func (h *Handler) DeleteFeatureFlag(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "flag_id")
	flags := h.store.GetFeatureFlags()

	if _, found := flags[id]; !found {
		twincore.JSON(w, http.StatusNotFound, map[string]any{
			"type":   "invalid_request",
			"code":   "not_found",
			"detail": "Feature flag not found.",
		})
		return
	}

	h.store.DeleteFeatureFlag(id)
	w.WriteHeader(http.StatusNoContent)
}

// ListEarlyAccessFeatures handles GET /api/early_access_features/
func (h *Handler) ListEarlyAccessFeatures(w http.ResponseWriter, r *http.Request) {
	// Early access features are flags with a specific convention
	// Return empty list for now — features are managed through flags
	twincore.JSON(w, http.StatusOK, map[string]any{
		"earlyAccessFeatures": []any{},
	})
}

// flagToAPI converts a FeatureFlag to the PostHog API response format.
func flagToAPI(flag store.FeatureFlag) map[string]any {
	result := map[string]any{
		"id":                           flag.Key, // use key as ID in sim
		"key":                          flag.Key,
		"name":                         flag.Key,
		"active":                       flag.Enabled,
		"is_simple_flag":               flag.Variant == "",
		"rollout_percentage":           100,
		"ensure_experience_continuity": false,
		"filters": map[string]any{
			"groups": []map[string]any{
				{"rollout_percentage": 100},
			},
		},
	}
	if flag.Variant != "" {
		result["filters"].(map[string]any)["multivariate"] = map[string]any{
			"variants": []map[string]any{
				{"key": flag.Variant, "rollout_percentage": 100},
			},
		}
	}
	return result
}

// ensure imports are used
var _ = fmt.Sprintf
var _ = strconv.Itoa
