package main

import (
	a "agent-relay-local/internal/assessment"
	"context"
	"strings"
	"time"
)

// Receipt only records bounded features. No text, paths or model output.
type Receipt struct {
	Features   a.Features `json:"features"`
	Task       string     `json:"task"`
	Attempt    int        `json:"attempt"`
	CheckedAt  time.Time  `json:"checked_at,omitzero"`
	Verdict    string     `json:"verdict,omitempty"`
	RetryAfter time.Time  `json:"retry_after,omitzero"`
	Decision   string     `json:"decision,omitempty"`
}

func newReceipt(r Request, id string) *Receipt {
	f := a.Features{Kind: resolveKind(r.Kind, r.Prompt), Tool: "agy", FileCountKnown: r.fileCount > 0, FileCount: r.fileCount, InputSizeBucket: a.BucketInputSize(len(r.Prompt)), VerificationMode: r.Format}
	if r.managed {
		f.TemplateVersion = "isolate-v1"
		f.VerificationVersion = "v1"
		f.VerificationMode = "isolated"
	}
	return &Receipt{Task: id, Attempt: 1, Features: f.Normalize()}
}
func retryReceipt(j Job) *Receipt {
	r := newReceipt(j.Request, j.ID)
	if j.Evidence != nil {
		r.Features = j.Evidence.Features
		r.Task = j.Evidence.Task
		r.Attempt = j.Evidence.Attempt
	}
	r.Attempt++
	return r
}
func noteResult(ctx context.Context, targets []string, ok bool, log string) {
	v, _ := ctx.Value(validationKey{}).(*validationRun)
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	ids := v.attempts[strings.Join(targets, "\x00")]
	if len(ids) == 0 {
		return
	}
	if v.results == nil {
		v.results = map[string]string{}
	}
	id := ids[len(ids)-1]
	if ok {
		v.results[id] = "pass"
	} else if c := repoFailClass(log); c == "compile" || c == "test" {
		v.results[id] = "fail"
	}
}

// A transport outage belongs to its requested channel. Provider throttling is
// shared by users of that provider pool, never by unrelated transports/models.
func poolKey(model string) string {
	if model == "" || strings.HasPrefix(model, "gemini-") {
		return "pool:gemini"
	}
	if strings.HasPrefix(model, "claude-") || strings.HasPrefix(model, "gpt-") {
		return "pool:third"
	}
	return "pool:unknown"
}
func gateKeys(r Request) []string {
	keys := []string{r.Transport, poolKey(r.Model)}
	if r.Model != "" {
		keys = append(keys, "model:"+r.Model)
	}
	return keys
}
func (s *scheduler) available(r Request, now time.Time) bool {
	for _, k := range gateKeys(r) {
		if !s.gate(k).allow(now) {
			return false
		}
	}
	return true
}

// Selection is worker-local. A plan never claims a probe. Keep the original
// eligible set, quota and Carbon boundary if an automatic fallback is needed.
type selectionKey struct{}
type selection struct {
	models map[string]struct{}
	kind   string
	small  bool
}

func (s selection) alternate(r Request, c Choice, blocked func(string) bool) string {
	if r.Model != "" || r.Continue != "" {
		return ""
	}
	eligible := make(map[string]struct{})
	for id := range s.models {
		if id != c.Model && poolKey(id) == poolKey(c.Model) && carbon(Request{Model: id}) == carbon(Request{Model: c.Model}) {
			eligible[id] = struct{}{}
		}
	}
	for len(eligible) > 0 {
		m, e := providerSelectModel(eligible, s.kind, "", c.Remaining, s.small)
		if e != nil || m == "" {
			break
		}
		if !blocked(m) {
			return m
		}
		delete(eligible, m)
	}
	return ""
}
func attribution(j Job) *a.Cause {
	code := j.Failure
	if j.Cancel || j.State == queueStateCanceled {
		code = "canceled"
	} else if code == "" && j.Evidence != nil {
		switch j.Evidence.Verdict {
		case "pass":
			if j.Verification == "passed" {
				code = "verified_pass"
			}
		case "fail":
			code = "model_quality"
		}
	}
	if code == "" {
		return nil
	}
	c := a.Attribute(code)
	return &c
}

// Access to worker gates here and in scheduler.next/update is serialized
// by the same queue.lock. No provider calls or waits under that lock.
type dispatchGateKey struct{}

func checkSelection(ctx context.Context, h string, j *Job, info selection, c *Choice, n time.Time) error {
	s, _ := ctx.Value(dispatchGateKey{}).(*scheduler)
	if s == nil || j.Request.Demo {
		return applyQuality(h, j, info, c, n)
	}
	can := func(key string) bool { g := s.gates[key]; return g == nil || g.probe == j.ID || g.allow(n) }
	if !can(poolKey(c.Model)) || !can(j.Request.Transport) {
		return errQualityWait
	}
	for m := range info.models {
		if !can("model:" + m) {
			delete(info.models, m)
		}
	}
	if !can("model:" + c.Model) {
		if j.Request.Model != "" || j.NextTurn || j.Request.Continue != "" {
			return errQualityWait
		}
		c.Model = info.alternate(j.Request, *c, func(string) bool { return false })
		if c.Model == "" {
			return errQualityWait
		}
		if j.Evidence != nil {
			j.Evidence.Decision = "availability_fallback"
		}
	}
	if err := applyQuality(h, j, info, c, n); err != nil {
		return err
	}
	if g := s.gates["model:"+c.Model]; g != nil {
		g.start(j.ID, n)
	}
	return nil
}
