package assessment

import (
	"math"
	"sort"
	"time"
)

// QualityKey identifies an isolated comparable quality bucket.
type QualityKey struct {
	Tool      string
	ModelTier string
	TaskKind  string
	Condition string
}

// Sample represents a single task execution and verification observation.
type Sample struct {
	Group         QualityKey
	ProjectID     string
	TaskID        string
	Attempt       int
	VerifyVersion int
	TemplateID    string
	FaultID       string
	At            time.Time
	Eligible      bool
	Unknown       bool
	Passed        bool
}

// Options configures quality windows and statistical significance thresholds.
// Zero-valued fields fall back to DefaultOptions.
type Options struct {
	RecentTaskLimit          int
	ShortWindow              time.Duration
	BaselineWindow           time.Duration
	MinShortSamples          int
	MinBaselineSamples       int
	MinFailureRate           float64
	MinFailureRateDelta      float64
	SignificanceAlpha        float64
	AllowSingleProjectGlobal bool
}

// DefaultOptions returns the R09 replay thresholds from the design specification.
func DefaultOptions() Options {
	return Options{
		RecentTaskLimit:     10,
		ShortWindow:         24 * time.Hour,
		BaselineWindow:      30 * 24 * time.Hour,
		MinShortSamples:     10,
		MinBaselineSamples:  10,
		MinFailureRate:      0.40,
		MinFailureRateDelta: 0.10,
		SignificanceAlpha:   0.05,
	}
}

// QualityReason explains the evaluation outcome for observability and shadow diagnostics.
type QualityReason string

const (
	ReasonHealthy                     QualityReason = "healthy"
	ReasonInsufficientShortSamples    QualityReason = "insufficient_short_samples"
	ReasonBelowFailureThreshold       QualityReason = "below_failure_threshold"
	ReasonInsufficientBaseline        QualityReason = "insufficient_baseline"
	ReasonNotStatisticallySignificant QualityReason = "not_statistically_significant"
	ReasonSingleProjectIsolated       QualityReason = "single_project_isolated"
	ReasonDegraded                    QualityReason = "degraded"
)

// WindowStats summarizes task-deduplicated quality metrics within a window.
type WindowStats struct {
	TotalTasks       int
	PassedTasks      int
	FailedTasks      int
	FirstPassedTasks int
	UnknownTasks     int
	ObservedTasks    int
	DedupedAttempts  int
	DedupedFailures  int
	FailureRate      float64
	FinalPassRate    float64
	FirstPassRate    float64
	UnknownRate      float64
}

// GroupAssessment holds long-term baseline, short-term windows, and trigger verdict.
type GroupAssessment struct {
	ProjectID       string
	Group           QualityKey
	Baseline        WindowStats
	Short24h        WindowStats
	Recent          WindowStats
	FailureDelta    float64
	PValue          float64
	FailingProjects int
	IsolatedProject string
	ObserveOnly     bool
	Triggered       bool
	QualityReason   QualityReason
}

// Report contains deterministic global and per-project group assessments.
type Report struct {
	Global   []GroupAssessment
	Projects []GroupAssessment
}

// Decision returns the effective assessment for projectID and group.
// A triggered global degradation applies across projects; otherwise the project's
// own assessment is preferred, falling back to the global assessment.
func (r Report) Decision(projectID string, group QualityKey) (GroupAssessment, bool) {
	var globalMatch GroupAssessment
	hasGlobal := false
	for _, g := range r.Global {
		if g.Group == group {
			globalMatch = g
			hasGlobal = true
			if g.Triggered {
				return g, true
			}
			break
		}
	}
	if projectID != "" {
		for _, p := range r.Projects {
			if p.ProjectID == projectID && p.Group == group {
				return p, true
			}
		}
	}
	if hasGlobal {
		return globalMatch, true
	}
	return GroupAssessment{}, false
}

type indexedSample struct {
	Sample
	seq int
}

type taskKind uint8

const (
	taskScored taskKind = iota + 1
	taskUnknown
	taskObserved
)

type canonicalTask struct {
	kind            taskKind
	projectID       string
	taskID          string
	templateID      string
	faultID         string
	at              time.Time
	seq             int
	firstPassed     bool
	finalPassed     bool
	dedupedAttempts int
}

type projectGroupKey struct {
	projectID string
	group     QualityKey
}

type taskIdentity struct {
	projectID string
	taskID    string
}

// Evaluate groups samples, deduplicates tasks and correlated template/fault failures,
// separates the 30-day historical baseline from the 24-hour and recent-N short windows,
// and judges statistically significant degradation without spreading single-project faults.
func Evaluate(samples []Sample, now time.Time, opts ...Options) Report {
	if len(samples) == 0 {
		return Report{}
	}
	cfg := resolveOptions(opts)

	byGlobal := make(map[QualityKey][]indexedSample)
	globalKeys := make([]QualityKey, 0)
	byProject := make(map[projectGroupKey][]indexedSample)
	projectKeys := make([]projectGroupKey, 0)

	for i, s := range samples {
		idx := indexedSample{Sample: s, seq: i}
		if _, ok := byGlobal[s.Group]; !ok {
			globalKeys = append(globalKeys, s.Group)
		}
		byGlobal[s.Group] = append(byGlobal[s.Group], idx)

		if s.ProjectID != "" {
			pg := projectGroupKey{projectID: s.ProjectID, group: s.Group}
			if _, ok := byProject[pg]; !ok {
				projectKeys = append(projectKeys, pg)
			}
			byProject[pg] = append(byProject[pg], idx)
		}
	}

	sort.Slice(globalKeys, func(i, j int) bool {
		return lessGroupKey(globalKeys[i], globalKeys[j])
	})
	sort.Slice(projectKeys, func(i, j int) bool {
		if projectKeys[i].projectID != projectKeys[j].projectID {
			return projectKeys[i].projectID < projectKeys[j].projectID
		}
		return lessGroupKey(projectKeys[i].group, projectKeys[j].group)
	})

	report := Report{
		Global:   make([]GroupAssessment, 0, len(globalKeys)),
		Projects: make([]GroupAssessment, 0, len(projectKeys)),
	}
	for _, gk := range globalKeys {
		report.Global = append(report.Global, evaluateScope("", gk, byGlobal[gk], now, cfg, true))
	}
	for _, pk := range projectKeys {
		report.Projects = append(report.Projects, evaluateScope(pk.projectID, pk.group, byProject[pk], now, cfg, false))
	}
	local := map[QualityKey][]string{}
	for _, p := range report.Projects {
		if p.Triggered {
			local[p.Group] = append(local[p.Group], p.ProjectID)
		}
	}
	for i, g := range report.Global {
		if ids := local[g.Group]; !g.Triggered && len(ids) == 1 {
			g.QualityReason = ReasonSingleProjectIsolated
			g.IsolatedProject = ids[0]
			g.ObserveOnly = true
			report.Global[i] = g
		}
	}
	return report
}

func resolveOptions(opts []Options) Options {
	cfg := DefaultOptions()
	if len(opts) == 0 {
		return cfg
	}
	o := opts[0]
	if o.RecentTaskLimit > 0 {
		cfg.RecentTaskLimit = o.RecentTaskLimit
	}
	if o.ShortWindow > 0 {
		cfg.ShortWindow = o.ShortWindow
	}
	if o.BaselineWindow > 0 {
		cfg.BaselineWindow = o.BaselineWindow
	}
	if o.MinShortSamples > 0 {
		cfg.MinShortSamples = o.MinShortSamples
	}
	if o.MinBaselineSamples > 0 {
		cfg.MinBaselineSamples = o.MinBaselineSamples
	}
	if o.MinFailureRate > 0 {
		cfg.MinFailureRate = o.MinFailureRate
	}
	if o.MinFailureRateDelta > 0 {
		cfg.MinFailureRateDelta = o.MinFailureRateDelta
	}
	if o.SignificanceAlpha > 0 {
		cfg.SignificanceAlpha = o.SignificanceAlpha
	}
	cfg.AllowSingleProjectGlobal = o.AllowSingleProjectGlobal
	return cfg
}

func lessGroupKey(a, b QualityKey) bool {
	if a.Tool != b.Tool {
		return a.Tool < b.Tool
	}
	if a.ModelTier != b.ModelTier {
		return a.ModelTier < b.ModelTier
	}
	if a.TaskKind != b.TaskKind {
		return a.TaskKind < b.TaskKind
	}
	return a.Condition < b.Condition
}

func evaluateScope(projectID string, group QualityKey, raw []indexedSample, now time.Time, cfg Options, isGlobal bool) GroupAssessment {
	horizonStart := now.Add(-cfg.BaselineWindow)
	shortStart := now.Add(-cfg.ShortWindow)

	byTask := make(map[taskIdentity][]indexedSample)
	taskOrder := make([]taskIdentity, 0)
	for _, s := range raw {
		if s.TaskID == "" || s.At.IsZero() || s.At.After(now) || s.At.Before(horizonStart) {
			continue
		}
		tid := taskIdentity{projectID: s.ProjectID, taskID: s.TaskID}
		if _, ok := byTask[tid]; !ok {
			taskOrder = append(taskOrder, tid)
		}
		byTask[tid] = append(byTask[tid], s)
	}

	var baseTasks []canonicalTask
	var shortTasks []canonicalTask
	for _, tid := range taskOrder {
		ct := reduceTask(byTask[tid])
		if !ct.at.Before(shortStart) {
			shortTasks = append(shortTasks, ct)
		} else {
			baseTasks = append(baseTasks, ct)
		}
	}

	sortCanonicalTasks(baseTasks)
	sortCanonicalTasks(shortTasks)

	baseStats, _ := buildWindow(baseTasks)
	shortStats, shortKept, shortStartIdx := buildShortWindows(shortTasks, cfg.RecentTaskLimit)
	recentStats, recentKept := shortStats, shortKept
	if shortStartIdx > 0 {
		recentStats, recentKept = buildWindow(shortTasks[shortStartIdx:])
	}

	out := GroupAssessment{
		ProjectID: projectID,
		Group:     group,
		Baseline:  baseStats,
		Short24h:  shortStats,
		Recent:    recentStats,
		PValue:    1.0,
	}

	if shortStats.TotalTasks < cfg.MinShortSamples {
		out.ObserveOnly = shortStats.FailedTasks > 0
		out.QualityReason = ReasonInsufficientShortSamples
		return out
	}

	const eps = 1e-12
	out.FailureDelta = recentStats.FailureRate - baseStats.FailureRate
	if baseStats.TotalTasks > 0 {
		out.PValue = fisherExactOneSided(
			recentStats.FailedTasks, recentStats.TotalTasks,
			baseStats.FailedTasks, baseStats.TotalTasks,
		)
	}

	if recentStats.FailedTasks == 0 {
		out.QualityReason = ReasonHealthy
		return out
	}
	if recentStats.FailureRate+eps < cfg.MinFailureRate {
		out.ObserveOnly = true
		out.QualityReason = ReasonBelowFailureThreshold
		return out
	}
	if baseStats.TotalTasks < cfg.MinBaselineSamples {
		out.ObserveOnly = true
		out.QualityReason = ReasonInsufficientBaseline
		return out
	}

	best := evaluateCandidate(recentStats, recentKept, baseStats, cfg, isGlobal)
	if shortStats.TotalTasks > recentStats.TotalTasks && shortStats.FailureRate+eps >= cfg.MinFailureRate {
		alt := evaluateCandidate(shortStats, shortKept, baseStats, cfg, isGlobal)
		if betterCandidate(alt, best) {
			best = alt
		}
	}

	out.FailureDelta = best.delta
	out.PValue = best.pValue
	out.FailingProjects = best.degradedProjects

	if !best.significant {
		out.ObserveOnly = true
		out.QualityReason = ReasonNotStatisticallySignificant
		return out
	}
	if best.isolated {
		out.ObserveOnly = true
		out.IsolatedProject = best.singleProject
		out.QualityReason = ReasonSingleProjectIsolated
		return out
	}

	out.Triggered = true
	out.QualityReason = ReasonDegraded
	return out
}

type candidateEval struct {
	delta            float64
	pValue           float64
	significant      bool
	isolated         bool
	triggered        bool
	degradedProjects int
	singleProject    string
}

func evaluateCandidate(short WindowStats, tasks []canonicalTask, base WindowStats, cfg Options, isGlobal bool) candidateEval {
	const eps = 1e-12
	delta := short.FailureRate - base.FailureRate
	pVal := fisherExactOneSided(short.FailedTasks, short.TotalTasks, base.FailedTasks, base.TotalTasks)
	sig := delta+eps >= cfg.MinFailureRateDelta && pVal <= cfg.SignificanceAlpha
	degProjs, singleProj, hasUnscoped := analyzeProjectSpread(tasks, base.FailureRate)
	isolated := isGlobal && !cfg.AllowSingleProjectGlobal && !hasUnscoped && degProjs <= 1
	return candidateEval{
		delta:            delta,
		pValue:           pVal,
		significant:      sig,
		isolated:         isolated,
		triggered:        sig && !isolated,
		degradedProjects: degProjs,
		singleProject:    singleProj,
	}
}

func betterCandidate(cand, cur candidateEval) bool {
	if cand.triggered != cur.triggered {
		return cand.triggered
	}
	if cand.significant != cur.significant {
		return cand.significant
	}
	return cand.pValue < cur.pValue
}

func reduceTask(records []indexedSample) canonicalTask {
	byAttempt := make(map[int]indexedSample, len(records))
	for _, r := range records {
		existing, ok := byAttempt[r.Attempt]
		if !ok || newerVersion(r, existing) {
			byAttempt[r.Attempt] = r
		}
	}

	attempts := make([]indexedSample, 0, len(byAttempt))
	for _, r := range byAttempt {
		attempts = append(attempts, r)
	}
	sort.Slice(attempts, func(i, j int) bool {
		a, b := attempts[i], attempts[j]
		if a.Attempt > 0 && b.Attempt > 0 && a.Attempt != b.Attempt {
			return a.Attempt < b.Attempt
		}
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.Attempt != b.Attempt {
			return a.Attempt < b.Attempt
		}
		return a.seq < b.seq
	})

	var scored []indexedSample
	for _, r := range attempts {
		if r.Eligible && !r.Unknown {
			scored = append(scored, r)
		}
	}

	deduped := len(records) - 1
	if len(scored) > 0 {
		first := scored[0]
		final := scored[len(scored)-1]
		return canonicalTask{
			kind:            taskScored,
			projectID:       final.ProjectID,
			taskID:          final.TaskID,
			templateID:      final.TemplateID,
			faultID:         final.FaultID,
			at:              final.At,
			seq:             final.seq,
			firstPassed:     first.Passed,
			finalPassed:     final.Passed,
			dedupedAttempts: deduped,
		}
	}

	last := attempts[len(attempts)-1]
	kind := taskObserved
	if last.Unknown {
		kind = taskUnknown
	}
	return canonicalTask{
		kind:            kind,
		projectID:       last.ProjectID,
		taskID:          last.TaskID,
		at:              last.At,
		seq:             last.seq,
		dedupedAttempts: deduped,
	}
}

func newerVersion(cand, cur indexedSample) bool {
	if cand.VerifyVersion != cur.VerifyVersion {
		return cand.VerifyVersion > cur.VerifyVersion
	}
	if !cand.At.Equal(cur.At) {
		return cand.At.After(cur.At)
	}
	return cand.seq > cur.seq
}

func sortCanonicalTasks(tasks []canonicalTask) {
	sort.Slice(tasks, func(i, j int) bool {
		if !tasks[i].at.Equal(tasks[j].at) {
			return tasks[i].at.Before(tasks[j].at)
		}
		return tasks[i].seq < tasks[j].seq
	})
}

func buildShortWindows(tasks []canonicalTask, recentLimit int) (WindowStats, []canonicalTask, int) {
	stats, kept, keptIndices := buildWindowIndexed(tasks)
	if recentLimit <= 0 || len(kept) <= recentLimit {
		return stats, kept, 0
	}
	startIdx := keptIndices[len(keptIndices)-recentLimit]
	return stats, kept, startIdx
}

func buildWindow(tasks []canonicalTask) (WindowStats, []canonicalTask) {
	stats, kept, _ := buildWindowIndexed(tasks)
	return stats, kept
}

func buildWindowIndexed(tasks []canonicalTask) (WindowStats, []canonicalTask, []int) {
	var stats WindowStats
	if len(tasks) == 0 {
		return stats, nil, nil
	}

	collapsed := make([]bool, len(tasks))
	seenTpl := make(map[string]bool)
	seenFault := make(map[string]bool)

	for i := len(tasks) - 1; i >= 0; i-- {
		t := tasks[i]
		stats.DedupedAttempts += t.dedupedAttempts
		switch t.kind {
		case taskUnknown:
			stats.UnknownTasks++
		case taskObserved:
			stats.ObservedTasks++
		case taskScored:
			if !t.finalPassed {
				dupTpl := t.templateID != "" && seenTpl[t.templateID]
				dupFault := t.faultID != "" && seenFault[t.faultID]
				if dupTpl || dupFault {
					collapsed[i] = true
					stats.DedupedFailures++
					continue
				}
				if t.templateID != "" {
					seenTpl[t.templateID] = true
				}
				if t.faultID != "" {
					seenFault[t.faultID] = true
				}
			}
		}
	}

	kept := make([]canonicalTask, 0, len(tasks))
	keptIndices := make([]int, 0, len(tasks))
	for i, t := range tasks {
		if t.kind != taskScored || collapsed[i] {
			continue
		}
		stats.TotalTasks++
		if t.finalPassed {
			stats.PassedTasks++
		} else {
			stats.FailedTasks++
		}
		if t.firstPassed {
			stats.FirstPassedTasks++
		}
		kept = append(kept, t)
		keptIndices = append(keptIndices, i)
	}

	if stats.TotalTasks > 0 {
		total := float64(stats.TotalTasks)
		stats.FailureRate = float64(stats.FailedTasks) / total
		stats.FinalPassRate = float64(stats.PassedTasks) / total
		stats.FirstPassRate = float64(stats.FirstPassedTasks) / total
	}
	if denom := stats.TotalTasks + stats.UnknownTasks; denom > 0 {
		stats.UnknownRate = float64(stats.UnknownTasks) / float64(denom)
	}
	return stats, kept, keptIndices
}

func analyzeProjectSpread(tasks []canonicalTask, baseFailureRate float64) (int, string, bool) {
	type counts struct {
		total  int
		failed int
	}
	byProj := make(map[string]counts)
	hasUnscopedFailure := false
	for _, t := range tasks {
		if t.projectID == "" {
			if !t.finalPassed {
				hasUnscopedFailure = true
			}
			continue
		}
		c := byProj[t.projectID]
		c.total++
		if !t.finalPassed {
			c.failed++
		}
		byProj[t.projectID] = c
	}
	degraded := 0
	single := ""
	for pid, c := range byProj {
		if c.failed > 0 && float64(c.failed)/float64(c.total) > baseFailureRate {
			degraded++
			single = pid
		}
	}
	if degraded != 1 {
		single = ""
	}
	return degraded, single, hasUnscopedFailure
}

// fisherExactOneSided returns P(X >= f1) under H0: p_short <= p_base
// where X ~ Hypergeometric(N = n1+n0, K = f1+f0, n = n1).
func fisherExactOneSided(f1, n1, f0, n0 int) float64 {
	if n1 <= 0 || n0 <= 0 || f1 <= 0 {
		return 1.0
	}
	p1 := float64(f1) / float64(n1)
	p0 := float64(f0) / float64(n0)
	if p1 <= p0 {
		return 1.0
	}

	totalN := n1 + n0
	totalK := f1 + f0
	minX := 0
	if totalK-n0 > minX {
		minX = totalK - n0
	}
	if f1 <= minX {
		return 1.0
	}
	maxX := n1
	if totalK < maxX {
		maxX = totalK
	}

	if maxX-f1 > 50000 {
		pPool := float64(totalK) / float64(totalN)
		se := math.Sqrt(pPool * (1.0 - pPool) * (1.0/float64(n1) + 1.0/float64(n0)))
		if se == 0 {
			return 1.0
		}
		z := (p1 - p0) / se
		return 0.5 * math.Erfc(z/math.Sqrt2)
	}

	lnDenom := lnChoose(totalN, totalK)
	sum := 0.0
	for x := f1; x <= maxX; x++ {
		lnProb := lnChoose(n1, x) + lnChoose(n0, totalK-x) - lnDenom
		sum += math.Exp(lnProb)
	}
	if sum > 1.0 {
		return 1.0
	}
	return sum
}

func lnChoose(n, k int) float64 {
	if k < 0 || k > n {
		return math.Inf(-1)
	}
	if k == 0 || k == n {
		return 0
	}
	lnN, _ := math.Lgamma(float64(n + 1))
	lnK, _ := math.Lgamma(float64(k + 1))
	lnNK, _ := math.Lgamma(float64(n - k + 1))
	return lnN - lnK - lnNK
}
