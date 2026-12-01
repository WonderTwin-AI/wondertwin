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
	Properties map[string]any `json:"properties,omitempty"`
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
// back as before. Filters is the JSON object exactly as the client sent it, so
// keys the emulator does not model (super_groups, holdout_groups) and payloads
// sent as objects or strings read back unchanged; TypedFilters decodes it for
// evaluation. Until the evaluation slices read Filters, Enabled, Variant and
// Payload still decide an evaluation.
type FeatureFlag struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Variant string `json:"variant,omitempty"` // optional multivariate variant
	Payload string `json:"payload,omitempty"` // optional JSON payload

	ID        int            `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Filters   map[string]any `json:"filters,omitempty"`
	Deleted   bool           `json:"deleted,omitempty"`
	Archived  bool           `json:"archived,omitempty"`
	Version   int            `json:"version,omitempty"`
	Tags      []string       `json:"tags,omitempty"`
	CreatedBy map[string]any `json:"created_by,omitempty"`
	CreatedAt string         `json:"created_at,omitempty"`
	UpdatedAt string         `json:"updated_at,omitempty"`
}

// TypedFilters decodes the stored filters into the shape evaluation reads.
// Keys the typed form does not declare are left out of it, not out of Filters.
func (f FeatureFlag) TypedFilters() (*FeatureFlagFilters, error) {
	if f.Filters == nil {
		return nil, nil
	}
	raw, err := json.Marshal(f.Filters)
	if err != nil {
		return nil, err
	}
	var typed FeatureFlagFilters
	if err := json.Unmarshal(raw, &typed); err != nil {
		return nil, err
	}
	return &typed, nil
}

// FeatureFlagFilters is a flag's targeting: condition groups with rollout
// percentages and properties, multivariate variants and payloads
// (record-type-catalog.json, FeatureFlagFilters; ph-br-006). Properties and
// payload values stay generic so every operator, property type and payload
// shape the vendor accepts decodes. INFERENCE: payloads sent as JSON objects
// rather than JSON-encoded strings are accepted; the vendor was not observed
// with them.
type FeatureFlagFilters struct {
	Groups                    []FlagConditionGroup `json:"groups,omitempty"`
	Multivariate              *FlagMultivariate    `json:"multivariate,omitempty"`
	Payloads                  map[string]any       `json:"payloads,omitempty"`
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

// Person represents an identified user with properties.
type Person struct {
	DistinctID string         `json:"distinct_id"`
	Properties map[string]any `json:"properties,omitempty"`
	CreatedAt  string         `json:"created_at"`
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
