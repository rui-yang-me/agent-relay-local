package assessment

import (
	"math"
	"sort"
	"sync"
	"time"
)

// ExecutionStatus records the raw execution outcome independently from verification.
type ExecutionStatus string

const (
	ExecutionUnknown    ExecutionStatus = "unknown"
	ExecutionSucceeded  ExecutionStatus = "succeeded"
	ExecutionFailed     ExecutionStatus = "failed"
	ExecutionCanceled   ExecutionStatus = "canceled"
	ExecutionIncomplete ExecutionStatus = "incomplete"
)

// DeliveryEvidence classifies the concrete evidence behind a verification or delivery state.
type DeliveryEvidence string

const (
	DeliveryEvidenceUnknown         DeliveryEvidence = "unknown"
	DeliveryEvidenceGenerated       DeliveryEvidence = "generated"
	DeliveryEvidenceUnverified      DeliveryEvidence = "unverified"
	DeliveryEvidenceSuperseded      DeliveryEvidence = "superseded"
	DeliveryEvidenceHumanAccepted   DeliveryEvidence = "human_accepted"
	DeliveryEvidenceIndependentTest DeliveryEvidence = "independent_test_pass"
	DeliveryEvidenceFailed          DeliveryEvidence = "failed"
)

// VerificationStatus records the normalized conclusion of first verification or final delivery.
type VerificationStatus string

const (
	VerificationUnknown    VerificationStatus = "unknown"
	VerificationPassed     VerificationStatus = "passed"
	VerificationFailed     VerificationStatus = "failed"
	VerificationGenerated  VerificationStatus = "generated"
	VerificationUnverified VerificationStatus = "unverified"
	VerificationSuperseded VerificationStatus = "superseded"
	VerificationCanceled   VerificationStatus = "canceled"
	VerificationIncomplete VerificationStatus = "incomplete"
)

// VerificationRecord captures a versioned verification conclusion with explicit evidence.
type VerificationRecord struct {
	Status     VerificationStatus `json:"status"`
	Evidence   DeliveryEvidence   `json:"evidence"`
	Attempt    int                `json:"attempt,omitempty"`
	Version    int                `json:"version,omitempty"`
	RecordedAt time.Time          `json:"recorded_at,omitempty"`
}

// Normalized enforces R04/R08 invariants: missing evidence is recorded as unknown,
// and unverified, generated, superseded, or unknown records never masquerade as passed.
func (r VerificationRecord) Normalized() VerificationRecord {
	out := r
	if out.Attempt < 0 {
		out.Attempt = 0
	}
	if out.Version < 0 {
		out.Version = 0
	}
	out.Evidence = normalizeDeliveryEvidence(out.Evidence)

	switch out.Status {
	case VerificationCanceled:
		return out
	case VerificationIncomplete:
		return out
	case VerificationFailed:
		if out.Evidence == DeliveryEvidenceUnknown {
			out.Evidence = DeliveryEvidenceFailed
		}
		return out
	}

	switch out.Evidence {
	case DeliveryEvidenceFailed:
		out.Status = VerificationFailed
	case DeliveryEvidenceSuperseded:
		out.Status = VerificationSuperseded
	case DeliveryEvidenceHumanAccepted, DeliveryEvidenceIndependentTest:
		if out.Status == VerificationSuperseded {
			out.Evidence = DeliveryEvidenceSuperseded
			return out
		}
		out.Status = VerificationPassed
	case DeliveryEvidenceUnverified:
		out.Status = VerificationUnverified
	case DeliveryEvidenceGenerated:
		out.Status = VerificationGenerated
	default:
		switch out.Status {
		case VerificationSuperseded:
			out.Evidence = DeliveryEvidenceSuperseded
		case VerificationUnverified:
			out.Evidence = DeliveryEvidenceUnverified
		case VerificationGenerated:
			out.Evidence = DeliveryEvidenceGenerated
		default:
			out.Status = VerificationUnknown
			out.Evidence = DeliveryEvidenceUnknown
		}
	}
	return out
}

// IsPassed reports whether the record represents a verified pass backed by human or test evidence.
func (r VerificationRecord) IsPassed() bool {
	n := r.Normalized()
	return n.Status == VerificationPassed &&
		(n.Evidence == DeliveryEvidenceHumanAccepted || n.Evidence == DeliveryEvidenceIndependentTest)
}

// IsFailed reports whether the record represents a definitive verification failure.
func (r VerificationRecord) IsFailed() bool {
	return r.Normalized().Status == VerificationFailed
}

// IsDefinitive reports whether the record has a clear pass or fail verification verdict.
func (r VerificationRecord) IsDefinitive() bool {
	n := r.Normalized()
	return n.Status == VerificationPassed || n.Status == VerificationFailed
}

// IsUnknown reports whether no verification evidence is available.
func (r VerificationRecord) IsUnknown() bool {
	return r.Normalized().Status == VerificationUnknown
}

// WaitBreakdown decomposes end-to-end delivery time across waiting and execution phases.
type WaitBreakdown struct {
	Queue        time.Duration `json:"queue,omitempty"`
	Preflight    time.Duration `json:"preflight,omitempty"`
	Execution    time.Duration `json:"execution,omitempty"`
	RetryBackoff time.Duration `json:"retry_backoff,omitempty"`
	Verification time.Duration `json:"verification,omitempty"`
	Other        time.Duration `json:"other,omitempty"`
}

// Normalized clamps negative durations to zero.
func (w WaitBreakdown) Normalized() WaitBreakdown {
	return WaitBreakdown{
		Queue:        clampNonNegativeDuration(w.Queue),
		Preflight:    clampNonNegativeDuration(w.Preflight),
		Execution:    clampNonNegativeDuration(w.Execution),
		RetryBackoff: clampNonNegativeDuration(w.RetryBackoff),
		Verification: clampNonNegativeDuration(w.Verification),
		Other:        clampNonNegativeDuration(w.Other),
	}
}

// Total returns the sum of all non-negative breakdown phases.
func (w WaitBreakdown) Total() time.Duration {
	n := w.Normalized()
	return n.Queue + n.Preflight + n.Execution + n.RetryBackoff + n.Verification + n.Other
}

// QuotaUsage tracks quota/cost consumption while distinguishing unknown quota from zero.
type QuotaUsage struct {
	Known  bool    `json:"known"`
	Units  float64 `json:"units,omitempty"`
	Tokens int64   `json:"tokens,omitempty"`
}

// KnownQuota constructs a known quota usage value.
func KnownQuota(units float64, tokens int64) QuotaUsage {
	return QuotaUsage{Known: true, Units: units, Tokens: tokens}.Normalized()
}

// UnknownQuota constructs an explicitly unknown quota usage value.
func UnknownQuota() QuotaUsage {
	return QuotaUsage{}
}

// Normalized ensures invalid or unknown quota values are never treated as zero.
func (q QuotaUsage) Normalized() QuotaUsage {
	if !q.Known || math.IsNaN(q.Units) || math.IsInf(q.Units, 0) || q.Units < 0 {
		return QuotaUsage{}
	}
	if q.Tokens < 0 {
		q.Tokens = 0
	}
	return q
}

// Delivery captures task-level execution, first verification, final delivery, waits, rework, and quota.
type Delivery struct {
	TaskID              string             `json:"task_id"`
	Kind                string             `json:"kind,omitempty"`
	Complexity          string             `json:"complexity,omitempty"`
	Model               string             `json:"model,omitempty"`
	Tool                string             `json:"tool,omitempty"`
	CreatedAt           time.Time          `json:"created_at,omitempty"`
	FirstAttemptAt      time.Time          `json:"first_attempt_at,omitempty"`
	ExecutionFinishedAt time.Time          `json:"execution_finished_at,omitempty"`
	FirstVerifiedAt     time.Time          `json:"first_verified_at,omitempty"`
	FinalizedAt         time.Time          `json:"finalized_at,omitempty"`
	Execution           ExecutionStatus    `json:"execution"`
	FirstVerification   VerificationRecord `json:"first_verification"`
	FinalDelivery       VerificationRecord `json:"final_delivery"`
	Attempts            int                `json:"attempts,omitempty"`
	Reworks             int                `json:"reworks,omitempty"`
	Waits               WaitBreakdown      `json:"waits,omitempty"`
	Quota               QuotaUsage         `json:"quota,omitempty"`
}

// Normalized returns a copy of Delivery with all fields normalized to safe invariants.
func (d Delivery) Normalized() Delivery {
	out := d
	out.Execution = normalizeExecutionStatus(out.Execution)
	out.FirstVerification = out.FirstVerification.Normalized()
	out.FinalDelivery = out.FinalDelivery.Normalized()
	if out.FirstVerifiedAt.IsZero() && !out.FirstVerification.RecordedAt.IsZero() {
		out.FirstVerifiedAt = out.FirstVerification.RecordedAt
	}
	if out.FinalizedAt.IsZero() && !out.FinalDelivery.RecordedAt.IsZero() {
		out.FinalizedAt = out.FinalDelivery.RecordedAt
	}
	if out.Attempts < 0 {
		out.Attempts = 0
	}
	if out.Reworks < 0 {
		out.Reworks = 0
	}
	out.Waits = out.Waits.Normalized()
	out.Quota = out.Quota.Normalized()
	return out
}

// EffectiveAttempts returns the total attempt count reconciled with explicit rework count.
func (d Delivery) EffectiveAttempts() int {
	n := d.Normalized()
	if n.Attempts > 0 {
		return maxInt(n.Attempts, n.Reworks+1)
	}
	if n.Reworks > 0 {
		return n.Reworks + 1
	}
	return 0
}

// EffectiveReworks returns the rework count reconciled with total attempts.
func (d Delivery) EffectiveReworks() int {
	n := d.Normalized()
	if n.Reworks > 0 {
		return n.Reworks
	}
	if n.Attempts > 1 {
		return n.Attempts - 1
	}
	return 0
}

// IsCanceled reports whether the task was canceled during execution or delivery.
func (d Delivery) IsCanceled() bool {
	n := d.Normalized()
	return n.Execution == ExecutionCanceled || n.FinalDelivery.Status == VerificationCanceled
}

// IsIncomplete reports whether the task is incomplete and not canceled.
func (d Delivery) IsIncomplete() bool {
	n := d.Normalized()
	if n.IsCanceled() {
		return false
	}
	return n.Execution == ExecutionIncomplete || n.FinalDelivery.Status == VerificationIncomplete
}

// FinalDeliveryTime returns the best-known timestamp for final delivery conclusion.
func (d Delivery) FinalDeliveryTime() time.Time {
	if !d.FinalizedAt.IsZero() {
		return d.FinalizedAt
	}
	return d.FinalDelivery.RecordedAt
}

// EndToEndDuration computes elapsed wall-clock time from creation to final verification,
// falling back to wait breakdown total only when final verification is definitive.
func (d Delivery) EndToEndDuration() (time.Duration, bool) {
	n := d.Normalized()
	if !n.CreatedAt.IsZero() {
		end := n.FinalDeliveryTime()
		if !end.IsZero() && !end.Before(n.CreatedAt) {
			return end.Sub(n.CreatedAt), true
		}
	}
	if n.FinalDelivery.IsDefinitive() {
		if total := n.Waits.Total(); total > 0 {
			return total, true
		}
	}
	return 0, false
}

// ObservationWindow specifies the wall-clock interval for effective throughput calculation.
type ObservationWindow struct {
	Start    time.Time     `json:"start,omitempty"`
	End      time.Time     `json:"end,omitempty"`
	Duration time.Duration `json:"duration,omitempty"`
}

// ExecutionSummary aggregates task execution states.
type ExecutionSummary struct {
	Succeeded  int `json:"succeeded"`
	Failed     int `json:"failed"`
	Canceled   int `json:"canceled"`
	Incomplete int `json:"incomplete"`
	Unknown    int `json:"unknown"`
}

// VerificationSummary aggregates verification outcomes while keeping every evidence kind distinct.
type VerificationSummary struct {
	TotalTasks            int     `json:"total_tasks"`
	Passed                int     `json:"passed"`
	HumanAccepted         int     `json:"human_accepted"`
	IndependentTestPassed int     `json:"independent_test_passed"`
	Failed                int     `json:"failed"`
	GeneratedOnly         int     `json:"generated_only"`
	Unverified            int     `json:"unverified"`
	Superseded            int     `json:"superseded"`
	Canceled              int     `json:"canceled"`
	Incomplete            int     `json:"incomplete"`
	Unknown               int     `json:"unknown"`
	DefinitiveCount       int     `json:"definitive_count"`
	PassRate              float64 `json:"pass_rate"`
	HasPassRate           bool    `json:"has_pass_rate"`
	UnknownRate           float64 `json:"unknown_rate"`
	Coverage              float64 `json:"coverage"`
}

// LatencySummary aggregates duration percentiles and coverage.
type LatencySummary struct {
	SampleCount   int           `json:"sample_count"`
	TotalEligible int           `json:"total_eligible"`
	Coverage      float64       `json:"coverage"`
	P50           time.Duration `json:"p50"`
	P95           time.Duration `json:"p95"`
	Mean          time.Duration `json:"mean"`
	Min           time.Duration `json:"min"`
	Max           time.Duration `json:"max"`
}

// WaitSummary aggregates phase-by-phase wait durations.
type WaitSummary struct {
	SampleCount int           `json:"sample_count"`
	TotalTasks  int           `json:"total_tasks"`
	Coverage    float64       `json:"coverage"`
	Total       WaitBreakdown `json:"total"`
	Mean        WaitBreakdown `json:"mean"`
}

// ReworkSummary aggregates attempt and rework statistics across unique tasks.
type ReworkSummary struct {
	TotalTasks    int     `json:"total_tasks"`
	ReworkedTasks int     `json:"reworked_tasks"`
	TotalAttempts int     `json:"total_attempts"`
	TotalReworks  int     `json:"total_reworks"`
	ReworkRate    float64 `json:"rework_rate"`
	AvgReworks    float64 `json:"avg_reworks"`
}

// QuotaSummary aggregates known quota/cost usage without treating unknown entries as zero.
type QuotaSummary struct {
	KnownSamples   int     `json:"known_samples"`
	UnknownSamples int     `json:"unknown_samples"`
	TotalSamples   int     `json:"total_samples"`
	Coverage       float64 `json:"coverage"`
	TotalUnits     float64 `json:"total_units,omitempty"`
	AvgUnits       float64 `json:"avg_units,omitempty"`
	HasAvg         bool    `json:"has_avg"`
	TotalTokens    int64   `json:"total_tokens"`
}

// ThroughputSummary reports effective qualified delivery throughput over wall-clock time.
type ThroughputSummary struct {
	QualifiedTasks int           `json:"qualified_tasks"`
	WallClock      time.Duration `json:"wall_clock"`
	TasksPerHour   float64       `json:"tasks_per_hour"`
	TasksPerMinute float64       `json:"tasks_per_minute"`
	HasThroughput  bool          `json:"has_throughput"`
}

// DeliverySummary holds end-to-end delivery, verification, wait, rework, quota, and throughput metrics.
type DeliverySummary struct {
	TotalTasks        int                 `json:"total_tasks"`
	CanceledTasks     int                 `json:"canceled_tasks"`
	IncompleteTasks   int                 `json:"incomplete_tasks"`
	Execution         ExecutionSummary    `json:"execution"`
	FirstVerification VerificationSummary `json:"first_verification"`
	FinalDelivery     VerificationSummary `json:"final_delivery"`
	EndToEndLatency   LatencySummary      `json:"end_to_end_latency"`
	QualifiedLatency  LatencySummary      `json:"qualified_latency"`
	Waits             WaitSummary         `json:"waits"`
	Rework            ReworkSummary       `json:"rework"`
	Quota             QuotaSummary        `json:"quota"`
	QualifiedQuota    QuotaSummary        `json:"qualified_quota"`
	Throughput        ThroughputSummary   `json:"throughput"`
}

// DeliveryGroupKey identifies a comparison cohort for grouped delivery summaries.
type DeliveryGroupKey struct {
	Kind       string `json:"kind"`
	Complexity string `json:"complexity"`
	Model      string `json:"model,omitempty"`
	Tool       string `json:"tool,omitempty"`
}

// SummarizeDeliveries deduplicates deliveries by TaskID and computes R04/R08 metrics.
func SummarizeDeliveries(deliveries []Delivery, window ObservationWindow) DeliverySummary {
	unique := deduplicateDeliveries(deliveries)
	sum := DeliverySummary{
		TotalTasks: len(unique),
	}
	sum.FirstVerification.TotalTasks = len(unique)
	sum.FinalDelivery.TotalTasks = len(unique)
	sum.Waits.TotalTasks = len(unique)
	sum.Rework.TotalTasks = len(unique)

	var (
		e2eDurations       []time.Duration
		qualifiedDurations []time.Duration
		allQuotas          []QuotaUsage
		qualifiedQuotas    []QuotaUsage
	)

	for _, d := range unique {
		switch d.Execution {
		case ExecutionSucceeded:
			sum.Execution.Succeeded++
		case ExecutionFailed:
			sum.Execution.Failed++
		case ExecutionCanceled:
			sum.Execution.Canceled++
		case ExecutionIncomplete:
			sum.Execution.Incomplete++
		default:
			sum.Execution.Unknown++
		}

		if d.IsCanceled() {
			sum.CanceledTasks++
		} else if d.IsIncomplete() {
			sum.IncompleteTasks++
		}

		recordVerificationCount(&sum.FirstVerification, d.FirstVerification)
		recordVerificationCount(&sum.FinalDelivery, d.FinalDelivery)

		if d.FinalDelivery.IsDefinitive() {
			sum.EndToEndLatency.TotalEligible++
			if dur, ok := d.EndToEndDuration(); ok {
				e2eDurations = append(e2eDurations, dur)
			}
		}
		if d.FinalDelivery.IsPassed() {
			sum.QualifiedLatency.TotalEligible++
			if dur, ok := d.EndToEndDuration(); ok {
				qualifiedDurations = append(qualifiedDurations, dur)
			}
			qualifiedQuotas = append(qualifiedQuotas, d.Quota)
		}
		allQuotas = append(allQuotas, d.Quota)

		if d.Waits.Total() > 0 {
			sum.Waits.SampleCount++
			sum.Waits.Total.Queue += d.Waits.Queue
			sum.Waits.Total.Preflight += d.Waits.Preflight
			sum.Waits.Total.Execution += d.Waits.Execution
			sum.Waits.Total.RetryBackoff += d.Waits.RetryBackoff
			sum.Waits.Total.Verification += d.Waits.Verification
			sum.Waits.Total.Other += d.Waits.Other
		}

		attempts := d.EffectiveAttempts()
		reworks := d.EffectiveReworks()
		sum.Rework.TotalAttempts += attempts
		sum.Rework.TotalReworks += reworks
		if reworks > 0 {
			sum.Rework.ReworkedTasks++
		}
	}

	finalizeVerificationSummary(&sum.FirstVerification)
	finalizeVerificationSummary(&sum.FinalDelivery)
	sum.EndToEndLatency = computeLatencySummary(e2eDurations, sum.EndToEndLatency.TotalEligible)
	sum.QualifiedLatency = computeLatencySummary(qualifiedDurations, sum.QualifiedLatency.TotalEligible)
	sum.Waits = finalizeWaitSummary(sum.Waits)
	if sum.Rework.TotalTasks > 0 {
		sum.Rework.ReworkRate = float64(sum.Rework.ReworkedTasks) / float64(sum.Rework.TotalTasks)
		sum.Rework.AvgReworks = float64(sum.Rework.TotalReworks) / float64(sum.Rework.TotalTasks)
	}
	sum.Quota = computeQuotaSummary(allQuotas)
	sum.QualifiedQuota = computeQuotaSummary(qualifiedQuotas)
	sum.Throughput = computeThroughputSummary(unique, window)
	return sum
}

// SummarizeDeliveriesByGroup groups unique deliveries by Kind and Complexity.
func SummarizeDeliveriesByGroup(deliveries []Delivery, window ObservationWindow) map[DeliveryGroupKey]DeliverySummary {
	return SummarizeDeliveriesBy(deliveries, window, func(d Delivery) DeliveryGroupKey {
		return DeliveryGroupKey{
			Kind:       nonEmptyOrUnknown(d.Kind),
			Complexity: nonEmptyOrUnknown(d.Complexity),
		}
	})
}

// SummarizeDeliveriesBy groups deduplicated deliveries using a custom key selector.
func SummarizeDeliveriesBy(deliveries []Delivery, window ObservationWindow, keyFn func(Delivery) DeliveryGroupKey) map[DeliveryGroupKey]DeliverySummary {
	unique := deduplicateDeliveries(deliveries)
	grouped := make(map[DeliveryGroupKey][]Delivery)
	for _, d := range unique {
		var k DeliveryGroupKey
		if keyFn != nil {
			k = keyFn(d)
		} else {
			k = DeliveryGroupKey{
				Kind:       nonEmptyOrUnknown(d.Kind),
				Complexity: nonEmptyOrUnknown(d.Complexity),
			}
		}
		grouped[k] = append(grouped[k], d)
	}
	out := make(map[DeliveryGroupKey]DeliverySummary, len(grouped))
	for k, items := range grouped {
		out[k] = SummarizeDeliveries(items, window)
	}
	return out
}

// DeliveryTracker maintains task-level Delivery records with versioned late-verification backfill.
type DeliveryTracker struct {
	mu    sync.RWMutex
	byID  map[string]Delivery
	order []string
}

// NewDeliveryTracker creates an empty DeliveryTracker.
func NewDeliveryTracker() *DeliveryTracker {
	return &DeliveryTracker{
		byID: make(map[string]Delivery),
	}
}

// Record inserts or merges a Delivery record by TaskID.
func (t *DeliveryTracker) Record(d Delivery) {
	n := d.Normalized()
	if n.TaskID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.byID[n.TaskID]; ok {
		t.byID[n.TaskID] = mergeDelivery(cur, n)
		return
	}
	t.byID[n.TaskID] = n
	t.order = append(t.order, n.TaskID)
}

// BackfillFirstVerification applies a late or updated first-verification record if newer.
// Returns false if the taskID is empty or the record is stale/duplicate.
func (t *DeliveryTracker) BackfillFirstVerification(taskID string, rec VerificationRecord) bool {
	if taskID == "" {
		return false
	}
	nRec := rec.Normalized()
	t.mu.Lock()
	defer t.mu.Unlock()
	d, ok := t.byID[taskID]
	if !ok {
		d = Delivery{TaskID: taskID, Execution: ExecutionUnknown}.Normalized()
		t.order = append(t.order, taskID)
	}
	if !isVerificationNewer(d.FirstVerification, nRec) {
		return false
	}
	d.FirstVerification = nRec
	if !nRec.RecordedAt.IsZero() {
		d.FirstVerifiedAt = nRec.RecordedAt
	}
	t.byID[taskID] = d
	return true
}

// BackfillFinalDelivery applies a late or updated final-delivery record if newer.
// Returns false if the taskID is empty or the record is stale/duplicate.
func (t *DeliveryTracker) BackfillFinalDelivery(taskID string, rec VerificationRecord) bool {
	if taskID == "" {
		return false
	}
	nRec := rec.Normalized()
	t.mu.Lock()
	defer t.mu.Unlock()
	d, ok := t.byID[taskID]
	if !ok {
		d = Delivery{TaskID: taskID, Execution: ExecutionUnknown}.Normalized()
		t.order = append(t.order, taskID)
	}
	if !isVerificationNewer(d.FinalDelivery, nRec) {
		return false
	}
	d.FinalDelivery = nRec
	if !nRec.RecordedAt.IsZero() {
		if d.FinalizedAt.IsZero() || nRec.RecordedAt.After(d.FinalizedAt) {
			d.FinalizedAt = nRec.RecordedAt
		}
		if d.Waits.Verification == 0 && !d.ExecutionFinishedAt.IsZero() && nRec.RecordedAt.After(d.ExecutionFinishedAt) {
			d.Waits.Verification = nRec.RecordedAt.Sub(d.ExecutionFinishedAt)
		}
	}
	t.byID[taskID] = d
	return true
}

// ApplyCombinedVerification backfills final-delivery verdicts from a combined verification result.
// Only members with definitive attributed or passed verdicts are updated; unattributed,
// group-only, baseline-failed, and environment-fault members are left unpenalized.
func (t *DeliveryTracker) ApplyCombinedVerification(res CombinedVerificationResult, recordedAt time.Time, version int) int {
	records := CombinedVerificationRecords(res, recordedAt, version)
	applied := 0
	for taskID, rec := range records {
		if t.BackfillFinalDelivery(taskID, rec) {
			applied++
		}
	}
	return applied
}

// Get returns the tracked Delivery for taskID if present.
func (t *DeliveryTracker) Get(taskID string) (Delivery, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	d, ok := t.byID[taskID]
	return d, ok
}

// Deliveries returns a snapshot of all tracked deliveries in insertion order.
func (t *DeliveryTracker) Deliveries() []Delivery {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]Delivery, 0, len(t.order))
	for _, id := range t.order {
		if d, ok := t.byID[id]; ok {
			out = append(out, d)
		}
	}
	return out
}

// Summarize computes a DeliverySummary over all tracked tasks.
func (t *DeliveryTracker) Summarize(window ObservationWindow) DeliverySummary {
	return SummarizeDeliveries(t.Deliveries(), window)
}

// SummarizeByGroup computes grouped summaries over all tracked tasks.
func (t *DeliveryTracker) SummarizeByGroup(window ObservationWindow) map[DeliveryGroupKey]DeliverySummary {
	return SummarizeDeliveriesByGroup(t.Deliveries(), window)
}

// BaselineStatus indicates the health of the baseline prior to combined verification.
type BaselineStatus string

const (
	BaselineUnknown BaselineStatus = "unknown"
	BaselinePassed  BaselineStatus = "passed"
	BaselineFailed  BaselineStatus = "failed"
)

// JointVerificationStatus indicates the outcome of running combined verification across members.
type JointVerificationStatus string

const (
	JointUnknown JointVerificationStatus = "unknown"
	JointPassed  JointVerificationStatus = "passed"
	JointFailed  JointVerificationStatus = "failed"
)

// IsolatedVerificationStatus indicates the outcome of testing a single member independently.
type IsolatedVerificationStatus string

const (
	IsolatedUnknown   IsolatedVerificationStatus = "unknown"
	IsolatedPassed    IsolatedVerificationStatus = "passed"
	IsolatedFailed    IsolatedVerificationStatus = "failed"
	IsolatedEnvFailed IsolatedVerificationStatus = "env_failed"
	IsolatedFlaky     IsolatedVerificationStatus = "flaky"
)

// CombinedOutcome classifies the overall attribution result of combined verification (R05).
type CombinedOutcome string

const (
	CombinedUnknown          CombinedOutcome = "unknown"
	CombinedPassed           CombinedOutcome = "passed"
	CombinedAttributed       CombinedOutcome = "attributed"
	CombinedGroupFailed      CombinedOutcome = "group_failed"
	CombinedBaselineFailed   CombinedOutcome = "baseline_failed"
	CombinedBaselineUnknown  CombinedOutcome = "baseline_unknown"
	CombinedEnvironmentFault CombinedOutcome = "environment_fault"
)

// MemberVerdict classifies the per-member attribution decision in combined verification.
type MemberVerdict string

const (
	MemberUnknown           MemberVerdict = "unknown"
	MemberPassed            MemberVerdict = "passed"
	MemberAttributedFailure MemberVerdict = "attributed_failure"
	MemberExonerated        MemberVerdict = "exonerated"
	MemberUnattributed      MemberVerdict = "unattributed"
	MemberGroupFailureOnly  MemberVerdict = "group_failure_only"
	MemberBaselineFailed    MemberVerdict = "baseline_failed"
	MemberEnvironmentFault  MemberVerdict = "environment_fault"
)

// CombinedMemberInput describes one task participating in a combined verification run.
type CombinedMemberInput struct {
	TaskID           string                     `json:"task_id"`
	Attempt          int                        `json:"attempt,omitempty"`
	Isolated         IsolatedVerificationStatus `json:"isolated"`
	FailureSignature string                     `json:"failure_signature,omitempty"`
}

// CombinedVerificationInput captures baseline, joint, and isolated evidence for R05 attribution.
type CombinedVerificationInput struct {
	BatchID               string                  `json:"batch_id,omitempty"`
	Baseline              BaselineStatus          `json:"baseline"`
	Joint                 JointVerificationStatus `json:"joint"`
	JointFailureSignature string                  `json:"joint_failure_signature,omitempty"`
	EnvironmentFault      bool                    `json:"environment_fault,omitempty"`
	EnvironmentReason     string                  `json:"environment_reason,omitempty"`
	Members               []CombinedMemberInput   `json:"members"`
}

// CombinedMemberResult records whether a member is eligible for scoring or penalty.
type CombinedMemberResult struct {
	TaskID          string                     `json:"task_id"`
	Attempt         int                        `json:"attempt,omitempty"`
	Isolated        IsolatedVerificationStatus `json:"isolated"`
	Verdict         MemberVerdict              `json:"verdict"`
	ScoreEligible   bool                       `json:"score_eligible"`
	Penalize        bool                       `json:"penalize"`
	ReproducedJoint bool                       `json:"reproduced_joint"`
	Reason          string                     `json:"reason"`
}

// CombinedVerificationResult is the full R05 attribution output for a combined verification batch.
type CombinedVerificationResult struct {
	BatchID             string                  `json:"batch_id,omitempty"`
	Baseline            BaselineStatus          `json:"baseline"`
	Joint               JointVerificationStatus `json:"joint"`
	Outcome             CombinedOutcome         `json:"outcome"`
	GroupFailed         bool                    `json:"group_failed"`
	BaselineFailed      bool                    `json:"baseline_failed"`
	EnvironmentFault    bool                    `json:"environment_fault"`
	InteractionFailure  bool                    `json:"interaction_failure"`
	AttributedTaskIDs   []string                `json:"attributed_task_ids,omitempty"`
	ExoneratedTaskIDs   []string                `json:"exonerated_task_ids,omitempty"`
	UnattributedTaskIDs []string                `json:"unattributed_task_ids,omitempty"`
	Members             []CombinedMemberResult  `json:"members"`
	Reason              string                  `json:"reason"`
}

// EvaluateCombinedVerification performs evidence-based attribution for combined verification (R05):
//   - Baseline failure never penalizes any member.
//   - Shared environment failure never penalizes any member.
//   - When joint verification fails on a passing baseline, only members with matching
//     independent reproduction are scored/penalized.
//   - When fault cannot be isolated, only group failure is recorded and no member is penalized.
func EvaluateCombinedVerification(in CombinedVerificationInput) CombinedVerificationResult {
	baseline := normalizeBaselineStatus(in.Baseline)
	joint := normalizeJointStatus(in.Joint)
	members := deduplicateCombinedMembers(in.Members)

	res := CombinedVerificationResult{
		BatchID:  in.BatchID,
		Baseline: baseline,
		Joint:    joint,
		Outcome:  CombinedUnknown,
		Members:  make([]CombinedMemberResult, 0, len(members)),
	}

	if len(members) == 0 {
		res.Reason = "no_members"
		return res
	}

	if baseline == BaselineFailed {
		res.Outcome = CombinedBaselineFailed
		res.BaselineFailed = true
		res.Reason = "baseline_failed"
		for _, m := range members {
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:   m.TaskID,
				Attempt:  m.Attempt,
				Isolated: m.Isolated,
				Verdict:  MemberBaselineFailed,
				Reason:   "baseline_failed",
			})
			res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
		}
		return res
	}

	if in.EnvironmentFault {
		reason := in.EnvironmentReason
		if reason == "" {
			reason = "environment_fault"
		}
		res.Outcome = CombinedEnvironmentFault
		res.EnvironmentFault = true
		res.Reason = reason
		for _, m := range members {
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:   m.TaskID,
				Attempt:  m.Attempt,
				Isolated: m.Isolated,
				Verdict:  MemberEnvironmentFault,
				Reason:   reason,
			})
			res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
		}
		return res
	}

	switch joint {
	case JointUnknown:
		res.Outcome = CombinedUnknown
		res.Reason = "joint_status_unknown"
		for _, m := range members {
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:   m.TaskID,
				Attempt:  m.Attempt,
				Isolated: m.Isolated,
				Verdict:  MemberUnknown,
				Reason:   "joint_status_unknown",
			})
			res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
		}
		return res

	case JointPassed:
		res.Outcome = CombinedPassed
		res.Reason = "joint_passed"
		for _, m := range members {
			if m.Isolated == IsolatedFailed || m.Isolated == IsolatedFlaky {
				res.Members = append(res.Members, CombinedMemberResult{
					TaskID:   m.TaskID,
					Attempt:  m.Attempt,
					Isolated: m.Isolated,
					Verdict:  MemberUnattributed,
					Reason:   "contradicting_isolated_result",
				})
				res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
				continue
			}
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:        m.TaskID,
				Attempt:       m.Attempt,
				Isolated:      m.Isolated,
				Verdict:       MemberPassed,
				ScoreEligible: true,
				Reason:        "joint_passed",
			})
		}
		return res
	}

	// Joint verification failed.
	res.GroupFailed = true
	if baseline != BaselinePassed {
		res.Outcome = CombinedBaselineUnknown
		res.Reason = "baseline_unknown"
		for _, m := range members {
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:   m.TaskID,
				Attempt:  m.Attempt,
				Isolated: m.Isolated,
				Verdict:  MemberUnattributed,
				Reason:   "baseline_unknown",
			})
			res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
		}
		return res
	}

	reproduced := make([]bool, len(members))
	sigMismatch := make([]bool, len(members))
	reproducedCount := 0
	allIsolatedPassed := true
	for i, m := range members {
		if m.Isolated != IsolatedPassed {
			allIsolatedPassed = false
		}
		if m.Isolated == IsolatedFailed {
			if in.JointFailureSignature != "" && m.FailureSignature != "" && m.FailureSignature != in.JointFailureSignature {
				sigMismatch[i] = true
				continue
			}
			reproduced[i] = true
			reproducedCount++
		}
	}

	if reproducedCount > 0 {
		res.Outcome = CombinedAttributed
		res.Reason = "isolated_reproduction_attributed"
		for i, m := range members {
			if reproduced[i] {
				res.Members = append(res.Members, CombinedMemberResult{
					TaskID:          m.TaskID,
					Attempt:         m.Attempt,
					Isolated:        m.Isolated,
					Verdict:         MemberAttributedFailure,
					ScoreEligible:   true,
					Penalize:        true,
					ReproducedJoint: true,
					Reason:          "independent_reproduction",
				})
				res.AttributedTaskIDs = append(res.AttributedTaskIDs, m.TaskID)
				continue
			}
			if m.Isolated == IsolatedPassed {
				res.Members = append(res.Members, CombinedMemberResult{
					TaskID:   m.TaskID,
					Attempt:  m.Attempt,
					Isolated: m.Isolated,
					Verdict:  MemberExonerated,
					Reason:   "independent_pass_exonerated",
				})
				res.ExoneratedTaskIDs = append(res.ExoneratedTaskIDs, m.TaskID)
				continue
			}
			reason := "not_independently_reproduced"
			if sigMismatch[i] {
				reason = "failure_signature_mismatch"
			} else if m.Isolated == IsolatedEnvFailed {
				reason = "isolated_env_failed"
			} else if m.Isolated == IsolatedFlaky {
				reason = "isolated_flaky"
			}
			res.Members = append(res.Members, CombinedMemberResult{
				TaskID:   m.TaskID,
				Attempt:  m.Attempt,
				Isolated: m.Isolated,
				Verdict:  MemberUnattributed,
				Reason:   reason,
			})
			res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
		}
		return res
	}

	if len(members) == 1 && members[0].Isolated == IsolatedUnknown {
		m := members[0]
		res.Outcome = CombinedAttributed
		res.Reason = "single_member_on_passing_baseline"
		res.Members = append(res.Members, CombinedMemberResult{
			TaskID:          m.TaskID,
			Attempt:         m.Attempt,
			Isolated:        m.Isolated,
			Verdict:         MemberAttributedFailure,
			ScoreEligible:   true,
			Penalize:        true,
			ReproducedJoint: true,
			Reason:          "single_member_on_passing_baseline",
		})
		res.AttributedTaskIDs = append(res.AttributedTaskIDs, m.TaskID)
		return res
	}

	res.Outcome = CombinedGroupFailed
	if len(members) > 1 && allIsolatedPassed {
		res.InteractionFailure = true
		res.Reason = "interaction_failure_unattributed"
	} else {
		res.Reason = "group_failure_unattributed"
	}
	for i, m := range members {
		reason := res.Reason
		if sigMismatch[i] {
			reason = "failure_signature_mismatch"
		}
		res.Members = append(res.Members, CombinedMemberResult{
			TaskID:   m.TaskID,
			Attempt:  m.Attempt,
			Isolated: m.Isolated,
			Verdict:  MemberGroupFailureOnly,
			Reason:   reason,
		})
		res.UnattributedTaskIDs = append(res.UnattributedTaskIDs, m.TaskID)
	}
	return res
}

// CombinedVerificationRecords converts definitive member verdicts into VerificationRecords.
// Unattributed, group-only, baseline-failed, and environment-fault members produce no record.
func CombinedVerificationRecords(res CombinedVerificationResult, recordedAt time.Time, version int) map[string]VerificationRecord {
	out := make(map[string]VerificationRecord)
	for _, m := range res.Members {
		if m.TaskID == "" {
			continue
		}
		switch m.Verdict {
		case MemberPassed, MemberExonerated:
			out[m.TaskID] = VerificationRecord{
				Status:     VerificationPassed,
				Evidence:   DeliveryEvidenceIndependentTest,
				Attempt:    m.Attempt,
				Version:    version,
				RecordedAt: recordedAt,
			}.Normalized()
		case MemberAttributedFailure:
			out[m.TaskID] = VerificationRecord{
				Status:     VerificationFailed,
				Evidence:   DeliveryEvidenceFailed,
				Attempt:    m.Attempt,
				Version:    version,
				RecordedAt: recordedAt,
			}.Normalized()
		}
	}
	return out
}

func normalizeExecutionStatus(s ExecutionStatus) ExecutionStatus {
	switch s {
	case ExecutionSucceeded, ExecutionFailed, ExecutionCanceled, ExecutionIncomplete, ExecutionUnknown:
		return s
	default:
		return ExecutionUnknown
	}
}

func normalizeDeliveryEvidence(e DeliveryEvidence) DeliveryEvidence {
	switch e {
	case DeliveryEvidenceUnknown,
		DeliveryEvidenceGenerated,
		DeliveryEvidenceUnverified,
		DeliveryEvidenceSuperseded,
		DeliveryEvidenceHumanAccepted,
		DeliveryEvidenceIndependentTest,
		DeliveryEvidenceFailed:
		return e
	default:
		return DeliveryEvidenceUnknown
	}
}

func normalizeBaselineStatus(s BaselineStatus) BaselineStatus {
	switch s {
	case BaselinePassed, BaselineFailed, BaselineUnknown:
		return s
	default:
		return BaselineUnknown
	}
}

func normalizeJointStatus(s JointVerificationStatus) JointVerificationStatus {
	switch s {
	case JointPassed, JointFailed, JointUnknown:
		return s
	default:
		return JointUnknown
	}
}

func normalizeIsolatedStatus(s IsolatedVerificationStatus) IsolatedVerificationStatus {
	switch s {
	case IsolatedPassed, IsolatedFailed, IsolatedEnvFailed, IsolatedFlaky, IsolatedUnknown:
		return s
	default:
		return IsolatedUnknown
	}
}

func deduplicateDeliveries(deliveries []Delivery) []Delivery {
	if len(deliveries) == 0 {
		return nil
	}
	byID := make(map[string]int, len(deliveries))
	out := make([]Delivery, 0, len(deliveries))
	for _, raw := range deliveries {
		d := raw.Normalized()
		if d.TaskID == "" {
			out = append(out, d)
			continue
		}
		if idx, exists := byID[d.TaskID]; exists {
			out[idx] = mergeDelivery(out[idx], d)
			continue
		}
		byID[d.TaskID] = len(out)
		out = append(out, d)
	}
	return out
}

func mergeDelivery(cur, inc Delivery) Delivery {
	out := cur
	if inc.Kind != "" {
		out.Kind = inc.Kind
	}
	if inc.Complexity != "" {
		out.Complexity = inc.Complexity
	}
	if inc.Model != "" {
		out.Model = inc.Model
	}
	if inc.Tool != "" {
		out.Tool = inc.Tool
	}
	if out.CreatedAt.IsZero() || (!inc.CreatedAt.IsZero() && inc.CreatedAt.Before(out.CreatedAt)) {
		out.CreatedAt = inc.CreatedAt
	}
	if out.FirstAttemptAt.IsZero() || (!inc.FirstAttemptAt.IsZero() && inc.FirstAttemptAt.Before(out.FirstAttemptAt)) {
		out.FirstAttemptAt = inc.FirstAttemptAt
	}
	if out.ExecutionFinishedAt.IsZero() || (!inc.ExecutionFinishedAt.IsZero() && inc.ExecutionFinishedAt.After(out.ExecutionFinishedAt)) {
		out.ExecutionFinishedAt = inc.ExecutionFinishedAt
	}
	if inc.Execution != ExecutionUnknown {
		if out.Execution == ExecutionUnknown || out.Execution == ExecutionIncomplete || inc.Execution != ExecutionIncomplete {
			out.Execution = inc.Execution
		}
	}
	if isVerificationNewer(out.FirstVerification, inc.FirstVerification) {
		out.FirstVerification = inc.FirstVerification
		if !inc.FirstVerifiedAt.IsZero() {
			out.FirstVerifiedAt = inc.FirstVerifiedAt
		} else if !inc.FirstVerification.RecordedAt.IsZero() {
			out.FirstVerifiedAt = inc.FirstVerification.RecordedAt
		}
	} else if out.FirstVerifiedAt.IsZero() && !inc.FirstVerifiedAt.IsZero() {
		out.FirstVerifiedAt = inc.FirstVerifiedAt
	}
	if isVerificationNewer(out.FinalDelivery, inc.FinalDelivery) {
		out.FinalDelivery = inc.FinalDelivery
		if !inc.FinalizedAt.IsZero() {
			out.FinalizedAt = inc.FinalizedAt
		} else if !inc.FinalDelivery.RecordedAt.IsZero() {
			out.FinalizedAt = inc.FinalDelivery.RecordedAt
		}
	} else if out.FinalizedAt.IsZero() && !inc.FinalizedAt.IsZero() {
		out.FinalizedAt = inc.FinalizedAt
	}
	out.Attempts = maxInt(out.Attempts, inc.Attempts)
	out.Reworks = maxInt(out.Reworks, inc.Reworks)
	out.Waits = WaitBreakdown{
		Queue:        maxDuration(out.Waits.Queue, inc.Waits.Queue),
		Preflight:    maxDuration(out.Waits.Preflight, inc.Waits.Preflight),
		Execution:    maxDuration(out.Waits.Execution, inc.Waits.Execution),
		RetryBackoff: maxDuration(out.Waits.RetryBackoff, inc.Waits.RetryBackoff),
		Verification: maxDuration(out.Waits.Verification, inc.Waits.Verification),
		Other:        maxDuration(out.Waits.Other, inc.Waits.Other),
	}
	if inc.Quota.Known {
		if !out.Quota.Known || inc.Quota.Units >= out.Quota.Units {
			out.Quota = inc.Quota
		}
	}
	return out.Normalized()
}

func isVerificationNewer(cur, inc VerificationRecord) bool {
	c := cur.Normalized()
	n := inc.Normalized()
	if n.Status == VerificationUnknown && n.Evidence == DeliveryEvidenceUnknown {
		return false
	}
	if c.Status == VerificationUnknown && c.Evidence == DeliveryEvidenceUnknown {
		return true
	}
	if n.Version != c.Version {
		return n.Version > c.Version
	}
	if n.Attempt != c.Attempt {
		return n.Attempt > c.Attempt
	}
	return n.RecordedAt.After(c.RecordedAt)
}

func recordVerificationCount(s *VerificationSummary, rec VerificationRecord) {
	n := rec.Normalized()
	switch n.Status {
	case VerificationPassed:
		s.Passed++
		switch n.Evidence {
		case DeliveryEvidenceHumanAccepted:
			s.HumanAccepted++
		case DeliveryEvidenceIndependentTest:
			s.IndependentTestPassed++
		}
	case VerificationFailed:
		s.Failed++
	case VerificationGenerated:
		s.GeneratedOnly++
	case VerificationUnverified:
		s.Unverified++
	case VerificationSuperseded:
		s.Superseded++
	case VerificationCanceled:
		s.Canceled++
	case VerificationIncomplete:
		s.Incomplete++
	default:
		s.Unknown++
	}
}

func finalizeVerificationSummary(s *VerificationSummary) {
	s.DefinitiveCount = s.Passed + s.Failed
	if s.DefinitiveCount > 0 {
		s.HasPassRate = true
		s.PassRate = float64(s.Passed) / float64(s.DefinitiveCount)
	}
	if s.TotalTasks > 0 {
		s.UnknownRate = float64(s.Unknown) / float64(s.TotalTasks)
		s.Coverage = float64(s.DefinitiveCount) / float64(s.TotalTasks)
	}
}

func computeLatencySummary(durations []time.Duration, totalEligible int) LatencySummary {
	s := LatencySummary{
		SampleCount:   len(durations),
		TotalEligible: totalEligible,
	}
	if totalEligible > 0 {
		s.Coverage = float64(len(durations)) / float64(totalEligible)
	}
	if len(durations) == 0 {
		return s
	}
	sorted := make([]time.Duration, len(durations))
	copy(sorted, durations)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	s.Min = sorted[0]
	s.Max = sorted[len(sorted)-1]
	s.Mean = sum / time.Duration(len(sorted))
	s.P50 = deliveryPercentile(sorted, 0.50)
	s.P95 = deliveryPercentile(sorted, 0.95)
	return s
}

func deliveryPercentile(sorted []time.Duration, p float64) time.Duration {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

func finalizeWaitSummary(w WaitSummary) WaitSummary {
	if w.TotalTasks > 0 {
		w.Coverage = float64(w.SampleCount) / float64(w.TotalTasks)
	}
	if w.SampleCount > 0 {
		n := time.Duration(w.SampleCount)
		w.Mean = WaitBreakdown{
			Queue:        w.Total.Queue / n,
			Preflight:    w.Total.Preflight / n,
			Execution:    w.Total.Execution / n,
			RetryBackoff: w.Total.RetryBackoff / n,
			Verification: w.Total.Verification / n,
			Other:        w.Total.Other / n,
		}
	}
	return w
}

func computeQuotaSummary(quotas []QuotaUsage) QuotaSummary {
	s := QuotaSummary{
		TotalSamples: len(quotas),
	}
	for _, raw := range quotas {
		q := raw.Normalized()
		if !q.Known {
			s.UnknownSamples++
			continue
		}
		s.KnownSamples++
		s.TotalUnits += q.Units
		s.TotalTokens += q.Tokens
	}
	if s.TotalSamples > 0 {
		s.Coverage = float64(s.KnownSamples) / float64(s.TotalSamples)
	}
	if s.KnownSamples > 0 {
		s.HasAvg = true
		s.AvgUnits = s.TotalUnits / float64(s.KnownSamples)
	}
	return s
}

func computeThroughputSummary(deliveries []Delivery, window ObservationWindow) ThroughputSummary {
	var out ThroughputSummary
	if !window.Start.IsZero() && !window.End.IsZero() {
		if !window.End.After(window.Start) {
			return out
		}
		out.WallClock = window.End.Sub(window.Start)
		for _, d := range deliveries {
			if !d.FinalDelivery.IsPassed() {
				continue
			}
			fin := d.FinalDeliveryTime()
			if fin.IsZero() || fin.Before(window.Start) || fin.After(window.End) {
				continue
			}
			out.QualifiedTasks++
		}
	} else if window.Duration > 0 {
		out.WallClock = window.Duration
		for _, d := range deliveries {
			if d.FinalDelivery.IsPassed() {
				out.QualifiedTasks++
			}
		}
	} else {
		var earliest, latest time.Time
		for _, d := range deliveries {
			if !d.CreatedAt.IsZero() && (earliest.IsZero() || d.CreatedAt.Before(earliest)) {
				earliest = d.CreatedAt
			}
			fin := d.FinalDeliveryTime()
			if !fin.IsZero() && (latest.IsZero() || fin.After(latest)) {
				latest = fin
			}
			if d.FinalDelivery.IsPassed() {
				out.QualifiedTasks++
			}
		}
		if !earliest.IsZero() && !latest.IsZero() && latest.After(earliest) {
			out.WallClock = latest.Sub(earliest)
		}
	}

	if out.WallClock > 0 {
		out.HasThroughput = true
		out.TasksPerHour = float64(out.QualifiedTasks) / out.WallClock.Hours()
		out.TasksPerMinute = float64(out.QualifiedTasks) / out.WallClock.Minutes()
	}
	return out
}

func deduplicateCombinedMembers(members []CombinedMemberInput) []CombinedMemberInput {
	if len(members) == 0 {
		return nil
	}
	byID := make(map[string]int, len(members))
	out := make([]CombinedMemberInput, 0, len(members))
	for _, raw := range members {
		m := raw
		m.Isolated = normalizeIsolatedStatus(m.Isolated)
		if m.Attempt < 0 {
			m.Attempt = 0
		}
		if m.TaskID == "" {
			continue
		}
		if idx, exists := byID[m.TaskID]; exists {
			cur := out[idx]
			cur.Attempt = maxInt(cur.Attempt, m.Attempt)
			if (cur.Isolated == IsolatedPassed && m.Isolated == IsolatedFailed) ||
				(cur.Isolated == IsolatedFailed && m.Isolated == IsolatedPassed) {
				cur.Isolated = IsolatedFlaky
			} else if cur.Isolated == IsolatedUnknown && m.Isolated != IsolatedUnknown {
				cur.Isolated = m.Isolated
			} else if m.Isolated == IsolatedFlaky {
				cur.Isolated = IsolatedFlaky
			}
			if cur.FailureSignature == "" && m.FailureSignature != "" {
				cur.FailureSignature = m.FailureSignature
			}
			out[idx] = cur
			continue
		}
		byID[m.TaskID] = len(out)
		out = append(out, m)
	}
	return out
}

func nonEmptyOrUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func clampNonNegativeDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

func maxInt(a, b int) int {
	if a >= b {
		return a
	}
	return b
}

func maxDuration(a, b time.Duration) time.Duration {
	if a >= b {
		return a
	}
	return b
}
