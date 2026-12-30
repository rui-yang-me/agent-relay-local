package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type schedulerKey struct{}
type observation struct {
	wait              time.Duration
	id, channel, code string
	aborted           bool
	quota             float64
	success, limited  bool
	latency           time.Duration
	group             string
}
type scheduler struct {
	gates     map[string]*outageGate
	active    map[string]context.CancelFunc // A returning worker still owns its slot until doneCh.
	window    adaptiveWindow
	groups    map[string]*adaptiveWindow
	fair      fairPicker
	events    chan observation
	remaining float64
	sampled   time.Time
	pressure  bool
	memory    memoryWindow
	memoryCap int
	checkAt   time.Time
}

func carbon(r Request) bool {
	if strings.TrimSpace(r.Model) != "" {
		return strings.Contains(strings.ToLower(r.Model), "carbon")
	}
	return r.Kind == "complex" || r.Kind == "design"
}
func overlap(a, b Request) bool {
	if a.Workspace == b.Workspace && (!a.Snapshot || !b.Snapshot) {
		return true
	}
	for _, x := range a.Claims {
		for _, y := range b.Claims {
			if strings.EqualFold(x, y) {
				return true
			}
		}
	}
	return false
}
func positive(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}
func modeFor(r Request, l limits) string {
	if r.Mode != "" {
		return r.Mode
	}
	return l.Mode
}
func weightFor(r Request, l limits) int {
	if r.Weight != 0 {
		return r.Weight
	}
	if l.Weight != 0 {
		return l.Weight
	}
	switch modeFor(r, l) {
	case "performance":
		return 4
	case "background", "economy":
		return 1
	}
	return 2
}
func groupFor(r Request) string { return projectOf(r) + "/" + r.Batch }
func (s *scheduler) group(k string) *adaptiveWindow {
	if s.groups == nil {
		s.groups = map[string]*adaptiveWindow{}
	}
	if s.groups[k] == nil {
		s.groups[k] = &adaptiveWindow{}
	}
	return s.groups[k]
}
func (s *scheduler) observe(now time.Time, e observation, backlog bool) {
	if e.quota > 0 {
		if now.Sub(s.sampled) > 30*time.Second || s.remaining == 0 || e.quota < s.remaining {
			s.remaining = e.quota
			s.sampled = now
		}
		return
	}
	if e.id != "" {
		code := e.code
		if e.aborted {
			code = "canceled"
		}
		gate := s.gate(e.channel)
		gate.finish(e.id, code, now)
		if e.limited && e.wait > 0 && gate.until.Before(now.Add(e.wait)) {
			gate.open = true
			gate.until = now.Add(e.wait)
			gate.probing = false
			gate.probe = ""
		}
	}
	if e.aborted {
		return
	}
	s.window.observe(now, e.success, e.limited, backlog, e.latency)
	s.group(e.group).observe(now, e.success, e.limited, backlog, e.latency)
	if i := strings.LastIndexByte(e.group, '/'); i >= 0 && i < len(e.group)-1 {
		s.group(e.group[:i+1]).observe(now, e.success, e.limited, backlog, e.latency)
	}
}
func (s *scheduler) next(jobs []Job, byID map[string]int, b policyBook, now time.Time) int {
	global := b.get(globalScope, now)
	if global.Paused {
		return -1
	}
	var running []Request
	totalCarbon := 0
	probing := false
	counts := map[string]int{}
	for _, j := range jobs {
		if j.State != queueStateRunning {
			continue
		}
		r := dispatchRequest(j)
		running = append(running, r)
		if !r.Demo && (j.Phase == "models" || j.Phase == "quota") {
			probing = true
		}
		counts[projectOf(r)]++
		counts[groupFor(r)]++
		if carbon(r) {
			totalCarbon++
			counts[projectOf(r)+"/#carbon"]++
		}
	}
	weights := map[string]int{}
	idx := map[string]int{}
	// Each project is considered once, irrespective of its number of batches.
	for i, j := range jobs {
		if j.State != queueStateQueued || s.active[j.ID] != nil || j.Mail.Paused || j.Cancel || !queueDepsSucceeded(jobs, byID, j.Request.Depends) {
			continue
		}
		r := dispatchRequest(j)
		if !r.Demo && !s.gate(r.Transport).allow(now) {
			continue
		}
		k := projectOf(r)
		l := b.get(k, now)
		if l.Paused {
			continue
		}
		rem := s.remaining
		if r.Demo {
			rem = 1
		} else if rem == 0 || now.Sub(s.sampled) > 30*time.Second {
			// Allow only a single real preflight until its live quota is known.
			if probing {
				continue
			}
			if rem == 0 {
				rem = 1
			}
		}
		m := modeFor(r, l)
		globalMode := global.Mode
		if globalMode == "" {
			globalMode = "auto"
		}
		cap := s.window.capacity(now, globalMode, rem, s.pressure)
		if global.Mode == "" && m == "performance" && !s.window.degrade && !s.pressure {
			cap = max(cap, min(6, quotaCap(rem)))
		}
		if (m == "" || m == "auto") && global.Mode == "" && !s.window.degrade && !s.pressure && len(running) >= cap {
			for _, a := range running {
				if projectOf(a) != k && modeFor(a, b.get(projectOf(a), now)) == "performance" {
					cap = agedCapacity(j, now, len(running), cap, true, rem)
					break
				}
			}
		}
		// Apply host pressure after performance boosts, across all projects.
		if s.memoryCap > 0 {
			cap = min(cap, s.memoryCap)
		}
		if len(running) >= min(cap, positive(global.Max, 8)) || counts[k] >= positive(l.Max, 8) {
			continue
		}
		if carbon(r) && (totalCarbon >= positive(global.Carbon, 2) || counts[k+"/#carbon"] >= positive(l.Carbon, 8)) {
			continue
		}
		if counts[groupFor(r)] >= positive(r.BatchMax, 8) {
			continue
		}
		if l.Mode != "" && r.Mode == "" && counts[k] >= s.group(k+"/").capacity(now, l.Mode, rem, s.pressure) {
			continue
		}
		if r.Mode != "" && counts[groupFor(r)] >= s.group(groupFor(r)).capacity(now, m, rem, s.pressure) {
			continue
		}
		conflict := false
		for _, a := range running {
			if overlap(r, a) {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		weight := weightFor(r, l)
		if _, seen := idx[k]; !seen {
			idx[k] = i
			weights[k] = weight
		}
	}
	if len(idx) == 0 {
		return -1
	}
	return idx[s.fair.pick(weights)]
}

type cooldown struct {
	Limit int
	Until time.Time
}

func (s *scheduler) restore(home string) {
	raw, e := storeQueueReadFileNoSymlink(filepath.Join(home, "cooldown.json"))
	var c cooldown
	if e == nil && json.Unmarshal(raw, &c) == nil && c.Limit >= 1 && c.Limit <= 8 && time.Now().Before(c.Until) {
		s.window.Limit = c.Limit
		s.window.Until = c.Until
		s.window.degrade = true
	}
}
func (s *scheduler) update(home string, now time.Time, jobs []Job) error {
	prior := s.window.Until
	for {
		select {
		case e := <-s.events:
			s.observe(now, e, queueHasQueued(jobs))
		default:
			if len(s.groups) > 0 {
				live := map[string]bool{}
				for _, j := range jobs {
					if storeQueueIsActiveState(j.State) {
						live[groupFor(j.Request)] = true
						live[projectOf(j.Request)+"/"] = true
					}
				}
				for key := range s.groups {
					if !live[key] {
						delete(s.groups, key)
					}
				}
			}
			if prior != s.window.Until {
				return storeAtomic(filepath.Join(home, "cooldown.json"), cooldown{s.window.Limit, s.window.Until})
			}
			return nil
		}
	}
}
func (s *scheduler) sample() {
	if time.Now().Before(s.checkAt) {
		return
	}
	if runtime.GOOS == "darwin" {
		raw, err := readDarwinPressure()
		level, parseErr := strconv.Atoi(strings.TrimSpace(raw))
		outs, ok := readSwapOut()
		s.memoryCap = s.memory.sample(time.Now(), level, outs, ok && err == nil && parseErr == nil)
		if level == 4 {
			s.memoryCap = 1
		}
	} else {
		s.pressure = memoryPressure()
	}
	s.checkAt = time.Now().Add(15 * time.Second)
}
func sendObservation(ctx context.Context, e observation) {
	if ch, ok := ctx.Value(schedulerKey{}).(chan observation); ok {
		ch <- e
	}
}

var errRateLimited = errors.New("provider rate limited")
