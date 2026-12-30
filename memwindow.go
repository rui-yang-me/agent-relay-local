package main

import "time"

type swapPoint struct {
	at    time.Time
	bytes uint64
}
type memoryWindow struct {
	history []swapPoint
	last    time.Time
	limit   int
}

func (w *memoryWindow) sample(now time.Time, level int, outs uint64, valid bool) int {
	h := w.history
	bad := !valid || (level != 1 && level != 2 && level != 4)
	reset := bad || (len(h) > 0 && (outs < h[len(h)-1].bytes || now.Sub(h[len(h)-1].at) > 30*time.Second || !now.After(h[len(h)-1].at)))
	if reset {
		h = nil
	}
	cap := 8
	if level == 4 || bad {
		cap = 1
		h = nil
	} else {
		h = append(h, swapPoint{now, outs})
		for len(h) > 1 && now.Sub(h[1].at) >= time.Minute {
			h = h[1:]
		}
		delta := outs - h[0].bytes
		switch {
		case reset || delta >= 256<<20:
			cap = 2
		case level == 2 && now.Sub(h[0].at) < time.Minute:
			cap = 2
		case level == 2 && delta >= 64<<20:
			cap = 4
		case level == 2:
			cap = 6
		}
	}
	w.history = h
	if w.limit != 0 && cap > w.limit {
		if now.Sub(w.last) < 15*time.Second {
			return w.limit
		}
		cap = min(cap, w.limit+2)
	}
	if cap != w.limit {
		w.last = now
	}
	w.limit = cap
	return cap
}
