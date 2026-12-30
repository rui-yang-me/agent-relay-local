package main

import (
	"testing"
	"time"
)

func TestCandidateGrid(t *testing.T) {
	const totalTasks = 24
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	durations := make([]time.Duration, totalTasks)
	var totalWork, maxTaskDur time.Duration
	for i := range totalTasks {
		d := time.Duration(10+(i%4)*5) * time.Millisecond
		durations[i] = d
		totalWork += d
		if d > maxTaskDur {
			maxTaskDur = d
		}
	}

	type runningTask struct {
		idx      int
		startAt  time.Time
		finishAt time.Time
	}

	warmHistory := func(w *memoryWindow) {
		for _, off := range []time.Duration{-65 * time.Second, -40 * time.Second, -15 * time.Second} {
			if got := w.sample(base.Add(off), 1, 0, true); got != 8 {
				t.Fatalf("warmup sample at %v got %d, want 8", off, got)
			}
		}
	}

	runSim := func(cand int, quota float64, pressure func(*memoryWindow) int) (done, peak, memCap int, maxRound, elapsed time.Duration) {
		s := scheduler{
			window:    adaptiveWindow{Limit: cand, mode: "auto"},
			remaining: quota,
			sampled:   base,
		}
		memCap = pressure(&s.memory)
		s.memoryCap = memCap
		allowed := min(cand, memCap, quotaCap(quota))

		jobs := scheduleJobs(totalTasks, "a")
		policy := policyBook{globalScope: {Base: limits{Max: cand}}}
		dispatched := make([]bool, totalTasks)
		var inflight []runningTask
		started := 0
		now := base

		for {
			for {
				idx := s.next(jobs, nil, policy, now)
				if idx == -1 {
					break
				}
				if idx < 0 || idx >= totalTasks || dispatched[idx] || jobs[idx].State != queueStateQueued {
					t.Fatalf("invalid scheduler selection %d", idx)
				}
				dispatched[idx] = true
				started++
				jobs[idx].State = queueStateRunning
				inflight = append(inflight, runningTask{
					idx:      idx,
					startAt:  now,
					finishAt: now.Add(durations[idx]),
				})
				if len(inflight) > allowed {
					t.Fatalf("concurrency %d exceeded cap %d (cand=%d memCap=%d quota=%.2f)", len(inflight), allowed, cand, memCap, quota)
				}
				if len(inflight) > peak {
					peak = len(inflight)
				}
			}
			if len(inflight) == 0 {
				break
			}
			nextAt := inflight[0].finishAt
			for _, rt := range inflight[1:] {
				if rt.finishAt.Before(nextAt) {
					nextAt = rt.finishAt
				}
			}
			step := nextAt.Sub(now)
			if step <= 0 || step > maxTaskDur {
				t.Fatalf("invalid round duration %v (max %v)", step, maxTaskDur)
			}
			if step > maxRound {
				maxRound = step
			}
			now = nextAt

			kept := inflight[:0]
			for _, rt := range inflight {
				if rt.finishAt.Equal(now) {
					jobs[rt.idx].State = queueStateQueued
					jobs[rt.idx].Cancel = true
					r := dispatchRequest(jobs[rt.idx])
					s.observe(now, observation{
						success: true,
						latency: now.Sub(rt.startAt),
						group:   groupFor(r),
					}, started < totalTasks)
					done++
				} else {
					kept = append(kept, rt)
				}
			}
			inflight = kept
		}
		return done, peak, memCap, maxRound, now.Sub(base)
	}

	candidates := []int{4, 6, 8}
	maxTotalByCand := map[int]time.Duration{
		4: 120 * time.Millisecond,
		6: 90 * time.Millisecond,
		8: 70 * time.Millisecond,
	}
	var prevElapsed time.Duration
	for _, cand := range candidates {
		done, peak, memCap, maxRound, elapsed := runSim(cand, 0.90, func(w *memoryWindow) int {
			return w.sample(base, 1, 0, true)
		})
		waveCeiling := time.Duration(totalTasks/cand) * maxTaskDur
		if memCap != 8 || done != totalTasks || peak != cand {
			t.Fatalf("baseline cand=%d: done=%d peak=%d memCap=%d", cand, done, peak, memCap)
		}
		if maxRound > maxTaskDur || elapsed > maxTotalByCand[cand] || elapsed > waveCeiling {
			t.Fatalf("baseline cand=%d: maxRound=%v elapsed=%v (ceil=%v)", cand, maxRound, elapsed, maxTotalByCand[cand])
		}
		if prevElapsed > 0 && elapsed >= prevElapsed {
			t.Fatalf("expected faster completion at cand=%d: got %v >= %v", cand, elapsed, prevElapsed)
		}
		prevElapsed = elapsed
	}

	cases := []struct {
		name     string
		quota    float64
		wantMem  int
		wantQCap int
		pressure func(*memoryWindow) int
	}{
		{
			name: "pressure1_normal", quota: 0.90, wantMem: 8, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
		{
			name: "pressure1_swap_spike", quota: 0.90, wantMem: 2, wantQCap: 8,
			pressure: func(w *memoryWindow) int {
				w.sample(base.Add(-10*time.Second), 1, 0, true)
				return w.sample(base, 1, 256<<20, true)
			},
		},
		{
			name: "pressure2_short_window", quota: 0.90, wantMem: 2, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 2, 0, true) },
		},
		{
			name: "pressure2_sustained_64m", quota: 0.90, wantMem: 4, wantQCap: 8,
			pressure: func(w *memoryWindow) int {
				warmHistory(w)
				return w.sample(base, 2, 64<<20, true)
			},
		},
		{
			name: "pressure2_sustained_clean", quota: 0.90, wantMem: 6, wantQCap: 8,
			pressure: func(w *memoryWindow) int {
				warmHistory(w)
				return w.sample(base, 2, 0, true)
			},
		},
		{
			name: "pressure4_critical", quota: 0.90, wantMem: 1, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 4, 0, true) },
		},
		{
			name: "pressure_invalid_read", quota: 0.90, wantMem: 1, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, false) },
		},
		{
			name: "pressure_invalid_level", quota: 0.90, wantMem: 1, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 3, 0, true) },
		},
		{
			name: "pressure_zero_level", quota: 0.90, wantMem: 1, wantQCap: 8,
			pressure: func(w *memoryWindow) int { return w.sample(base, 0, 0, true) },
		},
		{
			name: "low_quota_040", quota: 0.40, wantMem: 8, wantQCap: 6,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
		{
			name: "low_quota_020", quota: 0.20, wantMem: 8, wantQCap: 3,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
		{
			name: "low_quota_012", quota: 0.12, wantMem: 8, wantQCap: 1,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
		{
			name: "combined_pressure2_low_quota", quota: 0.20, wantMem: 2, wantQCap: 3,
			pressure: func(w *memoryWindow) int { return w.sample(base, 2, 0, true) },
		},
		{
			name: "exhausted_quota_010", quota: 0.10, wantMem: 8, wantQCap: 0,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
		{
			name: "exhausted_quota_005", quota: 0.05, wantMem: 8, wantQCap: 0,
			pressure: func(w *memoryWindow) int { return w.sample(base, 1, 0, true) },
		},
	}

	for _, tc := range cases {
		if gotQ := quotaCap(tc.quota); gotQ != tc.wantQCap {
			t.Fatalf("%s: quotaCap(%.2f)=%d, want %d", tc.name, tc.quota, gotQ, tc.wantQCap)
		}
		for _, cand := range candidates {
			done, peak, memCap, maxRound, elapsed := runSim(cand, tc.quota, tc.pressure)
			t.Logf("%s cap=%d done=%d peak=%d simulated=%v", tc.name, cand, done, peak, elapsed)
			if memCap != tc.wantMem {
				t.Fatalf("%s cand=%d: memCap=%d, want %d", tc.name, cand, memCap, tc.wantMem)
			}
			wantCap := min(cand, tc.wantMem, tc.wantQCap)
			if wantCap == 0 {
				if done != 0 || peak != 0 {
					t.Fatalf("%s cand=%d: expected blocked queue, got done=%d peak=%d", tc.name, cand, done, peak)
				}
				continue
			}
			bound := (totalWork-maxTaskDur)/time.Duration(wantCap) + maxTaskDur
			waves := time.Duration((totalTasks+wantCap-1)/wantCap) * maxTaskDur
			if done != totalTasks || peak != wantCap {
				t.Fatalf("%s cand=%d: done=%d peak=%d, want done=%d peak=%d", tc.name, cand, done, peak, totalTasks, wantCap)
			}
			if maxRound > maxTaskDur || elapsed > bound || elapsed > waves {
				t.Fatalf("%s cand=%d: maxRound=%v elapsed=%v bound=%v waves=%v", tc.name, cand, maxRound, elapsed, bound, waves)
			}
		}
	}

	s := scheduler{
		window:    adaptiveWindow{Limit: 8, mode: "auto"},
		remaining: 0.90,
		sampled:   base,
	}
	s.memoryCap = s.memory.sample(base, 1, 0, true)
	jobs := scheduleJobs(totalTasks, "a")
	policy := policyBook{globalScope: {Base: limits{Max: 8}}}
	for range 8 {
		idx := s.next(jobs, nil, policy, base)
		if idx == -1 {
			t.Fatal("expected initial wave of 8")
		}
		jobs[idx].State = queueStateRunning
	}
	tightAt := base.Add(10 * time.Millisecond)
	s.memoryCap = s.memory.sample(tightAt, 4, 0, true)
	s.remaining = 0.20
	s.sampled = tightAt
	if s.memoryCap != 1 || s.next(jobs, nil, policy, tightAt) != -1 {
		t.Fatal("dispatched while over tightened pressure cap")
	}
}
