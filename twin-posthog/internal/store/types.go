// Package store defines the PostHog twin's state types and in-memory store.
package store

import "encoding/json"

// StoredEvent is an analytics event the emulator holds after capture. Token is
// the project key the event arrived under; ReceivedAt is read from the
// emulator clock, so it is deterministic when the clock is seeded.
type StoredEvent struct {
	UUID       string         `json:"uuid"`
	Event      string         `json:"event"`
	DistinctID string         `json:"distinct_id"`
	Properties map[string]any `json:"properties"`
	Timestamp  string         `json:"timestamp"`
	Token      string         `json:"token"`
	ReceivedAt string         `json:"received_at"`
}

// FeatureFlag is a PostHog feature flag record. Key, Enabled, Variant and
// Payload are the shape the admin seed route and the evaluation routes read
// today; Enabled is the vendor's "active". The remaining fields are the
// management record (record-type-catalog.json, FeatureFlag): a numeric ID,
// Version, Filters, soft-delete and archive flags, and audit fields. They are
// omitted from JSON when empty, so a flag seeded in the legacy shape reads
// back as before. An empty but present Filters is still written, so a flag
// created with filters {} keeps them through a state save and load. Filters
// is the JSON object as the client sent it, plus a null
// aggregation_group_type_index on the filters and each group when a groups
// list is sent, so keys the emulator does not model (super_groups,
// holdout_groups) and payloads sent as objects or strings read back
// unchanged. Evaluation reads Filters; a flag seeded
// without Filters is still decided by Enabled, Variant and Payload.
type FeatureFlag struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Variant string `json:"variant,omitempty"` // optional multivariate variant
	Payload string `json:"payload,omitempty"` // optional JSON payload

	ID       int            `json:"id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Filters  map[string]any `json:"filters,omitempty"`
	Deleted  bool           `json:"deleted,omitempty"`
	Archived bool           `json:"archived,omitempty"`
	// RemoteConfiguration marks a flag the remote_config route serves, and
	// EncryptedPayloads that its payload is held encrypted by the vendor. The
	// emulator stores the payload as sent and does not encrypt it.
	RemoteConfiguration bool           `json:"is_remote_configuration,omitempty"`
	EncryptedPayloads   bool           `json:"has_encrypted_payloads,omitempty"`
	Version             int            `json:"version,omitempty"`
	Tags                []string       `json:"tags,omitempty"`
	CreatedBy           map[string]any `json:"created_by,omitempty"`
	CreatedAt           string         `json:"created_at,omitempty"`
	UpdatedAt           string         `json:"updated_at,omitempty"`
}

// MarshalJSON writes Filters when it is present but empty, which omitempty
// alone would drop, so absent and empty filters stay distinct.
func (f FeatureFlag) MarshalJSON() ([]byte, error) {
	type plain FeatureFlag
	if f.Filters == nil || len(f.Filters) > 0 {
		return json.Marshal(plain(f))
	}
	return json.Marshal(struct {
		plain
		Filters map[string]any `json:"filters"`
	}{plain(f), f.Filters})
}

// FeatureFlagFilters is a flag's targeting: condition groups with rollout
// percentages and properties, multivariate variants and payloads
// (record-type-catalog.json, FeatureFlagFilters; ph-br-006). It is the typed
// view an evaluation slice decodes FeatureFlag.Filters into; storage and
// responses use FeatureFlag.Filters as sent, not this struct.
type FeatureFlagFilters struct {
	Groups                    []FlagConditionGroup `json:"groups,omitempty"`
	Multivariate              *FlagMultivariate    `json:"multivariate,omitempty"`
	Payloads                  map[string]string    `json:"payloads,omitempty"`
	AggregationGroupTypeIndex *int                 `json:"aggregation_group_type_index,omitempty"`
	FeatureEnrollment         *bool                `json:"feature_enrollment,omitempty"`
	EarlyExit                 bool                 `json:"early_exit,omitempty"`
}

// FlagConditionGroup is one condition set. Sets are OR-ed; a set matches when
// all its Properties match and the user falls inside RolloutPercentage.
type FlagConditionGroup struct {
	Properties                []map[string]any `json:"properties"`
	RolloutPercentage         *float64         `json:"rollout_percentage,omitempty"`
	Variant                   string           `json:"variant,omitempty"`
	AggregationGroupTypeIndex *int             `json:"aggregation_group_type_index,omitempty"`
}

// FlagMultivariate holds a flag's variants; their rollout percentages sum to 100.
type FlagMultivariate struct {
	Variants []FlagVariant `json:"variants"`
}

// FlagVariant is one multivariate variant.
type FlagVariant struct {
	Key               string  `json:"key"`
	Name              string  `json:"name,omitempty"`
	RolloutPercentage float64 `json:"rollout_percentage"`
}

// Person represents an identified user with properties. DistinctID is the
// id the person was created under; DistinctIDs holds every id that resolves
// to it, that one included, so an alias or an $anon_distinct_id merge shows
// here. A person saved before DistinctIDs existed reads back with it empty:
// use IDs.
type Person struct {
	DistinctID  string         `json:"distinct_id"`
	DistinctIDs []string       `json:"distinct_ids"`
	Properties  map[string]any `json:"properties"`
	CreatedAt   string         `json:"created_at"`
}

// IDs returns every distinct id that resolves to the person.
func (p Person) IDs() []string {
	if len(p.DistinctIDs) > 0 {
		return p.DistinctIDs
	}
	return []string{p.DistinctID}
}

// HasID reports whether id resolves to the person.
func (p Person) HasID(id string) bool {
	for _, d := range p.IDs() {
		if d == id {
			return true
		}
	}
	return false
}

// AliasMapping links two distinct IDs.
type AliasMapping struct {
	Alias      string `json:"alias"`
	DistinctID string `json:"distinct_id"`
	CreatedAt  string `json:"created_at"`
}

// Group represents a group identity.
type Group struct {
	Type       string         `json:"type"`
	Key        string         `json:"key"`
	Properties map[string]any `json:"properties,omitempty"`
	CreatedAt  string         `json:"created_at"`
}

// EarlyAccessFeature is an early access feature attached to a flag
// (record-type-catalog.json, EarlyAccessFeature). FlagKey names the flag it
// enables; the public list passes it through unchanged and does not look the
// flag up.
type EarlyAccessFeature struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Description      string         `json:"description,omitempty"`
	Stage            string         `json:"stage"`
	DocumentationURL string         `json:"documentation_url,omitempty"`
	FlagKey          string         `json:"flag_key"`
	Payload          map[string]any `json:"payload,omitempty"`
	CreatedAt        string         `json:"created_at,omitempty"`
}
