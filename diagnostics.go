package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type JobDiagnostics struct {
	WaitMS     map[string]int64 `json:"wait_ms,omitempty"`
	Capacity   []capacityChange `json:"capacity_changes,omitempty"`
	Delivery   string           `json:"delivery"`
	Wait       string           `json:"wait_advice,omitempty"`
	Stages     map[string]int64 `json:"stages_ms,omitempty"`
	AcceptedAt time.Time        `json:"accepted_at,omitzero"`

	Paused   bool `json:"paused,omitempty"`
	Pending  int  `json:"pending,omitempty"`
	Steering bool `json:"stopping_for_correction,omitempty"`

	Project string `json:"project,omitempty"`
	Batch   string `json:"batch,omitempty"`
	Mode    string `json:"mode,omitempty"`

	Continue      string      `json:"continue,omitempty"`
	Recovered     bool        `json:"session_reloaded,omitempty"`
	Usage         *RelayUsage `json:"usage,omitempty"`
	Transport     string      `json:"transport,omitempty"`
	UsedTransport string      `json:"used_transport,omitempty"`
	Fallback      bool        `json:"fallback,omitempty"`
	Progress      Progress    `json:"progress"`
	Failure       string      `json:"failure,omitempty"`
	FailedAt      string      `json:"failed_at,omitempty"`
	Format        string      `json:"format,omitempty"`
}

func diagnostics(j Job) JobDiagnostics {
	return JobDiagnostics{WaitMS: j.WaitMS, Capacity: j.Capacity, Delivery: delivery(j), Wait: waitAdvice(j, time.Now()), Stages: j.Stages, AcceptedAt: j.AcceptedAt, Pending: pending(j), Paused: j.Mail.Paused, Steering: j.Mail.Steering, Project: j.Request.Project, Batch: j.Request.Batch, Mode: j.Request.Mode, Continue: j.Request.Continue, Recovered: j.Recovered, Usage: j.Usage, Transport: j.Request.Transport, UsedTransport: j.UsedTransport, Fallback: j.Fallback, Progress: jobProgress(j, time.Now()), Failure: j.Failure, FailedAt: j.FailedAt, Format: j.Request.Format}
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
	case strings.Contains(s, "http 429"), strings.Contains(s, "too many requests"), strings.Contains(s, "quota exceeded"), strings.Contains(s, "resource_exhausted"), strings.Contains(s, "rate limit exceeded"):
		return "rate_limited"
	case strings.Contains(s, "connection timed out"), strings.Contains(s, "i/o timeout"):
		return "network_timeout"
	case strings.Contains(s, "connection reset by peer"), strings.Contains(s, "network is unreachable"), strings.Contains(s, "temporary failure in name resolution"):
		return "network_unavailable"
	}
	return ""
}
func diagnoseError(err error) string {
	switch {
	case errors.Is(err, errRateLimited):
		return "rate_limited"
	case errors.Is(err, errACPUnavailable):
		return "acp_unavailable"
	case errors.Is(err, errACPSetup):
		return "acp_setup"
	case errors.Is(err, errACPDenied):
		return "permission_denied"
	case errors.Is(err, errACPResult):
		return "invalid_response"
	case errors.Is(err, errACPInterrupted):
		return "acp_interrupted"
	}
	var exit *providerExit
	if errors.As(err, &exit) && exit.hint != "" {
		return exit.hint
	}
	return failureCode(err)
}
