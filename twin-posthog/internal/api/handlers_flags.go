package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// flagsRequest is the body of POST /flags/ (record-type-catalog.json,
// FlagsRequest): the project key, the distinct id and the person properties
// the condition sets match on, each under the name the SDKs send and its
// dollar alias.
type flagsRequest struct {
	APIKey           string         `json:"api_key"`
	Token            string         `json:"token"`
	DistinctID       string         `json:"distinct_id"`
	DollarDistinctID string         `json:"$distinct_id"`
	PersonProperties map[string]any `json:"person_properties"`
	DollarProperties map[string]any `json:"$properties"`
	FlagKeys         []string       `json:"flag_keys"`
	FlagKeysToEval   []string       `json:"flag_keys_to_evaluate"`
}

// Flags handles POST /flags/. It evaluates every flag for the distinct id and
// answers the v4 shape for exactly ?v=4 and the v2 shape for ?v=2, ?v=3 and no
// version (ph-br-005, observed; D1). A missing project key answers 401 and a
// missing distinct_id answers 400 with the vendor's plain-text message
// (record-type-catalog.json, FlagsRequest). The answer lists soft-deleted
// flags nowhere and survey-targeting flags like any other (ph-br-007).
// requestId and evaluatedAt come from the emulator, so they repeat for a
// seeded clock; that and quotaLimited being empty are INFERENCE.
func (h *Handler) Flags(w http.ResponseWriter, r *http.Request) {
	// /flags is the v2 successor to /decide and PostHog gates it on the project
	// token identically. Read through readCaptureBody so the form-wrapped,
	// base64 and gzipped shapes posthog-js sends decode here exactly as they do
	// on /capture: a plain json.Decoder would see zero values for all of them
	// and 401 a request that did carry a key. The body itself is optional, so a
	// decode failure is not fatal: a header or query param can still satisfy it.
	body, formKey, err := readCaptureBody(r)
	if err != nil {
		twincore.JSON(w, http.StatusBadRequest, map[string]any{
			"status": 0,
			"error":  "Invalid request body: " + err.Error(),
		})
		return
	}
	var req flagsRequest
	_ = json.Unmarshal(body, &req)
	flagsKey := req.APIKey
	if flagsKey == "" {
		flagsKey = req.Token
	}
	if flagsKey == "" {
		flagsKey = formKey
	}
	if resolveAPIKey(r, flagsKey, nil) == "" {
		noKeyError(w)
		return
	}
	distinctID := req.DistinctID
	if distinctID == "" {
		distinctID = req.DollarDistinctID
	}
	if distinctID == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("The distinct_id field is missing from the request. Please include a valid identifier."))
		return
	}
	person := req.PersonProperties
	if person == nil {
		person = req.DollarProperties
	}

	flags := h.store.GetFeatureFlags()
	if keys := append(req.FlagKeys, req.FlagKeysToEval...); len(keys) > 0 {
		wanted := make(map[string]store.FeatureFlag, len(keys))
		for _, k := range keys {
			if f, ok := flags[k]; ok {
				wanted[k] = f
			}
		}
		flags = wanted
	}
	results := evaluateFlags(flags, distinctID, person)

	resp := map[string]any{
		"errorsWhileComputingFlags": false,
		"requestId":                 requestUUID(h.store.Events.NextID()),
		"evaluatedAt":               h.store.Clock.Now().UnixMilli(),
		"quotaLimited":              []string{},
	}
	if r.URL.Query().Get("v") == "4" {
		resp["flags"] = flagsV4(results)
	} else {
		resp["flags"] = flagsV2(results)
	}
	twincore.JSON(w, http.StatusOK, resp)
}

// requestUUID renders an emulator id as the UUID the vendor's requestId is,
// from the first 16 bytes of its SHA-256 with the version 4 and RFC 4122
// variant bits set. The id counts up from the emulator's start, so a run
// repeats.
func requestUUID(id string) string {
	sum := sha256.Sum256([]byte(id))
	sum[6] = sum[6]&0x0f | 0x40 // version 4
	sum[8] = sum[8]&0x3f | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// LocalEvaluation handles GET /api/feature_flag/local_evaluation
// Returns flag definitions for local evaluation by the SDK.
func (h *Handler) LocalEvaluation(w http.ResponseWriter, r *http.Request) {
	// Check for personal API key in Authorization header
	auth := r.Header.Get("Authorization")
	if auth == "" {
		twincore.JSON(w, http.StatusUnauthorized, map[string]any{
			"type":   "authentication_error",
			"code":   "unauthorized",
			"detail": "Personal API key required. Pass as Authorization: Bearer <key>.",
		})
		return
	}

	flags := h.store.GetFeatureFlags()

	// Build flag definitions for local evaluation
	flagDefs := make([]map[string]any, 0, len(flags))
	for _, flag := range flags {
		def := map[string]any{
			"id":                 flag.Key,
			"key":                flag.Key,
			"name":               flag.Key,
			"active":             flag.Enabled,
			"is_simple_flag":     true,
			"rollout_percentage": 100,
			"filters": map[string]any{
				"groups": []map[string]any{
					{
						"rollout_percentage": 100,
					},
				},
			},
			"ensure_experience_continuity": false,
		}
		if flag.Variant != "" {
			def["filters"].(map[string]any)["multivariate"] = map[string]any{
				"variants": []map[string]any{
					{
						"key":                flag.Variant,
						"rollout_percentage": 100,
					},
				},
			}
		}
		flagDefs = append(flagDefs, def)
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"flags":              flagDefs,
		"group_type_mapping": map[string]any{},
	})
}
