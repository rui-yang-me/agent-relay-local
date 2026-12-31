package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTraceNoDoubleCount(t *testing.T) {
	var s scheduleTrace
	n := time.Now()
	j := Job{ID: "a"}
	s.mark("a", "memory", n)
	for i := range 20 {
		s.mark("a", "memory", n.Add(time.Duration(i)*time.Millisecond))
		s.capacity("a", i%8, "memory", n)
	}
	s.mark("a", "batch", n.Add(time.Second))
	s.finish(&j, n.Add(1500*time.Millisecond))
	if len(s) != 0 || len(j.Capacity) != 8 || j.WaitMS["batch"] != 500 || j.WaitMS["memory"] != 1000 {
		t.Fatal(j)
	}
}
func TestTraceSchedulerConflict(t *testing.T) {
	n := time.Now()
	jobs := scheduleJobs(1, "a", "b")
	jobs[0].State = queueStateRunning
	jobs[1].Request.Claims = []string{"same"}
	jobs[0].Request.Claims = []string{"same"}
	s := scheduler{remaining: 1, sampled: n}
	if s.next(jobs, nil, policyBook{}, n) != -1 || s.telemetry[jobs[1].ID].reason != "write_conflict" {
		t.Fatal(s.telemetry)
	}
}
func TestCacheIsolationAndLimit(t *testing.T) {
	invalidatePreflight()
	defer invalidatePreflight()
	var hits atomic.Int32
	run := func(ctx context.Context) ([]byte, error) {
		hits.Add(1)
		time.Sleep(10 * time.Millisecond)
		return []byte(providerTestModels), nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			b, err := cachedQuery(context.Background(), "models", run)
			if err != nil || string(b) != providerTestModels {
				t.Error(err)
				return
			}
			b[0] = 'x'
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
	t.Setenv("AGY_HOME", t.TempDir())
	_, _ = cachedQuery(context.Background(), "models", run)
	invalidatePreflight()
	_, _ = cachedQuery(context.Background(), "models", run)
	if hits.Load() != 3 {
		t.Fatal(hits.Load())
	}
	for range 2 {
		_, _ = cachedQuery(context.Background(), "usage\x00--json", func(context.Context) ([]byte, error) { hits.Add(1); return []byte(providerTestUsageJSON(.08, .8)), nil })
	}
	if hits.Load() != 5 {
		t.Fatal("cached low quota")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := cachedQuery(ctx, "models", run); e == nil {
		t.Fatal("cancel ignored")
	}
}

func TestTraceMeasuredLimits(t *testing.T) {
	for _, kind := range []string{"model", "batch", "memory", "quota_probe", "dependency", "paused"} {
		t.Run(kind, func(t *testing.T) {
			n := time.Now()
			s := scheduler{remaining: 1, sampled: n}
			jobs := scheduleJobs(3, "a")
			for i := range 2 {
				jobs[i].State = queueStateRunning
			}
			switch kind {
			case "model":
				for i := range jobs {
					jobs[i].Request.Kind = "complex"
				}
			case "batch":
				jobs[2].Request.BatchMax = 2
			case "memory":
				s.memoryCap = 2
			case "dependency":
				jobs[2].Request.Depends = []string{jobs[0].ID}
			case "quota_probe":
				s.remaining = 0
				jobs[0].Phase = "models"
			case "paused":
				jobs[2].Mail.Paused = true
			}
			if s.next(jobs, map[string]int{jobs[0].ID: 0}, policyBook{}, n) != -1 || s.telemetry[jobs[2].ID].reason != kind {
				t.Fatal(s.telemetry[jobs[2].ID])
			}
		})
	}
}
