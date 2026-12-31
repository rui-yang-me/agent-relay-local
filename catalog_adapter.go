package main

import (
	"agent-relay-local/internal/catalog"
	"strings"
	"time"
)

// Indexed under discovery's environment digest and guarded by discovery.Mutex.
// Cache hits are not fresh observations. Do not infer quota from a model ID.
var inventories = map[[32]byte]*catalog.Catalog{}

func modelKey(id string) catalog.Key {
	parts := strings.Split(id, "-")
	k := catalog.Key{Tool: "agy", ModelID: id, Vendor: parts[0]}
	switch parts[len(parts)-1] {
	case "low", "medium", "high", "xhigh":
		k.Thinking = parts[len(parts)-1]
	}
	return k.Normalize()
}
func inventoryUpdate(env [32]byte, data []byte, now time.Time) {
	c := inventories[env]
	if c == nil {
		if len(inventories) >= 16 {
			clear(inventories)
		}
		c = catalog.New(catalog.Config{MissingGrace: 10 * time.Minute})
		inventories[env] = c
	}
	snap := catalog.Snapshot{Tool: "agy", Complete: true}
	for id := range providerParseModels(data) {
		if !strings.Contains(id, "-") || len(id) > 128 {
			snap.Complete = false
			continue
		}
		group := poolKey(id)
		if group == "pool:unknown" {
			group = ""
		}
		snap.Entries = append(snap.Entries, catalog.Observation{Key: modelKey(id), QuotaGroup: group, Pending: true, Quota: catalog.QuotaUnknown})
	}
	if len(snap.Entries) > 0 && len(snap.Entries) <= 512 {
		c.Apply(snap, now)
	}
}

// A response from a previous discovery generation may not validate a
// newly reintroduced model. A successful invocation attests only this ID.
func observedEpoch(id string) uint64 {
	key := environmentKey("models")
	discovery.Lock()
	defer discovery.Unlock()
	if c := inventories[key]; c != nil {
		if e, ok := c.Get(modelKey(id)); ok {
			return uint64(e.Epoch)
		}
	}
	return 0
}
func verifiedModel(id string, epoch uint64) {
	if epoch == 0 {
		return
	}
	key := environmentKey("models")
	discovery.Lock()
	defer discovery.Unlock()
	c := inventories[key]
	if c == nil {
		return
	}
	k := modelKey(id)
	e, ok := c.Get(k)
	if !ok || uint64(e.Epoch) != epoch || e.State == catalog.StateMissing || e.State == catalog.StateRetired || e.QuotaGroup == "" {
		return
	}
	c.Apply(catalog.Snapshot{Tool: "agy", Entries: []catalog.Observation{{Key: k, Quota: catalog.QuotaAvailable, Verified: true}}}, time.Now())
}
