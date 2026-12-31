package breaker

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

const (
	SnapshotVersion = 1
	floatEps        = 1e-9
	defaultEventCap = 128
)

var ErrInvalidSnapshot = errors.New("breaker: invalid or unsupported snapshot")

type Kind string

const (
	KindAvailability Kind = "availability"
	KindQuality      Kind = "quality"
)

type Mode string

const (
	ModeEnforce Mode = "enforce"
	ModeShadow  Mode = "shadow"
)

type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

type Verdict uint8

const (
	VerdictUnknown Verdict = iota
	VerdictPass
	VerdictFail
	VerdictCancel
)

type Key struct {
	Kind  Kind   `json:"kind"`
	Scope string `json:"scope"`
}

func (k Key) Valid() bool {
	if k.Scope == "" {
		return false
	}
	return k.Kind == KindAvailability || k.Kind == KindQuality
}

func (k Key) String() string {
	if k.Kind == "" {
		return k.Scope
	}
	return string(k.Kind) + ":" + k.Scope
}

func normalizeKey(k Key) Key {
	if k.Kind == "" {
		k.Kind = KindAvailability
	}
	return k
}

func ScopeNetwork(channel string) Key {
	if channel == "" {
		channel = "global"
	}
	return Key{Kind: KindAvailability, Scope: "network:" + channel}
}

func ScopeChannel(tool string) Key {
	return Key{Kind: KindAvailability, Scope: "channel:" + tool}
}

func ScopeQuotaGroup(tool, group string) Key {
	return Key{Kind: KindAvailability, Scope: "quota:" + tool + ":" + group}
}

func ScopeModel(tool, model string) Key {
	return Key{Kind: KindAvailability, Scope: "model:" + tool + ":" + model}
}

func ScopeQuality(tool, modelTier, taskKind, condition string) Key {
	s := "model:" + tool + ":" + modelTier + ":" + taskKind
	if condition != "" {
		s += ":" + condition
	}
	return Key{Kind: KindQuality, Scope: s}
}

type Config struct {
	Kind                    Kind
	Mode                    Mode
	Window                  time.Duration
	Cooldown                time.Duration
	MaxCooldown             time.Duration
	BackoffFactor           float64
	ProbeTimeout            time.Duration
	RecoverSuccesses        int
	AllowedCauses           []string
	RequireComparable       bool
	AllowExplicitOverride   bool
	RespectRetryAfter       bool
	SameCauseThreshold      int
	WindowSize              int
	MinSamples              int
	FailureRateThreshold    float64
	SameCauseRatioThreshold float64
	RequireBaseline         bool
	BaselineWindow          time.Duration
	MinBaselineSamples      int
	MinBaselineDelta        float64
	MaxHistory              int
}

func LegacyOutageConfig() Config {
	return Config{
		Kind:               KindAvailability,
		Mode:               ModeEnforce,
		Window:             30 * time.Second,
		Cooldown:           60 * time.Second,
		MaxCooldown:        60 * time.Second,
		BackoffFactor:      1.0,
		ProbeTimeout:       0,
		RecoverSuccesses:   1,
		AllowedCauses:      []string{"network_unavailable", "network_timeout", "rate_limited"},
		SameCauseThreshold: 3,
	}
}

func DefaultAvailabilityConfig() Config {
	return Config{
		Kind:               KindAvailability,
		Mode:               ModeEnforce,
		Window:             30 * time.Second,
		Cooldown:           60 * time.Second,
		MaxCooldown:        30 * time.Minute,
		BackoffFactor:      2.0,
		ProbeTimeout:       2 * time.Minute,
		RecoverSuccesses:   1,
		RespectRetryAfter:  true,
		SameCauseThreshold: 3,
	}
}

func CandidateAvailabilityConfig() Config {
	return Config{
		Kind:                    KindAvailability,
		Mode:                    ModeEnforce,
		Window:                  30 * time.Second,
		Cooldown:                60 * time.Second,
		MaxCooldown:             30 * time.Minute,
		BackoffFactor:           2.0,
		ProbeTimeout:            2 * time.Minute,
		RecoverSuccesses:        1,
		RespectRetryAfter:       true,
		WindowSize:              10,
		MinSamples:              5,
		SameCauseRatioThreshold: 0.60,
		MaxHistory:              64,
	}
}

func DefaultQualityConfig() Config {
	return Config{
		Kind:                  KindQuality,
		Mode:                  ModeShadow,
		Window:                24 * time.Hour,
		Cooldown:              30 * time.Minute,
		MaxCooldown:           6 * time.Hour,
		BackoffFactor:         2.0,
		ProbeTimeout:          30 * time.Minute,
		RecoverSuccesses:      3,
		RequireComparable:     true,
		AllowExplicitOverride: true,
		WindowSize:            10,
		MinSamples:            10,
		FailureRateThreshold:  0.40,
		RequireBaseline:       true,
		BaselineWindow:        30 * 24 * time.Hour,
		MinBaselineSamples:    10,
		MinBaselineDelta:      0.15,
		MaxHistory:            128,
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Kind == "" {
		cfg.Kind = KindAvailability
	}
	if cfg.Mode == "" {
		if cfg.Kind == KindQuality {
			cfg.Mode = ModeShadow
		} else {
			cfg.Mode = ModeEnforce
		}
	}
	if cfg.Window <= 0 {
		if cfg.Kind == KindQuality {
			cfg.Window = 24 * time.Hour
		} else {
			cfg.Window = 30 * time.Second
		}
	}
	if cfg.Cooldown <= 0 {
		if cfg.Kind == KindQuality {
			cfg.Cooldown = 30 * time.Minute
		} else {
			cfg.Cooldown = 60 * time.Second
		}
	}
	if cfg.MaxCooldown < cfg.Cooldown {
		cfg.MaxCooldown = cfg.Cooldown
	}
	if cfg.BackoffFactor < 1.0 {
		cfg.BackoffFactor = 1.0
	}
	if cfg.RecoverSuccesses < 1 {
		cfg.RecoverSuccesses = 1
	}
	if cfg.RequireBaseline && cfg.BaselineWindow <= 0 {
		cfg.BaselineWindow = 30 * 24 * time.Hour
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = 128
	}
	if len(cfg.AllowedCauses) > 0 {
		cp := make([]string, len(cfg.AllowedCauses))
		copy(cp, cfg.AllowedCauses)
		cfg.AllowedCauses = cp
	}
	return cfg
}

type Request struct {
	TaskID     string
	AttemptID  string
	Explicit   bool
	Comparable bool
}

type Permit struct {
	Key       Key
	TaskID    string
	AttemptID string
	OpenGen   uint64
	LeaseID   uint64
	Allowed   bool
	Probe     bool
	Shadow    bool
	Issued    bool
}

type Baseline struct {
	Samples     int
	FailureRate float64
}

type Outcome struct {
	Verdict       Verdict
	Cause         string
	TaskID        string
	AttemptID     string
	VerifyVersion string
	RetryAfter    time.Duration
	TripImmediate bool
	Baseline      *Baseline
}

type Decision struct {
	Key              Key
	Mode             Mode
	State            State
	Allowed          bool
	Probe            bool
	ShadowWouldBlock bool
	Overridden       bool
	Reason           string
	Warning          string
	RetryAfter       time.Duration
	Until            time.Time
	OpenGen          uint64
	BackoffStep      int
	RecoverCount     int
	RecoverNeed      int
	TrafficRatio     float64
	LastCause        string
}

type Snapshot struct {
	Version int            `json:"version"`
	SavedAt time.Time      `json:"saved_at"`
	Gates   []GateSnapshot `json:"gates"`
}

type GateSnapshot struct {
	Key             Key      `json:"key"`
	Open            bool     `json:"open"`
	OpenGen         uint64   `json:"open_gen"`
	RemainingMillis int64    `json:"remaining_ms"`
	BackoffStep     int      `json:"backoff_step"`
	RecoverCount    int      `json:"recover_count"`
	RecoverTasks    []string `json:"recover_tasks,omitempty"`
	LastCause       string   `json:"last_cause,omitempty"`
}

type hitSlot struct {
	id string
	at time.Time
}

type sampleEntry struct {
	id     string
	at     time.Time
	failed bool
	cause  string
}

type eventKey struct {
	task    string
	attempt string
	version string
}

type Gate struct {
	mu           sync.Mutex
	key          Key
	cfg          Config
	allowedSet   map[string]struct{}
	hits         map[string][]hitSlot
	samples      []sampleEntry
	shortStart   int
	open         bool
	openGen      uint64
	until        time.Time
	probing      bool
	probeID      string
	activeLease  uint64
	nextLease    uint64
	leaseUntil   time.Time
	backoffStep  int
	recoverCount int
	recoverTasks map[string]struct{}
	lastCause    string
	lastNow      time.Time
	seenSet      map[eventKey]struct{}
	seenRing     []eventKey
	seenIdx      int
}

func NewGate(cfg Config) *Gate {
	norm := normalizeConfig(cfg)
	g := &Gate{
		key:        Key{Kind: norm.Kind, Scope: "default"},
		cfg:        norm,
		shortStart: -1,
	}
	if len(norm.AllowedCauses) > 0 {
		g.allowedSet = make(map[string]struct{}, len(norm.AllowedCauses))
		for _, c := range norm.AllowedCauses {
			g.allowedSet[c] = struct{}{}
		}
	}
	return g
}

func NewOutageGate() *Gate {
	return NewGate(LegacyOutageConfig())
}

func (g *Gate) SetMode(mode Mode) {
	if g == nil || (mode != ModeEnforce && mode != ModeShadow) {
		return
	}
	g.mu.Lock()
	g.cfg.Mode = mode
	g.mu.Unlock()
}

func (g *Gate) Mode() Mode {
	if g == nil {
		return ModeEnforce
	}
	g.mu.Lock()
	m := g.cfg.Mode
	g.mu.Unlock()
	return m
}

func (g *Gate) Peek(now time.Time) Decision {
	if g == nil {
		return Decision{Mode: ModeEnforce, State: StateClosed, Allowed: true, RecoverNeed: 1, TrafficRatio: 1.0}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, d := g.evaluateLocked(Request{Comparable: true}, false, now)
	return d
}

func (g *Gate) Check(req Request, now time.Time) Decision {
	if g == nil {
		return Decision{Mode: ModeEnforce, State: StateClosed, Allowed: true, RecoverNeed: 1, TrafficRatio: 1.0}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, d := g.evaluateLocked(req, false, now)
	return d
}

func (g *Gate) TryAcquire(req Request, now time.Time) (Permit, Decision) {
	if g == nil {
		return Permit{TaskID: req.TaskID, AttemptID: req.AttemptID, Allowed: true, Issued: true},
			Decision{Mode: ModeEnforce, State: StateClosed, Allowed: true, RecoverNeed: 1, TrafficRatio: 1.0}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.evaluateLocked(req, true, now)
}

func (g *Gate) Release(permit Permit, now time.Time) {
	if g == nil || !permit.Probe {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.adjustClockLocked(now)
	if g.open && g.probing && permit.OpenGen == g.openGen && permit.LeaseID != 0 && permit.LeaseID == g.activeLease {
		g.clearProbeLocked()
	}
}

func (g *Gate) Finish(permit Permit, outcome Outcome, now time.Time) Decision {
	if g == nil {
		return Decision{Mode: ModeEnforce, State: StateClosed, Allowed: true, RecoverNeed: 1, TrafficRatio: 1.0}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.finishLocked(permit, outcome, now)
}

func (g *Gate) Record(taskID string, outcome Outcome, now time.Time) Decision {
	if outcome.TaskID == "" {
		outcome.TaskID = taskID
	}
	return g.Finish(Permit{Key: g.key, TaskID: taskID}, outcome, now)
}

func (g *Gate) Reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.resetLocked()
	g.mu.Unlock()
}

func (g *Gate) Allow(now time.Time) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.adjustClockLocked(now)
	g.expireProbeIfStaleLocked(now)
	if !g.open {
		return true
	}
	return !now.Before(g.until) && !g.probing
}

func (g *Gate) Start(id string, now time.Time) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.adjustClockLocked(now)
	g.expireProbeIfStaleLocked(now)
	if !g.open || now.Before(g.until) || g.probing {
		return false
	}
	g.nextLease++
	g.probing = true
	g.activeLease = g.nextLease
	g.probeID = id
	if g.cfg.ProbeTimeout > 0 {
		g.leaseUntil = now.Add(g.cfg.ProbeTimeout)
	} else {
		g.leaseUntil = time.Time{}
	}
	return true
}

func (g *Gate) FinishCode(id, code string, now time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var out Outcome
	if code == "" {
		out = Outcome{Verdict: VerdictPass, TaskID: id}
	} else {
		out = Outcome{Verdict: VerdictFail, Cause: code, TaskID: id}
	}
	if g.open {
		if !g.probing || g.probeID != id {
			return
		}
		p := Permit{
			Key:     g.key,
			TaskID:  id,
			OpenGen: g.openGen,
			LeaseID: g.activeLease,
			Probe:   true,
			Issued:  true,
		}
		g.finishLocked(p, out, now)
		return
	}
	if code == "" && g.cfg.MinSamples == 0 {
		return
	}
	g.finishLocked(Permit{Key: g.key, TaskID: id}, out, now)
}

func (g *Gate) ExportSnapshot(now time.Time) GateSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.adjustClockLocked(now)
	g.expireProbeIfStaleLocked(now)
	var remMs int64
	if g.open && now.Before(g.until) {
		rem := g.until.Sub(now)
		if rem > g.cfg.MaxCooldown {
			rem = g.cfg.MaxCooldown
		}
		if rem > 0 {
			remMs = rem.Milliseconds()
			if remMs == 0 {
				remMs = 1
			}
		}
	}
	var tasks []string
	if len(g.recoverTasks) > 0 {
		tasks = make([]string, 0, len(g.recoverTasks))
		for id := range g.recoverTasks {
			tasks = append(tasks, id)
		}
	}
	return GateSnapshot{
		Key:             g.key,
		Open:            g.open,
		OpenGen:         g.openGen,
		RemainingMillis: remMs,
		BackoffStep:     g.backoffStep,
		RecoverCount:    g.recoverCount,
		RecoverTasks:    tasks,
		LastCause:       g.lastCause,
	}
}

func (g *Gate) RestoreSnapshot(gs GateSnapshot, savedAt, now time.Time) error {
	if gs.RemainingMillis > (24*time.Hour).Milliseconds() || gs.BackoffStep > 1024 {
		g.Reset()
		return ErrInvalidSnapshot
	}
	if gs.RemainingMillis < 0 || gs.BackoffStep < 0 || gs.RecoverCount < 0 {
		g.Reset()
		return ErrInvalidSnapshot
	}
	if !gs.Open && (gs.RemainingMillis > 0 || gs.RecoverCount > 0) {
		g.Reset()
		return ErrInvalidSnapshot
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resetLocked()
	if gs.Key.Scope != "" {
		g.key = gs.Key
	}
	g.open = gs.Open
	g.openGen = gs.OpenGen
	if g.open && g.openGen == 0 {
		g.openGen = 1
	}
	g.backoffStep = gs.BackoffStep
	g.lastCause = gs.LastCause
	g.lastNow = now
	if g.open {
		rem := time.Duration(gs.RemainingMillis) * time.Millisecond
		if rem > g.cfg.MaxCooldown {
			rem = g.cfg.MaxCooldown
		}
		if !savedAt.IsZero() && now.After(savedAt) {
			elapsed := now.Sub(savedAt)
			if elapsed >= rem {
				rem = 0
			} else {
				rem -= elapsed
			}
		}
		if rem > 0 {
			g.until = now.Add(rem)
		} else {
			g.until = now
		}
		rc := gs.RecoverCount
		if rc >= g.cfg.RecoverSuccesses {
			rc = g.cfg.RecoverSuccesses - 1
		}
		g.recoverCount = rc
		if len(gs.RecoverTasks) > 0 && rc > 0 {
			g.recoverTasks = make(map[string]struct{}, rc)
			for _, id := range gs.RecoverTasks {
				if id != "" && len(g.recoverTasks) < rc {
					g.recoverTasks[id] = struct{}{}
				}
			}
		}
	}
	return nil
}

func (g *Gate) resetLocked() {
	g.hits = nil
	g.samples = nil
	g.shortStart = -1
	g.open = false
	g.openGen = 0
	g.until = time.Time{}
	g.clearProbeLocked()
	g.backoffStep = 0
	g.recoverCount = 0
	g.recoverTasks = nil
	g.lastCause = ""
	g.lastNow = time.Time{}
	g.seenSet = nil
	g.seenRing = nil
	g.seenIdx = 0
}

func (g *Gate) clearProbeLocked() {
	g.probing = false
	g.probeID = ""
	g.activeLease = 0
	g.leaseUntil = time.Time{}
}

func (g *Gate) adjustClockLocked(now time.Time) {
	if now.IsZero() {
		return
	}
	if !g.lastNow.IsZero() && now.Before(g.lastNow) {
		if g.open && !g.until.IsZero() {
			if rem := g.until.Sub(now); rem > g.cfg.MaxCooldown {
				g.until = now.Add(g.cfg.MaxCooldown)
			}
		}
		if g.probing && !g.leaseUntil.IsZero() && g.cfg.ProbeTimeout > 0 {
			if rem := g.leaseUntil.Sub(now); rem > g.cfg.ProbeTimeout {
				g.leaseUntil = now.Add(g.cfg.ProbeTimeout)
			}
		}
	}
	g.lastNow = now
}

func (g *Gate) expireProbeIfStaleLocked(now time.Time) {
	if g.probing && g.cfg.ProbeTimeout > 0 && !g.leaseUntil.IsZero() && !now.Before(g.leaseUntil) {
		g.clearProbeLocked()
	}
}

func (g *Gate) isAllowedCauseLocked(cause string) bool {
	if cause == "" {
		return false
	}
	if len(g.allowedSet) == 0 {
		return true
	}
	_, ok := g.allowedSet[cause]
	return ok
}

func (g *Gate) hasRecoveredTaskLocked(taskID string) bool {
	if taskID == "" || len(g.recoverTasks) == 0 {
		return false
	}
	_, ok := g.recoverTasks[taskID]
	return ok
}

func (g *Gate) hasSeenEventLocked(ek eventKey) bool {
	if g.seenSet == nil {
		return false
	}
	_, ok := g.seenSet[ek]
	return ok
}

func (g *Gate) markSeenEventLocked(ek eventKey) {
	if g.seenSet == nil {
		g.seenSet = make(map[eventKey]struct{}, defaultEventCap)
		g.seenRing = make([]eventKey, 0, defaultEventCap)
	}
	if _, ok := g.seenSet[ek]; ok {
		return
	}
	if len(g.seenRing) < defaultEventCap {
		g.seenRing = append(g.seenRing, ek)
	} else {
		old := g.seenRing[g.seenIdx]
		delete(g.seenSet, old)
		g.seenRing[g.seenIdx] = ek
		g.seenIdx = (g.seenIdx + 1) % defaultEventCap
	}
	g.seenSet[ek] = struct{}{}
}

func (g *Gate) evaluateLocked(req Request, consumeProbe bool, now time.Time) (Permit, Decision) {
	g.adjustClockLocked(now)
	g.expireProbeIfStaleLocked(now)
	d := Decision{
		Key:          g.key,
		Mode:         g.cfg.Mode,
		OpenGen:      g.openGen,
		BackoffStep:  g.backoffStep,
		RecoverCount: g.recoverCount,
		RecoverNeed:  g.cfg.RecoverSuccesses,
		LastCause:    g.lastCause,
	}
	shadow := g.cfg.Mode == ModeShadow
	if !g.open {
		d.State = StateClosed
		d.Allowed = true
		d.TrafficRatio = 1.0
		return Permit{
			Key:       g.key,
			TaskID:    req.TaskID,
			AttemptID: req.AttemptID,
			OpenGen:   g.openGen,
			Allowed:   true,
			Shadow:    shadow,
			Issued:    consumeProbe,
		}, d
	}
	if now.Before(g.until) {
		d.State = StateOpen
		d.Until = g.until
		d.RetryAfter = g.until.Sub(now)
		d.TrafficRatio = 0.0
		if req.Explicit && g.cfg.AllowExplicitOverride {
			d.Allowed = true
			d.Overridden = true
			d.Reason = "explicit_override"
			d.Warning = "explicit selection overrides quality breaker"
			return Permit{
				Key:       g.key,
				TaskID:    req.TaskID,
				AttemptID: req.AttemptID,
				OpenGen:   g.openGen,
				Allowed:   true,
				Shadow:    shadow,
				Issued:    consumeProbe,
			}, d
		}
		if shadow {
			d.Allowed = true
			d.ShadowWouldBlock = true
			d.Reason = "shadow_open"
			d.Warning = "shadow breaker open"
			return Permit{
				Key:       g.key,
				TaskID:    req.TaskID,
				AttemptID: req.AttemptID,
				OpenGen:   g.openGen,
				Allowed:   true,
				Shadow:    true,
				Issued:    consumeProbe,
			}, d
		}
		d.Allowed = false
		d.Reason = "breaker_open"
		d.Warning = "breaker open"
		return Permit{
			Key:       g.key,
			TaskID:    req.TaskID,
			AttemptID: req.AttemptID,
			OpenGen:   g.openGen,
			Allowed:   false,
			Issued:    consumeProbe,
		}, d
	}

	d.State = StateHalfOpen
	d.TrafficRatio = float64(g.recoverCount+1) / float64(g.cfg.RecoverSuccesses+1)
	blockReason := ""
	if g.probing {
		blockReason = "probe_busy"
	} else if g.cfg.RequireComparable && !req.Comparable {
		blockReason = "probe_not_comparable"
	} else if req.TaskID != "" && g.hasRecoveredTaskLocked(req.TaskID) {
		blockReason = "probe_duplicate_task"
	}
	if blockReason == "" {
		d.Allowed = true
		p := Permit{
			Key:       g.key,
			TaskID:    req.TaskID,
			AttemptID: req.AttemptID,
			OpenGen:   g.openGen,
			Allowed:   true,
			Shadow:    shadow,
			Issued:    consumeProbe,
		}
		if consumeProbe {
			g.nextLease++
			g.probing = true
			g.activeLease = g.nextLease
			if req.AttemptID != "" {
				g.probeID = req.AttemptID
			} else {
				g.probeID = req.TaskID
			}
			if g.cfg.ProbeTimeout > 0 {
				g.leaseUntil = now.Add(g.cfg.ProbeTimeout)
			} else {
				g.leaseUntil = time.Time{}
			}
			p.Probe = true
			p.LeaseID = g.activeLease
			d.Probe = true
		}
		return p, d
	}
	if req.Explicit && g.cfg.AllowExplicitOverride {
		d.Allowed = true
		d.Overridden = true
		d.Reason = "explicit_override"
		d.Warning = "explicit selection overrides half-open quality breaker"
		return Permit{
			Key:       g.key,
			TaskID:    req.TaskID,
			AttemptID: req.AttemptID,
			OpenGen:   g.openGen,
			Allowed:   true,
			Shadow:    shadow,
			Issued:    consumeProbe,
		}, d
	}
	if shadow {
		d.Allowed = true
		d.ShadowWouldBlock = true
		d.Reason = "shadow_" + blockReason
		d.Warning = "shadow breaker half-open: " + blockReason
		return Permit{
			Key:       g.key,
			TaskID:    req.TaskID,
			AttemptID: req.AttemptID,
			OpenGen:   g.openGen,
			Allowed:   true,
			Shadow:    true,
			Issued:    consumeProbe,
		}, d
	}
	d.Allowed = false
	d.Reason = blockReason
	d.Warning = "breaker half-open: " + blockReason
	return Permit{
		Key:       g.key,
		TaskID:    req.TaskID,
		AttemptID: req.AttemptID,
		OpenGen:   g.openGen,
		Allowed:   false,
		Issued:    consumeProbe,
	}, d
}

func (g *Gate) peekDecisionLocked(now time.Time) Decision {
	_, d := g.evaluateLocked(Request{Comparable: true}, false, now)
	return d
}

func (g *Gate) computeCooldownLocked(step int, retryAfter time.Duration) time.Duration {
	if g.cfg.RespectRetryAfter && retryAfter > 0 {
		if retryAfter > g.cfg.MaxCooldown {
			return g.cfg.MaxCooldown
		}
		return retryAfter
	}
	cd := g.cfg.Cooldown
	if step > 0 && g.cfg.BackoffFactor > 1.0 {
		cur := float64(cd)
		maxF := float64(g.cfg.MaxCooldown)
		for i := 0; i < step; i++ {
			cur *= g.cfg.BackoffFactor
			if cur >= maxF {
				return g.cfg.MaxCooldown
			}
		}
		cd = time.Duration(cur)
	}
	if cd > g.cfg.MaxCooldown {
		return g.cfg.MaxCooldown
	}
	return cd
}

func (g *Gate) tripOpenLocked(cause string, retryAfter time.Duration, now time.Time, trimShortWindow bool) {
	g.open = true
	g.openGen++
	g.backoffStep = 0
	g.recoverCount = 0
	g.recoverTasks = nil
	g.lastCause = cause
	g.clearProbeLocked()
	g.hits = nil
	if trimShortWindow && g.shortStart >= 0 && g.shortStart <= len(g.samples) {
		g.samples = g.samples[:g.shortStart]
		g.shortStart = -1
	}
	g.until = now.Add(g.computeCooldownLocked(0, retryAfter))
}

func (g *Gate) finishLocked(permit Permit, outcome Outcome, now time.Time) Decision {
	g.adjustClockLocked(now)
	g.expireProbeIfStaleLocked(now)
	taskID := permit.TaskID
	if taskID == "" {
		taskID = outcome.TaskID
	}
	attemptID := permit.AttemptID
	if attemptID == "" {
		attemptID = outcome.AttemptID
	}
	hasEventID := attemptID != "" || outcome.VerifyVersion != ""
	ek := eventKey{task: taskID, attempt: attemptID, version: outcome.VerifyVersion}
	if hasEventID && g.hasSeenEventLocked(ek) {
		return g.peekDecisionLocked(now)
	}
	verdict := outcome.Verdict
	if verdict == VerdictFail && !g.isAllowedCauseLocked(outcome.Cause) {
		verdict = VerdictUnknown
	}
	// Only an explicit provider throttle (never a stale probe receipt)
	if g.open && !permit.Issued && g.cfg.Kind == KindAvailability && outcome.TripImmediate && outcome.RetryAfter > 0 && verdict == VerdictFail && outcome.Cause == "rate_limited" {
		if now.Add(outcome.RetryAfter).After(g.until) {
			g.tripOpenLocked(outcome.Cause, outcome.RetryAfter, now, false)
		}
		return g.peekDecisionLocked(now)
	}
	if g.open {
		matchesProbe := g.probing && permit.Probe && permit.OpenGen == g.openGen && permit.LeaseID != 0 && permit.LeaseID == g.activeLease
		if !matchesProbe {
			return g.peekDecisionLocked(now)
		}
		if hasEventID {
			g.markSeenEventLocked(ek)
		}
		g.clearProbeLocked()
		switch verdict {
		case VerdictPass:
			if taskID != "" {
				if g.hasRecoveredTaskLocked(taskID) {
					return g.peekDecisionLocked(now)
				}
				if g.recoverTasks == nil {
					g.recoverTasks = make(map[string]struct{}, g.cfg.RecoverSuccesses)
				}
				g.recoverTasks[taskID] = struct{}{}
			}
			g.recoverCount++
			if g.recoverCount >= g.cfg.RecoverSuccesses {
				g.open = false
				g.until = time.Time{}
				g.backoffStep = 0
				g.recoverCount = 0
				g.recoverTasks = nil
				g.lastCause = ""
				g.hits = nil
			}
		case VerdictFail:
			g.openGen++
			g.backoffStep++
			g.recoverCount = 0
			g.recoverTasks = nil
			g.lastCause = outcome.Cause
			g.until = now.Add(g.computeCooldownLocked(g.backoffStep, outcome.RetryAfter))
		}
		return g.peekDecisionLocked(now)
	}

	if permit.Issued && permit.OpenGen != g.openGen {
		return g.peekDecisionLocked(now)
	}
	if hasEventID {
		g.markSeenEventLocked(ek)
	}
	if verdict == VerdictUnknown || verdict == VerdictCancel {
		return g.peekDecisionLocked(now)
	}
	if verdict == VerdictFail && outcome.TripImmediate {
		g.tripOpenLocked(outcome.Cause, outcome.RetryAfter, now, false)
		return g.peekDecisionLocked(now)
	}
	if verdict == VerdictFail && g.cfg.SameCauseThreshold > 0 {
		if g.recordSameCauseHitLocked(taskID, outcome.Cause, now) {
			g.tripOpenLocked(outcome.Cause, outcome.RetryAfter, now, false)
			return g.peekDecisionLocked(now)
		}
	}
	if g.cfg.MinSamples > 0 && (g.cfg.FailureRateThreshold > 0 || g.cfg.SameCauseRatioThreshold > 0) {
		tripped, tripCause := g.recordSampleAndCheckRatioLocked(taskID, verdict == VerdictFail, outcome.Cause, outcome.Baseline, now)
		if tripped {
			if tripCause == "" {
				tripCause = outcome.Cause
			}
			g.tripOpenLocked(tripCause, outcome.RetryAfter, now, true)
			return g.peekDecisionLocked(now)
		}
	}
	return g.peekDecisionLocked(now)
}

func (g *Gate) recordSameCauseHitLocked(taskID, cause string, now time.Time) bool {
	k := g.cfg.SameCauseThreshold
	if k <= 1 {
		return true
	}
	if g.hits == nil {
		g.hits = make(map[string][]hitSlot)
	}
	for c, list := range g.hits {
		keep := list[:0]
		for _, h := range list {
			if now.Sub(h.at) <= g.cfg.Window {
				keep = append(keep, h)
			}
		}
		if len(keep) == 0 {
			delete(g.hits, c)
		} else {
			g.hits[c] = keep
		}
	}
	list := g.hits[cause]
	if taskID != "" {
		for i := range list {
			if list[i].id == taskID {
				if now.After(list[i].at) {
					list[i].at = now
				}
				g.hits[cause] = list
				return false
			}
		}
	}
	if len(list) < k-1 {
		g.hits[cause] = append(list, hitSlot{id: taskID, at: now})
		return false
	}
	earliest, latest := now, now
	oldestIdx := 0
	for i := range list {
		if list[i].at.Before(earliest) {
			earliest = list[i].at
		}
		if list[i].at.After(latest) {
			latest = list[i].at
		}
		if list[i].at.Before(list[oldestIdx].at) {
			oldestIdx = i
		}
	}
	if latest.Sub(earliest) <= g.cfg.Window {
		return true
	}
	if now.After(earliest) {
		list[oldestIdx] = hitSlot{id: taskID, at: now}
		g.hits[cause] = list
	}
	return false
}

func (g *Gate) insertSampleOrderedLocked(entry sampleEntry) {
	n := len(g.samples)
	if n == 0 || !entry.at.Before(g.samples[n-1].at) {
		g.samples = append(g.samples, entry)
		return
	}
	g.samples = append(g.samples, entry)
	for i := n; i > 0 && g.samples[i].at.Before(g.samples[i-1].at); i-- {
		g.samples[i], g.samples[i-1] = g.samples[i-1], g.samples[i]
	}
}

func (g *Gate) recordSampleAndCheckRatioLocked(taskID string, failed bool, cause string, extBase *Baseline, now time.Time) (bool, string) {
	retention := g.cfg.Window
	if g.cfg.RequireBaseline && g.cfg.BaselineWindow > retention {
		retention = g.cfg.BaselineWindow
	}
	if retention > 0 && len(g.samples) > 0 {
		keep := g.samples[:0]
		for _, s := range g.samples {
			if now.Sub(s.at) <= retention {
				keep = append(keep, s)
			}
		}
		g.samples = keep
	}
	entry := sampleEntry{id: taskID, at: now, failed: failed, cause: cause}
	updated := false
	if taskID != "" {
		for i := range g.samples {
			if g.samples[i].id == taskID {
				if !now.Before(g.samples[i].at) {
					g.samples = append(g.samples[:i], g.samples[i+1:]...)
					g.insertSampleOrderedLocked(entry)
				} else {
					g.samples[i].failed = failed
					g.samples[i].cause = cause
				}
				updated = true
				break
			}
		}
	}
	if !updated {
		g.insertSampleOrderedLocked(entry)
		if len(g.samples) > g.cfg.MaxHistory {
			drop := len(g.samples) - g.cfg.MaxHistory
			g.samples = append([]sampleEntry(nil), g.samples[drop:]...)
		}
	}

	shortStart := len(g.samples)
	for shortStart > 0 {
		if g.cfg.Window > 0 && now.Sub(g.samples[shortStart-1].at) > g.cfg.Window {
			break
		}
		shortStart--
	}
	if g.cfg.WindowSize > 0 && len(g.samples)-shortStart > g.cfg.WindowSize {
		shortStart = len(g.samples) - g.cfg.WindowSize
	}
	g.shortStart = shortStart
	short := g.samples[shortStart:]
	if len(short) < g.cfg.MinSamples {
		return false, ""
	}

	fails := 0
	var topCause string
	topCauseCount := 0
	var causeCounts map[string]int
	for _, s := range short {
		if !s.failed {
			continue
		}
		fails++
		if s.cause != "" {
			if causeCounts == nil {
				causeCounts = make(map[string]int, 4)
			}
			causeCounts[s.cause]++
			if causeCounts[s.cause] > topCauseCount {
				topCauseCount = causeCounts[s.cause]
				topCause = s.cause
			}
		}
	}
	failRate := float64(fails) / float64(len(short))
	topCauseRatio := float64(topCauseCount) / float64(len(short))
	if g.cfg.FailureRateThreshold > 0 && failRate+floatEps < g.cfg.FailureRateThreshold {
		return false, ""
	}
	if g.cfg.SameCauseRatioThreshold > 0 && topCauseRatio+floatEps < g.cfg.SameCauseRatioThreshold {
		return false, ""
	}
	if g.cfg.RequireBaseline {
		var baseSamples int
		var baseRate float64
		if extBase != nil {
			baseSamples = extBase.Samples
			baseRate = extBase.FailureRate
		} else {
			baseSlice := g.samples[:shortStart]
			baseSamples = len(baseSlice)
			if baseSamples > 0 {
				baseFails := 0
				for _, s := range baseSlice {
					if s.failed {
						baseFails++
					}
				}
				baseRate = float64(baseFails) / float64(baseSamples)
			}
		}
		if baseSamples < g.cfg.MinBaselineSamples {
			return false, ""
		}
		if (failRate-baseRate)+floatEps < g.cfg.MinBaselineDelta {
			return false, ""
		}
	}
	if topCause == "" {
		topCause = "quality_degraded"
	}
	return true, topCause
}

type Breaker struct {
	mu         sync.RWMutex
	availCfg   Config
	qualityCfg Config
	customCfgs map[Key]Config
	gates      map[Key]*Gate
}

func New(availCfg, qualityCfg Config) *Breaker {
	availCfg.Kind = KindAvailability
	qualityCfg.Kind = KindQuality
	return &Breaker{
		availCfg:   normalizeConfig(availCfg),
		qualityCfg: normalizeConfig(qualityCfg),
		customCfgs: make(map[Key]Config),
		gates:      make(map[Key]*Gate),
	}
}

func NewDefault() *Breaker {
	return New(DefaultAvailabilityConfig(), DefaultQualityConfig())
}

func (b *Breaker) configForLocked(key Key) Config {
	if cfg, ok := b.customCfgs[key]; ok {
		return cfg
	}
	if key.Kind == KindQuality {
		return b.qualityCfg
	}
	return b.availCfg
}

func (b *Breaker) lookupGate(key Key) (*Gate, Config) {
	b.mu.RLock()
	g := b.gates[key]
	cfg := b.configForLocked(key)
	b.mu.RUnlock()
	return g, cfg
}

func (b *Breaker) gateFor(key Key) *Gate {
	b.mu.RLock()
	g := b.gates[key]
	b.mu.RUnlock()
	if g != nil {
		return g
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if g = b.gates[key]; g != nil {
		return g
	}
	g = NewGate(b.configForLocked(key))
	g.key = key
	b.gates[key] = g
	return g
}

func (b *Breaker) SetConfig(key Key, cfg Config) {
	key = normalizeKey(key)
	cfg.Kind = key.Kind
	norm := normalizeConfig(cfg)
	b.mu.Lock()
	b.customCfgs[key] = norm
	if existing, ok := b.gates[key]; ok {
		snap := existing.ExportSnapshot(time.Time{})
		g := NewGate(norm)
		g.key = key
		_ = g.RestoreSnapshot(snap, time.Time{}, time.Time{})
		b.gates[key] = g
	}
	b.mu.Unlock()
}

func (b *Breaker) SetMode(key Key, mode Mode) {
	if mode != ModeEnforce && mode != ModeShadow {
		return
	}
	key = normalizeKey(key)
	b.mu.Lock()
	cfg := b.configForLocked(key)
	cfg.Mode = mode
	b.customCfgs[key] = cfg
	g := b.gates[key]
	b.mu.Unlock()
	if g != nil {
		g.SetMode(mode)
	}
}

func (b *Breaker) SetKindMode(kind Kind, mode Mode) {
	if mode != ModeEnforce && mode != ModeShadow {
		return
	}
	b.mu.Lock()
	if kind == KindQuality {
		b.qualityCfg.Mode = mode
	} else {
		b.availCfg.Mode = mode
	}
	var targets []*Gate
	for k, g := range b.gates {
		if k.Kind == kind {
			if _, custom := b.customCfgs[k]; !custom {
				targets = append(targets, g)
			}
		}
	}
	b.mu.Unlock()
	for _, g := range targets {
		g.SetMode(mode)
	}
}

func (b *Breaker) Peek(key Key, now time.Time) Decision {
	key = normalizeKey(key)
	g, cfg := b.lookupGate(key)
	if g == nil {
		return Decision{
			Key:          key,
			Mode:         cfg.Mode,
			State:        StateClosed,
			Allowed:      true,
			RecoverNeed:  cfg.RecoverSuccesses,
			TrafficRatio: 1.0,
		}
	}
	return g.Peek(now)
}

func (b *Breaker) Check(key Key, req Request, now time.Time) Decision {
	key = normalizeKey(key)
	g, cfg := b.lookupGate(key)
	if g == nil {
		return Decision{
			Key:          key,
			Mode:         cfg.Mode,
			State:        StateClosed,
			Allowed:      true,
			RecoverNeed:  cfg.RecoverSuccesses,
			TrafficRatio: 1.0,
		}
	}
	return g.Check(req, now)
}

func (b *Breaker) CheckAll(keys []Key, req Request, now time.Time) Decision {
	last := Decision{State: StateClosed, Allowed: true, TrafficRatio: 1.0}
	for _, k := range keys {
		d := b.Check(k, req, now)
		if !d.Allowed {
			return d
		}
		if d.ShadowWouldBlock || d.Overridden || last.Key.Scope == "" {
			last = d
		}
	}
	return last
}

func (b *Breaker) TryAcquire(key Key, req Request, now time.Time) (Permit, Decision) {
	key = normalizeKey(key)
	return b.gateFor(key).TryAcquire(req, now)
}

func (b *Breaker) TryAcquireAll(keys []Key, req Request, now time.Time) ([]Permit, Decision) {
	permits := make([]Permit, 0, len(keys))
	last := Decision{State: StateClosed, Allowed: true, TrafficRatio: 1.0}
	for _, k := range keys {
		p, d := b.TryAcquire(k, req, now)
		if !d.Allowed {
			b.ReleaseAll(permits, now)
			return nil, d
		}
		permits = append(permits, p)
		if d.Probe || d.ShadowWouldBlock || d.Overridden || last.Key.Scope == "" {
			last = d
		}
	}
	return permits, last
}

func (b *Breaker) Release(permit Permit, now time.Time) {
	if !permit.Probe {
		return
	}
	key := normalizeKey(permit.Key)
	g, _ := b.lookupGate(key)
	if g != nil {
		g.Release(permit, now)
	}
}

func (b *Breaker) ReleaseAll(permits []Permit, now time.Time) {
	for _, p := range permits {
		b.Release(p, now)
	}
}

func (b *Breaker) Finish(permit Permit, outcome Outcome, now time.Time) Decision {
	key := normalizeKey(permit.Key)
	permit.Key = key
	return b.gateFor(key).Finish(permit, outcome, now)
}

func (b *Breaker) Record(key Key, taskID string, outcome Outcome, now time.Time) Decision {
	key = normalizeKey(key)
	return b.gateFor(key).Record(taskID, outcome, now)
}

func (b *Breaker) FinishAttributed(permits []Permit, faultKey Key, outcome Outcome, now time.Time) Decision {
	if faultKey.Scope != "" {
		faultKey = normalizeKey(faultKey)
	}
	if outcome.Verdict != VerdictFail {
		var last Decision
		for _, p := range permits {
			last = b.Finish(p, outcome, now)
		}
		return last
	}
	faultHandled := false
	var faultDec Decision
	neutral := Outcome{
		Verdict:       VerdictUnknown,
		TaskID:        outcome.TaskID,
		AttemptID:     outcome.AttemptID,
		VerifyVersion: outcome.VerifyVersion,
	}
	for _, p := range permits {
		pk := normalizeKey(p.Key)
		if faultKey.Scope != "" && pk == faultKey {
			faultDec = b.Finish(p, outcome, now)
			faultHandled = true
		} else {
			b.Finish(p, neutral, now)
		}
	}
	if !faultHandled && faultKey.Scope != "" {
		faultDec = b.Record(faultKey, outcome.TaskID, outcome, now)
	}
	return faultDec
}

func (b *Breaker) Reset(key Key) {
	key = normalizeKey(key)
	b.mu.Lock()
	delete(b.gates, key)
	b.mu.Unlock()
}

func (b *Breaker) ResetAll() {
	b.mu.Lock()
	b.gates = make(map[Key]*Gate)
	b.mu.Unlock()
}

func (b *Breaker) Keys() []Key {
	b.mu.RLock()
	out := make([]Key, 0, len(b.gates))
	for k := range b.gates {
		out = append(out, k)
	}
	b.mu.RUnlock()
	return out
}

func (b *Breaker) ExportSnapshot(now time.Time) Snapshot {
	b.mu.RLock()
	gates := make([]*Gate, 0, len(b.gates))
	for _, g := range b.gates {
		gates = append(gates, g)
	}
	b.mu.RUnlock()

	snaps := make([]GateSnapshot, 0, len(gates))
	for _, g := range gates {
		gs := g.ExportSnapshot(now)
		if gs.Open || gs.OpenGen > 0 {
			snaps = append(snaps, gs)
		}
	}
	return Snapshot{
		Version: SnapshotVersion,
		SavedAt: now,
		Gates:   snaps,
	}
}

func (b *Breaker) RestoreSnapshot(snap Snapshot, now time.Time) error {
	if snap.Version != SnapshotVersion {
		b.ResetAll()
		return ErrInvalidSnapshot
	}
	seen := make(map[Key]struct{}, len(snap.Gates))
	for _, gs := range snap.Gates {
		if !gs.Key.Valid() || gs.RemainingMillis < 0 || gs.BackoffStep < 0 || gs.RecoverCount < 0 {
			b.ResetAll()
			return ErrInvalidSnapshot
		}
		if !gs.Open && (gs.RemainingMillis > 0 || gs.RecoverCount > 0) {
			b.ResetAll()
			return ErrInvalidSnapshot
		}
		if _, dup := seen[gs.Key]; dup {
			b.ResetAll()
			return ErrInvalidSnapshot
		}
		seen[gs.Key] = struct{}{}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	next := make(map[Key]*Gate, len(snap.Gates))
	for _, gs := range snap.Gates {
		g := NewGate(b.configForLocked(gs.Key))
		g.key = gs.Key
		if err := g.RestoreSnapshot(gs, snap.SavedAt, now); err != nil {
			b.gates = make(map[Key]*Gate)
			return err
		}
		next[gs.Key] = g
	}
	b.gates = next
	return nil
}

func (b *Breaker) MarshalSnapshot(now time.Time) ([]byte, error) {
	return json.Marshal(b.ExportSnapshot(now))
}

func (b *Breaker) UnmarshalSnapshot(data []byte, now time.Time) error {
	if len(data) == 0 {
		b.ResetAll()
		return ErrInvalidSnapshot
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		b.ResetAll()
		return ErrInvalidSnapshot
	}
	return b.RestoreSnapshot(snap, now)
}
