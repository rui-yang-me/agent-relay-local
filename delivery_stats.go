package main

import (
	a "agent-relay-local/internal/assessment"
	"sort"
	"time"
)

func taskOf(j Job) (string, int) {
	if r := j.Evidence; r != nil && r.Task != "" {
		return r.Task, max(1, r.Attempt)
	}
	return j.ID, 1
}
func conclusion(j Job) a.VerificationRecord {
	_, n := taskOf(j)
	v := a.VerificationRecord{Attempt: n, Version: 1, RecordedAt: j.Updated, Status: a.VerificationUnknown}
	if r := j.Evidence; r != nil && !r.CheckedAt.IsZero() {
		v.RecordedAt = r.CheckedAt
	}
	switch {
	case j.Cancel || j.State == queueStateCanceled:
		v.Status = a.VerificationCanceled
	case storeQueueIsActiveState(j.State):
		v.Status = a.VerificationIncomplete
	case j.State != queueStateSucceeded:
	case !j.AcceptedAt.IsZero() && releaseOK(j):
		v.Status = a.VerificationPassed
		v.Evidence = a.DeliveryEvidenceHumanAccepted
		v.RecordedAt = j.AcceptedAt
	case j.Verification == "passed":
		v.Status = a.VerificationPassed
		v.Evidence = a.DeliveryEvidenceIndependentTest
	case j.Verification == "rejected" || j.Evidence != nil && j.Evidence.Verdict == "fail":
		v.Status = a.VerificationFailed
		v.Evidence = a.DeliveryEvidenceFailed
	case j.Verification == "superseded":
		v.Status = a.VerificationSuperseded
		v.Evidence = a.DeliveryEvidenceSuperseded
	case j.Verification == "pending":
		v.Status = a.VerificationUnverified
		v.Evidence = a.DeliveryEvidenceUnverified
	default:
		v.Status = a.VerificationGenerated
		v.Evidence = a.DeliveryEvidenceGenerated
	}
	return v
}
func deliveryStats(jobs []Job, now time.Time) a.DeliverySummary {
	sort.SliceStable(jobs, func(i, k int) bool { return jobs[i].Created.Before(jobs[k].Created) })
	by := map[string]*a.Delivery{}
	var window a.ObservationWindow
	window.End = now
	for _, j := range jobs {
		id, n := taskOf(j)
		if window.Start.IsZero() {
			window.Start = j.Created
		}
		d := by[id]
		if d == nil {
			d = &a.Delivery{TaskID: id, CreatedAt: j.Created, Quota: a.QuotaUsage{Known: n == 1}}
			by[id] = d
		}
		if j.Usage == nil {
			d.Quota.Known = false
		} else {
			d.Quota.Tokens += j.Usage.Total
		}
		d.Waits.Queue += time.Duration(j.Stages["dispatch"]+j.Stages["dependency"]) * time.Millisecond
		d.Waits.Preflight += time.Duration(j.Stages["models"]+j.Stages["quota"]) * time.Millisecond
		d.Waits.Execution += time.Duration(j.ExecutionMS) * time.Millisecond
		d.Attempts++
		d.Reworks = d.Attempts - 1
		switch j.State {
		case queueStateSucceeded:
			d.Execution = a.ExecutionSucceeded
		case queueStateCanceled:
			d.Execution = a.ExecutionCanceled
		case queueStateRunning, queueStateQueued:
			d.Execution = a.ExecutionIncomplete
		default:
			d.Execution = a.ExecutionFailed
		}
		v := conclusion(j)
		if d.Attempts == 1 && n == 1 {
			d.FirstVerification = v
		}
		d.FinalDelivery = v
		d.ExecutionFinishedAt = j.Updated
		if v.RecordedAt.After(j.Updated) {
			d.Waits.Verification += v.RecordedAt.Sub(j.Updated)
		}
	}
	ds := make([]a.Delivery, 0, len(by))
	for _, d := range by {
		ds = append(ds, *d)
	}
	return a.SummarizeDeliveries(ds, window)
}

type projectAssessment struct {
	a.DeliverySummary
	Groups map[string]groupCounts `json:"comparable_groups,omitempty"`
}
type groupCounts struct {
	Tasks    int  `json:"tasks"`
	Valid    int  `json:"eligible"`
	Failed   int  `json:"failed"`
	Static   bool `json:"use_default"`
	Isolated int  `json:"isolated_templates"`
}

func projectAssessmentFor(rows []Job, now time.Time) projectAssessment {
	out := projectAssessment{deliveryStats(rows, now), map[string]groupCounts{}}
	var attempts []a.AttemptRecord
	for _, j := range rows {
		if j.Request.Demo || j.Evidence == nil || storeQueueIsActiveState(j.State) {
			continue
		}
		id, n := taskOf(j)
		c := a.Attribute("unknown")
		if x := attribution(j); x != nil {
			c = *x
		}
		attempts = append(attempts, a.AttemptRecord{TaskID: id, AttemptID: j.ID, Attempt: n, Features: j.Evidence.Features, Cause: c})
	}
	for k, v := range a.AggregateByGroup(attempts, a.DefaultGroupConfig()) {
		out.Groups[k.String()] = groupCounts{v.UniqueTasks, v.EffectiveEligibleTasks, v.EffectiveFailedTasks, v.UseDefaultRule, len(v.IsolatedTemplates)}
	}
	return out
}
