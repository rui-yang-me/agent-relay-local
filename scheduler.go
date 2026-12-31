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
	model             string
	aborted           bool
	quota             float64
	success, limited  bool
	latency           time.Duration
	group             string
}
type scheduler struct {
	gatesDirty bool
	telemetry  scheduleTrace
	gates      map[string]*outageGate
	active     map[string]context.CancelFunc // A returning worker still owns its slot until doneCh.
	window     adaptiveWindow
	groups     map[string]*adaptiveWindow
	fair       fairPicker
	events     chan observation
	remaining  float64
	sampled    time.Time
	pressure   bool
	memory     memoryWindow
	memoryCap  int
	checkAt    time.Time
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
		for _, g := range s.gates {
			if g.probe == e.id {
				s.gatesDirty = true
			}
		}
		scope := e.channel
		if e.model != "" && code == "rate_limited" {
			scope = poolKey(e.model)
		}
		if e.model != "" && code == failureCodeModelUnavailable {
			scope = "model:" + e.model
		}
		// A single outcome can own several half-open permits. Unknown outcomes
		// release unrelated permits but never count as successful probes.
		for k, g := range s.gates {
			if k != scope && g.probe == e.id {
				other := "canceled"
				if code == "" && e.success {
					other = ""
				}
				g.finish(e.id, other, now)
			}
		}
		gate := s.gate(scope)
		before := gate.core().Peek(now)
		if e.limited && e.wait > 0 {
			gate.limit(e.id, e.wait, now)
		} else {
			gate.finish(e.id, code, now)
		}
		after := gate.core().Peek(now)
		if before.OpenGen != after.OpenGen || before.State != after.State || before.Until != after.Until {
			s.gatesDirty = true
		}
	}
	if e.aborted {
		return
	}
	if e.limited && e.model != "" {
		return
	} // pool cooldown owns this rate limit
	s.window.observe(now, e.success, e.limited, backlog, e.latency)
	s.group(e.group).observe(now, e.success, e.limited, backlog, e.latency)
	if i := strings.LastIndexByte(e.group, '/'); i >= 0 && i < len(e.group)-1 {
		s.group(e.group[:i+1]).observe(now, e.success, e.limited, backlog, e.latency)
	}
}
func (s *scheduler) next(jobs []Job, byID map[string]int, b policyBook, now time.Time) int {
	global := b.get(globalScope, now)
	s.telemetry.begin(now, jobs)
	if global.Paused {
		for _, j := range jobs {
			if j.State == queueStateQueued {
				s.telemetry.mark(j.ID, "global_pause", now)
			}
		}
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
		if j.State != queueStateQueued || j.Cancel {
			continue
		}
		wait := func(reason string) { s.telemetry.mark(j.ID, reason, now) }
		if s.active[j.ID] != nil {
			wait("worker_exit")
			continue
		}
		if j.Evidence != nil && j.Evidence.RetryAfter.After(now) && j.Evidence.RetryAfter.Sub(now) <= time.Minute {
			wait("quality_wait")
			continue
		}
		if j.Mail.Paused {
			wait("paused")
			continue
		}
		if !queueDepsSucceeded(jobs, byID, j.Request.Depends) {
			wait("dependency")
			continue
		}
		r := dispatchRequest(j)
		if !r.Demo && !s.available(r, now) {
			wait("cooldown")
			continue
		}
		k := projectOf(r)
		l := b.get(k, now)
		if l.Paused {
			wait("project_pause")
			continue
		}
		rem := s.remaining
		if r.Demo {
			rem = 1
		} else if rem == 0 || now.Sub(s.sampled) > 30*time.Second {
			// Allow only a single real preflight until its live quota is known.
			if probing {
				wait("quota_probe")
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
		limit := min(cap, positive(global.Max, 8))
		why := "adaptive"
		switch {
		case limit == positive(global.Max, 8) && global.Max > 0:
			why = "global"
		case limit == s.memoryCap && s.memoryCap > 0 || s.pressure && limit == 2:
			why = "memory"
		case limit == quotaCap(rem) && limit < 8:
			why = "quota"
		case s.window.degrade:
			why = "cooldown"
		}
		s.telemetry.capacity(j.ID, limit, why, now)
		if len(running) >= limit {
			wait(why)
			continue
		}
		if counts[k] >= positive(l.Max, 8) {
			wait("project")
			continue
		}
		if carbon(r) && (totalCarbon >= positive(global.Carbon, 2) || counts[k+"/#carbon"] >= positive(l.Carbon, 8)) {
			wait("model")
			continue
		}
		if counts[groupFor(r)] >= positive(r.BatchMax, 8) {
			wait("batch")
			continue
		}
		if l.Mode != "" && r.Mode == "" && counts[k] >= s.group(k+"/").capacity(now, l.Mode, rem, s.pressure) {
			wait("project_mode")
			continue
		}
		if r.Mode != "" && counts[groupFor(r)] >= s.group(groupFor(r)).capacity(now, m, rem, s.pressure) {
			wait("batch_mode")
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
			wait("write_conflict")
			continue
		}
		wait("fairness")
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
	s.loadGates(home, time.Now())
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
	dirty := false
	for {
		select {
		case e := <-s.events:
			s.observe(now, e, queueHasQueued(jobs))
			if e.id != "" {
				dirty = dirty || s.gatesDirty
				s.gatesDirty = false
			}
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
			if dirty {
				if err := s.saveGates(home, now); err != nil {
					return err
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
