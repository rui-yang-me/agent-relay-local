package main

import (
	a "agent-relay-local/internal/assessment"
	b "agent-relay-local/internal/breaker"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Caller owns queue.lock. A bounded receipt index allows a late validation
// from another process without holding a worker slot or reading task bodies.
const historyVersion = 1

type qualityBook struct {
	Version int
	Rows    map[string]*qualityRow
}
type qualityRow struct {
	At          time.Time
	Samples     []a.Sample
	LastTrigger bool
	Gate        b.GateSnapshot
	Saved       time.Time
	Probe       string
	LeaseUntil  time.Time
}

func qualityPath(home, k string) string {
	return filepath.Join(home, fmt.Sprintf("quality-v1-%x.json", sha256.Sum256([]byte(k))[0]%32))
}
func readBook(home, k string) qualityBook {
	var b qualityBook
	p := qualityPath(home, k)
	if st, e := os.Lstat(p); e == nil && st.Mode().IsRegular() && st.Size() <= 1<<20 {
		raw, err := storeQueueReadFileNoSymlink(p)
		if err == nil && json.Unmarshal(raw, &b) == nil && b.Version == historyVersion && b.Rows != nil && len(b.Rows) <= 8 {
			for _, v := range b.Rows {
				if v == nil || len(v.Samples) > 128 {
					return qualityBook{historyVersion, map[string]*qualityRow{}}
				}
			}
			return b
		}
	}
	return qualityBook{historyVersion, map[string]*qualityRow{}}
}
func qualityScope(j Job, model string) string {
	if j.Evidence == nil || j.Request.Demo || j.Request.Continue != "" || j.NextTurn || model == "" {
		return ""
	}
	f := j.Evidence.Features
	if f.VerificationMode != "isolated" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q", []string{projectOf(j.Request), model, f.Kind, f.Tool, f.VerificationMode, f.TemplateVersion, f.VerificationVersion, string(f.InputSizeBucket), string(f.FileCountBucket)}))))
}
func recordQuality(home string, sums []storeQueueSummary) {
	for _, s := range sums {
		k := qualityScope(s.Job, s.Model)
		if k == "" || s.Cancel {
			continue
		}
		if s.Evidence.Decision == "quality_probe" && (s.Verification == "superseded" || s.Evidence.Verdict != "pass" && s.Evidence.Verdict != "fail") {
			releaseQuality(home, s.Job)
		}
		if s.Verification == "superseded" {
			continue
		}
		r := s.Evidence
		if !(r.Verdict == "pass" && s.Verification == "passed" || r.Verdict == "fail" && s.Verification == "rejected") {
			continue
		}
		b := readBook(home, k)
		row := b.Rows[k]
		if row == nil {
			if len(b.Rows) >= 8 {
				oldest := ""
				for key, v := range b.Rows {
					if v.Gate.Open || v.Probe != "" {
						continue
					}
					if oldest == "" || v.At.Before(b.Rows[oldest].At) {
						oldest = key
					}
				}
				if oldest == "" {
					continue
				}
				delete(b.Rows, oldest)
			}
			row = &qualityRow{}
			b.Rows[k] = row
		}
		row.observe(k, r)
		_ = storeAtomic(qualityPath(home, k), b)
	}
}
func (row *qualityRow) observe(k string, r *Receipt) {
	for _, v := range row.Samples {
		if v.TaskID == r.Task && v.Attempt >= r.Attempt {
			return
		}
	}
	row.At = r.CheckedAt
	sample := a.Sample{Group: a.QualityKey{Condition: k}, ProjectID: k, TaskID: r.Task, At: r.CheckedAt, Attempt: r.Attempt, VerifyVersion: 1, Eligible: true, Passed: r.Verdict == "pass"}
	row.Samples = append(row.Samples, sample)
	if len(row.Samples) > 128 {
		row.Samples = row.Samples[len(row.Samples)-128:]
	}
	d, _ := a.Evaluate(row.Samples, r.CheckedAt).Decision(k, sample.Group)
	row.updateGate(r, d.Triggered)
}

// New workers enforce by default. Explicit unknown settings fail back to observation.
func qualityMode() string {
	if mode, set := os.LookupEnv("RELAY_QUALITY_MODE"); set && mode != "enforce" {
		return "shadow"
	}
	return "enforce"
}

// Called after quota and cancellation checks, before consuming a follow-up.
// Only an explicit candidate experiment may steer automatic selection.
func applyQuality(home string, j *Job, info selection, c *Choice, now time.Time) error {
	k := qualityScope(*j, c.Model)
	if k == "" {
		return nil
	}
	b := readBook(home, k)
	row := b.Rows[k]
	if row == nil {
		return nil
	}
	j.Evidence.Decision = "default"
	if !row.blocked(now) {
		return nil
	}
	if j.Request.Model != "" {
		j.Evidence.Decision = "explicit_quality_warning"
		return nil
	}
	if qualityMode() != "enforce" {
		j.Evidence.Decision = "shadow_only"
		return nil
	}
	if row.acquire(j.ID, now) {
		j.Evidence.Decision = "quality_probe"
		return storeAtomic(qualityPath(home, k), b)
	}
	alt := info.alternate(j.Request, *c, func(id string) bool {
		key := qualityScope(*j, id)
		v := readBook(home, key).Rows[key]
		return v != nil && v.blocked(now)
	})
	if alt == "" {
		j.Evidence.Decision = "quality_wait"
		return errQualityWait
	}
	j.Evidence.Decision = "quality_fallback"
	c.Model = alt
	return nil
}

var errQualityWait = fmt.Errorf("quality cooldown: no eligible alternative")

func qualityWaiting(jobs []Job, n time.Time) bool {
	for _, j := range jobs {
		if j.State == queueStateQueued && j.Evidence != nil && j.Evidence.RetryAfter.After(n) {
			return true
		}
	}
	return false
}

// Persist just the gate and the accepted job ID, never a worker slot.
// queue.lock serializes acquire with the verification process.
func (row *qualityRow) core(n time.Time) *b.Gate {
	cfg := b.DefaultQualityConfig()
	cfg.Mode = b.ModeEnforce
	g := b.NewGate(cfg)
	if row.Gate.Open {
		_ = g.RestoreSnapshot(row.Gate, row.Saved, n)
	}
	return g
}
func (row *qualityRow) blocked(n time.Time) bool { return row.core(n).Peek(n).State != b.StateClosed }
func (row *qualityRow) acquire(id string, n time.Time) bool {
	if row.Probe != "" && n.Before(row.LeaseUntil) && row.LeaseUntil.Sub(n) <= 30*time.Minute {
		return false
	}
	g := row.core(n)
	if !g.Start(id, n) {
		return false
	}
	row.Probe = id
	row.LeaseUntil = n.Add(30 * time.Minute)
	return true
}
func (row *qualityRow) updateGate(r *Receipt, trigger bool) {
	n := r.CheckedAt
	g := row.core(n)
	if row.Probe == r.Task && r.Decision == "quality_probe" {
		if n.Before(row.LeaseUntil) && row.LeaseUntil.Sub(n) <= 30*time.Minute && g.Start(r.Task, n) {
			code := ""
			if r.Verdict == "fail" {
				code = "quality"
			}
			g.FinishCode(r.Task, code, n)
		}
		row.Probe = ""
	} else if trigger && !row.LastTrigger && !row.Gate.Open {
		g.Record(r.Task, b.Outcome{Verdict: b.VerdictFail, Cause: "quality", TripImmediate: true}, n)
	}
	row.LastTrigger = trigger
	row.Gate = g.ExportSnapshot(n)
	row.Saved = n
}
func releaseQuality(home string, j Job) {
	if j.Evidence == nil || j.Evidence.Decision != "quality_probe" {
		return
	}
	k := qualityScope(j, j.Model)
	book := readBook(home, k)
	row := book.Rows[k]
	if row != nil && row.Probe == j.ID {
		row.Probe = ""
		row.LeaseUntil = time.Time{}
		_ = storeAtomic(qualityPath(home, k), book)
	}
}
