package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// captureRequest represents a PostHog capture request body.
type captureRequest struct {
	APIKey string `json:"api_key"`
	// UUID is the event's own id. Capture v1 sets it in code from each
	// event's required uuid; it is never decoded from a legacy body, so
	// legacy capture leaves it empty and the store assigns one.
	UUID       string         `json:"-"`
	Event      string         `json:"event"`
	DistinctID string         `json:"distinct_id"`
	Properties map[string]any `json:"properties,omitempty"`
	Timestamp  string         `json:"timestamp,omitempty"`
	// Set carries person properties posthog-go sends beside properties, as the
	// event's own $set, instead of inside properties.$set as posthog-python and
	// posthog-js do.
	Set map[string]any `json:"$set,omitempty"`
}

// batchRequest represents a PostHog batch capture request body.
type batchRequest struct {
	APIKey string           `json:"api_key"`
	Batch  []captureRequest `json:"batch"`
}

// decideRequest represents a PostHog /decide request body.
type decideRequest struct {
	APIKey           string         `json:"api_key"`
	DistinctID       string         `json:"distinct_id"`
	Token            string         `json:"token"`
	PersonProperties map[string]any `json:"person_properties"`
}

// resolveAPIKey returns the project key for a request, checking every place
// PostHog accepts one: the body's api_key, the X-PostHog-Api-Key header, the
// Authorization header, the ?api_key query param, and properties.$token, which
// is where the JS SDK puts it. Any non-empty key is accepted — this twin has no
// project registry to validate against, so it distinguishes "no key" from "some
// key" rather than "right key" from "wrong key".
func resolveAPIKey(r *http.Request, bodyKey string, props map[string]any) string {
	if bodyKey != "" {
		return bodyKey
	}
	if key := apiKeyFromRequest(r); key != "" {
		return key
	}
	if props != nil {
		if token, ok := props["$token"].(string); ok && token != "" {
			return token
		}
	}
	return ""
}

// distinctIDOf returns an event's distinct id: its own field, else the
// distinct_id or $distinct_id inside properties. posthog-go sends an alias
// event with the id only in properties, and posthog-js repeats it there. That
// the vendor reads it from properties is INFERENCE from the SDK payloads; it
// was not observed.
func distinctIDOf(e captureRequest) string {
	if e.DistinctID != "" {
		return e.DistinctID
	}
	for _, k := range []string{"distinct_id", "$distinct_id"} {
		if v, ok := e.Properties[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// eventKey returns the project key carried by a single batch event, from its
// own api_key or its properties.$token.
func eventKey(e captureRequest) string {
	if e.APIKey != "" {
		return e.APIKey
	}
	if t, ok := e.Properties["$token"].(string); ok {
		return t
	}
	return ""
}

// CaptureEvent handles POST /capture, POST /e and POST /i/v0/e.
// Requires a project key; answers 401 without one. The body is one event or
// a JSON array of events, the form posthog-js's request queue flushes
// (INFERENCE from posthog-js source, not observed on the vendor), or a
// {api_key, batch} envelope as posthog-js 1.455.4 sends (INFERENCE). An array
// takes its project key as /batch/ does: from the request, else from the first
// event carrying one, and one rejected event rejects the whole request.
func (h *Handler) CaptureEvent(w http.ResponseWriter, r *http.Request) {
	body, formKey, err := readCaptureBody(r)
	if err != nil {
		ingestBodyError(w, err)
		return
	}
	if ingestEmptyBody(body) {
		ingestText(w, http.StatusBadRequest, msgNoPayload)
		return
	}
	events, err := decodeCaptureEvents(body)
	if err != nil {
		ingestText(w, http.StatusBadRequest, msgParsePrefix+err.Error())
		return
	}

	token := ""
	if len(events) > 0 {
		captureKey := events[0].APIKey
		if captureKey == "" {
			captureKey = formKey
		}
		token = resolveAPIKey(r, captureKey, events[0].Properties)
	} else {
		token = resolveAPIKey(r, formKey, nil)
	}
	for i := 1; token == "" && i < len(events); i++ {
		token = eventKey(events[i])
	}
	if token == "" {
		ingestText(w, http.StatusUnauthorized, msgNoAPIKey)
		return
	}

	if len(events) == 0 {
		ingestText(w, http.StatusBadRequest, msgEmptyBatch)
		return
	}
	for i := range events {
		if msg := validateIngestEvent(&events[i]); msg != "" {
			ingestText(w, http.StatusBadRequest, msg)
			return
		}
	}

	for _, event := range events {
		h.storeEvent(event, token)
	}

	ingestOK(w)
}

// captureBody is a single-event capture body, or the {"api_key":..,"batch":[..]}
// envelope posthog-js 1.455.4 posts uncompressed captures in (INFERENCE from
// that SDK's behaviour, not observed on the vendor).
type captureBody struct {
	captureRequest
	Batch *[]captureRequest `json:"batch"`
}

// decodeCaptureEvents reads a capture body as a JSON array of events when it
// is one, as the events of a {api_key, batch} envelope when it is one, with
// the envelope's api_key applied to every event, and as a single event
// otherwise.
func decodeCaptureEvents(body []byte) ([]captureRequest, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '[' {
		var events []captureRequest
		if err := dec.Decode(&events); err != nil {
			return nil, err
		}
		return events, nil
	}
	var req captureBody
	if err := dec.Decode(&req); err != nil {
		return nil, err
	}
	if req.Batch != nil {
		events := *req.Batch
		if req.APIKey != "" {
			for i := range events {
				events[i].APIKey = req.APIKey
			}
		}
		return events, nil
	}
	return []captureRequest{req.captureRequest}, nil
}

// validateIngestEvent applies the checks every capture route makes on one
// event, in the order the capture service reports them: an event name, then a
// distinct_id (its own field, else inside properties). It cuts a distinct_id
// over 200 characters to 200 (ph-ee-002, a hypothesis from the docs, not
// observed) and returns the text/plain rejection, or "" when the event is
// accepted. The rejections are observed on /i/v0/e/ (ph-ee-014); /capture/
// and /e/ share them by the same service (INFERENCE).
func validateIngestEvent(e *captureRequest) string {
	if e.Event == "" {
		return msgNoEventName
	}
	e.DistinctID = distinctIDOf(*e)
	if e.DistinctID == "" {
		return msgNoDistinctID
	}
	if r := []rune(e.DistinctID); len(r) > maxDistinctIDLen {
		e.DistinctID = string(r[:maxDistinctIDLen])
	}
	return ""
}

// BatchCapture handles POST /batch. Requires a project key on the envelope or
// on any event in the batch; answers 401 without one.
func (h *Handler) BatchCapture(w http.ResponseWriter, r *http.Request) {
	body, formKey, err := readCaptureBody(r)
	if err != nil {
		ingestBodyError(w, err)
		return
	}
	if ingestEmptyBody(body) {
		ingestText(w, http.StatusBadRequest, msgNoPayload)
		return
	}
	var req batchRequest
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil {
		ingestText(w, http.StatusBadRequest, msgParsePrefix+err.Error())
		return
	}

	// PostHog reads a batch's project key once, from the envelope or else from
	// the first event that carries one, and files the whole batch under that
	// project. Resolve it the same way and store it on every event, so a later
	// event's own api_key or $token never splits the batch across projects.
	envelopeKey := req.APIKey
	if envelopeKey == "" {
		envelopeKey = formKey
	}
	token := resolveAPIKey(r, envelopeKey, nil)
	for i := 0; token == "" && i < len(req.Batch); i++ {
		token = eventKey(req.Batch[i])
	}
	if token == "" {
		ingestText(w, http.StatusUnauthorized, msgNoAPIKey)
		return
	}

	// Validate the whole batch before storing any of it: the capture service
	// answers one status for the request, so a rejected event rejects the
	// batch. An empty batch is 400 (ph-br-004, observed); a missing event name
	// or distinct_id is 400 as on the single-event route (ph-ee-014, observed
	// there; /batch/ itself was not probed for these two, ph-ee-001).
	if len(req.Batch) == 0 {
		ingestText(w, http.StatusBadRequest, msgEmptyBatch)
		return
	}
	for i := range req.Batch {
		if msg := validateIngestEvent(&req.Batch[i]); msg != "" {
			ingestText(w, http.StatusBadRequest, msg)
			return
		}
	}

	for _, event := range req.Batch {
		h.storeEvent(event, token)
	}

	ingestOK(w)
}

// Decide handles POST /decide/ (feature flag evaluation, the legacy shape).
// Requires a project key, sent as api_key or token; answers 401 without one.
// It answers {featureFlags, featureFlagPayloads, errorsWhileComputingFlags,
// requestId, evaluatedAt} from the evaluation /flags uses (ph-br-005, D9).
func (h *Handler) Decide(w http.ResponseWriter, r *http.Request) {
	// Same body handling as /capture and /flags: posthog-js sends /decide
	// form-wrapped and compressed too, and a plain json.Decoder would 400 those
	// even when they carry a valid token.
	body, formKey, err := readCaptureBody(r)
	if err != nil {
		twincore.JSON(w, http.StatusBadRequest, map[string]any{
			"status": 0,
			"error":  "Invalid request body: " + err.Error(),
		})
		return
	}
	var req decideRequest
	if err := json.Unmarshal(body, &req); err != nil {
		twincore.JSON(w, http.StatusBadRequest, map[string]any{
			"status": 0,
			"error":  "Invalid request body: " + err.Error(),
		})
		return
	}

	// /decide takes the project key as either api_key or token.
	decideKey := req.APIKey
	if decideKey == "" {
		decideKey = req.Token
	}
	if decideKey == "" {
		decideKey = formKey
	}
	if resolveAPIKey(r, decideKey, nil) == "" {
		noKeyError(w)
		return
	}

	// The legacy shape comes from the same evaluation as /flags (ph-br-005),
	// so a condition set, a rollout or a variant decides here exactly as it
	// does there. A request with no distinct_id evaluates for the empty id:
	// whether /decide answers 400 for it as /flags does was not observed
	// (INFERENCE).
	results := evaluateFlags(h.store.GetFeatureFlags(), nil, req.DistinctID, req.PersonProperties)
	featureFlags, featureFlagPayloads := legacyFlags(results)

	twincore.JSON(w, http.StatusOK, map[string]any{
		"featureFlags":              featureFlags,
		"featureFlagPayloads":       featureFlagPayloads,
		"errorsWhileComputingFlags": false,
		"requestId":                 requestUUID(h.store.Events.NextID()),
		"evaluatedAt":               h.store.Clock.Now().UnixMilli(),
		"quotaLimited":              []string{},
	})
}

// storeEvent saves a captured event to the store and processes special event types.
func (h *Handler) storeEvent(req captureRequest, token string) {
	now := h.store.Clock.Now()

	ts := req.Timestamp
	if ts == "" {
		ts = now.UTC().Format(time.RFC3339)
	}

	id := req.UUID
	if id == "" {
		id = h.store.Events.NextID()
	}

	// Fold a top-level $set (posthog-go) into a copy of properties.$set, so the
	// stored event reads back the same as one sent by posthog-python or
	// posthog-js. The request's own map is left untouched.
	props := req.Properties
	if len(req.Set) > 0 {
		props = make(map[string]any, len(req.Properties)+1)
		for k, v := range req.Properties {
			props[k] = v
		}
		set := make(map[string]any, len(req.Set))
		if existing, ok := req.Properties["$set"].(map[string]any); ok {
			for k, v := range existing {
				set[k] = v
			}
		}
		for k, v := range req.Set {
			set[k] = v
		}
		props["$set"] = set
	}

	if props == nil {
		props = map[string]any{}
	}
	evt := store.StoredEvent{
		UUID:       id,
		Event:      req.Event,
		DistinctID: req.DistinctID,
		Properties: props,
		Timestamp:  ts,
		Token:      token,
		ReceivedAt: now.UTC().Format(time.RFC3339),
	}

	h.store.Events.Set(id, evt)

	// Process special event types (store-level processing for API responses).
	switch req.Event {
	case "$identify":
		h.processIdentify(req, ts)
	case "$create_alias":
		h.processAlias(req, ts)
	case "$groupidentify":
		h.processGroupIdentify(req, ts)
	}
}

// processIdentify upserts a Person from an $identify event.
func (h *Handler) processIdentify(req captureRequest, ts string) {
	props := make(map[string]any)

	// Merge $set properties, from properties.$set and from the event's own $set.
	if req.Properties != nil {
		if setProps, ok := req.Properties["$set"].(map[string]any); ok {
			for k, v := range setProps {
				props[k] = v
			}
		}
	}
	for k, v := range req.Set {
		props[k] = v
	}

	// Check if person already exists and merge. Any id that resolves to the
	// person finds it, so an identify after an alias updates the same person.
	ids, existing := h.store.Persons.FilterWithIDs(func(_ string, p store.Person) bool {
		return p.HasID(req.DistinctID)
	})

	if len(existing) > 0 {
		for k, v := range existing[0].Properties {
			if _, exists := props[k]; !exists {
				props[k] = v
			}
		}
		h.store.Persons.Set(ids[0], store.Person{
			DistinctID:  existing[0].DistinctID,
			DistinctIDs: existing[0].IDs(),
			Properties:  props,
			CreatedAt:   existing[0].CreatedAt,
		})
	} else {
		id := h.store.Persons.NextID()
		h.store.Persons.Set(id, store.Person{
			DistinctID:  req.DistinctID,
			DistinctIDs: []string{req.DistinctID},
			Properties:  props,
			CreatedAt:   ts,
		})
	}

	// posthog-js sends the anonymous id it used before login; identify joins
	// it to the person.
	if anon, _ := req.Properties["$anon_distinct_id"].(string); anon != "" {
		h.joinDistinctID(req.DistinctID, anon)
	}
}

// joinDistinctID makes other resolve to the person that primary resolves to.
// When other already belongs to a different person, that person's ids and
// properties are folded in (the surviving person's own properties win) and
// its record is removed. A primary with no person is left alone: an alias
// does not create one. INFERENCE: the vendor merges persons on identify and
// alias; the emulator does the same for ids and properties only.
func (h *Handler) joinDistinctID(primary, other string) {
	pids, owners := h.store.Persons.FilterWithIDs(func(_ string, p store.Person) bool {
		return p.HasID(primary)
	})
	if len(owners) == 0 {
		return
	}
	keep := owners[0]
	if keep.HasID(other) {
		return
	}
	merged := append([]string{}, keep.IDs()...)
	props := make(map[string]any, len(keep.Properties))
	for k, v := range keep.Properties {
		props[k] = v
	}
	oids, others := h.store.Persons.FilterWithIDs(func(_ string, p store.Person) bool {
		return p.HasID(other)
	})
	if len(others) > 0 {
		merged = append(merged, others[0].IDs()...)
		for k, v := range others[0].Properties {
			if _, ok := props[k]; !ok {
				props[k] = v
			}
		}
		h.store.Persons.Delete(oids[0])
	} else {
		merged = append(merged, other)
	}
	h.store.Persons.Set(pids[0], store.Person{
		DistinctID:  keep.DistinctID,
		DistinctIDs: merged,
		Properties:  props,
		CreatedAt:   keep.CreatedAt,
	})
}

// processAlias stores an AliasMapping from a $create_alias event.
func (h *Handler) processAlias(req captureRequest, ts string) {
	alias := ""
	if req.Properties != nil {
		if a, ok := req.Properties["alias"].(string); ok {
			alias = a
		}
	}
	if alias == "" {
		return
	}

	id := h.store.Aliases.NextID()
	h.store.Aliases.Set(id, store.AliasMapping{
		Alias:      alias,
		DistinctID: req.DistinctID,
		CreatedAt:  ts,
	})
	h.joinDistinctID(req.DistinctID, alias)
}

// processGroupIdentify upserts a Group from a $groupidentify event.
func (h *Handler) processGroupIdentify(req captureRequest, ts string) {
	if req.Properties == nil {
		return
	}

	groupType, _ := req.Properties["$group_type"].(string)
	groupKey, _ := req.Properties["$group_key"].(string)
	if groupType == "" || groupKey == "" {
		return
	}

	props := make(map[string]any)
	if setProps, ok := req.Properties["$group_set"].(map[string]any); ok {
		for k, v := range setProps {
			props[k] = v
		}
	}

	// Check if group already exists
	ids, existing := h.store.Groups.FilterWithIDs(func(_ string, g store.Group) bool {
		return g.Type == groupType && g.Key == groupKey
	})

	if len(existing) > 0 {
		// Merge properties
		for k, v := range existing[0].Properties {
			if _, exists := props[k]; !exists {
				props[k] = v
			}
		}
		h.store.Groups.Set(ids[0], store.Group{
			Type:       groupType,
			Key:        groupKey,
			Properties: props,
			CreatedAt:  existing[0].CreatedAt,
		})
		return
	}

	id := h.store.Groups.NextID()
	h.store.Groups.Set(id, store.Group{
		Type:       groupType,
		Key:        groupKey,
		Properties: props,
		CreatedAt:  ts,
	})
}

// AdminListEvents handles GET /admin/events
// Supports ?event={name} and ?distinct_id={id} query parameters.
func (h *Handler) AdminListEvents(w http.ResponseWriter, r *http.Request) {
	eventFilter := r.URL.Query().Get("event")
	distinctIDFilter := r.URL.Query().Get("distinct_id")

	events := h.store.Events.List()

	if eventFilter != "" || distinctIDFilter != "" {
		filtered := []store.StoredEvent{}
		for _, evt := range events {
			if eventFilter != "" && evt.Event != eventFilter {
				continue
			}
			if distinctIDFilter != "" && evt.DistinctID != distinctIDFilter {
				continue
			}
			filtered = append(filtered, evt)
		}
		events = filtered
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"events": events,
		"total":  len(events),
	})
}

// AdminSetFeatureFlags handles POST /admin/feature-flags
func (h *Handler) AdminSetFeatureFlags(w http.ResponseWriter, r *http.Request) {
	var flags []store.FeatureFlag
	if err := json.NewDecoder(r.Body).Decode(&flags); err != nil {
		twincore.Error(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	h.store.SetFeatureFlags(flags)

	twincore.JSON(w, http.StatusOK, map[string]any{
		"status": "set",
		"flags":  h.store.GetFeatureFlags(),
	})
}

// seedRequest is the body of POST /admin/seed. A key left out leaves that
// part of the state alone; a key present replaces it.
type seedRequest struct {
	FeatureFlags       *[]store.FeatureFlag        `json:"feature_flags"`
	EarlyAccessFeature *[]store.EarlyAccessFeature `json:"early_access_features"`
}

// earlyAccessStages is the vendor's stage enum (OpenAPI StageEnum).
var earlyAccessStages = map[string]bool{
	"draft": true, "concept": true, "alpha": true, "beta": true,
	"general-availability": true, "archived": true,
}

// AdminSeed handles POST /admin/seed, the one call a test makes to set up
// evaluation without the Management routes: full flag records (filters,
// variants, payloads, ids) and early access features. It is a test affordance
// of the emulator with no vendor equivalent, so nothing here is INFERENCE
// about the vendor. Flags replace all flags, as POST /admin/feature-flags
// does; features replace all features. The whole body is checked before
// anything is stored, so a bad record seeds nothing. A feature with no id gets
// the next free eaf_NNNNNN and one with no created_at gets the emulator clock.
func (h *Handler) AdminSeed(w http.ResponseWriter, r *http.Request) {
	var req seedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		twincore.Error(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.FeatureFlags != nil {
		keys := map[string]bool{}
		ids := map[int]bool{}
		for i, f := range *req.FeatureFlags {
			switch {
			case f.Key == "":
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("feature_flags[%d]: key is required", i))
				return
			case keys[f.Key]:
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("feature_flags[%d]: key %q is used twice", i, f.Key))
				return
			case f.ID != 0 && ids[f.ID]:
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("feature_flags[%d]: id %d is used twice", i, f.ID))
				return
			}
			keys[f.Key] = true
			ids[f.ID] = true
		}
	}
	var features []store.EarlyAccessFeature
	if req.EarlyAccessFeature != nil {
		now := h.store.Clock.Now().UTC().Format(time.RFC3339)
		supplied := map[string]bool{}
		for _, f := range *req.EarlyAccessFeature {
			supplied[f.ID] = true
		}
		seen := map[string]bool{}
		next := 0
		for i, f := range *req.EarlyAccessFeature {
			if f.ID == "" {
				for {
					next++
					f.ID = fmt.Sprintf("eaf_%06d", next)
					if !supplied[f.ID] {
						break
					}
				}
			}
			if f.CreatedAt == "" {
				f.CreatedAt = now
			}
			switch {
			case f.Name == "":
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("early_access_features[%d]: name is required", i))
				return
			case f.FlagKey == "":
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("early_access_features[%d]: flag_key is required", i))
				return
			case !earlyAccessStages[f.Stage]:
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("early_access_features[%d]: stage %q is not one of draft, concept, alpha, beta, general-availability, archived", i, f.Stage))
				return
			case seen[f.ID]:
				twincore.Error(w, http.StatusBadRequest, fmt.Sprintf("early_access_features[%d]: id %q is used twice", i, f.ID))
				return
			}
			seen[f.ID] = true
			features = append(features, f)
		}
	}

	if req.FeatureFlags != nil {
		h.store.SetFeatureFlags(*req.FeatureFlags)
	}
	if req.EarlyAccessFeature != nil {
		h.store.SetEarlyAccessFeatures(features)
	}
	twincore.JSON(w, http.StatusOK, map[string]any{
		"status":                "seeded",
		"feature_flags":         len(h.store.GetFeatureFlags()),
		"early_access_features": len(h.store.ListEarlyAccessFeatures()),
	})
}

// AdminGetFeatureFlags handles GET /admin/feature-flags
func (h *Handler) AdminGetFeatureFlags(w http.ResponseWriter, r *http.Request) {
	twincore.JSON(w, http.StatusOK, h.store.GetFeatureFlags())
}

// AdminListPersons handles GET /admin/persons
// Supports ?distinct_id={id}, which matches any id that resolves to the person.
func (h *Handler) AdminListPersons(w http.ResponseWriter, r *http.Request) {
	distinctIDFilter := r.URL.Query().Get("distinct_id")

	persons := h.store.Persons.List()

	if distinctIDFilter != "" {
		filtered := []store.Person{}
		for _, p := range persons {
			if p.HasID(distinctIDFilter) {
				filtered = append(filtered, p)
			}
		}
		persons = filtered
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"persons": persons,
		"total":   len(persons),
	})
}

// AdminListAliases handles GET /admin/aliases
func (h *Handler) AdminListAliases(w http.ResponseWriter, r *http.Request) {
	aliases := h.store.Aliases.List()

	twincore.JSON(w, http.StatusOK, map[string]any{
		"aliases": aliases,
		"total":   len(aliases),
	})
}

// AdminListGroups handles GET /admin/groups
// Supports ?type={groupType} and ?key={groupKey} query parameters.
func (h *Handler) AdminListGroups(w http.ResponseWriter, r *http.Request) {
	typeFilter := r.URL.Query().Get("type")
	keyFilter := r.URL.Query().Get("key")

	groups := h.store.Groups.List()

	if typeFilter != "" || keyFilter != "" {
		filtered := []store.Group{}
		for _, g := range groups {
			if (typeFilter == "" || g.Type == typeFilter) && (keyFilter == "" || g.Key == keyFilter) {
				filtered = append(filtered, g)
			}
		}
		groups = filtered
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"groups": groups,
		"total":  len(groups),
	})
}
