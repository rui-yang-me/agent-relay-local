package main

import "time"

type outageGateHit struct {
	id   string
	at   time.Time
	used bool
}

type outageGate struct {
	hits    [3][2]outageGateHit
	until   time.Time
	probe   string
	open    bool
	probing bool
}

func outageGateCodeIndex(code string) int {
	switch code {
	case "network_unavailable":
		return 0
	case "network_timeout":
		return 1
	case "rate_limited":
		return 2
	default:
		return -1
	}
}

func (g *outageGate) allow(now time.Time) bool {
	if g == nil || !g.open {
		return true
	}
	return !now.Before(g.until) && !g.probing
}

func (g *outageGate) start(id string, now time.Time) {
	if g == nil || !g.open || now.Before(g.until) || g.probing {
		return
	}
	g.probing = true
	g.probe = id
}

func (g *outageGate) finish(id, code string, now time.Time) {
	const (
		windowDur   = 30 * time.Second
		cooldownDur = 60 * time.Second
	)
	if g == nil {
		return
	}
	if g.open {
		if !g.probing || id != g.probe {
			return
		}
		g.probing = false
		g.probe = ""
		if code == "" {
			g.open = false
			g.until = time.Time{}
			g.hits = [3][2]outageGateHit{}
			return
		}
		if outageGateCodeIndex(code) >= 0 {
			g.until = now.Add(cooldownDur)
		}
		return
	}
	idx := outageGateCodeIndex(code)
	if idx < 0 {
		return
	}
	slots := &g.hits[idx]
	for i := range slots {
		if slots[i].used && now.Sub(slots[i].at) > windowDur {
			slots[i] = outageGateHit{}
		}
	}
	for i := range slots {
		if slots[i].used && slots[i].id == id {
			if now.After(slots[i].at) {
				slots[i].at = now
			}
			return
		}
	}
	for i := range slots {
		if !slots[i].used {
			slots[i] = outageGateHit{id: id, at: now, used: true}
			return
		}
	}
	earliest, latest := now, now
	for i := range slots {
		if slots[i].at.Before(earliest) {
			earliest = slots[i].at
		}
		if slots[i].at.After(latest) {
			latest = slots[i].at
		}
	}
	if latest.Sub(earliest) <= windowDur {
		g.hits = [3][2]outageGateHit{}
		g.open = true
		g.until = now.Add(cooldownDur)
		g.probing = false
		g.probe = ""
		return
	}
	if now.After(earliest) {
		if slots[0].at.Before(slots[1].at) {
			slots[0] = outageGateHit{id: id, at: now, used: true}
		} else {
			slots[1] = outageGateHit{id: id, at: now, used: true}
		}
	}
}
