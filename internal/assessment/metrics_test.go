package assessment

import (
	"math"
	"sync"
	"testing"
	"time"
)

func assertAlmostEqual(t *testing.T, got, want, eps float64, label string) {
	t.Helper()
	if math.Abs(got-want) > eps {
		t.Fatalf("%s: got %.6f, want %.6f (eps %.6f)", label, got, want, eps)
	}
}

func TestR04DeliveryEvidenceDistinctionAndUnknown(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	deliveries := []Delivery{
		{
			TaskID:      "t-generated",
			CreatedAt:   base,
			FinalizedAt: base.Add(time.Minute),
			Execution:   ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Status:   VerificationPassed, // must NOT masquerade as passed
				Evidence: DeliveryEvidenceGenerated,
			},
			FinalDelivery: VerificationRecord{
				Status:   VerificationPassed, // must NOT masquerade as passed
				Evidence: DeliveryEvidenceGenerated,
			},
		},
		{
			TaskID:      "t-unverified",
			CreatedAt:   base,
			FinalizedAt: base.Add(2 * time.Minute),
			Execution:   ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Status:   VerificationPassed, // must NOT masquerade as passed
				Evidence: DeliveryEvidenceUnverified,
			},
			FinalDelivery: VerificationRecord{
				Evidence: DeliveryEvidenceUnverified,
			},
		},
		{
			TaskID:      "t-superseded",
			CreatedAt:   base,
			FinalizedAt: base.Add(3 * time.Minute),
			Execution:   ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Evidence: DeliveryEvidenceSuperseded,
			},
			FinalDelivery: VerificationRecord{
				Evidence: DeliveryEvidenceSuperseded,
			},
		},
		{
			TaskID:      "t-human",
			CreatedAt:   base,
			FinalizedAt: base.Add(4 * time.Minute),
			Execution:   ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Evidence: DeliveryEvidenceFailed,
			},
			FinalDelivery: VerificationRecord{
				Evidence: DeliveryEvidenceHumanAccepted,
			},
			Attempts: 2,
		},
		{
			TaskID:      "t-indep-test",
			CreatedAt:   base,
			FinalizedAt: base.Add(5 * time.Minute),
			Execution:   ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Evidence: DeliveryEvidenceIndependentTest,
			},
			FinalDelivery: VerificationRecord{
				Evidence: DeliveryEvidenceIndependentTest,
			},
			Attempts: 1,
		},
		{
			TaskID:    "t-no-evidence",
			CreatedAt: base,
			Execution: ExecutionSucceeded,
			FirstVerification: VerificationRecord{
				Status: VerificationPassed, // missing evidence -> unknown
			},
			FinalDelivery: VerificationRecord{},
		},
	}

	sum := SummarizeDeliveries(deliveries, ObservationWindow{Start: base, End: base.Add(time.Hour)})

	if sum.TotalTasks != 6 {
		t.Fatalf("TotalTasks = %d, want 6", sum.TotalTasks)
	}
	if sum.Execution.Succeeded != 6 {
		t.Fatalf("Execution.Succeeded = %d, want 6", sum.Execution.Succeeded)
	}

	// First verification: 1 independent test pass, 1 fail, 1 generated, 1 unverified, 1 superseded, 1 unknown.
	fv := sum.FirstVerification
	if fv.Passed != 1 || fv.IndependentTestPassed != 1 || fv.HumanAccepted != 0 || fv.Failed != 1 {
		t.Fatalf("unexpected first verification pass/fail: %+v", fv)
	}
	if fv.GeneratedOnly != 1 || fv.Unverified != 1 || fv.Superseded != 1 || fv.Unknown != 1 {
		t.Fatalf("unexpected first verification categories: %+v", fv)
	}
	if !fv.HasPassRate || fv.DefinitiveCount != 2 {
		t.Fatalf("unexpected first verification definitive count: %+v", fv)
	}
	assertAlmostEqual(t, fv.PassRate, 0.5, 1e-9, "FirstVerification.PassRate")
	assertAlmostEqual(t, fv.UnknownRate, 1.0/6.0, 1e-9, "FirstVerification.UnknownRate")

	// Final delivery: 2 passed (1 human + 1 independent test), 0 failed, 1 generated, 1 unverified, 1 superseded, 1 unknown.
	fd := sum.FinalDelivery
	if fd.Passed != 2 || fd.HumanAccepted != 1 || fd.IndependentTestPassed != 1 || fd.Failed != 0 {
		t.Fatalf("unexpected final delivery pass/fail: %+v", fd)
	}
	if fd.GeneratedOnly != 1 || fd.Unverified != 1 || fd.Superseded != 1 || fd.Unknown != 1 {
		t.Fatalf("unexpected final delivery categories: %+v", fd)
	}
	assertAlmostEqual(t, fd.PassRate, 1.0, 1e-9, "FinalDelivery.PassRate")
	assertAlmostEqual(t, fd.Coverage, 2.0/6.0, 1e-9, "FinalDelivery.Coverage")

	// Unverified/generated/superseded/unknown tasks must NOT count toward effective throughput.
	if sum.Throughput.QualifiedTasks != 2 {
		t.Fatalf("Throughput.QualifiedTasks = %d, want 2", sum.Throughput.QualifiedTasks)
	}
}

func TestR04DeliveryTrackerBackfillAndDeduplication(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tracker := NewDeliveryTracker()

	tracker.Record(Delivery{
		TaskID:              "task-1",
		Kind:                "code",
		Complexity:          "standard",
		CreatedAt:           base,
		ExecutionFinishedAt: base.Add(2 * time.Minute),
		Execution:           ExecutionSucceeded,
		Attempts:            1,
		Waits: WaitBreakdown{
			Queue:     30 * time.Second,
			Execution: 90 * time.Second,
		},
	})

	if !tracker.BackfillFirstVerification("task-1", VerificationRecord{
		Evidence:   DeliveryEvidenceFailed,
		Attempt:    1,
		Version:    1,
		RecordedAt: base.Add(3 * time.Minute),
	}) {
		t.Fatalf("expected first verification v1 to be applied")
	}

	// Duplicate same version/attempt/time must be ignored.
	if tracker.BackfillFirstVerification("task-1", VerificationRecord{
		Evidence:   DeliveryEvidenceIndependentTest,
		Attempt:    1,
		Version:    1,
		RecordedAt: base.Add(3 * time.Minute),
	}) {
		t.Fatalf("expected duplicate first verification v1 to be ignored")
	}

	// Late final delivery v2 after rework.
	if !tracker.BackfillFinalDelivery("task-1", VerificationRecord{
		Evidence:   DeliveryEvidenceIndependentTest,
		Attempt:    2,
		Version:    2,
		RecordedAt: base.Add(5 * time.Minute),
	}) {
		t.Fatalf("expected final delivery v2 to be applied")
	}

	// Stale final delivery v1 arriving later must be ignored.
	if tracker.BackfillFinalDelivery("task-1", VerificationRecord{
		Evidence:   DeliveryEvidenceFailed,
		Attempt:    1,
		Version:    1,
		RecordedAt: base.Add(6 * time.Minute),
	}) {
		t.Fatalf("expected stale final delivery v1 to be ignored")
	}

	d, ok := tracker.Get("task-1")
	if !ok {
		t.Fatalf("expected task-1 to exist")
	}
	if !d.FirstVerification.IsFailed() {
		t.Fatalf("expected first verification failed, got %+v", d.FirstVerification)
	}
	if !d.FinalDelivery.IsPassed() || d.FinalDelivery.Evidence != DeliveryEvidenceIndependentTest {
		t.Fatalf("expected final delivery independent test pass, got %+v", d.FinalDelivery)
	}
	if d.Waits.Verification != 3*time.Minute {
		t.Fatalf("Waits.Verification = %v, want 3m", d.Waits.Verification)
	}
	dur, ok := d.EndToEndDuration()
	if !ok || dur != 5*time.Minute {
		t.Fatalf("EndToEndDuration = (%v, %v), want (5m, true)", dur, ok)
	}

	// Concurrent safety check under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tracker.Record(Delivery{
				TaskID:    "task-1",
				Execution: ExecutionSucceeded,
				Attempts:  idx + 1,
			})
			_ = tracker.Summarize(ObservationWindow{Duration: time.Hour})
		}(i)
	}
	wg.Wait()
}

func TestR05CombinedVerificationOnlyBReproduces(t *testing.T) {
	// Case 1: A and C independently pass, only B reproduces -> only B scored/penalized.
	res := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-1",
		Baseline: BaselinePassed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Attempt: 1, Isolated: IsolatedPassed},
			{TaskID: "B", Attempt: 1, Isolated: IsolatedFailed},
			{TaskID: "C", Attempt: 1, Isolated: IsolatedPassed},
		},
	})

	if res.Outcome != CombinedAttributed || !res.GroupFailed {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	if len(res.AttributedTaskIDs) != 1 || res.AttributedTaskIDs[0] != "B" {
		t.Fatalf("AttributedTaskIDs = %v, want [B]", res.AttributedTaskIDs)
	}
	if len(res.ExoneratedTaskIDs) != 2 {
		t.Fatalf("ExoneratedTaskIDs = %v, want [A C]", res.ExoneratedTaskIDs)
	}
	for _, m := range res.Members {
		if m.TaskID == "B" {
			if !m.Penalize || !m.ScoreEligible || m.Verdict != MemberAttributedFailure {
				t.Fatalf("expected B penalized and attributed, got %+v", m)
			}
		} else {
			if m.Penalize || m.ScoreEligible || m.Verdict != MemberExonerated {
				t.Fatalf("expected %s exonerated and not penalized, got %+v", m.TaskID, m)
			}
		}
	}

	// Case 2: A and C not tested independently, only B reproduces -> still only B scored.
	res2 := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-2",
		Baseline: BaselinePassed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedUnknown},
			{TaskID: "B", Isolated: IsolatedFailed},
			{TaskID: "C", Isolated: IsolatedUnknown},
		},
	})
	if res2.Outcome != CombinedAttributed || len(res2.AttributedTaskIDs) != 1 || res2.AttributedTaskIDs[0] != "B" {
		t.Fatalf("unexpected result when only B isolated: %+v", res2)
	}
	if len(res2.UnattributedTaskIDs) != 2 {
		t.Fatalf("expected A and C unattributed, got %v", res2.UnattributedTaskIDs)
	}
}

func TestR05CombinedVerificationMultipleCausesAndSignatureMismatch(t *testing.T) {
	res := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:               "batch-multi",
		Baseline:              BaselinePassed,
		Joint:                 JointFailed,
		JointFailureSignature: "TestAuth",
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedFailed, FailureSignature: "TestAuth"},
			{TaskID: "B", Isolated: IsolatedFailed, FailureSignature: "TestBilling"},
			{TaskID: "C", Isolated: IsolatedFailed, FailureSignature: "TestAuth"},
		},
	})
	if res.Outcome != CombinedAttributed {
		t.Fatalf("Outcome = %q, want %q", res.Outcome, CombinedAttributed)
	}
	if len(res.AttributedTaskIDs) != 2 || res.AttributedTaskIDs[0] != "A" || res.AttributedTaskIDs[1] != "C" {
		t.Fatalf("AttributedTaskIDs = %v, want [A C]", res.AttributedTaskIDs)
	}
	if len(res.UnattributedTaskIDs) != 1 || res.UnattributedTaskIDs[0] != "B" {
		t.Fatalf("expected B unattributed due to signature mismatch, got %v", res.UnattributedTaskIDs)
	}
}

func TestR05CombinedVerificationUnattributableGroupFailure(t *testing.T) {
	// All pass independently -> interaction failure, group failure only, nobody penalized.
	interaction := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-interact",
		Baseline: BaselinePassed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedPassed},
			{TaskID: "B", Isolated: IsolatedPassed},
			{TaskID: "C", Isolated: IsolatedPassed},
		},
	})
	if interaction.Outcome != CombinedGroupFailed || !interaction.GroupFailed || !interaction.InteractionFailure {
		t.Fatalf("expected interaction group failure, got %+v", interaction)
	}
	if len(interaction.AttributedTaskIDs) != 0 {
		t.Fatalf("expected no attributed tasks, got %v", interaction.AttributedTaskIDs)
	}
	for _, m := range interaction.Members {
		if m.Penalize || m.ScoreEligible || m.Verdict != MemberGroupFailureOnly {
			t.Fatalf("expected group failure only without penalty for %s, got %+v", m.TaskID, m)
		}
	}

	// No isolated runs -> group failure only, nobody penalized.
	noIso := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-noiso",
		Baseline: BaselinePassed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedUnknown},
			{TaskID: "B", Isolated: IsolatedFlaky},
			{TaskID: "C", Isolated: IsolatedEnvFailed},
		},
	})
	if noIso.Outcome != CombinedGroupFailed || !noIso.GroupFailed || noIso.InteractionFailure {
		t.Fatalf("expected non-interaction group failure, got %+v", noIso)
	}
	for _, m := range noIso.Members {
		if m.Penalize || m.ScoreEligible {
			t.Fatalf("expected no penalty for %s, got %+v", m.TaskID, m)
		}
	}
}

func TestR05CombinedVerificationBaselineFailedUnknownAndEnvFault(t *testing.T) {
	// Baseline failed -> never penalize even if B also fails isolated.
	baseFail := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-base-fail",
		Baseline: BaselineFailed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedPassed},
			{TaskID: "B", Isolated: IsolatedFailed},
			{TaskID: "C", Isolated: IsolatedFailed},
		},
	})
	if baseFail.Outcome != CombinedBaselineFailed || !baseFail.BaselineFailed || baseFail.GroupFailed {
		t.Fatalf("unexpected baseline failed result: %+v", baseFail)
	}
	for _, m := range baseFail.Members {
		if m.Penalize || m.ScoreEligible || m.Verdict != MemberBaselineFailed {
			t.Fatalf("baseline failure must not penalize %s: %+v", m.TaskID, m)
		}
	}

	// Baseline unknown -> do not penalize.
	baseUnknown := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:  "batch-base-unknown",
		Baseline: BaselineUnknown,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedPassed},
			{TaskID: "B", Isolated: IsolatedFailed},
		},
	})
	if baseUnknown.Outcome != CombinedBaselineUnknown || !baseUnknown.GroupFailed {
		t.Fatalf("unexpected baseline unknown result: %+v", baseUnknown)
	}
	for _, m := range baseUnknown.Members {
		if m.Penalize || m.ScoreEligible {
			t.Fatalf("baseline unknown must not penalize %s: %+v", m.TaskID, m)
		}
	}

	// Environment fault -> do not penalize.
	envFault := EvaluateCombinedVerification(CombinedVerificationInput{
		BatchID:           "batch-env",
		Baseline:          BaselinePassed,
		Joint:             JointFailed,
		EnvironmentFault:  true,
		EnvironmentReason: "dns_outage",
		Members: []CombinedMemberInput{
			{TaskID: "A", Isolated: IsolatedFailed},
			{TaskID: "B", Isolated: IsolatedFailed},
		},
	})
	if envFault.Outcome != CombinedEnvironmentFault || !envFault.EnvironmentFault || envFault.Reason != "dns_outage" {
		t.Fatalf("unexpected environment fault result: %+v", envFault)
	}
	for _, m := range envFault.Members {
		if m.Penalize || m.ScoreEligible || m.Verdict != MemberEnvironmentFault {
			t.Fatalf("env fault must not penalize %s: %+v", m.TaskID, m)
		}
	}
}

func TestR05ApplyCombinedVerificationToTracker(t *testing.T) {
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	tracker := NewDeliveryTracker()
	for _, id := range []string{"A", "B", "C"} {
		tracker.Record(Delivery{
			TaskID:    id,
			CreatedAt: now.Add(-5 * time.Minute),
			Execution: ExecutionSucceeded,
		})
	}

	res := EvaluateCombinedVerification(CombinedVerificationInput{
		Baseline: BaselinePassed,
		Joint:    JointFailed,
		Members: []CombinedMemberInput{
			{TaskID: "A", Attempt: 1, Isolated: IsolatedPassed},
			{TaskID: "B", Attempt: 1, Isolated: IsolatedFailed},
			{TaskID: "C", Attempt: 1, Isolated: IsolatedUnknown},
		},
	})

	applied := tracker.ApplyCombinedVerification(res, now, 1)
	if applied != 2 {
		t.Fatalf("applied = %d, want 2 (A exonerated, B attributed)", applied)
	}
	a, _ := tracker.Get("A")
	b, _ := tracker.Get("B")
	c, _ := tracker.Get("C")
	if !a.FinalDelivery.IsPassed() {
		t.Fatalf("expected A passed via independent test exoneration, got %+v", a.FinalDelivery)
	}
	if !b.FinalDelivery.IsFailed() {
		t.Fatalf("expected B failed via independent reproduction, got %+v", b.FinalDelivery)
	}
	if !c.FinalDelivery.IsUnknown() {
		t.Fatalf("expected C to remain unknown (unattributed), got %+v", c.FinalDelivery)
	}
}

func TestR08DeliverySummaryMetricsLatencyQuotaThroughput(t *testing.T) {
	start := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	window := ObservationWindow{Start: start, End: start.Add(time.Hour)}

	deliveries := []Delivery{
		{
			TaskID:            "t1",
			Kind:              "code",
			Complexity:        "standard",
			CreatedAt:         start.Add(5 * time.Minute),
			FinalizedAt:       start.Add(15 * time.Minute), // 10m e2e
			Execution:         ExecutionSucceeded,
			FirstVerification: VerificationRecord{Evidence: DeliveryEvidenceIndependentTest, Version: 1},
			FinalDelivery:     VerificationRecord{Evidence: DeliveryEvidenceIndependentTest, Version: 1},
			Attempts:          1,
			Waits:             WaitBreakdown{Queue: 2 * time.Minute, Execution: 6 * time.Minute, Verification: 2 * time.Minute},
			Quota:             KnownQuota(10.0, 1000),
		},
		// Duplicate earlier snapshot of t1 must be deduplicated.
		{
			TaskID:    "t1",
			CreatedAt: start.Add(5 * time.Minute),
			Execution: ExecutionSucceeded,
			Attempts:  1,
		},
		{
			TaskID:            "t2",
			Kind:              "code",
			Complexity:        "complex",
			CreatedAt:         start.Add(10 * time.Minute),
			FinalizedAt:       start.Add(40 * time.Minute), // 30m e2e
			Execution:         ExecutionSucceeded,
			FirstVerification: VerificationRecord{Evidence: DeliveryEvidenceFailed, Version: 1},
			FinalDelivery:     VerificationRecord{Evidence: DeliveryEvidenceHumanAccepted, Version: 2},
			Attempts:          3, // 2 reworks
			Waits:             WaitBreakdown{Queue: 4 * time.Minute, Execution: 16 * time.Minute, RetryBackoff: 6 * time.Minute, Verification: 4 * time.Minute},
			Quota:             UnknownQuota(), // MUST NOT be counted as zero
		},
		{
			TaskID:            "t3-failed",
			Kind:              "code",
			Complexity:        "complex",
			CreatedAt:         start.Add(10 * time.Minute),
			FinalizedAt:       start.Add(30 * time.Minute), // 20m e2e
			Execution:         ExecutionSucceeded,
			FirstVerification: VerificationRecord{Evidence: DeliveryEvidenceFailed, Version: 1},
			FinalDelivery:     VerificationRecord{Evidence: DeliveryEvidenceFailed, Version: 1},
			Attempts:          2,
			Waits:             WaitBreakdown{Queue: 3 * time.Minute, Execution: 15 * time.Minute, Verification: 2 * time.Minute},
			Quota:             KnownQuota(20.0, 2000),
		},
		{
			TaskID:        "t4-unverified",
			Kind:          "code",
			Complexity:    "standard",
			CreatedAt:     start.Add(15 * time.Minute),
			FinalizedAt:   start.Add(20 * time.Minute),
			Execution:     ExecutionSucceeded,
			FinalDelivery: VerificationRecord{Evidence: DeliveryEvidenceUnverified},
			Attempts:      1,
			Quota:         UnknownQuota(),
		},
		{
			TaskID:    "t5-canceled",
			CreatedAt: start.Add(20 * time.Minute),
			Execution: ExecutionCanceled,
			Quota:     UnknownQuota(),
		},
		{
			TaskID:    "t6-incomplete",
			CreatedAt: start.Add(25 * time.Minute),
			Execution: ExecutionIncomplete,
			Attempts:  1,
			Quota:     UnknownQuota(),
		},
		{
			TaskID:            "t7-out-of-window",
			Kind:              "code",
			Complexity:        "standard",
			CreatedAt:         start.Add(-30 * time.Minute),
			FinalizedAt:       start.Add(-10 * time.Minute), // before observation window
			Execution:         ExecutionSucceeded,
			FirstVerification: VerificationRecord{Evidence: DeliveryEvidenceIndependentTest},
			FinalDelivery:     VerificationRecord{Evidence: DeliveryEvidenceIndependentTest},
			Attempts:          1,
			Quota:             KnownQuota(5.0, 500),
		},
	}

	sum := SummarizeDeliveries(deliveries, window)

	if sum.TotalTasks != 7 {
		t.Fatalf("TotalTasks = %d, want 7 (deduplicated)", sum.TotalTasks)
	}
	if sum.CanceledTasks != 1 || sum.IncompleteTasks != 1 {
		t.Fatalf("Canceled=%d Incomplete=%d, want 1, 1", sum.CanceledTasks, sum.IncompleteTasks)
	}

	// Final delivery: 3 passed (t1, t2, t7), 1 failed (t3) -> 3/4 pass rate.
	if sum.FinalDelivery.Passed != 3 || sum.FinalDelivery.Failed != 1 || sum.FinalDelivery.Unverified != 1 {
		t.Fatalf("unexpected FinalDelivery summary: %+v", sum.FinalDelivery)
	}
	assertAlmostEqual(t, sum.FinalDelivery.PassRate, 0.75, 1e-9, "FinalDelivery.PassRate")

	// End-to-end latency across definitive deliveries: t1=10m, t3=20m, t7=20m, t2=30m -> P50=20m, P95=30m.
	if sum.EndToEndLatency.SampleCount != 4 || sum.EndToEndLatency.P50 != 20*time.Minute || sum.EndToEndLatency.P95 != 30*time.Minute {
		t.Fatalf("unexpected EndToEndLatency: %+v", sum.EndToEndLatency)
	}
	// Qualified latency: t1=10m, t7=20m, t2=30m -> P50=20m, P95=30m.
	if sum.QualifiedLatency.SampleCount != 3 || sum.QualifiedLatency.P50 != 20*time.Minute || sum.QualifiedLatency.P95 != 30*time.Minute {
		t.Fatalf("unexpected QualifiedLatency: %+v", sum.QualifiedLatency)
	}

	// Quota: 3 known (10, 20, 5) out of 7; avg = 35/3, NOT 35/7.
	if sum.Quota.KnownSamples != 3 || sum.Quota.UnknownSamples != 4 || !sum.Quota.HasAvg {
		t.Fatalf("unexpected Quota summary: %+v", sum.Quota)
	}
	assertAlmostEqual(t, sum.Quota.Coverage, 3.0/7.0, 1e-9, "Quota.Coverage")
	assertAlmostEqual(t, sum.Quota.TotalUnits, 35.0, 1e-9, "Quota.TotalUnits")
	assertAlmostEqual(t, sum.Quota.AvgUnits, 35.0/3.0, 1e-9, "Quota.AvgUnits")

	// QualifiedQuota: 2 known (t1=10, t7=5), 1 unknown (t2) -> cumulative cost = 15, avg = 7.5.
	if sum.QualifiedQuota.KnownSamples != 2 || sum.QualifiedQuota.UnknownSamples != 1 {
		t.Fatalf("unexpected QualifiedQuota: %+v", sum.QualifiedQuota)
	}
	assertAlmostEqual(t, sum.QualifiedQuota.TotalUnits, 15.0, 1e-9, "QualifiedQuota.TotalUnits")
	assertAlmostEqual(t, sum.QualifiedQuota.AvgUnits, 7.5, 1e-9, "QualifiedQuota.AvgUnits")
	assertAlmostEqual(t, sum.QualifiedQuota.Coverage, 2.0/3.0, 1e-9, "QualifiedQuota.Coverage")

	// Rework: t2 (2 reworks), t3 (1 rework) -> 2 reworked tasks, 3 total reworks.
	if sum.Rework.ReworkedTasks != 2 || sum.Rework.TotalReworks != 3 {
		t.Fatalf("unexpected Rework summary: %+v", sum.Rework)
	}

	// Effective throughput: only t1 and t2 passed inside [10:00, 11:00] -> 2 tasks/hour.
	if !sum.Throughput.HasThroughput || sum.Throughput.QualifiedTasks != 2 || sum.Throughput.WallClock != time.Hour {
		t.Fatalf("unexpected Throughput: %+v", sum.Throughput)
	}
	assertAlmostEqual(t, sum.Throughput.TasksPerHour, 2.0, 1e-9, "Throughput.TasksPerHour")

	// Wait breakdown: 3 tasks with waits (t1, t2, t3).
	if sum.Waits.SampleCount != 3 || sum.Waits.Total.Queue != 9*time.Minute || sum.Waits.Mean.Queue != 3*time.Minute {
		t.Fatalf("unexpected WaitSummary: %+v", sum.Waits)
	}
}

func TestR08SummarizeDeliveriesByGroup(t *testing.T) {
	start := time.Date(2026, 1, 4, 8, 0, 0, 0, time.UTC)
	deliveries := []Delivery{
		{
			TaskID:        "g1",
			Kind:          "fix",
			Complexity:    "light",
			CreatedAt:     start,
			FinalizedAt:   start.Add(2 * time.Minute),
			Execution:     ExecutionSucceeded,
			FinalDelivery: VerificationRecord{Evidence: DeliveryEvidenceIndependentTest},
			Quota:         KnownQuota(1.5, 150),
		},
		{
			TaskID:        "g2",
			Kind:          "fix",
			Complexity:    "complex",
			CreatedAt:     start,
			FinalizedAt:   start.Add(12 * time.Minute),
			Execution:     ExecutionSucceeded,
			FinalDelivery: VerificationRecord{Evidence: DeliveryEvidenceFailed},
			Quota:         KnownQuota(9.0, 900),
		},
		{
			TaskID:        "g3",
			Kind:          "",
			Complexity:    "",
			CreatedAt:     start,
			FinalizedAt:   start.Add(6 * time.Minute),
			Execution:     ExecutionSucceeded,
			FinalDelivery: VerificationRecord{Evidence: DeliveryEvidenceHumanAccepted},
			Quota:         UnknownQuota(),
		},
	}

	groups := SummarizeDeliveriesByGroup(deliveries, ObservationWindow{Duration: time.Hour})
	if len(groups) != 3 {
		t.Fatalf("len(groups) = %d, want 3", len(groups))
	}

	lightKey := DeliveryGroupKey{Kind: "fix", Complexity: "light"}
	lightSum, ok := groups[lightKey]
	if !ok || lightSum.FinalDelivery.Passed != 1 || lightSum.QualifiedQuota.TotalUnits != 1.5 {
		t.Fatalf("unexpected light group summary: ok=%v sum=%+v", ok, lightSum)
	}

	complexKey := DeliveryGroupKey{Kind: "fix", Complexity: "complex"}
	complexSum, ok := groups[complexKey]
	if !ok || complexSum.FinalDelivery.Failed != 1 || complexSum.FinalDelivery.PassRate != 0 || complexSum.QualifiedQuota.KnownSamples != 0 {
		t.Fatalf("unexpected complex group summary: ok=%v sum=%+v", ok, complexSum)
	}

	unknownKey := DeliveryGroupKey{Kind: "unknown", Complexity: "unknown"}
	unknownSum, ok := groups[unknownKey]
	if !ok || unknownSum.FinalDelivery.HumanAccepted != 1 || unknownSum.Quota.HasAvg {
		t.Fatalf("unexpected unknown group summary: ok=%v sum=%+v", ok, unknownSum)
	}
}
