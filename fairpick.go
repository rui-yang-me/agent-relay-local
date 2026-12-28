package main

import "slices"

type fairPicker struct {
	cur map[string]int
}

func (p *fairPicker) pick(weights map[string]int) string {
	if len(weights) == 0 {
		p.cur = nil
		return ""
	}
	if p.cur == nil {
		p.cur = make(map[string]int, len(weights))
	}

	keys := make([]string, 0, len(weights))
	total := 0
	for k, w := range weights {
		if w <= 0 {
			continue
		}
		w = min(max(w, 1), 8)
		keys = append(keys, k)
		total += w
	}
	if len(keys) == 0 {
		clear(p.cur)
		return ""
	}
	slices.Sort(keys)

	for k := range p.cur {
		if weights[k] <= 0 {
			delete(p.cur, k)
		}
	}

	if len(keys) == 1 {
		p.cur[keys[0]] = 0
		return keys[0]
	}
	best := ""
	bestVal := 0
	for i, k := range keys {
		w := min(max(weights[k], 1), 8)
		v := p.cur[k] + w
		p.cur[k] = v
		if i == 0 || v > bestVal {
			best = k
			bestVal = v
		}
	}

	p.cur[best] -= total
	return best
}
