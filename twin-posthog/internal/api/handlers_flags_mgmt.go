package api

import (
	"encoding/json"
	"errors"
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

// validFlagKey checks a flag key from a request body and answers the 400 when
// it is missing, empty or too long. It reports whether the key is usable.
func validFlagKey(w http.ResponseWriter, key *string) bool {
	if key == nil || *key == "" {
		flagValidationError(w, "required", "This field is required.", "key")
		return false
	}
	if len(*key) > maxFlagKeyLength {
		flagValidationError(w, "max_length",
			fmt.Sprintf("Ensure this field has no more than %d characters.", maxFlagKeyLength), "key")
		return false
	}
	return true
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
		"type":                 "human",
	}
}

// CreateFeatureFlag handles POST /api/projects/{project_id}/feature_flags/.
// It answers 201 with the full flag record, version 1, filters as sent
// (ph-br-009). A missing key answers 400 code required, and a key held by a
// flag that is not deleted answers 400 code unique with attr key. The other
// create refusals (ph-br-020) are listed on createFlagProblem. The project
// id in the path is accepted and ignored: the emulator holds one project.
func (h *Handler) CreateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key      *string        `json:"key"`
		Name     string         `json:"name"`
		Active   *bool          `json:"active"`
		Archived bool           `json:"archived"`
		Tags     []string       `json:"tags"`
		Filters  map[string]any `json:"filters"`

		RemoteConfiguration bool `json:"is_remote_configuration"`
		EncryptedPayloads   bool `json:"has_encrypted_payloads"`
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
	if !validFlagKey(w, req.Key) {
		return
	}
	if p := h.createFlagProblem(*req.Key, req.Filters); p != nil {
		flagValidationError(w, p.Code, p.Detail, p.Attr)
		return
	}

	active := true
	if req.Active != nil {
		active = *req.Active
	}
	filters := createFilters(req.Filters)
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

		RemoteConfiguration: req.RemoteConfiguration,
		EncryptedPayloads:   req.EncryptedPayloads,
	})
	if err != nil {
		flagValidationError(w, "unique", "There is already a feature flag with this key.", "key")
		return
	}
	twincore.JSON(w, http.StatusCreated, flagRecord(flag))
}

// createFilters is the filters a created flag holds (ph-br-020, observed
// 2026-12-02): a create without filters holds {groups: []}, which targets
// no one, and filters sent with a groups list gain aggregation_group_type_index
// null on the filters and on each group that does not carry one. Filters
// without a groups list are kept as sent (INFERENCE: not observed). PUT and
// PATCH store sent filters through it too (INFERENCE: only create was probed).
func createFilters(sent map[string]any) map[string]any {
	if sent == nil {
		return map[string]any{"groups": []any{}}
	}
	groups, ok := sent["groups"].([]any)
	if !ok {
		return sent
	}
	out := make(map[string]any, len(sent)+1)
	for k, v := range sent {
		out[k] = v
	}
	if _, has := out["aggregation_group_type_index"]; !has {
		out["aggregation_group_type_index"] = nil
	}
	filled := make([]any, len(groups))
	for i, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			filled[i] = g
			continue
		}
		cp := make(map[string]any, len(gm)+1)
		for k, v := range gm {
			cp[k] = v
		}
		if _, has := cp["aggregation_group_type_index"]; !has {
			cp["aggregation_group_type_index"] = nil
		}
		filled[i] = cp
	}
	out["groups"] = filled
	return out
}

// flagStatus is the record's status: DELETED once soft-deleted (observed,
// ph-br-009) and ACTIVE otherwise, including when active is false (ph-br-020,
// observed 2026-12-02 on create; INFERENCE that read, PUT and PATCH answer the
// same).
func flagStatus(flag store.FeatureFlag) string {
	if flag.Deleted {
		return "DELETED"
	}
	return "ACTIVE"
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
		"surveys":                      []any{},
		"features":                     []any{},
		"can_edit":                     true,
		"tags":                         tags,
		"evaluation_contexts":          []any{},
		"usage_dashboard":              nil,
		"analytics_dashboards":         []any{},
		"has_enriched_analytics":       false,
		"user_access_level":            "manager",
		"is_remote_configuration":      flag.RemoteConfiguration,
		"has_encrypted_payloads":       flag.EncryptedPayloads,
		"status":                       flagStatus(flag),
		"evaluation_runtime":           "all",
		"bucketing_identifier":         "distinct_id",
		"last_called_at":               nil,
		"is_used_in_replay_settings":   false,
		"is_eligible_for_experiment":   false,
	}
}

// flagWrite is the body of a flag update. A field left out of a PATCH keeps
// its value; PUT replaces the record and falls back to the creation defaults.
type flagWrite struct {
	Key      *string        `json:"key"`
	Name     *string        `json:"name"`
	Active   *bool          `json:"active"`
	Archived *bool          `json:"archived"`
	Tags     *[]string      `json:"tags"`
	Filters  map[string]any `json:"filters"`
	Deleted  *bool          `json:"deleted"`

	RemoteConfiguration *bool `json:"is_remote_configuration"`
	EncryptedPayloads   *bool `json:"has_encrypted_payloads"`
}

// updateFlag is the shared body of PUT and PATCH on a flag. The id is the
// numeric id; an id that is not a number or that no flag holds answers 404.
// A change of key to one a live flag holds answers 400 code unique. Setting
// deleted true soft-deletes the flag and answers 200 with the record
// (ph-br-009, observed); deleted false on a deleted flag restores it
// (INFERENCE: not observed).
func (h *Handler) updateFlag(w http.ResponseWriter, r *http.Request, replace bool) {
	id, err := strconv.Atoi(chi.URLParam(r, "flag_id"))
	if err != nil {
		flagNotFound(w)
		return
	}
	if _, ok := h.store.FlagByID(id); !ok {
		flagNotFound(w)
		return
	}
	var req flagWrite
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
	if (replace || req.Key != nil) && !validFlagKey(w, req.Key) {
		return
	}
	flag, err := h.store.UpdateFlag(id, func(f *store.FeatureFlag) {
		if replace {
			// PUT replaces every writable field; one left out takes the
			// creation default (INFERENCE, as for creation).
			f.Name, f.Enabled, f.Archived, f.Tags = "", true, false, []string{}
			f.RemoteConfiguration, f.EncryptedPayloads = false, false
			f.Filters = createFilters(nil)
		}
		if req.Key != nil {
			f.Key = *req.Key
		}
		if req.Name != nil {
			f.Name = *req.Name
		}
		if req.Active != nil {
			f.Enabled = *req.Active
		}
		if req.Archived != nil {
			f.Archived = *req.Archived
		}
		if req.Tags != nil {
			f.Tags = *req.Tags
		}
		if req.Filters != nil {
			f.Filters = createFilters(req.Filters)
		}
		if req.Deleted != nil {
			f.Deleted = *req.Deleted
		}
		if req.RemoteConfiguration != nil {
			f.RemoteConfiguration = *req.RemoteConfiguration
		}
		if req.EncryptedPayloads != nil {
			f.EncryptedPayloads = *req.EncryptedPayloads
		}
	})
	switch {
	case errors.Is(err, store.ErrFlagKeyTaken):
		flagValidationError(w, "unique", "There is already a feature flag with this key.", "key")
	case err != nil:
		flagNotFound(w)
	default:
		twincore.JSON(w, http.StatusOK, flagRecord(flag))
	}
}

// UpdateFeatureFlag handles PATCH /api/projects/{project_id}/feature_flags/{id}/.
func (h *Handler) UpdateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	h.updateFlag(w, r, false)
}

// ReplaceFeatureFlag handles PUT /api/projects/{project_id}/feature_flags/{id}/.
// PUT is in scope as the operator's PROPOSED default (mvp.json), not from the
// 2026-11-16 carve-out.
func (h *Handler) ReplaceFeatureFlag(w http.ResponseWriter, r *http.Request) {
	h.updateFlag(w, r, true)
}

// DeleteFeatureFlag handles DELETE /api/projects/{project_id}/feature_flags/{id}/.
// The vendor does not hard delete a flag: the answer is 405 with an empty
// body (ph-ee-008, observed on a flag that existed). The same answer for an
// id no flag holds is INFERENCE, as is the absence of an Allow header; a
// flag is deleted with PATCH deleted true.
func (h *Handler) DeleteFeatureFlag(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusMethodNotAllowed)
}

// publicEarlyAccessStages are the stages the public list returns when the
// request names none. INFERENCE: taken from the stage union of posthog-js's
// EarlyAccessFeature type (concept, alpha, beta); the vendor's default was
// not observed. A request can name others with repeated stage= parameters,
// which posthog-js builds from its stages argument (general-availability is
// valid there); draft and archived features are never listed.
var publicEarlyAccessStages = []string{"concept", "alpha", "beta"}

// ListEarlyAccessFeatures handles GET /api/early_access_features/?token=, the
// public list posthog-js reads (D7, ph-br-012). With a token it answers 200
// {earlyAccessFeatures: [...]}, observed empty for a project with none
// (obs-007, 2026-11-16). The emulator lists the features the store holds, in
// id order.
//
// Each feature is the shape posthog-js hands its callback (the
// EarlyAccessFeature type in @posthog/types, which getEarlyAccessFeatures
// passes through unchanged): name, description, stage, documentationUrl,
// imageUrl, payload and flagKey. INFERENCE, not observed: that the vendor's
// public body has exactly these keys, which stages it lists by default, and
// the answer to a missing token (the project key error the capture routes
// use). The token is not checked against a project; any non-empty token is
// accepted, as on the other routes.
func (h *Handler) ListEarlyAccessFeatures(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("token") == "" {
		noKeyError(w)
		return
	}
	stages := r.URL.Query()["stage"]
	if len(stages) == 0 {
		stages = publicEarlyAccessStages
	}
	listed := map[string]bool{}
	for _, st := range stages {
		listed[st] = true
	}

	features := h.store.ListEarlyAccessFeatures()
	out := make([]map[string]any, 0, len(features))
	for _, f := range features {
		if !listed[f.Stage] || f.Stage == "draft" || f.Stage == "archived" {
			continue
		}
		var docURL any
		if f.DocumentationURL != "" {
			docURL = f.DocumentationURL
		}
		payload := f.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		out = append(out, map[string]any{
			"name":             f.Name,
			"description":      f.Description,
			"stage":            f.Stage,
			"documentationUrl": docURL,
			"imageUrl":         nil,
			"payload":          payload,
			"flagKey":          f.FlagKey,
		})
	}
	twincore.JSON(w, http.StatusOK, map[string]any{"earlyAccessFeatures": out})
}

// FlagRemoteConfig handles GET /api/projects/{project_id}/feature_flags/{id}/remote_config/.
// An ordinary flag answers 404 (ph-br-009, observed 2026-11-16). A flag marked
// is_remote_configuration answers 200 with its payload for the "true" key,
// decoded from JSON when it is a string. INFERENCE: the vendor's body for a
// remote configuration flag was not observed, nor was a flag with no payload,
// which answers 200 null here. The emulator does not encrypt, so a flag with
// encrypted payloads answers the payload as stored.
func (h *Handler) FlagRemoteConfig(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "flag_id"))
	if err != nil {
		flagNotFound(w)
		return
	}
	flag, ok := h.store.FlagByID(id)
	if !ok || flag.Deleted || !flag.RemoteConfiguration {
		flagNotFound(w)
		return
	}
	var payload any
	if payloads, ok := flag.Filters["payloads"].(map[string]any); ok {
		payload = payloads["true"]
	}
	if text, ok := payload.(string); ok {
		var decoded any
		if json.Unmarshal([]byte(text), &decoded) == nil {
			payload = decoded
		}
	}
	if payload == nil {
		// twincore.JSON writes no body for nil; the answer here is a JSON null.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("null\n"))
		return
	}
	twincore.JSON(w, http.StatusOK, payload)
}
