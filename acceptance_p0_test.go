package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCandidateMix(t *testing.T) {
	now := time.Now()
	jobs := append(scheduleJobs(5, "busy"), scheduleJobs(1, "other")...)
	for i := range 5 {
		jobs[i].State = queueStateRunning
		jobs[i].Request.Mode = "performance"
	}
	s := scheduler{sampled: now, remaining: .8, memoryCap: 6}
	jobs[5].Created = now.Add(-time.Second)
	if s.next(jobs, nil, nil, now) >= 0 {
		t.Fatal("early boost")
	}
	jobs[5].Created = now.Add(-2 * time.Minute)
	if s.next(jobs, nil, nil, now) != 5 {
		t.Fatal("starvation")
	}
	s.memoryCap = 4
	if s.next(jobs, nil, nil, now) >= 0 {
		t.Fatal("memory")
	}
	s.memoryCap = 6
	s.remaining = .2
	if s.next(jobs, nil, nil, now) >= 0 {
		t.Fatal("quota")
	}
}
func TestCandidatePhases(t *testing.T) {
	n := time.Now()
	var c stageClock
	c.enter("models", n)
	c.enter("models", n.Add(time.Millisecond))
	c.enter("quota", n.Add(5*time.Millisecond))
	m := c.finish(n.Add(9 * time.Millisecond))
	if m["models"] != 5 || m["quota"] != 4 {
		t.Fatal(m)
	}
	j := Job{Created: n, Request: Request{Depends: []string{"a"}}}
	m = waitSplit(j, []Job{{ID: "a", Updated: n.Add(time.Second), State: queueStateSucceeded}}, map[string]int{"a": 0}, n.Add(3*time.Second))
	if m["dependency"] != 1000 || m["dispatch"] != 2000 {
		t.Fatal(m)
	}
	if waitSplit(j, nil, nil, n) != nil {
		t.Fatal("missing")
	}
}
func TestCandidateRisk(t *testing.T) {
	for _, task := range []string{"deploy to production", "重新签名", "修改权限", "操作实机"} {
		var b bytes.Buffer
		attempt := 0
		plan := repoPlan{Rounds: 3, Jobs: []repoJob{{Name: "a", Task: task, Targets: []string{"a.go"}, Tests: []string{"TestA"}}}}
		check := func() (string, bool, error) {
			if attempt == 0 {
				return "", true, nil
			}
			return "--- FAIL: TestA (0.00s)", false, nil
		}
		err := runRepoLoop(context.Background(), &b, plan, t.TempDir(), check, func() error { return nil }, func(context.Context, io.Writer, repoJob, string) (map[string]string, error) {
			attempt++
			return map[string]string{"a.go": "package a"}, nil
		})
		if err == nil || attempt != 1 || !strings.Contains(b.String(), "review") {
			t.Fatal(task, attempt, err, b.String())
		}
	}
}
func TestCandidatePolicyFailClosed(t *testing.T) {
	const actual = "gemini-4-neon-high"
	a := map[string]struct{}{"gemini-helium-high": {}, actual: {}}
	for _, v := range []string{`{"version":1,"light":["gemini-helium-high"],"standard":["gemini-4-neon-medium"]}`, `{"version":2}`, `{"version":1,"version":1}`, `{"version":1,"light":["other"],"standard":[]}`} {
		t.Setenv(directPolicyEnv, v)
		m, r := directRoute(a, "light", "", actual, .9)
		if strings.Contains(v, "neon-medium") {
			if m != "gemini-helium-high" {
				t.Fatal(m, r)
			}
		} else if m != actual || r != "invalid_policy" {
			t.Fatal(m, r)
		}
		real, e := providerSelectModel(a, "light", "", .9, false)
		if real != m || e != nil {
			t.Fatal("selected policy did not control dispatch")
		}
	}
}
func TestCandidateBackoff(t *testing.T) {
	n := time.Now()
	var s scheduler
	e := retryDelayError([]byte(`{"retry_after":120}`))
	if diagnoseError(e) != "rate_limited" {
		t.Fatal(e)
	}
	s.observe(n, observation{id: "1", channel: "acp", limited: true, wait: e.(*retryDelay).d, code: "rate_limited"}, true)
	g := s.gate("acp")
	if g.allow(n.Add(119*time.Second)) || !g.allow(n.Add(120*time.Second)) || !s.gate("cli").allow(n) {
		t.Fatal("retry window")
	}
	if retryDelayError([]byte(`{"retry_after":-1}`)) != errRateLimited {
		t.Fatal("negative")
	}
}
func TestCandidateAcceptanceReadback(t *testing.T) {
	h := t.TempDir()
	t.Setenv("RELAY_HOME", h)
	j := stTestJob("accept1", t.TempDir(), "input", queueStateSucceeded, "output", time.Now().UTC())
	stTestNoErr(t, queueWriteJobs(h, []Job{j}))
	var at time.Time
	for range 2 {
		stTestNoErr(t, cliCmdAccept([]string{j.ID}, io.Discard))
		got, err := Get(j.ID)
		stTestNoErr(t, err)
		if got.AcceptedAt.IsZero() || (!at.IsZero() && !got.AcceptedAt.Equal(at)) || got.Request.Prompt != "" {
			t.Fatal("acceptance not stable")
		}
		at = got.AcceptedAt
	}
}
