package main

import (
	"testing"
	"time"
)

func TestWaitAdvice(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		job  Job
		age  time.Duration
		want string
	}{
		{name: "queued at threshold", job: Job{State: queueStateQueued, Created: base, Updated: base}, age: 60 * time.Second, want: ""},
		{name: "queued delayed", job: Job{State: queueStateQueued, Created: base, Updated: base}, age: 61 * time.Second, want: "queue_delay"},
		{name: "models at threshold", job: Job{State: queueStateRunning, Phase: "models", PhaseAt: base}, age: 30 * time.Second, want: ""},
		{name: "models delayed", job: Job{State: queueStateRunning, Phase: "models", PhaseAt: base}, age: 31 * time.Second, want: "preflight_delay"},
		{name: "quota at threshold", job: Job{State: queueStateRunning, Phase: "quota", PhaseAt: base}, age: 30 * time.Second, want: ""},
		{name: "quota delayed", job: Job{State: queueStateRunning, Phase: "quota", PhaseAt: base}, age: 31 * time.Second, want: "preflight_delay"},
		{name: "acp_setup at threshold", job: Job{State: queueStateRunning, Phase: "acp_setup", PhaseAt: base}, age: 30 * time.Second, want: ""},
		{name: "acp_setup delayed", job: Job{State: queueStateRunning, Phase: "acp_setup", PhaseAt: base}, age: 31 * time.Second, want: "setup_delay"},
		{name: "acp_prompt at threshold", job: Job{State: queueStateRunning, Phase: "acp_prompt", PhaseAt: base}, age: 120 * time.Second, want: ""},
		{name: "acp_prompt delayed", job: Job{State: queueStateRunning, Phase: "acp_prompt", PhaseAt: base}, age: 121 * time.Second, want: "first_output_delay"},
		{name: "acp_quiet immediate", job: Job{State: queueStateRunning, Phase: "acp_quiet", PhaseAt: base}, age: 0, want: "quiet"},
		{name: "other phase empty", job: Job{State: queueStateRunning, Phase: "executing", PhaseAt: base}, age: 300 * time.Second, want: ""},
		{name: "blank phase empty", job: Job{State: queueStateRunning, PhaseAt: base}, age: 300 * time.Second, want: ""},
		{name: "queued cancel flag", job: Job{State: queueStateQueued, Created: base, Updated: base, Cancel: true}, age: 120 * time.Second, want: ""},
		{name: "running cancel flag", job: Job{State: queueStateRunning, Phase: "acp_quiet", PhaseAt: base, Cancel: true}, age: 10 * time.Second, want: ""},
		{name: "paused no advice", job: Job{State: "paused", Phase: "acp_quiet", PhaseAt: base}, age: 60 * time.Second, want: ""},
		{name: "canceled no advice", job: Job{State: "canceled", Phase: "acp_quiet", PhaseAt: base}, age: 60 * time.Second, want: ""},
		{name: "done no advice", job: Job{State: "done", Phase: "acp_quiet", PhaseAt: base}, age: 60 * time.Second, want: ""},
		{name: "failed no advice", job: Job{State: "failed", Phase: "acp_prompt", PhaseAt: base}, age: 180 * time.Second, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			j := tc.job
			if j.Created.IsZero() {
				j.Created = base
			}
			if j.Updated.IsZero() {
				j.Updated = base.Add(tc.age)
			}
			if got := waitAdvice(j, base.Add(tc.age)); got != tc.want {
				t.Fatalf("waitAdvice(%q, %q, %v) = %q, want %q", j.State, j.Phase, tc.age, got, tc.want)
			}
		})
	}
}
