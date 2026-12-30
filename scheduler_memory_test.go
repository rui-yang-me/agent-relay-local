package main

import (
	"testing"
	"time"
)

func TestPressurePerformanceCap(t *testing.T) {
	now := time.Now()
	policy := policyBook{"a": {Base: limits{Mode: "performance"}}}
	for _, tc := range []struct {
		cap       int
		remaining float64
		want      int
	}{
		{1, .82, 1}, {2, .82, 2}, {4, .82, 4}, {6, .82, 6}, {8, .82, 6}, {6, .2, 3}, {6, .10, 0},
	} {
		s := scheduler{remaining: tc.remaining, sampled: now, memoryCap: tc.cap}
		if got := startSet(t, &s, policy, scheduleJobs(10, "a"), now)["a"]; got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
	s := scheduler{remaining: .9, sampled: now, memoryCap: 1}
	j := scheduleJobs(9, "a")
	for i := range 6 {
		j[i].State = queueStateRunning
	}
	if s.next(j, nil, policy, now) != -1 {
		t.Fatal("started while over budget")
	}
	for i := range 6 {
		if j[i].State != queueStateRunning {
			t.Fatal("interrupted")
		}
	}
}
