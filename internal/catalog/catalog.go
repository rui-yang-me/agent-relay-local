// Package catalog tracks normalized model identity, discovery lifecycle,
// capability epochs, and quota group mappings from provider snapshots.
// It performs no network I/O and holds no health or breaker state.
package catalog

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// State represents a model entry's lifecycle state.
type State string

const (
	StateDiscovered    State = "discovered"
	StatePendingVerify State = "pending_verify"
	StateActive        State = "active"
	StateMissing       State = "missing"
	StateRetired       State = "retired"
	StateReappeared    State = "reappeared"
)

// QuotaStatus represents the known availability of a model's quota group.
type QuotaStatus string

const (
	QuotaUnknown   QuotaStatus = "unknown"
	QuotaAvailable QuotaStatus = "available"
	QuotaExhausted QuotaStatus = "exhausted"
)

// ChangeKind identifies the transition emitted by Apply or verification calls.
type ChangeKind string

const (
	ChangeDiscovered    ChangeKind = "discovered"
	ChangePendingVerify ChangeKind = "pending_verify"
	ChangeActivated     ChangeKind = "activated"
	ChangeMissing       ChangeKind = "missing"
	ChangeRetired       ChangeKind = "retired"
	ChangeReappeared    ChangeKind = "reappeared"
	ChangeUpdated       ChangeKind = "updated"
)

// Key uniquely identifies a model by tool, vendor, model ID, and thinking level.
type Key struct {
	Tool     string `json:"tool"`
	Vendor   string `json:"vendor"`
	ModelID  string `json:"model_id"`
	Thinking string `json:"thinking,omitempty"`
}

// Normalize returns a canonical copy of k with whitespace trimmed and fields lowercased.
func (k Key) Normalize() Key {
	return Key{
		Tool:     normalizeField(k.Tool),
		Vendor:   normalizeField(k.Vendor),
		ModelID:  normalizeField(k.ModelID),
		Thinking: normalizeField(k.Thinking),
	}
}

// Valid reports whether k contains the required tool, vendor, and model ID.
func (k Key) Valid() bool {
	n := k.Normalize()
	return n.Tool != "" && n.Vendor != "" && n.ModelID != ""
}

// String returns the canonical string representation of k.
func (k Key) String() string {
	n := k.Normalize()
	base := n.Tool + "/" + n.Vendor + "/" + n.ModelID
	if n.Thinking == "" {
		return base
	}
	return base + "@" + n.Thinking
}

// Observation is a single model sighting within a Snapshot.
type Observation struct {
	Key        Key         `json:"key"`
	QuotaGroup string      `json:"quota_group,omitempty"`
	Quota      QuotaStatus `json:"quota,omitempty"`
	Revision   string      `json:"revision,omitempty"`
	Verified   bool        `json:"verified,omitempty"`
	Pending    bool        `json:"pending,omitempty"`
}

// Normalize returns a canonical copy of o.
// An empty Quota stays empty so Apply can distinguish omitted quota from an
// explicit QuotaUnknown update; any non-empty unrecognized value becomes QuotaUnknown.
func (o Observation) Normalize() Observation {
	q := QuotaStatus(normalizeField(string(o.Quota)))
	if q != "" {
		q = normalizeQuota(q)
	}
	return Observation{
		Key:        o.Key.Normalize(),
		QuotaGroup: normalizeField(o.QuotaGroup),
		Quota:      q,
		Revision:   normalizeField(o.Revision),
		Verified:   o.Verified,
		Pending:    o.Pending,
	}
}

// Snapshot is a discovery result supplied by provider/preflight.
// When Tool is non-empty, completeness and absence checks apply only to that tool.
// Failed (Err != "") or incomplete (Complete == false) snapshots never mark entries
// missing or retired.
type Snapshot struct {
	Tool     string        `json:"tool,omitempty"`
	Complete bool          `json:"complete"`
	Err      string        `json:"err,omitempty"`
	Entries  []Observation `json:"entries,omitempty"`
}

// Entry is an immutable value snapshot of a cataloged model.
type Entry struct {
	Key          Key         `json:"key"`
	State        State       `json:"state"`
	FirstSeen    time.Time   `json:"first_seen"`
	LastSeen     time.Time   `json:"last_seen"`
	VerifiedAt   time.Time   `json:"verified_at,omitempty"`
	MissingSince time.Time   `json:"missing_since,omitempty"`
	MissingCount int         `json:"missing_count"`
	RetiredAt    time.Time   `json:"retired_at,omitempty"`
	QuotaGroup   string      `json:"quota_group,omitempty"`
	Quota        QuotaStatus `json:"quota"`
	Epoch        int         `json:"epoch"`
	Revision     string      `json:"revision,omitempty"`
}

// AutoConsumable reports whether the entry is active and bound to a known,
// available quota group safe for automatic consumption.
func (e Entry) AutoConsumable() bool {
	return e.State == StateActive &&
		normalizeField(e.QuotaGroup) != "" &&
		e.Quota == QuotaAvailable
}

// Change records a single state or metadata transition.
type Change struct {
	Key       Key        `json:"key"`
	Kind      ChangeKind `json:"kind"`
	FromState State      `json:"from_state,omitempty"`
	ToState   State      `json:"to_state"`
	At        time.Time  `json:"at"`
	Reason    string     `json:"reason,omitempty"`
}

// Config configures lifecycle retirement thresholds.
type Config struct {
	// MissingThreshold is the number of consecutive complete absences required
	// before moving an entry from missing to retired. Defaults to 3.
	MissingThreshold int
	// MissingGrace is the minimum elapsed duration since LastSeen required
	// before confirming retirement. Zero disables the duration gate.
	MissingGrace time.Duration
}

func (c Config) normalized() Config {
	if c.MissingThreshold <= 0 {
		c.MissingThreshold = 3
	}
	if c.MissingGrace < 0 {
		c.MissingGrace = 0
	}
	return c
}

// Catalog maintains normalized model entries and applies discovery snapshots.
type Catalog struct {
	mu      sync.RWMutex
	cfg     Config
	entries map[Key]Entry
}

// New constructs an empty Catalog with normalized configuration defaults.
func New(cfg Config) *Catalog {
	return &Catalog{
		cfg:     cfg.normalized(),
		entries: make(map[Key]Entry),
	}
}

// Apply consumes snapshot at logical/wall timestamp now and returns deterministic changes.
// Failed snapshots (non-empty Err) are ignored completely.
// Incomplete snapshots or snapshots containing invalid/out-of-scope observations
// still upsert valid entries but never mark unseen entries missing or retired.
func (c *Catalog) Apply(snapshot Snapshot, now time.Time) []Change {
	if strings.TrimSpace(snapshot.Err) != "" {
		return nil
	}

	scopeTool := normalizeField(snapshot.Tool)
	dedup := make(map[Key]Observation, len(snapshot.Entries))
	hasInvalid := false
	for _, raw := range snapshot.Entries {
		obs := raw.Normalize()
		if scopeTool != "" && obs.Key.Tool == "" {
			obs.Key.Tool = scopeTool
		}
		if !obs.Key.Valid() {
			hasInvalid = true
			continue
		}
		if scopeTool != "" && obs.Key.Tool != scopeTool {
			hasInvalid = true
			continue
		}
		if prev, exists := dedup[obs.Key]; exists {
			obs = mergeObservation(prev, obs)
		}
		dedup[obs.Key] = obs
	}

	keys := make([]Key, 0, len(dedup))
	for k := range dedup {
		keys = append(keys, k)
	}
	sortKeys(keys)

	c.mu.Lock()
	defer c.mu.Unlock()

	var changes []Change
	for _, k := range keys {
		obs := dedup[k]
		if existing, exists := c.entries[k]; exists {
			updated, ch, changed := c.updatePresent(existing, obs, now)
			c.entries[k] = updated
			if changed {
				changes = append(changes, ch)
			}
			continue
		}
		created, ch := newEntry(obs, now)
		c.entries[k] = created
		changes = append(changes, ch)
	}

	if !snapshot.Complete || hasInvalid {
		return changes
	}

	missingKeys := make([]Key, 0, len(c.entries))
	for k := range c.entries {
		if _, ok := dedup[k]; ok {
			continue
		}
		if scopeTool != "" && k.Tool != scopeTool {
			continue
		}
		missingKeys = append(missingKeys, k)
	}
	sortKeys(missingKeys)

	for _, k := range missingKeys {
		existing := c.entries[k]
		if existing.State == StateRetired {
			existing.MissingCount++
			c.entries[k] = existing
			continue
		}
		updated, ch, changed := c.markAbsent(existing, now)
		c.entries[k] = updated
		if changed {
			changes = append(changes, ch)
		}
	}

	return changes
}

// MarkPendingVerify transitions an eligible entry into StatePendingVerify.
// Missing, retired, unknown, and already pending entries return false.
func (c *Catalog) MarkPendingVerify(key Key, now time.Time) (Change, bool) {
	k := key.Normalize()
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[k]
	if !ok {
		return Change{}, false
	}
	if e.State == StatePendingVerify || e.State == StateMissing || e.State == StateRetired {
		return Change{}, false
	}
	prev := e.State
	e.State = StatePendingVerify
	c.entries[k] = e
	return Change{
		Key:       k,
		Kind:      ChangePendingVerify,
		FromState: prev,
		ToState:   StatePendingVerify,
		At:        now,
		Reason:    "verify_requested",
	}, true
}

// MarkVerified transitions a discovered, pending, or reappeared entry into StateActive.
// Missing, retired, unknown, and already active entries return false.
func (c *Catalog) MarkVerified(key Key, now time.Time) (Change, bool) {
	k := key.Normalize()
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[k]
	if !ok {
		return Change{}, false
	}
	if e.State == StateMissing || e.State == StateRetired {
		return Change{}, false
	}
	e.VerifiedAt = advanceTime(e.VerifiedAt, now)
	if e.State == StateActive {
		c.entries[k] = e
		return Change{}, false
	}
	prev := e.State
	e.State = StateActive
	c.entries[k] = e
	return Change{
		Key:       k,
		Kind:      ChangeActivated,
		FromState: prev,
		ToState:   StateActive,
		At:        now,
		Reason:    "verified",
	}, true
}

// Get returns a value copy of the entry matching key after normalization.
func (c *Catalog) Get(key Key) (Entry, bool) {
	k := key.Normalize()
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.entries[k]
	return e, ok
}

// Entries returns value copies of all catalog entries sorted by Key.String().
func (c *Catalog) Entries() []Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key.String() < out[j].Key.String()
	})
	return out
}

// AutoConsumable returns active entries with a known, available quota group,
// sorted by Key.String().
func (c *Catalog) AutoConsumable() []Entry {
	all := c.Entries()
	out := make([]Entry, 0, len(all))
	for _, e := range all {
		if e.AutoConsumable() {
			out = append(out, e)
		}
	}
	return out
}

func newEntry(obs Observation, now time.Time) (Entry, Change) {
	quota := obs.Quota
	if quota == "" {
		quota = QuotaUnknown
	}
	state := StateDiscovered
	var verifiedAt time.Time
	switch {
	case obs.Verified:
		state = StateActive
		verifiedAt = now
	case obs.Pending:
		state = StatePendingVerify
	}
	e := Entry{
		Key:        obs.Key,
		State:      state,
		FirstSeen:  now,
		LastSeen:   now,
		VerifiedAt: verifiedAt,
		QuotaGroup: obs.QuotaGroup,
		Quota:      quota,
		Epoch:      1,
		Revision:   obs.Revision,
	}
	return e, Change{
		Key:     obs.Key,
		Kind:    ChangeDiscovered,
		ToState: state,
		At:      now,
		Reason:  "discovered",
	}
}

func (c *Catalog) updatePresent(e Entry, obs Observation, now time.Time) (Entry, Change, bool) {
	prevState := e.State
	e.LastSeen = advanceTime(e.LastSeen, now)

	var reasons []string
	if obs.QuotaGroup != "" && obs.QuotaGroup != e.QuotaGroup {
		e.QuotaGroup = obs.QuotaGroup
		reasons = append(reasons, "quota_group")
	}
	if obs.Quota != "" && obs.Quota != e.Quota {
		e.Quota = obs.Quota
		reasons = append(reasons, "quota")
	}

	revisionChanged := false
	if obs.Revision != "" && obs.Revision != e.Revision {
		if e.Revision != "" {
			revisionChanged = true
		}
		e.Revision = obs.Revision
		reasons = append(reasons, "revision")
	}

	if prevState == StateMissing || prevState == StateRetired {
		e.MissingCount = 0
		e.MissingSince = time.Time{}
		if prevState == StateRetired {
			e.RetiredAt = time.Time{}
			e.Epoch++
		} else if revisionChanged {
			e.Epoch++
		}
		if obs.Verified {
			e.State = StateActive
			e.VerifiedAt = advanceTime(e.VerifiedAt, now)
		} else {
			e.State = StateReappeared
		}
		reason := "reappeared"
		if len(reasons) > 0 {
			reason = reason + "," + strings.Join(reasons, ",")
		}
		return e, Change{
			Key:       e.Key,
			Kind:      ChangeReappeared,
			FromState: prevState,
			ToState:   e.State,
			At:        now,
			Reason:    reason,
		}, true
	}

	if revisionChanged {
		e.Epoch++
	}

	if obs.Verified {
		e.VerifiedAt = advanceTime(e.VerifiedAt, now)
		if prevState != StateActive {
			e.State = StateActive
			return e, Change{
				Key:       e.Key,
				Kind:      ChangeActivated,
				FromState: prevState,
				ToState:   StateActive,
				At:        now,
				Reason:    strings.Join(reasons, ","),
			}, true
		}
	} else if (obs.Pending || (revisionChanged && prevState == StateActive)) && prevState != StatePendingVerify {
		e.State = StatePendingVerify
		return e, Change{
			Key:       e.Key,
			Kind:      ChangePendingVerify,
			FromState: prevState,
			ToState:   StatePendingVerify,
			At:        now,
			Reason:    strings.Join(reasons, ","),
		}, true
	}

	if len(reasons) > 0 {
		return e, Change{
			Key:       e.Key,
			Kind:      ChangeUpdated,
			FromState: prevState,
			ToState:   e.State,
			At:        now,
			Reason:    strings.Join(reasons, ","),
		}, true
	}

	return e, Change{}, false
}

func (c *Catalog) markAbsent(e Entry, now time.Time) (Entry, Change, bool) {
	prevState := e.State
	e.MissingCount++
	if e.MissingSince.IsZero() && !now.IsZero() {
		e.MissingSince = now
	}

	graceOK := c.cfg.MissingGrace <= 0
	if !graceOK && !now.IsZero() && !e.LastSeen.IsZero() {
		graceOK = now.Sub(e.LastSeen) >= c.cfg.MissingGrace
	}

	if e.MissingCount >= c.cfg.MissingThreshold && graceOK {
		e.State = StateRetired
		e.RetiredAt = advanceTime(e.RetiredAt, now)
		return e, Change{
			Key:       e.Key,
			Kind:      ChangeRetired,
			FromState: prevState,
			ToState:   StateRetired,
			At:        now,
			Reason:    "absent",
		}, true
	}

	if prevState != StateMissing {
		e.State = StateMissing
		return e, Change{
			Key:       e.Key,
			Kind:      ChangeMissing,
			FromState: prevState,
			ToState:   StateMissing,
			At:        now,
			Reason:    "absent",
		}, true
	}

	return e, Change{}, false
}

func mergeObservation(prev, curr Observation) Observation {
	if curr.QuotaGroup != "" {
		prev.QuotaGroup = curr.QuotaGroup
	}
	if curr.Quota != "" {
		prev.Quota = curr.Quota
	}
	if curr.Revision != "" {
		prev.Revision = curr.Revision
	}
	prev.Verified = curr.Verified
	prev.Pending = curr.Pending
	return prev
}

func normalizeField(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func normalizeQuota(q QuotaStatus) QuotaStatus {
	switch QuotaStatus(normalizeField(string(q))) {
	case QuotaAvailable:
		return QuotaAvailable
	case QuotaExhausted:
		return QuotaExhausted
	default:
		return QuotaUnknown
	}
}

func advanceTime(current, next time.Time) time.Time {
	if next.IsZero() {
		return current
	}
	if current.IsZero() || next.After(current) {
		return next
	}
	return current
}

func sortKeys(keys []Key) {
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].String() < keys[j].String()
	})
}
