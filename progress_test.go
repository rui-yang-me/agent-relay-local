package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestJobProgressSnapshot(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name string
		job  Job
		now  time.Time
		want Progress
	}{
		{
			name: "queued_with_phase",
			job: Job{
				State:   "queued",
				Phase:   "queued",
				Created: base,
				PhaseAt: base,
				Updated: base,
			},
			now:  base.Add(1500 * time.Millisecond),
			want: Progress{Phase: "queued", ElapsedMS: 1500, PhaseMS: 1500},
		},
		{
			name: "running_explicit_phase",
			job: Job{
				State:   "running",
				Phase:   "executing",
				Model:   "m1",
				Created: base,
				PhaseAt: base.Add(2 * time.Second),
				Updated: base.Add(2 * time.Second),
			},
			now:  base.Add(5500 * time.Millisecond),
			want: Progress{Phase: "executing", ElapsedMS: 5500, PhaseMS: 3500},
		},
		{
			name: "legacy_queued_no_phase",
			job: Job{
				State:   "queued",
				Created: base,
				Updated: base.Add(time.Second),
			},
			now:  base.Add(3 * time.Second),
			want: Progress{Phase: "queued", ElapsedMS: 3000, PhaseMS: 3000},
		},
		{
			name: "legacy_running_selecting",
			job: Job{
				State:   "running",
				Created: base,
				Updated: base.Add(time.Second),
			},
			now:  base.Add(2600 * time.Millisecond),
			want: Progress{Phase: "selecting", ElapsedMS: 2600, PhaseMS: 1600},
		},
		{
			name: "legacy_running_executing",
			job: Job{
				State:   "running",
				Model:   "pro",
				Created: base,
				Updated: base.Add(2 * time.Second),
			},
			now:  base.Add(6 * time.Second),
			want: Progress{Phase: "executing", ElapsedMS: 6000, PhaseMS: 4000},
		},
		{
			name: "terminal_freezes_updated_and_uses_state",
			job: Job{
				State:   "failed",
				Phase:   "executing",
				Model:   "pro",
				Created: base,
				PhaseAt: base.Add(2 * time.Second),
				Updated: base.Add(7 * time.Second),
			},
			now:  base.Add(30 * time.Second),
			want: Progress{Phase: "failed", ElapsedMS: 7000, PhaseMS: 5000},
		},
		{
			name: "terminal_legacy_no_phase",
			job: Job{
				State:   "done",
				Created: base,
				Updated: base.Add(4 * time.Second),
			},
			now:  base.Add(20 * time.Second),
			want: Progress{Phase: "done", ElapsedMS: 4000, PhaseMS: 0},
		},
		{
			name: "clock_rollback_non_negative",
			job: Job{
				State:   "running",
				Phase:   "selecting",
				Created: base.Add(5 * time.Second),
				PhaseAt: base.Add(6 * time.Second),
			},
			now:  base.Add(4 * time.Second),
			want: Progress{Phase: "selecting", ElapsedMS: 0, PhaseMS: 0},
		},
		{
			name: "zero_timestamps_non_negative",
			job:  Job{State: "queued"},
			now:  time.Time{},
			want: Progress{Phase: "queued", ElapsedMS: 0, PhaseMS: 0},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := jobProgress(tc.job, tc.now); got != tc.want {
				t.Fatalf("jobProgress() = %+v, want %+v", got, tc.want)
			}
		})
	}

	raw, err := json.Marshal(Progress{Phase: "executing", ElapsedMS: 120, PhaseMS: 45})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	const wantJSON = `{"phase":"executing","elapsed_ms":120,"phase_ms":45}`
	if string(raw) != wantJSON {
		t.Fatalf("json = %s, want %s", raw, wantJSON)
	}
}
