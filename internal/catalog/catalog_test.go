package catalog

import (
	"encoding/json"
	"testing"
	"time"
)

func TestKeyNormalizeAndValid(t *testing.T) {
	k := Key{
		Tool:     "  ACP ",
		Vendor:   "Google ",
		ModelID:  " Helium-Pro ",
		Thinking: " HIGH ",
	}
	n := k.Normalize()
	if n.Tool != "acp" || n.Vendor != "google" || n.ModelID != "helium-pro" || n.Thinking != "high" {
		t.Fatalf("unexpected normalized key: %+v", n)
	}
	if got := k.String(); got != "acp/google/helium-pro@high" {
		t.Fatalf("unexpected string: %q", got)
	}
	if !k.Valid() {
		t.Fatal("expected key to be valid")
	}

	noThink := Key{Tool: "cli", Vendor: "google", ModelID: "helium"}
	if !noThink.Valid() {
		t.Fatal("expected key without thinking to be valid")
	}
	if got := noThink.String(); got != "cli/google/helium" {
		t.Fatalf("unexpected string without thinking: %q", got)
	}

	noneThink := Key{Tool: "cli", Vendor: "google", ModelID: "helium", Thinking: "none"}
	if noneThink.String() == noThink.String() {
		t.Fatal("explicit none thinking must not collapse into empty thinking")
	}

	for _, bad := range []Key{
		{Vendor: "google", ModelID: "helium"},
		{Tool: "acp", ModelID: "helium"},
		{Tool: "acp", Vendor: "google"},
		{Tool: "  ", Vendor: "google", ModelID: "helium"},
	} {
		if bad.Valid() {
			t.Fatalf("expected invalid key: %+v", bad)
		}
	}
}

func TestLifecycleFullCycle(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{MissingThreshold: 2})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium", Thinking: "high"}

	// Discover unverified.
	changes := cat.Apply(Snapshot{
		Tool:     "ACP",
		Complete: true,
		Entries: []Observation{{
			Key:        Key{Tool: " ACP ", Vendor: "Google", ModelID: "Helium", Thinking: "High"},
			QuotaGroup: "Pool-A",
			Quota:      QuotaAvailable,
			Revision:   "v1",
		}},
	}, t0)
	if len(changes) != 1 || changes[0].Kind != ChangeDiscovered || changes[0].ToState != StateDiscovered {
		t.Fatalf("unexpected discover changes: %+v", changes)
	}
	e, ok := cat.Get(k)
	if !ok || e.State != StateDiscovered || e.Epoch != 1 || !e.FirstSeen.Equal(t0) || !e.LastSeen.Equal(t0) {
		t.Fatalf("unexpected discovered entry: %+v (ok=%v)", e, ok)
	}
	if e.QuotaGroup != "pool-a" || e.Quota != QuotaAvailable || e.Revision != "v1" || e.AutoConsumable() {
		t.Fatalf("unexpected metadata or auto-consumable flag: %+v", e)
	}

	// Pending verify -> active.
	ch, ok := cat.MarkPendingVerify(k, t0.Add(time.Minute))
	if !ok || ch.Kind != ChangePendingVerify || ch.FromState != StateDiscovered || ch.ToState != StatePendingVerify {
		t.Fatalf("unexpected pending change: %+v (ok=%v)", ch, ok)
	}
	ch, ok = cat.MarkVerified(k, t0.Add(2*time.Minute))
	if !ok || ch.Kind != ChangeActivated || ch.FromState != StatePendingVerify || ch.ToState != StateActive {
		t.Fatalf("unexpected verify change: %+v (ok=%v)", ch, ok)
	}
	e, _ = cat.Get(k)
	if !e.AutoConsumable() || !e.VerifiedAt.Equal(t0.Add(2*time.Minute)) || !e.LastSeen.Equal(t0) {
		t.Fatalf("unexpected active entry: %+v", e)
	}

	// Missing -> retired.
	changes = cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(3*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeMissing || changes[0].ToState != StateMissing {
		t.Fatalf("unexpected missing changes: %+v", changes)
	}
	e, _ = cat.Get(k)
	if e.MissingCount != 1 || !e.MissingSince.Equal(t0.Add(3*time.Minute)) || e.AutoConsumable() {
		t.Fatalf("unexpected missing entry: %+v", e)
	}

	changes = cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(4*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeRetired || changes[0].FromState != StateMissing || changes[0].ToState != StateRetired {
		t.Fatalf("unexpected retired changes: %+v", changes)
	}
	e, _ = cat.Get(k)
	if e.MissingCount != 2 || !e.RetiredAt.Equal(t0.Add(4*time.Minute)) {
		t.Fatalf("unexpected retired entry: %+v", e)
	}

	// Subsequent absence emits no duplicate retirement.
	changes = cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(5*time.Minute))
	if len(changes) != 0 {
		t.Fatalf("expected no change while already retired, got: %+v", changes)
	}
	e, _ = cat.Get(k)
	if !e.RetiredAt.Equal(t0.Add(4 * time.Minute)) {
		t.Fatalf("RetiredAt must remain stable: %+v", e)
	}

	// Reappear after retirement bumps epoch and preserves FirstSeen.
	changes = cat.Apply(Snapshot{
		Tool:     "acp",
		Complete: true,
		Entries:  []Observation{{Key: k}},
	}, t0.Add(6*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeReappeared || changes[0].FromState != StateRetired || changes[0].ToState != StateReappeared {
		t.Fatalf("unexpected reappear changes: %+v", changes)
	}
	e, _ = cat.Get(k)
	if !e.FirstSeen.Equal(t0) || !e.LastSeen.Equal(t0.Add(6*time.Minute)) || e.Epoch != 2 {
		t.Fatalf("unexpected reappeared timestamps/epoch: %+v", e)
	}
	if e.MissingCount != 0 || !e.MissingSince.IsZero() || !e.RetiredAt.IsZero() || e.AutoConsumable() {
		t.Fatalf("expected cleared missing/retired fields: %+v", e)
	}

	// Re-verify via snapshot.
	changes = cat.Apply(Snapshot{
		Tool:     "acp",
		Complete: true,
		Entries:  []Observation{{Key: k, Verified: true}},
	}, t0.Add(7*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeActivated || changes[0].FromState != StateReappeared || changes[0].ToState != StateActive {
		t.Fatalf("unexpected reactivation changes: %+v", changes)
	}
	e, _ = cat.Get(k)
	if !e.AutoConsumable() || e.Epoch != 2 {
		t.Fatalf("unexpected reactivated entry: %+v", e)
	}
}

func TestMissingGraceAndThreshold(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{MissingThreshold: 2, MissingGrace: 10 * time.Minute})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium"}

	cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: k, Verified: true}}}, t0)

	changes := cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeMissing {
		t.Fatalf("expected missing on first absence: %+v", changes)
	}

	// Count threshold reached, grace period not yet elapsed.
	changes = cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(5*time.Minute))
	if len(changes) != 0 {
		t.Fatalf("expected no retirement before grace elapsed: %+v", changes)
	}
	e, _ := cat.Get(k)
	if e.State != StateMissing || e.MissingCount != 2 {
		t.Fatalf("expected still missing with count 2: %+v", e)
	}

	// Both count and grace satisfied.
	changes = cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(10*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeRetired {
		t.Fatalf("expected retired once grace elapsed: %+v", changes)
	}
}

func TestFailedAndIncompleteSnapshotsNeverRetire(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{MissingThreshold: 1})
	m1 := Key{Tool: "acp", Vendor: "google", ModelID: "m1"}
	m2 := Key{Tool: "cli", Vendor: "anthropic", ModelID: "m2"}
	m3 := Key{Tool: "acp", Vendor: "google", ModelID: "m3"}

	cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: m1, Verified: true}}}, t0)
	cat.Apply(Snapshot{Tool: "cli", Complete: true, Entries: []Observation{{Key: m2, Verified: true}}}, t0)

	// Failed snapshot is completely ignored.
	if changes := cat.Apply(Snapshot{Tool: "acp", Complete: true, Err: "timeout", Entries: []Observation{{Key: m3, Verified: true}}}, t0.Add(time.Minute)); len(changes) != 0 {
		t.Fatalf("failed snapshot must emit no changes: %+v", changes)
	}
	if _, ok := cat.Get(m3); ok {
		t.Fatal("failed snapshot must not insert entries")
	}

	// Incomplete empty snapshot never marks missing or retired.
	if changes := cat.Apply(Snapshot{Tool: "acp", Complete: false}, t0.Add(2*time.Minute)); len(changes) != 0 {
		t.Fatalf("incomplete snapshot must emit no changes: %+v", changes)
	}

	// Incomplete snapshot can discover new models without retiring existing ones.
	changes := cat.Apply(Snapshot{Tool: "acp", Complete: false, Entries: []Observation{{Key: m3, Verified: true}}}, t0.Add(3*time.Minute))
	if len(changes) != 1 || changes[0].Key != m3 || changes[0].Kind != ChangeDiscovered {
		t.Fatalf("unexpected incomplete upsert changes: %+v", changes)
	}
	if e, _ := cat.Get(m1); e.State != StateActive {
		t.Fatalf("m1 must stay active after incomplete snapshot: %+v", e)
	}

	// Invalid entry prevents retiring existing entries.
	if changes := cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: Key{ModelID: "broken"}}}}, t0.Add(4*time.Minute)); len(changes) != 0 {
		t.Fatalf("snapshot with invalid entry must not retire: %+v", changes)
	}

	// Out-of-scope tool entry prevents retiring existing entries.
	if changes := cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: m2, Verified: true}}}, t0.Add(5*time.Minute)); len(changes) != 0 {
		t.Fatalf("snapshot with mismatched tool must not retire: %+v", changes)
	}

	// Scoped complete snapshot inherits Tool and leaves other tools untouched.
	changes = cat.Apply(Snapshot{
		Tool:     "acp",
		Complete: true,
		Entries:  []Observation{{Key: Key{Vendor: "google", ModelID: "m3"}, Verified: true}},
	}, t0.Add(6*time.Minute))
	if len(changes) != 1 || changes[0].Key != m1 || changes[0].Kind != ChangeRetired {
		t.Fatalf("expected only m1 retired in acp scope: %+v", changes)
	}
	if e, _ := cat.Get(m2); e.State != StateActive {
		t.Fatalf("cli model m2 must not be affected by acp snapshot: %+v", e)
	}
	if e, _ := cat.Get(m3); e.State != StateActive {
		t.Fatalf("m3 must remain active: %+v", e)
	}
}

func TestQuotaUnknownNotAutoConsumable(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{})

	kUnknown := Key{Tool: "acp", Vendor: "google", ModelID: "u1"}
	kBogus := Key{Tool: "acp", Vendor: "google", ModelID: "u2"}
	kNoGroup := Key{Tool: "acp", Vendor: "google", ModelID: "u3"}
	kExhausted := Key{Tool: "acp", Vendor: "google", ModelID: "u4"}
	kReady := Key{Tool: "acp", Vendor: "google", ModelID: "ok"}

	cat.Apply(Snapshot{
		Complete: true,
		Entries: []Observation{
			{Key: kUnknown, QuotaGroup: "g1", Verified: true},
			{Key: kBogus, QuotaGroup: "g1", Quota: "bogus", Verified: true},
			{Key: kNoGroup, Quota: QuotaAvailable, Verified: true},
			{Key: kExhausted, QuotaGroup: "g1", Quota: QuotaExhausted, Verified: true},
			{Key: kReady, QuotaGroup: "g1", Quota: QuotaAvailable, Verified: true},
		},
	}, t0)

	if e, _ := cat.Get(kUnknown); e.Quota != QuotaUnknown || e.AutoConsumable() {
		t.Fatalf("empty quota must normalize to unknown and not be auto-consumable: %+v", e)
	}
	if e, _ := cat.Get(kBogus); e.Quota != QuotaUnknown || e.AutoConsumable() {
		t.Fatalf("unrecognized quota must normalize to unknown: %+v", e)
	}
	if e, _ := cat.Get(kNoGroup); e.AutoConsumable() {
		t.Fatalf("missing quota group must not be auto-consumable: %+v", e)
	}
	if e, _ := cat.Get(kExhausted); e.AutoConsumable() {
		t.Fatalf("exhausted quota must not be auto-consumable: %+v", e)
	}
	if list := cat.AutoConsumable(); len(list) != 1 || list[0].Key != kReady {
		t.Fatalf("expected only kReady auto-consumable: %+v", list)
	}

	// Omitted quota preserves previous available state.
	if changes := cat.Apply(Snapshot{Complete: false, Entries: []Observation{{Key: kReady, Verified: true}}}, t0.Add(time.Minute)); len(changes) != 0 {
		t.Fatalf("omitted quota should preserve existing state with no change: %+v", changes)
	}
	if e, _ := cat.Get(kReady); !e.AutoConsumable() {
		t.Fatalf("expected kReady to remain auto-consumable: %+v", e)
	}

	// Explicit unknown revokes auto-consumption.
	changes := cat.Apply(Snapshot{Complete: false, Entries: []Observation{{Key: kReady, Quota: QuotaUnknown, Verified: true}}}, t0.Add(2*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeUpdated || changes[0].Reason != "quota" {
		t.Fatalf("unexpected quota revoke changes: %+v", changes)
	}
	if e, _ := cat.Get(kReady); e.Quota != QuotaUnknown || e.AutoConsumable() {
		t.Fatalf("explicit unknown quota must revoke auto-consumption: %+v", e)
	}
}

func TestRevisionBumpAndDuplicateDeduplication(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium"}

	// Duplicate keys in one snapshot coalesce into a single entry and change.
	changes := cat.Apply(Snapshot{
		Complete: true,
		Entries: []Observation{
			{Key: Key{Tool: "ACP", Vendor: "Google", ModelID: "Helium"}, QuotaGroup: "g1", Quota: QuotaAvailable},
			{Key: k, Verified: true},
		},
	}, t0)
	if len(changes) != 1 || changes[0].Kind != ChangeDiscovered || changes[0].ToState != StateActive {
		t.Fatalf("expected single coalesced discovery change: %+v", changes)
	}
	e, _ := cat.Get(k)
	if e.Epoch != 1 || e.QuotaGroup != "g1" || e.Quota != QuotaAvailable {
		t.Fatalf("unexpected merged entry: %+v", e)
	}

	// Filling an initially empty revision does not bump epoch.
	changes = cat.Apply(Snapshot{Complete: false, Entries: []Observation{{Key: k, Revision: "r1", Verified: true}}}, t0.Add(time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeUpdated || changes[0].Reason != "revision" {
		t.Fatalf("unexpected revision fill change: %+v", changes)
	}
	if e, _ = cat.Get(k); e.Epoch != 1 || e.State != StateActive {
		t.Fatalf("initial revision fill must not bump epoch: %+v", e)
	}

	// Changing a non-empty revision bumps epoch and requires re-verification.
	changes = cat.Apply(Snapshot{Complete: false, Entries: []Observation{{Key: k, Revision: "r2"}}}, t0.Add(2*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangePendingVerify || changes[0].FromState != StateActive || changes[0].ToState != StatePendingVerify {
		t.Fatalf("expected pending verify on revision bump: %+v", changes)
	}
	if e, _ = cat.Get(k); e.Epoch != 2 || e.Revision != "r2" || e.AutoConsumable() {
		t.Fatalf("unexpected bumped entry: %+v", e)
	}
}

func TestClockRollbackDoesNotRegress(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 10, 0, 0, time.UTC)
	cat := New(Config{MissingThreshold: 1, MissingGrace: 5 * time.Minute})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium"}

	cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: k, Verified: true}}}, t0)
	cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: k, Verified: true}}}, t0.Add(-5*time.Minute))

	e, _ := cat.Get(k)
	if !e.LastSeen.Equal(t0) {
		t.Fatalf("LastSeen must not move backward: got %v want %v", e.LastSeen, t0)
	}

	changes := cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(-5*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeMissing {
		t.Fatalf("clock rollback must not prematurely retire: %+v", changes)
	}
}

func TestMarkHelpersAndMissingReappearKeepsEpoch(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{MissingThreshold: 3})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium"}

	if _, ok := cat.MarkPendingVerify(k, t0); ok {
		t.Fatal("unknown key must return false")
	}
	if _, ok := cat.MarkVerified(k, t0); ok {
		t.Fatal("unknown key must return false")
	}

	cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: k, Verified: true}}}, t0)
	if _, ok := cat.MarkVerified(k, t0); ok {
		t.Fatal("already active key must return false")
	}

	cat.Apply(Snapshot{Tool: "acp", Complete: true}, t0.Add(time.Minute))
	if _, ok := cat.MarkPendingVerify(k, t0.Add(2*time.Minute)); ok {
		t.Fatal("missing key must reject MarkPendingVerify")
	}
	if _, ok := cat.MarkVerified(k, t0.Add(2*time.Minute)); ok {
		t.Fatal("missing key must reject MarkVerified")
	}

	changes := cat.Apply(Snapshot{Tool: "acp", Complete: true, Entries: []Observation{{Key: k}}}, t0.Add(3*time.Minute))
	if len(changes) != 1 || changes[0].Kind != ChangeReappeared || changes[0].ToState != StateReappeared {
		t.Fatalf("unexpected reappear after missing: %+v", changes)
	}
	if e, _ := cat.Get(k); e.Epoch != 1 {
		t.Fatalf("transient missing reappear must keep epoch 1: %+v", e)
	}

	if _, ok := cat.MarkPendingVerify(k, t0.Add(4*time.Minute)); !ok {
		t.Fatal("expected reappeared key to accept MarkPendingVerify")
	}
	if _, ok := cat.MarkPendingVerify(k, t0.Add(4*time.Minute)); ok {
		t.Fatal("already pending key must return false")
	}
}

func TestValueTypesJSONRoundTrip(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cat := New(Config{})
	k := Key{Tool: "acp", Vendor: "google", ModelID: "helium", Thinking: "medium"}
	changes := cat.Apply(Snapshot{
		Tool:     "acp",
		Complete: true,
		Entries:  []Observation{{Key: k, QuotaGroup: "pool-b", Quota: QuotaAvailable, Revision: "r1", Verified: true}},
	}, t0)
	entry, _ := cat.Get(k)

	rawEntry, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal entry: %v", err)
	}
	var gotEntry Entry
	if err := json.Unmarshal(rawEntry, &gotEntry); err != nil {
		t.Fatalf("unmarshal entry: %v", err)
	}
	if gotEntry != entry {
		t.Fatalf("entry round-trip mismatch: got %+v want %+v", gotEntry, entry)
	}

	rawChange, err := json.Marshal(changes[0])
	if err != nil {
		t.Fatalf("marshal change: %v", err)
	}
	var gotChange Change
	if err := json.Unmarshal(rawChange, &gotChange); err != nil {
		t.Fatalf("unmarshal change: %v", err)
	}
	if gotChange != changes[0] {
		t.Fatalf("change round-trip mismatch: got %+v want %+v", gotChange, changes[0])
	}

	// Mutating returned copy must not affect catalog state.
	gotEntry.QuotaGroup = "tampered"
	if stored, _ := cat.Get(k); stored.QuotaGroup != "pool-b" {
		t.Fatalf("catalog state mutated through returned copy: %+v", stored)
	}
}
