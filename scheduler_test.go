package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func scheduleJobs(count int, names ...string) []Job {
	var jobs []Job
	for _, name := range names {
		for i := 0; i < count; i++ {
			jobs = append(jobs, Job{ID: fmt.Sprintf("%s%d", name, i), State: queueStateQueued, Request: Request{Project: name, Workspace: name, Snapshot: true, Kind: "standard"}})
		}
	}
	return jobs
}
func startSet(t *testing.T, s *scheduler, b policyBook, jobs []Job, now time.Time) map[string]int {
	t.Helper()
	res := map[string]int{}
	ids := map[string]int{}
	for i, j := range jobs {
		ids[j.ID] = i
	}
	for i := 0; i < 16; i++ {
		k := s.next(jobs, ids, b, now)
		if k < 0 {
			return res
		}
		jobs[k].State = queueStateRunning
		res[jobs[k].Request.Project]++
	}
	t.Fatal("unbounded starts")
	return nil
}
func TestSchedulerFairnessAndCaps(t *testing.T) {
	now := time.Now()
	s := scheduler{remaining: .85, sampled: now}
	b := policyBook{"a": {Base: limits{Weight: 4}}}
	jobs := scheduleJobs(12, "a", "b", "c")
	first := startSet(t, &s, b, jobs, now)
	if first["a"] != 2 || first["b"] != 1 || first["c"] != 1 {
		t.Fatal(first)
	}
	for range 4 {
		s.observe(now, observation{success: true, latency: time.Second}, true)
	}
	if s.window.Limit != 6 {
		t.Fatal(s.window)
	}
	for range 6 {
		s.observe(now, observation{success: true, latency: time.Second}, true)
	}
	next := startSet(t, &s, b, jobs, now)
	if next["a"] != 2 || next["b"] != 1 || next["c"] != 1 {
		t.Fatal(next)
	}
	s.observe(now, observation{limited: true}, true)
	if s.window.Limit != 4 || len(startSet(t, &s, b, jobs, now)) != 0 {
		t.Fatal("shrink killed or overbooked")
	}
	if got := startSet(t, &s, b, scheduleJobs(10, "a"), now); got["a"] != 4 {
		t.Fatal(got)
	}
}
func TestSchedulerIsolation(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name     string
		rem      float64
		pressure bool
		policy   limits
		n        int
	}{
		{"fresh", .9, false, limits{}, 4}, {"low", .11, false, limits{}, 1}, {"below", .1, false, limits{}, 0}, {"medium", .2, false, limits{}, 3}, {"memory", .9, true, limits{}, 2}, {"carbon", .9, false, limits{}, 2}, {"explicit", .9, false, limits{Max: 2}, 2}, {"paused", .9, false, limits{Paused: true}, 0}, {"batch", .9, false, limits{}, 2}, {"background", .9, false, limits{Mode: "background"}, 1}, {"performance", .9, false, limits{Mode: "performance"}, 6}, {"economy", .9, false, limits{Mode: "economy"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := scheduler{remaining: tc.rem, sampled: now, pressure: tc.pressure}
			j := scheduleJobs(10, "a")
			for i := range j {
				switch tc.name {
				case "carbon":
					j[i].Request.Kind = "complex"
				case "batch":
					j[i].Request.Batch = "test"
					j[i].Request.BatchMax = 2
				}
			}
			if got := startSet(t, &s, policyBook{"a": {Base: tc.policy}}, j, now); got["a"] != tc.n {
				t.Fatal(got)
			}
		})
	}
	s := scheduler{remaining: .85, sampled: now}
	j := scheduleJobs(5, "a", "b")
	b := policyBook{"a": {Temporary: limits{Paused: true}, Until: now.Add(time.Minute)}}
	if got := startSet(t, &s, b, j, now); got["a"] != 0 || got["b"] != 4 {
		t.Fatal(got)
	}
	if b.get("a", now.Add(time.Minute)).Paused {
		t.Fatal("stale pause")
	}
}
func TestPolicyAndClaims(t *testing.T) {
	home := lockedTestHome(t)
	ws := t.TempDir()
	_, e := policyCommand(policyInput{Action: "set", Persist: true, limits: limits{Max: 3}}, ws)
	queueTestNoErr(t, e)
	_, e = policyCommand(policyInput{Intent: "最多同时跑两个", TTL: "1m"}, ws)
	queueTestNoErr(t, e)
	b, e := loadPolicies(home)
	queueTestNoErr(t, e)
	k, e := identifyProject(ws, "")
	queueTestNoErr(t, e)
	if b.get(k, time.Now()).Max != 2 || b.get(k, time.Now().Add(2*time.Minute)).Max != 3 || b.get(globalScope, time.Now()).Max != 0 {
		t.Fatal(b)
	}
	a := Request{Workspace: ws, Alias: "a", Prompt: "x", Snapshot: true, Claims: []string{"main.go"}}
	j, e := Submit(a)
	queueTestNoErr(t, e)
	a.Alias = "b"
	a.Depends = []string{j.ID}
	if _, e = Submit(a); e == nil {
		t.Fatal("cross-project dependency accepted")
	}
	a.Depends = nil
	other, e := Submit(a)
	queueTestNoErr(t, e)
	if !overlap(j.Request, other.Request) {
		t.Fatal("cross project same target")
	}
	a.Claims = []string{"other.go"}
	if e = prepareProject(&a); e != nil || overlap(a, j.Request) {
		t.Fatal("independent targets", e)
	}
	a.Snapshot = false
	if !overlap(a, j.Request) {
		t.Fatal("lost workspace lock")
	}
	outside := t.TempDir()
	queueTestNoErr(t, os.Symlink(outside, filepath.Join(ws, "link")))
	a.Claims = []string{"link/file"}
	if e = prepareProject(&a); e == nil {
		t.Fatal("escaped")
	}
}
func TestMCPPolicyScope(t *testing.T) {
	home := lockedTestHome(t)
	t.Setenv("RELAY_PROJECT", "local")
	reply := mcpHandleLine([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"relay_policy","arguments":{"intent":"省着点额度"}}}`))
	raw, _ := json.Marshal(reply)
	if !strings.Contains(string(raw), "economy") {
		t.Fatal(string(raw))
	}
	b, e := loadPolicies(home)
	queueTestNoErr(t, e)
	if b.get("alias:local", time.Now()).Mode != "economy" || b.get(globalScope, time.Now()).Mode != "" {
		t.Fatal(b)
	}
	if mcpPolicy(json.RawMessage("2"), map[string]json.RawMessage{"global": json.RawMessage(`"true"`)}).Error == nil {
		t.Fatal("invalid scope")
	}
}
func TestACPLimitedFeedback(t *testing.T) {
	lines := make(chan acpLineResult, 1)
	lines <- acpLineResult{line: []byte(`{"jsonrpc":"2.0","id":4,"error":{"code":429,"message":"private"}}`)}
	rpc := acpRPC{lines: lines, send: func(context.Context, any) error { return nil }}
	_, e := rpc.call(t.Context(), 4, "session/prompt", nil)
	if diagnoseError(e) != "rate_limited" || strings.Contains(e.Error(), "private") {
		t.Fatal(e)
	}
}

func TestScopedLookupAndTimedPause(t *testing.T) {
	home := lockedTestHome(t)
	t.Setenv("RELAY_PROJECT", "A")
	ws := t.TempDir()
	j, e := Submit(Request{Workspace: ws, Alias: "B", Prompt: "test"})
	queueTestNoErr(t, e)
	args := map[string]json.RawMessage{"id": json.RawMessage(`"` + j.ID + `"`)}
	if _, msg := mcpDecodeSingleIDArg(args); msg == "" {
		t.Fatal("cross project lookup")
	}
	args["project"] = json.RawMessage(`"B"`)
	if _, msg := mcpDecodeSingleIDArg(args); msg != "" {
		t.Fatal(msg)
	}
	for _, p := range []policyInput{{Action: "pause", TTL: "1m", Project: "A"}, {Action: "set", TTL: "1h", Project: "A", limits: limits{Mode: "economy"}}} {
		_, e = policyCommand(p, ws)
		queueTestNoErr(t, e)
	}
	book, e := loadPolicies(home)
	queueTestNoErr(t, e)
	if !book.get("alias:A", time.Now()).Paused || book.get("alias:A", time.Now().Add(2*time.Minute)).Paused {
		t.Fatal("wrong expiry")
	}
}
func TestSnapshotParentWorkspace(t *testing.T) {
	root := t.TempDir()
	a := Request{Workspace: t.TempDir(), ProjectRoot: root, Claims: []string{"shared.go"}, Snapshot: true}
	b := Request{Workspace: t.TempDir(), ProjectRoot: root, Claims: []string{"shared.go"}, Snapshot: true}
	queueTestNoErr(t, prepareProject(&a))
	queueTestNoErr(t, prepareProject(&b))
	if a.Project != b.Project || !overlap(a, b) {
		t.Fatal("lost source identity")
	}
}
func TestCooldownSurvivesWorkerRestart(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	s := scheduler{events: make(chan observation, 2)}
	s.events <- observation{limited: true}
	s.events <- observation{limited: true}
	queueTestNoErr(t, s.update(home, now, nil))
	var next scheduler
	next.restore(home)
	if next.window.capacity(now, "performance", .8, false) != 2 {
		t.Fatal(next.window)
	}
}

func TestCarbonReservationMatchesTrimmedRequest(t *testing.T) {
	for _, kind := range []string{"design", "complex"} {
		if !carbon(Request{Kind: kind, Model: "  "}) {
			t.Fatal("blank override lost Carbon reservation", kind)
		}
		if carbon(Request{Kind: kind, Model: "gemini-4-hydrogen-high"}) {
			t.Fatal("explicit Hydrogen consumed Carbon capacity")
		}
	}
}
