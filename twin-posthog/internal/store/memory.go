package store

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	pkgstate "github.com/wondertwin-ai/wondertwin/twinkit/state"
)

// MemoryStore holds all PostHog twin state in memory.
type MemoryStore struct {
	Events  *pkgstate.Store[StoredEvent]
	Persons *pkgstate.Store[Person]
	Aliases *pkgstate.Store[AliasMapping]
	Groups  *pkgstate.Store[Group]
	Clock   *pkgstate.Clock

	mu           sync.RWMutex
	FeatureFlags map[string]FeatureFlag
	lastFlagID   int
	earlyAccess  map[string]EarlyAccessFeature
}

// surveyFlagPrefix marks the vendor's internal survey-targeting flags. They
// are evaluated like any flag but absent from the flag list and from
// /flags/definitions (ph-br-007).
const surveyFlagPrefix = "survey-targeting-"

// ErrFlagKeyTaken is returned by CreateFlag when a flag that is not deleted
// already uses the key. The vendor answers 400 code "unique" (ph-br-009).
var ErrFlagKeyTaken = errors.New("a feature flag with this key already exists")

// ErrFlagNotFound is returned by UpdateFlag when no flag has the id.
var ErrFlagNotFound = errors.New("no feature flag with this id")

// New creates a new MemoryStore with empty state.
func New() *MemoryStore {
	return &MemoryStore{
		Events:       pkgstate.New[StoredEvent]("evt"),
		Persons:      pkgstate.New[Person]("per"),
		Aliases:      pkgstate.New[AliasMapping]("als"),
		Groups:       pkgstate.New[Group]("grp"),
		Clock:        pkgstate.NewClock(),
		FeatureFlags: make(map[string]FeatureFlag),
		earlyAccess:  make(map[string]EarlyAccessFeature),
	}
}

// SetEarlyAccessFeature stores a feature by id, replacing any with that id.
func (s *MemoryStore) SetEarlyAccessFeature(f EarlyAccessFeature) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.earlyAccess[f.ID] = f
}

// SetEarlyAccessFeatures replaces every early access feature.
func (s *MemoryStore) SetEarlyAccessFeatures(features []EarlyAccessFeature) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.earlyAccess = make(map[string]EarlyAccessFeature, len(features))
	for _, f := range features {
		s.earlyAccess[f.ID] = f
	}
}

// ListEarlyAccessFeatures returns the features in id order.
func (s *MemoryStore) ListEarlyAccessFeatures() []EarlyAccessFeature {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]EarlyAccessFeature, 0, len(s.earlyAccess))
	for _, f := range s.earlyAccess {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// GetFeatureFlags returns a copy of all feature flags.
func (s *MemoryStore) GetFeatureFlags() map[string]FeatureFlag {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]FeatureFlag, len(s.FeatureFlags))
	for k, v := range s.FeatureFlags {
		out[k] = v
	}
	return out
}

// SetFeatureFlag sets or updates a feature flag by key. A flag without an id
// is given the next one, so every flag has a numeric id.
func (s *MemoryStore) SetFeatureFlag(flag FeatureFlag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if flag.ID == 0 {
		if prev, ok := s.FeatureFlags[flag.Key]; ok && prev.ID != 0 {
			flag.ID = prev.ID
		} else {
			flag.ID = s.nextFlagIDLocked()
		}
	}
	s.noteFlagIDLocked(flag.ID)
	s.FeatureFlags[flag.Key] = flag
}

// SetFeatureFlags replaces all feature flags, giving each without an id the
// next one. The id counter keeps rising across a replacement, so an id is
// never reused until Reset.
func (s *MemoryStore) SetFeatureFlags(flags []FeatureFlag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.FeatureFlags = make(map[string]FeatureFlag, len(flags))
	for _, f := range flags {
		s.noteFlagIDLocked(f.ID)
	}
	for _, f := range flags {
		if f.ID == 0 {
			f.ID = s.nextFlagIDLocked()
		}
		s.FeatureFlags[f.Key] = f
	}
}

func (s *MemoryStore) nextFlagIDLocked() int {
	s.lastFlagID++
	return s.lastFlagID
}

// noteFlagIDLocked keeps the counter above any id a caller supplied.
func (s *MemoryStore) noteFlagIDLocked(id int) {
	if id > s.lastFlagID {
		s.lastFlagID = id
	}
}

// CreateFlag adds a flag with the next numeric id (increasing from 1), Version
// 1 and creation and update times from the emulator clock, and returns it.
// It fails with ErrFlagKeyTaken when a flag that is not deleted has the key. A
// key held only by a soft-deleted flag is reused and the old record is
// replaced; that the vendor allows this is INFERENCE, not observed.
func (s *MemoryStore) CreateFlag(flag FeatureFlag) (FeatureFlag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.FeatureFlags[flag.Key]; ok && !prev.Deleted {
		return FeatureFlag{}, ErrFlagKeyTaken
	}
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	flag.ID = s.nextFlagIDLocked()
	flag.Deleted = false
	if flag.Version == 0 {
		flag.Version = 1
	}
	if flag.CreatedAt == "" {
		flag.CreatedAt = now
	}
	flag.UpdatedAt = now
	s.FeatureFlags[flag.Key] = flag
	return flag, nil
}

// UpdateFlag applies change to the flag with a numeric id and returns the
// stored result. The id, creation time and creator are kept whatever change
// does to them; Version rises by one and UpdatedAt takes the emulator clock
// (that the vendor bumps version on every update is INFERENCE, not observed).
// A change of key fails with ErrFlagKeyTaken when another flag that is not
// deleted holds the new key, and the record is left as it was. A key held
// only by a soft-deleted flag is taken over and that record dropped, as
// CreateFlag does. It fails with ErrFlagNotFound when no flag has the id.
func (s *MemoryStore) UpdateFlag(id int, change func(*FeatureFlag)) (FeatureFlag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldKey, found := "", false
	for k, f := range s.FeatureFlags {
		if f.ID == id {
			oldKey, found = k, true
			break
		}
	}
	if !found {
		return FeatureFlag{}, ErrFlagNotFound
	}
	flag := s.FeatureFlags[oldKey]
	kept := flag
	change(&flag)
	flag.ID, flag.CreatedAt, flag.CreatedBy = kept.ID, kept.CreatedAt, kept.CreatedBy
	if flag.Key != oldKey {
		if other, ok := s.FeatureFlags[flag.Key]; ok && !other.Deleted {
			return FeatureFlag{}, ErrFlagKeyTaken
		}
		delete(s.FeatureFlags, oldKey)
	}
	flag.Version = kept.Version + 1
	flag.UpdatedAt = s.Clock.Now().UTC().Format(time.RFC3339)
	s.FeatureFlags[flag.Key] = flag
	return flag, nil
}

// FlagByID returns the flag with a numeric id, deleted or not.
func (s *MemoryStore) FlagByID(id int) (FeatureFlag, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.FeatureFlags {
		if f.ID == id {
			return f, true
		}
	}
	return FeatureFlag{}, false
}

// ListFlags returns the flags the Management API lists, in id order: not
// deleted, and not a survey-targeting flag (ph-br-007). Evaluation reads
// GetFeatureFlags, which holds every record.
func (s *MemoryStore) ListFlags() []FeatureFlag {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FeatureFlag, 0, len(s.FeatureFlags))
	for _, f := range s.FeatureFlags {
		if f.Deleted || strings.HasPrefix(f.Key, surveyFlagPrefix) {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SoftDeleteFlag marks the flag with an id deleted and keeps the record,
// which is how the vendor deletes (ph-br-009, ph-ee-008). It returns the
// updated flag, or false when no flag has the id.
func (s *MemoryStore) SoftDeleteFlag(id int) (FeatureFlag, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.FeatureFlags {
		if f.ID == id {
			f.Deleted = true
			f.UpdatedAt = s.Clock.Now().UTC().Format(time.RFC3339)
			s.FeatureFlags[k] = f
			return f, true
		}
	}
	return FeatureFlag{}, false
}

// stateSnapshot is the JSON-serializable state for admin endpoints.
type stateSnapshot struct {
	Events       map[string]StoredEvent        `json:"events"`
	Persons      map[string]Person             `json:"persons"`
	Aliases      map[string]AliasMapping       `json:"aliases"`
	Groups       map[string]Group              `json:"groups"`
	FeatureFlags map[string]FeatureFlag        `json:"feature_flags"`
	LastFlagID   int                           `json:"last_flag_id,omitempty"`
	EarlyAccess  map[string]EarlyAccessFeature `json:"early_access_features,omitempty"`
}

// Snapshot returns the full state as a JSON-serializable value.
func (s *MemoryStore) Snapshot() any {
	return stateSnapshot{
		Events:       s.Events.Snapshot(),
		Persons:      s.Persons.Snapshot(),
		Aliases:      s.Aliases.Snapshot(),
		Groups:       s.Groups.Snapshot(),
		FeatureFlags: s.GetFeatureFlags(),
		LastFlagID:   s.flagIDCounter(),
		EarlyAccess:  s.earlyAccessCopy(),
	}
}

func (s *MemoryStore) earlyAccessCopy() map[string]EarlyAccessFeature {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]EarlyAccessFeature, len(s.earlyAccess))
	for k, v := range s.earlyAccess {
		out[k] = v
	}
	return out
}

func (s *MemoryStore) flagIDCounter() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastFlagID
}

// LoadState replaces the full state from a JSON body. Seed files and states
// saved before flags had ids carry flags without one; each gets the next id
// above the highest supplied, in key order so the result is deterministic.
func (s *MemoryStore) LoadState(data []byte) error {
	var snap stateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	s.Events.LoadSnapshot(snap.Events)
	s.Persons.LoadSnapshot(snap.Persons)
	s.Aliases.LoadSnapshot(snap.Aliases)
	s.Groups.LoadSnapshot(snap.Groups)
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.FeatureFlags != nil {
		s.FeatureFlags = snap.FeatureFlags
	}
	s.lastFlagID = snap.LastFlagID
	s.earlyAccess = make(map[string]EarlyAccessFeature, len(snap.EarlyAccess))
	for k, v := range snap.EarlyAccess {
		s.earlyAccess[k] = v
	}
	keys := make([]string, 0, len(s.FeatureFlags))
	for k, f := range s.FeatureFlags {
		s.noteFlagIDLocked(f.ID)
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if f := s.FeatureFlags[k]; f.ID == 0 {
			f.ID = s.nextFlagIDLocked()
			s.FeatureFlags[k] = f
		}
	}
	return nil
}

// Reset clears all state.
func (s *MemoryStore) Reset() {
	s.Events.Reset()
	s.Persons.Reset()
	s.Aliases.Reset()
	s.Groups.Reset()
	s.Clock.Reset()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.FeatureFlags = make(map[string]FeatureFlag)
	s.lastFlagID = 0
	s.earlyAccess = make(map[string]EarlyAccessFeature)
}
