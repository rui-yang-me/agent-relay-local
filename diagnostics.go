package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type JobDiagnostics struct {
	Progress Progress `json:"progress"`
	Failure  string   `json:"failure,omitempty"`
	FailedAt string   `json:"failed_at,omitempty"`
	Format   string   `json:"format,omitempty"`
}

func diagnostics(j Job) JobDiagnostics {
	return JobDiagnostics{Progress: jobProgress(j, time.Now()), Failure: j.Failure, FailedAt: j.FailedAt, Format: j.Request.Format}
}

func validFormat(s string) bool { return s == "" || s == "text" || s == "json" || s == "go" }

// Only persist phase transitions. Reading progress never needs a heartbeat writer.
func markPhase(home, id, phase string) error {
	return queueWithFileLock(home, func() error {
		jobs, err := queueReadHot(home)
		if err != nil {
			return err
		}
		for i := range jobs {
			j := &jobs[i]
			if j.ID != id {
				continue
			}
			if j.Cancel || j.State != queueStateRunning {
				return context.Canceled
			}
			if j.Phase == phase {
				return nil
			}
			j.Phase, j.PhaseAt = phase, time.Now().UTC()
			j.Updated = j.PhaseAt
			return queueWriteJobs(home, jobs)
		}
		return context.Canceled
	})
}

// An exit code alone cannot distinguish quota, login, or transport errors.
type providerExit struct {
	code int
	hint string
}

func (e *providerExit) Error() string   { return fmt.Sprintf("agy exited with code %d", e.code) }
func (e *providerExit) Timeout() bool   { return e.hint == "network_timeout" }
func (e *providerExit) Temporary() bool { return e.Timeout() || e.hint == "network_unavailable" }

func exitHint(stderr string) string {
	s := strings.ToLower(stderr)
	switch {
	case strings.Contains(s, "unauthenticated"), strings.Contains(s, "not logged in"), strings.Contains(s, "authentication failed"):
		return "auth"
	case strings.Contains(s, "permission denied"):
		return "permission_denied"
	case strings.Contains(s, "quota exceeded"), strings.Contains(s, "resource_exhausted"), strings.Contains(s, "rate limit exceeded"):
		return "rate_limited"
	case strings.Contains(s, "connection timed out"), strings.Contains(s, "i/o timeout"):
		return "network_timeout"
	case strings.Contains(s, "connection reset by peer"), strings.Contains(s, "network is unreachable"), strings.Contains(s, "temporary failure in name resolution"):
		return "network_unavailable"
	}
	return ""
}
func diagnoseError(err error) string {
	var exit *providerExit
	if errors.As(err, &exit) && exit.hint != "" {
		return exit.hint
	}
	return failureCode(err)
}
