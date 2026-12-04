package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"time"

	"github.com/wondertwin-ai/wondertwin/twinkit/sim"
	pkgstate "github.com/wondertwin-ai/wondertwin/twinkit/state"
)

// MemoryStore holds all Twilio twin state in memory.
type MemoryStore struct {
	Messages       *pkgstate.Store[Message]
	Verifications  *pkgstate.Store[Verification]
	VerifyServices *pkgstate.Store[VerifyService]
	Clock          *pkgstate.Clock
	OTPTTLSeconds  int // verification code TTL, default 600 (10 min)

	// AccountSID is the account the emulator reports on resources it creates:
	// AC plus 32 hex characters (id-001).
	AccountSID string

	// Rand is the deterministic per-twin random source. Wired by
	// main.go (and test setups) to twin.Rand so handler-level
	// randomness shares the simulator's seed.
	Rand *sim.Rand
}

// RandHex returns a deterministic hex string of n bytes drawn from
// the store's Rand. Handlers use it in place of crypto/rand so
// token-shaped output is reproducible per seed.
func (s *MemoryStore) RandHex(n int) string {
	if s == nil || s.Rand == nil || n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	for i := range buf {
		//nolint:gosec // G115: Intn(256) returns 0..255 by contract; the
		// conversion to byte cannot overflow.
		buf[i] = byte(s.Rand.Intn(256))
	}
	return hex.EncodeToString(buf)
}

// DefaultAccountSID is the account SID reported unless one is configured: AC
// plus 32 hex characters, fixed across runs. It is derived rather than written
// as a literal so no account-shaped string sits in the source.
var DefaultAccountSID = func() string {
	sum := sha256.Sum256([]byte("twin-twilio default account"))
	return "AC" + hex.EncodeToString(sum[:16])
}()

var accountSIDPattern = regexp.MustCompile(`^AC[0-9a-f]{32}$`)

// ValidAccountSID reports whether sid is AC plus 32 lowercase hex characters.
func ValidAccountSID(sid string) bool { return accountSIDPattern.MatchString(sid) }

// NewSID returns a Twilio SID: a two-letter prefix and 32 hex characters drawn
// from the kit's seeded generator, so SIDs are reproducible per seed (id-001).
// Rand must be set.
func (s *MemoryStore) NewSID(prefix string) string {
	return prefix + sim.NewIDGenerator(s.Rand).Hex(16)
}

// RandDigit returns a deterministic decimal digit (0..9) drawn from
// the store's Rand. Used by verification-code generation.
func (s *MemoryStore) RandDigit() int {
	if s == nil || s.Rand == nil {
		return 0
	}
	return s.Rand.Intn(10)
}

// New creates a new MemoryStore with empty state.
func New() *MemoryStore {
	return &MemoryStore{
		Messages:       pkgstate.New[Message]("SM"),
		Verifications:  pkgstate.New[Verification]("VE"),
		VerifyServices: pkgstate.New[VerifyService]("VA"),
		Clock:          pkgstate.NewClock(),
		OTPTTLSeconds:  600,
		AccountSID:     DefaultAccountSID,
	}
}

// snapshot is the persisted state. Order records each store's insertion
// order, because SIDs are random and dates keep whole seconds only.
type snapshot struct {
	Messages       map[string]Message       `json:"messages"`
	Verifications  map[string]Verification  `json:"verifications"`
	VerifyServices map[string]VerifyService `json:"verify_services,omitempty"`
	Order          snapshotOrder            `json:"order"`
}

type snapshotOrder struct {
	Messages       []string `json:"messages,omitempty"`
	Verifications  []string `json:"verifications,omitempty"`
	VerifyServices []string `json:"verify_services,omitempty"`
}

// Snapshot returns the full state as a JSON-serializable value.
func (s *MemoryStore) Snapshot() any {
	return snapshot{
		Messages:       s.Messages.Snapshot(),
		Verifications:  s.Verifications.Snapshot(),
		VerifyServices: s.VerifyServices.Snapshot(),
		Order: snapshotOrder{
			Messages:       s.Messages.ListIDs(),
			Verifications:  s.Verifications.ListIDs(),
			VerifyServices: s.VerifyServices.ListIDs(),
		},
	}
}

// LoadState replaces the full state from a JSON body.
func (s *MemoryStore) LoadState(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	if snap.Messages != nil {
		loadInCreationOrder(s.Messages, snap.Messages, snap.Order.Messages, func(m Message) time.Time { return m.DateCreated.Time })
	}
	if snap.Verifications != nil {
		loadInCreationOrder(s.Verifications, snap.Verifications, snap.Order.Verifications, func(v Verification) time.Time { return v.CreatedAt.Time })
	}
	if snap.VerifyServices != nil {
		loadInCreationOrder(s.VerifyServices, snap.VerifyServices, snap.Order.VerifyServices, func(v VerifyService) time.Time { return v.DateCreated.Time })
	}
	return nil
}

// loadInCreationOrder replaces st with items in the recorded insertion order.
// Items the order does not list (seeds written without one) follow, by
// creation time with SID as tiebreak. Handlers read List() as oldest first.
func loadInCreationOrder[T any](st *pkgstate.Store[T], items map[string]T, order []string, created func(T) time.Time) {
	rank := make(map[string]int, len(order))
	for i, id := range order {
		rank[id] = i
	}
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		ri, iok := rank[ids[i]]
		rj, jok := rank[ids[j]]
		if iok != jok {
			return iok
		}
		if iok {
			return ri < rj
		}
		ti, tj := created(items[ids[i]]), created(items[ids[j]])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return ids[i] < ids[j]
	})
	st.Reset()
	for _, id := range ids {
		st.Set(id, items[id])
	}
}

// Reset clears all state.
func (s *MemoryStore) Reset() {
	s.Messages.Reset()
	s.Verifications.Reset()
	s.VerifyServices.Reset()
	s.Clock.Reset()
}
