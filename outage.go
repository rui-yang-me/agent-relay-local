package main

import (
	b "agent-relay-local/internal/breaker"
	"encoding/json"
	"path/filepath"
	"time"
)

// Only the scheduler owns this compatibility adapter.
type outageGate struct {
	g     *b.Gate
	probe string
}

func (g *outageGate) core() *b.Gate {
	if g.g == nil {
		cfg := b.LegacyOutageConfig()
		cfg.RespectRetryAfter = true
		cfg.MaxCooldown = 30 * time.Minute
		cfg.AllowedCauses = append(cfg.AllowedCauses, "model_unavailable")
		g.g = b.NewGate(cfg)
	}
	return g.g
}
func (g *outageGate) allow(n time.Time) bool { return g == nil || g.core().Allow(n) }
func (g *outageGate) start(id string, n time.Time) {
	if g.core().Start(id, n) {
		g.probe = id
	}
}
func (g *outageGate) finish(id, code string, n time.Time) {
	g.core().FinishCode(id, code, n)
	if g.probe == id {
		g.probe = ""
	}
}
func (g *outageGate) limit(id string, wait time.Duration, n time.Time) {
	g.core().Record(id, b.Outcome{Verdict: b.VerdictFail, Cause: "rate_limited", RetryAfter: wait, TripImmediate: true}, n)
	g.probe = ""
}

type savedGates struct {
	Version int
	At      time.Time
	Open    map[string]b.GateSnapshot
}

func (s *scheduler) saveGates(h string, n time.Time) error {
	out := savedGates{1, n, map[string]b.GateSnapshot{}}
	for k, g := range s.gates {
		if snap := g.core().ExportSnapshot(n); snap.Open {
			out.Open[k] = snap
		}
	}
	return storeAtomic(filepath.Join(h, "availability-v1.json"), out)
}
func (s *scheduler) loadGates(h string, n time.Time) {
	data, e := storeQueueReadFileNoSymlink(filepath.Join(h, "availability-v1.json"))
	var v savedGates
	if e != nil || len(data) > 1<<20 || json.Unmarshal(data, &v) != nil || v.Version != 1 || len(v.Open) > 256 {
		return
	}
	for k, snap := range v.Open {
		if snap.Open {
			_ = s.gate(k).core().RestoreSnapshot(snap, v.At, n)
		}
	}
}
