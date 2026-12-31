package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Generation is a transport result. Only the supervising offline runner can
// attest to the combined candidate. A crashed runner leaves it unverified.
type validationKey struct{}
type validationRun struct {
	mu       sync.Mutex
	attempts map[string][]string
	results  map[string]string
}

func withValidation(ctx context.Context) (context.Context, *validationRun) {
	v := &validationRun{attempts: map[string][]string{}}
	return context.WithValue(ctx, validationKey{}, v), v
}
func (v *validationRun) track(targets []string, id string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := strings.Join(targets, "\x00")
	v.attempts[k] = append(v.attempts[k], id)
}
func (v *validationRun) finish(cause error) error {
	if len(v.attempts) == 0 {
		return cause
	}
	h, e := queueHomeDir()
	if e != nil {
		return errors.Join(cause, e)
	}
	e = queueWithFileLock(h, func() error {
		var sums []storeQueueSummary
		for _, ids := range v.attempts {
			for i, id := range ids {
				s, ok, err := storeQueueReadSummaryIfExists(h, id)
				if err != nil {
					return err
				}
				if !ok || s.State != queueStateSucceeded || s.Verification != "pending" {
					return errors.New("validation receipt unavailable")
				}
				s.Verification = "passed"
				if cause != nil {
					s.Verification = "rejected"
				}
				if i < len(ids)-1 {
					s.Verification = "superseded"
				}
				if r := s.Evidence; r != nil {
					r.Task = ids[0]
					r.Attempt = i + 1
					r.CheckedAt = time.Now().UTC()
					r.Verdict = v.results[id]
					if cause == nil && i == len(ids)-1 && r.Verdict == "" {
						r.Verdict = "combined_pass"
					}
				}
				sums = append(sums, s)
			}
		}
		for _, s := range sums {
			if err := storeAtomic(filepath.Join(h, storeQueueHistoryDir, s.ID+".json"), s); err != nil {
				return err
			}
		}
		recordQuality(h, sums)
		return nil
	})
	return errors.Join(cause, e)
}
func releaseOK(j Job) bool { return j.Verification == "" || j.Verification == "passed" }
func displayState(j Job) string {
	if j.State == queueStateSucceeded && !releaseOK(j) {
		return j.Verification
	}
	return j.State
}
func delivery(j Job) string {
	if j.State != queueStateSucceeded {
		return j.State
	}
	if !releaseOK(j) {
		return j.Verification
	}
	if !j.AcceptedAt.IsZero() {
		return "accepted"
	}
	if j.Verification == "passed" {
		return "verified"
	}
	if j.Request.Format == "edits" || j.Request.Format == "go" || len(j.Request.Claims) > 0 {
		return "candidate"
	}
	return "generated"
}
