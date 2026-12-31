package assessment

import (
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"
)

var (
	testNow   = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	testGroup = QualityKey{
		Tool:      "acp",
		ModelTier: "helium-high",
		TaskKind:  "code",
		Condition: "standard-go-test",
	}
)

func makeTasks(prefix, project string, group QualityKey, start time.Time, step time.Duration, total, failed int) []Sample {
	out := make([]Sample, 0, total)
	for i := 0; i < total; i++ {
		out = append(out, Sample{
			Group:     group,
			ProjectID: project,
			TaskID:    fmt.Sprintf("%s-%d", prefix, i),
			Attempt:   1,
			At:        start.Add(time.Duration(i) * step),
			Eligible:  true,
			Passed:    i >= failed,
		})
	}
	return out
}

func TestEvaluateDetectsDegradationAndSeparatesBaselineFromShortWindow(t *testing.T) {
	var samples []Sample
	// 20 clean baseline tasks 5..15 days ago.
	samples = append(samples, makeTasks("base", "", testGroup, testNow.Add(-15*24*time.Hour), 12*time.Hour, 20, 0)...)
	// 5 earlier failures inside the 24h window (must NOT leak into baseline).
	samples = append(samples, makeTasks("early24h", "", testGroup, testNow.Add(-12*time.Hour), 30*time.Minute, 5, 5)...)
	// Most recent 10 tasks: 6 failed, 4 passed (60% failure rate).
	samples = append(samples, makeTasks("recent", "", testGroup, testNow.Add(-2*time.Hour), 10*time.Minute, 10, 6)...)

	rep := Evaluate(samples, testNow)
	got, ok := rep.Decision("", testGroup)
	if !ok {
		t.Fatalf("expected decision for group")
	}
	if got.Baseline.TotalTasks != 20 || got.Baseline.FailedTasks != 0 {
		t.Fatalf("baseline polluted by short window: %+v", got.Baseline)
	}
	if got.Short24h.TotalTasks != 15 || got.Short24h.FailedTasks != 11 {
		t.Fatalf("unexpected 24h stats: %+v", got.Short24h)
	}
	if got.Recent.TotalTasks != 10 || got.Recent.FailedTasks != 6 {
		t.Fatalf("unexpected recent-10 stats: %+v", got.Recent)
	}
	if !got.Triggered || got.ObserveOnly || got.QualityReason != ReasonDegraded {
		t.Fatalf("expected triggered degradation, got %+v", got)
	}
	if got.PValue > 0.05 {
		t.Fatalf("expected p-value <= 0.05, got %v", got.PValue)
	}
}

func TestEvaluateRecentRecoveryPreventsStale24hTrigger(t *testing.T) {
	var samples []Sample
	samples = append(samples, makeTasks("base", "", testGroup, testNow.Add(-10*24*time.Hour), 6*time.Hour, 20, 0)...)
	// 10 failures 20h ago, followed by 10 consecutive passes 1h ago.
	samples = append(samples, makeTasks("old-burst", "", testGroup, testNow.Add(-20*time.Hour), 5*time.Minute, 10, 10)...)
	samples = append(samples, makeTasks("recovered", "", testGroup, testNow.Add(-2*time.Hour), 5*time.Minute, 10, 0)...)

	rep := Evaluate(samples, testNow)
	got, _ := rep.Decision("", testGroup)
	if got.Triggered || got.QualityReason != ReasonHealthy {
		t.Fatalf("expected healthy after 10 recent passes, got %+v", got)
	}
}

func TestEvaluateShortThresholdsAndFiveTwoObserveOnly(t *testing.T) {
	base := makeTasks("base", "", testGroup, testNow.Add(-10*24*time.Hour), 6*time.Hour, 20, 0)

	// Near 5 tasks with 2 failures (40%): observe only, never trigger.
	s1 := append([]Sample{}, base...)
	s1 = append(s1, makeTasks("five", "", testGroup, testNow.Add(-2*time.Hour), 10*time.Minute, 5, 2)...)
	g1, _ := Evaluate(s1, testNow).Decision("", testGroup)
	if g1.Triggered || !g1.ObserveOnly || g1.QualityReason != ReasonInsufficientShortSamples {
		t.Fatalf("expected observe-only on 2/5 failures, got %+v", g1)
	}

	// 10 tasks with 3 failures (30% < 40%): observe only.
	s2 := append([]Sample{}, base...)
	s2 = append(s2, makeTasks("ten3", "", testGroup, testNow.Add(-2*time.Hour), 10*time.Minute, 10, 3)...)
	g2, _ := Evaluate(s2, testNow).Decision("", testGroup)
	if g2.Triggered || !g2.ObserveOnly || g2.QualityReason != ReasonBelowFailureThreshold {
		t.Fatalf("expected below_failure_threshold on 3/10 failures, got %+v", g2)
	}
}

func TestEvaluateColdStartAndMinimumBaseline(t *testing.T) {
	short := makeTasks("short", "", testGroup, testNow.Add(-2*time.Hour), 5*time.Minute, 10, 4)

	// Cold start: 0 baseline samples.
	g0, _ := Evaluate(short, testNow).Decision("", testGroup)
	if g0.Triggered || !g0.ObserveOnly || g0.QualityReason != ReasonInsufficientBaseline {
		t.Fatalf("expected cold start insufficient_baseline, got %+v", g0)
	}

	// 9 baseline samples (< 10 minimum).
	s9 := append(makeTasks("b9", "", testGroup, testNow.Add(-5*24*time.Hour), time.Hour, 9, 0), short...)
	g9, _ := Evaluate(s9, testNow).Decision("", testGroup)
	if g9.Triggered || !g9.ObserveOnly || g9.QualityReason != ReasonInsufficientBaseline {
		t.Fatalf("expected insufficient_baseline for 9 baseline tasks, got %+v", g9)
	}

	// Exact 10 clean baseline samples vs 4/10 short failures: Fisher exact p = 210/4845 ~= 0.04334 <= 0.05.
	s10 := append(makeTasks("b10", "", testGroup, testNow.Add(-5*24*time.Hour), time.Hour, 10, 0), short...)
	g10, _ := Evaluate(s10, testNow).Decision("", testGroup)
	if !g10.Triggered || g10.QualityReason != ReasonDegraded {
		t.Fatalf("expected trigger at 10 clean baseline vs 4/10 failures, got %+v", g10)
	}
	if math.Abs(g10.PValue-(210.0/4845.0)) > 1e-9 {
		t.Fatalf("unexpected Fisher exact p-value: got %v want %v", g10.PValue, 210.0/4845.0)
	}
}

func TestEvaluateStatisticalSignificanceRules(t *testing.T) {
	// 4/10 (40%) vs noisy 2/10 (20%) baseline: Fisher p ~= 0.314 > 0.05 -> not significant.
	sNoisy := append(
		makeTasks("b-noisy", "", testGroup, testNow.Add(-6*24*time.Hour), time.Hour, 10, 2),
		makeTasks("s-noisy", "", testGroup, testNow.Add(-2*time.Hour), 5*time.Minute, 10, 4)...,
	)
	gNoisy, _ := Evaluate(sNoisy, testNow).Decision("", testGroup)
	if gNoisy.Triggered || !gNoisy.ObserveOnly || gNoisy.QualityReason != ReasonNotStatisticallySignificant {
		t.Fatalf("expected not_statistically_significant for 4/10 vs 2/10, got %+v", gNoisy)
	}
	if gNoisy.PValue <= 0.05 {
		t.Fatalf("expected p-value > 0.05, got %v", gNoisy.PValue)
	}

	// 4/10 (40%) vs already-degraded 18/50 (36%) baseline: delta 0.04 < 0.10 -> not significant.
	sHighBase := append(
		makeTasks("b-high", "", testGroup, testNow.Add(-10*24*time.Hour), time.Hour, 50, 18),
		makeTasks("s-high", "", testGroup, testNow.Add(-2*time.Hour), 5*time.Minute, 10, 4)...,
	)
	gHigh, _ := Evaluate(sHighBase, testNow).Decision("", testGroup)
	if gHigh.Triggered || !gHigh.ObserveOnly || gHigh.QualityReason != ReasonNotStatisticallySignificant {
		t.Fatalf("expected not_statistically_significant for 40%% vs 36%% baseline, got %+v", gHigh)
	}
}

func TestEvaluateExactWindowBoundaries(t *testing.T) {
	var samples []Sample
	// 1ns before 30d horizon -> excluded.
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "expired", Attempt: 1,
		At: testNow.Add(-30*24*time.Hour - time.Nanosecond), Eligible: true, Passed: true,
	})
	// Exact 30d boundary (9 tasks) + 1ns before 24h boundary (1 task) -> 10 baseline tasks.
	for i := 0; i < 9; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("b30-%d", i), Attempt: 1,
			At: testNow.Add(-30 * 24 * time.Hour), Eligible: true, Passed: true,
		})
	}
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "b-edge", Attempt: 1,
		At: testNow.Add(-24*time.Hour - time.Nanosecond), Eligible: true, Passed: true,
	})

	// Exact 24h boundary (failed) + 8 interior (3 failed, 5 passed) + exact now (passed) -> 10 short tasks, 4 failed.
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "s24-edge", Attempt: 1,
		At: testNow.Add(-24 * time.Hour), Eligible: true, Passed: false,
	})
	samples = append(samples, makeTasks("s-mid", "", testGroup, testNow.Add(-12*time.Hour), time.Hour, 8, 3)...)
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "s-now", Attempt: 1,
		At: testNow, Eligible: true, Passed: true,
	})
	// 1ns in future -> excluded.
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "future", Attempt: 1,
		At: testNow.Add(time.Nanosecond), Eligible: true, Passed: false,
	})

	got, _ := Evaluate(samples, testNow).Decision("", testGroup)
	if got.Baseline.TotalTasks != 10 {
		t.Fatalf("expected exactly 10 baseline tasks on boundaries, got %d", got.Baseline.TotalTasks)
	}
	if got.Short24h.TotalTasks != 10 || got.Short24h.FailedTasks != 4 {
		t.Fatalf("expected 10 short tasks with 4 failures on boundaries, got %+v", got.Short24h)
	}
	if !got.Triggered || got.QualityReason != ReasonDegraded {
		t.Fatalf("expected trigger at exact boundary counts, got %+v", got)
	}
}

func TestEvaluateDeduplicationTemplateFaultAndAttribution(t *testing.T) {
	var samples []Sample
	// 15 passing baseline tasks sharing a standard template (passes must NOT collapse).
	for i := 0; i < 15; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("base-%d", i), Attempt: 1,
			TemplateID: "tpl-standard", At: testNow.Add(-5*24*time.Hour + time.Duration(i)*time.Hour),
			Eligible: true, Passed: true,
		})
	}

	t0 := testNow.Add(-3 * time.Hour)
	// 1) Same task reworked 5 times (all failed) -> 1 failed task, 4 deduped attempts.
	for a := 1; a <= 5; a++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: "rework-fail", Attempt: a,
			At: t0.Add(time.Duration(a) * time.Minute), Eligible: true, Passed: false,
		})
	}
	// 2) Rework that failed attempt 1 then passed attempt 2 -> firstPass=false, finalPass=true.
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "rework-pass", Attempt: 1,
		At: t0.Add(10 * time.Minute), Eligible: true, Passed: false,
	}, Sample{
		Group: testGroup, TaskID: "rework-pass", Attempt: 2,
		At: t0.Add(11 * time.Minute), Eligible: true, Passed: true,
	})
	// 3) Verification v2 supersedes v1 on same attempt -> both firstPass and finalPass true.
	samples = append(samples, Sample{
		Group: testGroup, TaskID: "verify-backfill", Attempt: 1, VerifyVersion: 1,
		At: t0.Add(15 * time.Minute), Eligible: true, Passed: false,
	}, Sample{
		Group: testGroup, TaskID: "verify-backfill", Attempt: 1, VerifyVersion: 2,
		At: t0.Add(16 * time.Minute), Eligible: true, Passed: true,
	})
	// 4) 5 distinct tasks failing with the same broken template -> 1 failure, 4 deduped failures.
	for i := 0; i < 5; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("tpl-fail-%d", i), Attempt: 1,
			TemplateID: "tpl-broken", At: t0.Add(time.Duration(20+i) * time.Minute),
			Eligible: true, Passed: false,
		})
	}
	// 5) 4 distinct tasks failing with the same shared fault -> 1 failure, 3 deduped failures.
	for i := 0; i < 4; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("fault-fail-%d", i), Attempt: 1,
			FaultID: "shared-env-fault", At: t0.Add(time.Duration(30+i) * time.Minute),
			Eligible: true, Passed: false,
		})
	}
	// 6) 6 ineligible network/429 failures and 2 unknown outcomes -> never penalize quality.
	for i := 0; i < 6; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("net-429-%d", i), Attempt: 1,
			At: t0.Add(time.Duration(40+i) * time.Minute), Eligible: false, Passed: false,
		})
	}
	for i := 0; i < 2; i++ {
		samples = append(samples, Sample{
			Group: testGroup, TaskID: fmt.Sprintf("unverified-%d", i), Attempt: 1,
			At: t0.Add(time.Duration(50+i) * time.Minute), Eligible: false, Unknown: true,
		})
	}
	// 7) 5 normal passing tasks.
	samples = append(samples, makeTasks("ok", "", testGroup, t0.Add(60*time.Minute), time.Minute, 5, 0)...)

	got, _ := Evaluate(samples, testNow).Decision("", testGroup)
	if got.Baseline.TotalTasks != 15 {
		t.Fatalf("passing tasks sharing template should not collapse: %+v", got.Baseline)
	}
	s := got.Short24h
	if s.TotalTasks != 10 || s.FailedTasks != 3 || s.PassedTasks != 7 || s.FirstPassedTasks != 6 {
		t.Fatalf("unexpected deduplicated counts: %+v", s)
	}
	if s.DedupedAttempts != 6 || s.DedupedFailures != 7 || s.ObservedTasks != 6 || s.UnknownTasks != 2 {
		t.Fatalf("unexpected auxiliary counters: %+v", s)
	}
	if math.Abs(s.UnknownRate-(2.0/12.0)) > 1e-9 {
		t.Fatalf("unexpected unknown rate: %v", s.UnknownRate)
	}
	if got.Triggered || got.QualityReason != ReasonBelowFailureThreshold {
		t.Fatalf("expected no trigger after collapsing correlated failures, got %+v", got)
	}
}

func TestEvaluateProjectAndGroupIsolation(t *testing.T) {
	otherGroup := QualityKey{Tool: "acp", ModelTier: "carbon-high", TaskKind: "design", Condition: "doc"}

	var samples []Sample
	// proj-a has its own 12-pass baseline and degrades today (7/10 failures).
	samples = append(samples, makeTasks("pa-base", "proj-a", testGroup, testNow.Add(-10*24*time.Hour), 6*time.Hour, 12, 0)...)
	samples = append(samples, makeTasks("pa-short", "proj-a", testGroup, testNow.Add(-2*time.Hour), 5*time.Minute, 10, 7)...)
	// proj-b is completely healthy.
	samples = append(samples, makeTasks("pb-base", "proj-b", testGroup, testNow.Add(-10*24*time.Hour), 6*time.Hour, 12, 0)...)
	samples = append(samples, makeTasks("pb-short", "proj-b", testGroup, testNow.Add(-90*time.Minute), 5*time.Minute, 10, 0)...)
	// otherGroup in proj-a is healthy.
	samples = append(samples, makeTasks("og-base", "proj-a", otherGroup, testNow.Add(-8*24*time.Hour), 6*time.Hour, 12, 0)...)
	samples = append(samples, makeTasks("og-short", "proj-a", otherGroup, testNow.Add(-time.Hour), 5*time.Minute, 10, 0)...)

	rep := Evaluate(samples, testNow)
	da, _ := rep.Decision("proj-a", testGroup)
	if !da.Triggered || da.QualityReason != ReasonDegraded {
		t.Fatalf("expected proj-a to detect its own degradation, got %+v", da)
	}
	db, _ := rep.Decision("proj-b", testGroup)
	if db.Triggered {
		t.Fatalf("proj-a fault spread to proj-b: %+v", db)
	}
	dc, _ := rep.Decision("proj-c", testGroup)
	if dc.Triggered || dc.QualityReason != ReasonSingleProjectIsolated || dc.IsolatedProject != "proj-a" {
		t.Fatalf("expected global isolation for single-project fault, got %+v", dc)
	}
	dOther, _ := rep.Decision("proj-a", otherGroup)
	if dOther.Triggered || dOther.QualityReason != ReasonHealthy {
		t.Fatalf("expected otherGroup unaffected, got %+v", dOther)
	}

	// Multi-project degradation: both proj-a (3/5) and proj-b (3/5) degrade -> global triggers.
	var multi []Sample
	multi = append(multi, makeTasks("ma-base", "proj-a", testGroup, testNow.Add(-7*24*time.Hour), 4*time.Hour, 8, 0)...)
	multi = append(multi, makeTasks("mb-base", "proj-b", testGroup, testNow.Add(-6*24*time.Hour), 4*time.Hour, 8, 0)...)
	multi = append(multi, makeTasks("ma-short", "proj-a", testGroup, testNow.Add(-2*time.Hour), 10*time.Minute, 5, 3)...)
	multi = append(multi, makeTasks("mb-short", "proj-b", testGroup, testNow.Add(-time.Hour), 10*time.Minute, 5, 3)...)

	repMulti := Evaluate(multi, testNow)
	dGlobal, _ := repMulti.Decision("proj-c", testGroup)
	if !dGlobal.Triggered || dGlobal.FailingProjects != 2 || dGlobal.QualityReason != ReasonDegraded {
		t.Fatalf("expected multi-project degradation to trigger globally, got %+v", dGlobal)
	}
}

func TestEvaluatePureAndDeterministic(t *testing.T) {
	var input []Sample
	input = append(input, makeTasks("base", "proj-1", testGroup, testNow.Add(-5*24*time.Hour), 0, 12, 0)...)
	input = append(input, makeTasks("short", "proj-1", testGroup, testNow.Add(-time.Hour), 0, 12, 6)...)
	snapshot := append([]Sample(nil), input...)

	r1 := Evaluate(input, testNow)
	r2 := Evaluate(input, testNow)
	if !reflect.DeepEqual(input, snapshot) {
		t.Fatalf("Evaluate mutated input slice")
	}
	if !reflect.DeepEqual(r1, r2) {
		t.Fatalf("Evaluate was non-deterministic across identical runs")
	}
}
