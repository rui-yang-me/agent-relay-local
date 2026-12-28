package main

import (
	"math"
	"time"
)

type adaptiveWindow struct {
	Limit   int
	Until   time.Time
	mode    string
	succ    int
	hadBack bool
	baseLat time.Duration
	sumLat  time.Duration
	degrade bool
}

func modeSpec(mode string) (initLim, maxLim int) {
	switch mode {
	case "performance":
		return 6, 8
	case "economy":
		return 2, 4
	case "background":
		return 1, 3
	default:
		return 4, 8
	}
}

func quotaCap(rem float64) int {
	if math.IsNaN(rem) || rem <= 0.10 {
		return 0
	}
	if rem > 0.5 {
		return 8
	}
	if rem > 0.25 {
		return 6
	}
	if rem > 0.15 {
		return 3
	}
	return 1
}

func (w *adaptiveWindow) ensure(mode string) (int, int) {
	initLim, maxLim := modeSpec(mode)
	if w.Limit <= 0 {
		w.Limit = initLim
		w.mode = mode
		return initLim, maxLim
	}
	if w.mode != mode {
		w.mode = mode
		if !w.degrade {
			if w.Limit < initLim {
				w.Limit = initLim
			}
		}
		if w.Limit > maxLim {
			w.Limit = maxLim
		}
	}
	return initLim, maxLim
}

func (w *adaptiveWindow) resetRound() {
	w.succ = 0
	w.hadBack = false
	w.sumLat = 0
}

func (w *adaptiveWindow) observe(now time.Time, success, limited, backlog bool, latency time.Duration) {
	if w.Limit <= 0 {
		initLim, _ := modeSpec(w.mode)
		w.Limit = initLim
	}
	if latency < 0 {
		latency = 0
	}
	if limited {
		w.resetRound()
		w.degrade = true
		// Merge bursts of concurrent rate-limit signals during active cooldown window (one reduction per cooldown).
		if now.Before(w.Until) {
			return
		}
		half := w.Limit / 2
		if half < 1 {
			half = 1
		}
		w.Limit = half
		w.Until = now.Add(60 * time.Second)
		return
	}
	if !success {
		w.resetRound()
		return
	}
	if now.Before(w.Until) {
		w.resetRound()
		return
	}
	w.succ++
	if backlog {
		w.hadBack = true
	}
	w.sumLat += latency
	if w.succ < w.Limit {
		return
	}
	avg := w.sumLat / time.Duration(w.succ)
	backlogSeen := w.hadBack
	w.resetRound()
	severe := false
	if w.baseLat > 0 && avg > 0 && avg > w.baseLat*2 && avg-w.baseLat > 50*time.Millisecond {
		severe = true
	}
	if w.baseLat <= 0 && avg > 0 {
		w.baseLat = avg
	} else if avg > 0 && !severe {
		if avg < w.baseLat {
			w.baseLat = avg
		} else {
			w.baseLat = (w.baseLat*3 + avg) / 4
		}
	}
	if backlogSeen && !severe {
		_, maxLim := modeSpec(w.mode)
		next := w.Limit + 2
		if next > maxLim {
			next = maxLim
		}
		if next > 8 {
			next = 8
		}
		w.Limit = next
		if initLim, _ := modeSpec(w.mode); w.Limit >= initLim {
			w.degrade = false
		}
	}
}

func (w *adaptiveWindow) capacity(now time.Time, mode string, remaining float64, pressure bool) int {
	_, maxLim := w.ensure(mode)
	_ = now
	capLim := w.Limit
	if capLim > maxLim {
		capLim = maxLim
	}
	if capLim > 8 {
		capLim = 8
	}
	qc := quotaCap(remaining)
	if qc < capLim {
		capLim = qc
	}
	if pressure && capLim > 2 {
		capLim = 2
	}
	if capLim < 0 {
		return 0
	}
	return capLim
}
