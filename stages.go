package main

import (
	"strings"
	"time"
)

type stageClock struct {
	stage  string
	since  time.Time
	totals map[string]time.Duration
}

func (c *stageClock) enter(name string, now time.Time) {
	if c == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" || name == c.stage {
		return
	}
	c.record(now)
	if c.totals == nil {
		c.totals = make(map[string]time.Duration)
	}
	if _, ok := c.totals[name]; !ok {
		c.totals[name] = 0
	}
	c.stage = name
	c.since = now
}

func (c *stageClock) finish(now time.Time) map[string]int64 {
	if c == nil {
		return nil
	}
	c.record(now)
	c.stage = ""
	c.since = time.Time{}
	if len(c.totals) == 0 {
		return nil
	}
	out := make(map[string]int64, len(c.totals))
	for k, d := range c.totals {
		out[k] = d.Milliseconds()
	}
	return out
}

func (c *stageClock) record(now time.Time) {
	if c.stage == "" || c.since.IsZero() || now.IsZero() {
		return
	}
	if d := now.Sub(c.since); d > 0 {
		c.totals[c.stage] += d
	}
}

func waitSplit(j Job, jobs []Job, byID map[string]int, now time.Time) map[string]int64 {
	if j.NextTurn || j.ExecutionMS > 0 || j.Session != "" || j.Recovered {
		return nil
	}
	if j.Created.IsZero() || now.IsZero() || now.Before(j.Created) {
		return nil
	}
	if len(j.Request.Depends) == 0 {
		return map[string]int64{
			"dispatch": now.Sub(j.Created).Milliseconds(),
		}
	}
	var maxDone time.Time
	for _, depID := range j.Request.Depends {
		idx, ok := byID[depID]
		if !ok || idx < 0 || idx >= len(jobs) {
			return nil
		}
		done := jobs[idx].Updated
		if done.IsZero() {
			return nil
		}
		if done.After(maxDone) {
			maxDone = done
		}
	}
	if maxDone.After(now) {
		return nil
	}
	ready := maxDone
	if ready.Before(j.Created) {
		ready = j.Created
	}
	return map[string]int64{
		"dependency": ready.Sub(j.Created).Milliseconds(),
		"dispatch":   now.Sub(ready).Milliseconds(),
	}
}
