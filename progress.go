package main

import (
	"strings"
	"time"
)

type Progress struct {
	Phase     string `json:"phase"`
	ElapsedMS int64  `json:"elapsed_ms"`
	PhaseMS   int64  `json:"phase_ms"`
}

func jobProgress(j Job, now time.Time) Progress {
	state := strings.TrimSpace(j.State)
	phase := strings.TrimSpace(j.Phase)

	start := j.PhaseAt
	if start.IsZero() {
		start = j.Updated
		if state == queueStateQueued || start.IsZero() {
			start = j.Created
		}
	}
	switch state {
	case queueStateQueued:
		if phase == "" {
			phase = state
		}
	case queueStateRunning:
		if phase == "" {
			phase = "selecting"
			if j.Model != "" {
				phase = "executing"
			}
		}
	default:
		// Freeze elapsed time and duration of the final active phase.
		now = j.Updated
		phase = state
	}
	if state == queueStateSucceeded && !releaseOK(j) {
		phase = displayState(j)
	}
	return Progress{Phase: phase, ElapsedMS: progressClampMS(j.Created, now), PhaseMS: progressClampMS(start, now)}
}

func progressClampMS(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0
	}
	ms := end.Sub(start).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}
