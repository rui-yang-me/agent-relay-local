package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReceiptOwnership(t *testing.T) {
	j := Job{ID: "one", Request: Request{Prompt: "secret-task", Workspace: "/hidden", Kind: "complex", Format: "edits", managed: true}}
	j.Evidence = newReceipt(j.Request, j.ID)
	k := queueCloneJob(j)
	k.Evidence.Attempt++
	if j.Evidence.Attempt != 1 {
		t.Fatal("shared receipt")
	}
	j.Evidence = retryReceipt(j)
	j.ID = "two"
	j.Evidence = retryReceipt(j)
	if j.Evidence.Attempt != 3 || j.Evidence.Task != "one" {
		t.Fatal(j.Evidence)
	}
	b, _ := json.Marshal(j.Evidence)
	if strings.Contains(string(b), "secret-task") || strings.Contains(string(b), "hidden") {
		t.Fatal("raw input retained")
	}
	var old Job
	if json.Unmarshal([]byte(`{"id":"x","state":"succeeded"}`), &old) != nil || old.Evidence != nil {
		t.Fatal("legacy")
	}
}
func TestEvidenceNoInference(t *testing.T) {
	ctx, v := withValidation(context.Background())
	v.track([]string{"x"}, "a")
	noteResult(ctx, []string{"x"}, false, "infrastructure error")
	if v.results["a"] != "" {
		t.Fatal("unknown scored")
	}
	noteResult(ctx, []string{"x"}, false, "--- FAIL: TestFoo (0.01s)\nFAIL")
	if v.results["a"] != "fail" {
		t.Fatal(v.results)
	}
	v.track([]string{"x"}, "b")
	noteResult(ctx, []string{"x"}, true, "")
	if v.results["a"] != "fail" || v.results["b"] != "pass" {
		t.Fatal(v.results)
	}
}

func TestRoutePoolIsolation(t *testing.T) {
	s := scheduler{}
	n := time.Now()
	for i := range 3 {
		s.observe(n, observation{id: string(rune('a' + i)), channel: "acp", code: "rate_limited", limited: true, model: "gemini-4-neon-high"}, false)
	}
	if s.available(Request{Transport: "cli"}, n) || !s.available(Request{Transport: "acp", Model: "claude-opus-5-5-medium"}, n) {
		t.Fatal("quota pool leaked")
	}
}
func TestInventoryPartial(t *testing.T) {
	discovery.Lock()
	defer discovery.Unlock()
	var id [32]byte
	defer delete(inventories, id)
	n := time.Now()
	inventoryUpdate(id, []byte("gemini-4-neon-high\n"), n)
	inventoryUpdate(id, []byte("Fetching available models...\ngemini-helium-medium"), n.Add(time.Hour))
	e, ok := inventories[id].Get(modelKey("gemini-4-neon-high"))
	if !ok || e.State != "pending_verify" || e.AutoConsumable() {
		t.Fatal(e)
	}
}
func TestNoFallbackOutsidePool(t *testing.T) {
	s := selection{models: providerParseModels([]byte("gemini-4-carbon-medium\ngemini-4-neon-medium\nclaude-opus-5-5-medium")), kind: "standard"}
	c := Choice{Model: "gemini-helium-high", Remaining: 0.8}
	if m := s.alternate(Request{}, c, func(string) bool { return false }); m != "gemini-4-neon-medium" {
		t.Fatal(m)
	}
	if m := s.alternate(Request{Model: c.Model}, c, func(string) bool { return false }); m != "" {
		t.Fatal(m)
	}
}
func TestReceiptIntegration(t *testing.T) {
	h := t.TempDir()
	t.Setenv("RELAY_HOME", h)
	ctx, v := withValidation(context.Background())
	ids := []string{"work0001", "work0002", "work0003"}
	var jobs []Job
	for i, id := range ids {
		j := stTestJob(id, h, "input", queueStateSucceeded, "ok", time.Now().UTC())
		j.Verification = "pending"
		j.Evidence = newReceipt(j.Request, id)
		jobs = append(jobs, j)
		if i < 2 {
			v.track([]string{"a"}, id)
			noteResult(ctx, []string{"a"}, i == 1, "--- FAIL: TestOne\nFAIL")
		} else {
			v.track([]string{"b"}, id)
		}
	}
	stTestNoErr(t, queueWriteJobs(h, jobs))
	stTestNoErr(t, v.finish(nil))
	for i, id := range ids {
		s, ok, e := storeQueueReadSummaryIfExists(h, id)
		if !ok || e != nil || s.Evidence == nil || s.Evidence.CheckedAt.IsZero() || s.Evidence.Verdict != []string{"fail", "pass", "combined_pass"}[i] || (i == 1 && (s.Evidence.Task != ids[0] || s.Evidence.Attempt != 2)) {
			t.Fatalf("%v %v %+v", e, ok, s.Evidence)
		}
	}
}
func TestRollupSeparatesExecution(t *testing.T) {
	n := time.Now()
	j := Job{ID: "a", State: "succeeded", Created: n.Add(-time.Minute), Updated: n.Add(-time.Second)}
	s := deliveryStats([]Job{j}, n)
	if s.FinalDelivery.Passed != 0 || s.TotalTasks != 1 {
		t.Fatal(s.FinalDelivery)
	}
	j.Verification = "superseded"
	j.Evidence = &Receipt{Task: "a", Attempt: 1, Verdict: "fail"}
	k := j
	k.ID = "b"
	k.Created = n.Add(-time.Second)
	k.Verification = "passed"
	k.Evidence = &Receipt{Task: "a", Attempt: 2, Verdict: "pass", CheckedAt: n}
	s = deliveryStats([]Job{k, j}, n)
	if s.TotalTasks != 1 || s.FinalDelivery.Passed != 1 || s.FirstVerification.Failed != 1 {
		t.Fatal(s.FirstVerification, s.FinalDelivery)
	}
}
func TestShadowWindowAndIsolation(t *testing.T) {
	h := t.TempDir()
	n := time.Now().UTC()
	j := Job{Request: Request{Project: "site-a", Kind: "standard", managed: true}, Model: "gemini-helium-high", State: queueStateSucceeded}
	for i := range 24 {
		j.ID = fmt.Sprintf("sample%d", i)
		j.Evidence = newReceipt(j.Request, j.ID)
		r := j.Evidence
		r.Verdict = "pass"
		j.Verification = "passed"
		r.CheckedAt = n.Add(time.Duration(i-24) * time.Minute)
		if i < 14 {
			r.CheckedAt = r.CheckedAt.Add(-48 * time.Hour)
		} else if i >= 16 {
			r.Verdict = "fail"
			j.Verification = "rejected"
		}
		recordQuality(h, []storeQueueSummary{{Job: j}})
	}
	k := qualityScope(j, j.Model)
	row := readBook(h, k).Rows[k]
	if row == nil || !row.LastTrigger {
		t.Fatalf("missed regression %+v", row)
	}
	recordQuality(h, []storeQueueSummary{{Job: j}})
	if len(readBook(h, k).Rows[k].Samples) != 24 {
		t.Fatal("double counted")
	}
	j.Request.Project = "site-b"
	if qualityScope(j, j.Model) == k {
		t.Fatal("scope leak")
	}
}
func TestCandidateQualityExecution(t *testing.T) {
	n := time.Now()
	h := t.TempDir()
	t.Setenv("RELAY_QUALITY_MODE", "")
	j := Job{ID: "one", Request: Request{Project: "a", managed: true, Kind: "standard"}}
	j.Evidence = newReceipt(j.Request, j.ID)
	c := Choice{Model: "gemini-helium-high", Remaining: 0.8}
	info := selection{models: providerParseModels([]byte("gemini-4-neon-medium")), kind: "standard"}
	row := &qualityRow{}
	k := qualityScope(j, c.Model)
	row.updateGate(&Receipt{Task: "bad", CheckedAt: n, Verdict: "fail"}, true)
	if !row.Gate.Open {
		t.Fatal("not open")
	}
	stTestNoErr(t, storeAtomic(qualityPath(h, k), qualityBook{1, map[string]*qualityRow{k: row}}))
	check := func(at time.Time, want string) {
		t.Helper()
		choice := c
		if e := applyQuality(h, &j, info, &choice, at); e != nil || j.Evidence.Decision != want {
			t.Fatal(e, j.Evidence.Decision, want)
		}
		if (want == "quality_fallback") != (choice.Model != c.Model) {
			t.Fatal(choice)
		}
	}
	check(n, "shadow_only")
	t.Setenv("RELAY_QUALITY_MODE", "enforce")
	j.Request.Model = c.Model
	check(n, "explicit_quality_warning")
	j.Request.Model = ""
	check(n, "quality_fallback")
	at := n.Add(31 * time.Minute)
	for i := range 3 {
		j.ID = fmt.Sprintf("probe%d", i)
		j.Model = c.Model
		j.Evidence = newReceipt(j.Request, j.ID)
		check(at, "quality_probe")
		copy := *j.Evidence
		check(at, "quality_fallback")
		j.Evidence = &copy
		j.Evidence.CheckedAt = at.Add(time.Second)
		j.Evidence.Verdict = "pass"
		j.Verification = "passed"
		recordQuality(h, []storeQueueSummary{{Job: j}})
		at = at.Add(time.Minute)
	}
	check(at, "default")
}
func TestPoolRestore(t *testing.T) {
	h := t.TempDir()
	n := time.Now()
	var s, z scheduler
	s.observe(n, observation{id: "a", model: "gemini-helium-high", limited: true, wait: 120 * time.Second, code: "rate_limited"}, true)
	stTestNoErr(t, s.saveGates(h, n))
	z.loadGates(h, n.Add(time.Second))
	if z.available(Request{}, n.Add(time.Minute)) || !z.available(Request{}, n.Add(121*time.Second)) {
		t.Fatal("wrong restored deadline")
	}
}
func TestAutomaticExcludesCoolingModel(t *testing.T) {
	s := scheduler{}
	n := time.Now()
	m := "gemini-helium-high"
	for i := range 3 {
		s.observe(n, observation{model: m, id: fmt.Sprint(i), code: failureCodeModelUnavailable, channel: "acp"}, false)
	}
	ctx := context.WithValue(context.Background(), dispatchGateKey{}, &s)
	j := Job{ID: "x", Request: Request{Transport: "acp"}}
	info := selection{models: providerParseModels([]byte(m + "\ngemini-4-neon-medium")), kind: "standard"}
	c := Choice{Model: m, Remaining: 0.8}
	if err := checkSelection(ctx, t.TempDir(), &j, info, &c, n); err != nil || c.Model != "gemini-4-neon-medium" {
		t.Fatal(c, err)
	}
	j.Request.Model = m
	c.Model = m
	if checkSelection(ctx, t.TempDir(), &j, info, &c, n) != errQualityWait {
		t.Fatal("explicit must wait")
	}
}
func TestQualityNoEvidenceReleases(t *testing.T) {
	h := t.TempDir()
	n := time.Now()
	j := Job{ID: "probe", Model: "gemini-helium-high", Request: Request{managed: true, Project: "a"}}
	j.Evidence = newReceipt(j.Request, j.ID)
	j.Evidence.Decision = "quality_probe"
	k := qualityScope(j, j.Model)
	row := &qualityRow{}
	row.updateGate(&Receipt{Task: "x", CheckedAt: n, Verdict: "fail"}, true)
	if !row.acquire(j.ID, n.Add(time.Hour)) {
		t.Fatal("no probe")
	}
	stTestNoErr(t, storeAtomic(qualityPath(h, k), qualityBook{1, map[string]*qualityRow{k: row}}))
	releaseQuality(h, j)
	x := readBook(h, k).Rows[k]
	if x.Probe != "" || !x.Gate.Open || x.Gate.RecoverCount != 0 {
		t.Fatal(x)
	}
	stTestNoErr(t, storeAtomic(qualityPath(h, k), qualityBook{99, map[string]*qualityRow{k: row}}))
	if len(readBook(h, k).Rows) != 0 {
		t.Fatal("unknown version accepted")
	}
}
