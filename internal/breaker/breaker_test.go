package breaker

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutageGateLegacyParity(t *testing.T) {
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	var nilGate *Gate
	if !nilGate.Allow(base) {
		t.Fatal("nil gate must allow")
	}
	if nilGate.Start("p1", base) {
		t.Fatal("nil gate start must be false")
	}
	nilGate.FinishCode("p1", "network_timeout", base)

	for _, code := range []string{"network_unavailable", "network_timeout", "rate_limited"} {
		g := NewOutageGate()
		g.FinishCode("r1", code, base)
		g.FinishCode("r1", code, base.Add(5*time.Second))
		g.FinishCode("r2", code, base.Add(20*time.Second))
		if !g.Allow(base.Add(20 * time.Second)) {
			t.Fatalf("%s: 2 unique hits should stay closed", code)
		}

		g.FinishCode("r3", "unrecognized_code", base.Add(25*time.Second))
		if !g.Allow(base.Add(25 * time.Second)) {
			t.Fatalf("%s: unknown code should be ignored", code)
		}

		g.FinishCode("r3", code, base.Add(35*time.Second+time.Millisecond))
		if !g.Allow(base.Add(36 * time.Second)) {
			t.Fatalf("%s: expired first hit (>30s) must not trip", code)
		}

		g.FinishCode("r4", code, base.Add(50*time.Second))
		if g.Allow(base.Add(50 * time.Second)) {
			t.Fatalf("%s: 3 hits within 30s must open gate", code)
		}
		if g.Allow(base.Add(110*time.Second - time.Nanosecond)) {
			t.Fatalf("%s: must remain blocked before 60s cooldown", code)
		}
		if !g.Allow(base.Add(110 * time.Second)) {
			t.Fatalf("%s: must enter half-open at exact 60s cooldown", code)
		}

		if !g.Start("probe-1", base.Add(110*time.Second)) {
			t.Fatalf("%s: first probe must start", code)
		}
		if g.Allow(base.Add(110 * time.Second)) {
			t.Fatalf("%s: concurrent request must wait while probing", code)
		}
		if g.Start("probe-2", base.Add(110*time.Second)) {
			t.Fatalf("%s: second probe must be rejected", code)
		}

		g.FinishCode("wrong-id", "", base.Add(111*time.Second))
		if g.Allow(base.Add(111 * time.Second)) {
			t.Fatalf("%s: mismatched probe id must be ignored", code)
		}

		g.FinishCode("probe-1", "cancelled", base.Add(112*time.Second))
		if !g.Allow(base.Add(112 * time.Second)) {
			t.Fatalf("%s: non-outage probe code must release probe without re-cooling", code)
		}
		if g.Peek(base.Add(112*time.Second)).State != StateHalfOpen {
			t.Fatalf("%s: non-outage probe code must not falsely close gate", code)
		}

		if !g.Start("probe-2", base.Add(112*time.Second)) {
			t.Fatalf("%s: replacement probe must start", code)
		}
		g.FinishCode("probe-2", code, base.Add(113*time.Second))
		if g.Allow(base.Add(172 * time.Second)) {
			t.Fatalf("%s: failed probe must re-open for another 60s", code)
		}

		halfAt := base.Add(173 * time.Second)
		if !g.Start("probe-3", halfAt) {
			t.Fatalf("%s: probe after second cooldown must start", code)
		}
		g.FinishCode("probe-3", "", halfAt.Add(time.Second))
		if g.Peek(halfAt.Add(time.Second)).State != StateClosed {
			t.Fatalf("%s: empty code pass must close gate", code)
		}
	}

	mixed := NewOutageGate()
	mixed.FinishCode("a1", "network_unavailable", base)
	mixed.FinishCode("a2", "network_unavailable", base.Add(time.Second))
	mixed.FinishCode("b1", "network_timeout", base.Add(2*time.Second))
	mixed.FinishCode("b2", "network_timeout", base.Add(3*time.Second))
	mixed.FinishCode("c1", "rate_limited", base.Add(4*time.Second))
	mixed.FinishCode("c2", "rate_limited", base.Add(5*time.Second))
	if !mixed.Allow(base.Add(5 * time.Second)) {
		t.Fatal("2 hits across different causes must not open gate")
	}

	ooo := NewOutageGate()
	ooo.FinishCode("x1", "rate_limited", base.Add(20*time.Second))
	ooo.FinishCode("x2", "rate_limited", base.Add(25*time.Second))
	ooo.FinishCode("x3", "rate_limited", base.Add(-20*time.Second))
	if !ooo.Allow(base.Add(26 * time.Second)) {
		t.Fatal("out-of-order hit spanning >30s must not open gate")
	}
	ooo.FinishCode("x4", "rate_limited", base)
	if ooo.Allow(base.Add(26 * time.Second)) {
		t.Fatal("out-of-order hit within 30s span must open gate")
	}
}

func TestScopeIsolationAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	b := NewDefault()

	netKey := ScopeNetwork("global")
	chanKey := ScopeChannel("acp")
	quotaA := ScopeQuotaGroup("acp", "group-a")
	quotaB := ScopeQuotaGroup("acp", "group-b")
	modelA := ScopeModel("acp", "helium-high")
	modelB := ScopeModel("acp", "carbon-medium")
	qualA := ScopeQuality("acp", "helium-high", "standard", "")

	for i := 0; i < 3; i++ {
		b.Record(modelA, fmt.Sprintf("m-task-%d", i), Outcome{
			Verdict: VerdictFail,
			Cause:   "server_5xx",
		}, now.Add(time.Duration(i)*time.Second))
	}
	if b.Peek(modelA, now.Add(5*time.Second)).Allowed {
		t.Fatal("faulty modelA must be open")
	}
	for _, healthy := range []Key{chanKey, quotaA, quotaB, modelB, qualA} {
		if !b.Peek(healthy, now.Add(5*time.Second)).Allowed {
			t.Fatalf("sibling scope %s must remain unaffected", healthy)
		}
	}

	b.SetMode(qualA, ModeEnforce)
	models := []Key{modelB, ScopeModel("acp", "neon-high"), ScopeModel("acp", "carbon-high")}
	for i, mk := range models {
		chain := []Key{netKey, chanKey, mk, qualA}
		permits, dec := b.TryAcquireAll(chain, Request{
			TaskID:     fmt.Sprintf("net-task-%d", i),
			AttemptID:  "a1",
			Comparable: true,
		}, now.Add(time.Duration(10+i)*time.Second))
		if !dec.Allowed || len(permits) != len(chain) {
			t.Fatalf("expected chain acquire before network trip, got %+v", dec)
		}
		b.FinishAttributed(permits, netKey, Outcome{
			Verdict: VerdictFail,
			Cause:   "network_unavailable",
			TaskID:  fmt.Sprintf("net-task-%d", i),
		}, now.Add(time.Duration(10+i)*time.Second))
	}

	tCheck := now.Add(15 * time.Second)
	if b.Peek(netKey, tCheck).State != StateOpen {
		t.Fatal("shared network scope must open after 3 network failures")
	}
	for _, mk := range models {
		if b.Peek(mk, tCheck).State != StateClosed {
			t.Fatalf("shared network failure must not strike model scope %s", mk)
		}
	}
	if b.Peek(qualA, tCheck).State != StateClosed {
		t.Fatal("shared network failure must not penalize quality scope")
	}

	d := b.Record(quotaA, "rl-1", Outcome{
		Verdict:       VerdictFail,
		Cause:         "rate_limited",
		RetryAfter:    15 * time.Second,
		TripImmediate: true,
	}, tCheck)
	if d.State != StateOpen || d.RetryAfter != 15*time.Second {
		t.Fatalf("expected RetryAfter=15s priority on immediate rate limit, got %+v", d)
	}
	if !b.Peek(quotaB, tCheck).Allowed {
		t.Fatal("other quota group must stay closed")
	}
	if !b.Peek(quotaA, tCheck.Add(15*time.Second)).Allowed {
		t.Fatal("quotaA must enter half-open after vendor 15s RetryAfter")
	}

	dCap := b.Record(quotaB, "rl-huge", Outcome{
		Verdict:       VerdictFail,
		Cause:         "rate_limited",
		RetryAfter:    99 * time.Hour,
		TripImmediate: true,
	}, tCheck)
	if dCap.RetryAfter != 30*time.Minute {
		t.Fatalf("RetryAfter must be capped at 30m MaxCooldown, got %v", dCap.RetryAfter)
	}
}

func TestQualityBreakerWindowBaselineShadowAndOverride(t *testing.T) {
	base := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)
	b := NewDefault()
	qKey := ScopeQuality("acp", "carbon-medium", "complex", "go-test")
	aKey := ScopeModel("acp", "carbon-medium")

	coldKey := ScopeQuality("acp", "helium-medium", "light", "cold")
	for i := 0; i < 10; i++ {
		v := VerdictPass
		c := ""
		if i < 5 {
			v = VerdictFail
			c = "verify_failed"
		}
		b.Record(coldKey, fmt.Sprintf("cold-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(time.Duration(i)*time.Minute))
	}
	if b.Peek(coldKey, base.Add(15*time.Minute)).State != StateClosed {
		t.Fatal("cold start without >=10 baseline samples must not trip quality breaker")
	}

	noisyKey := ScopeQuality("acp", "helium-high", "standard", "noisy-base")
	for i := 0; i < 10; i++ {
		v := VerdictPass
		c := ""
		if i < 3 {
			v = VerdictFail
			c = "verify_failed"
		}
		b.Record(noisyKey, fmt.Sprintf("base-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 10; i++ {
		v := VerdictPass
		c := ""
		if i < 4 {
			v = VerdictFail
			c = "verify_failed"
		}
		b.Record(noisyKey, fmt.Sprintf("cur-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(2*time.Hour+time.Duration(i)*time.Minute))
	}
	if b.Peek(noisyKey, base.Add(3*time.Hour)).State != StateClosed {
		t.Fatal("40%% failure vs 30%% baseline (10%% delta < 15%%) must not trip")
	}

	for i := 0; i < 12; i++ {
		v := VerdictPass
		c := ""
		if i == 0 {
			v = VerdictFail
			c = "verify_failed"
		}
		b.Record(qKey, fmt.Sprintf("hist-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(time.Duration(i)*time.Hour))
	}

	tDay2 := base.Add(48 * time.Hour)
	for i := 0; i < 5; i++ {
		v := VerdictPass
		c := ""
		if i < 2 {
			v = VerdictFail
			c = "test_regression"
		}
		b.Record(qKey, fmt.Sprintf("short-%d", i), Outcome{Verdict: v, Cause: c}, tDay2.Add(time.Duration(i)*time.Minute))
	}
	if b.Peek(qKey, tDay2.Add(10*time.Minute)).State != StateClosed {
		t.Fatal("5 tasks with 2 failures must only observe and stay closed")
	}

	for attempt := 1; attempt <= 5; attempt++ {
		b.Record(qKey, "rework-task", Outcome{
			Verdict:   VerdictFail,
			Cause:     "test_regression",
			AttemptID: fmt.Sprintf("att-%d", attempt),
		}, tDay2.Add(time.Duration(10+attempt)*time.Minute))
	}
	if b.Peek(qKey, tDay2.Add(20*time.Minute)).State != StateClosed {
		t.Fatal("5 attempts of the same task must count as 1 independent task (total 6 < 10)")
	}

	for i := 5; i < 8; i++ {
		b.Record(qKey, fmt.Sprintf("short-%d", i), Outcome{Verdict: VerdictPass}, tDay2.Add(time.Duration(20+i)*time.Minute))
	}
	dTrip := b.Record(qKey, "short-8", Outcome{
		Verdict: VerdictFail,
		Cause:   "test_regression",
	}, tDay2.Add(30*time.Minute))

	if dTrip.State != StateOpen || dTrip.Mode != ModeShadow {
		t.Fatalf("expected quality gate open in shadow mode, got %+v", dTrip)
	}
	if !dTrip.Allowed || !dTrip.ShadowWouldBlock || dTrip.RetryAfter != 30*time.Minute {
		t.Fatalf("shadow mode must allow while flagging ShadowWouldBlock and 30m cooldown, got %+v", dTrip)
	}

	b.SetMode(qKey, ModeEnforce)
	dAuto := b.Check(qKey, Request{TaskID: "auto-1", Comparable: true}, tDay2.Add(31*time.Minute))
	if dAuto.Allowed || dAuto.Reason != "breaker_open" {
		t.Fatalf("enforce mode must block auto dispatch, got %+v", dAuto)
	}
	dExp := b.Check(qKey, Request{TaskID: "exp-1", Explicit: true}, tDay2.Add(31*time.Minute))
	if !dExp.Allowed || !dExp.Overridden || dExp.Warning == "" {
		t.Fatalf("explicit user selection must override quality breaker with warning, got %+v", dExp)
	}

	b.Record(aKey, "av-1", Outcome{Verdict: VerdictFail, Cause: "rate_limited", TripImmediate: true}, tDay2.Add(31*time.Minute))
	dHard := b.Check(aKey, Request{TaskID: "exp-hard", Explicit: true}, tDay2.Add(31*time.Minute))
	if dHard.Allowed || dHard.Overridden {
		t.Fatalf("explicit selection must NOT bypass hard availability breaker, got %+v", dHard)
	}

	cand := NewGate(CandidateAvailabilityConfig())
	for i := 0; i < 5; i++ {
		c := "rate_limited"
		v := VerdictFail
		if i >= 2 && i < 4 {
			c = "network_timeout"
		} else if i == 4 {
			v = VerdictPass
			c = ""
		}
		cand.Record(fmt.Sprintf("c1-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(time.Duration(i)*time.Second))
	}
	if cand.Peek(base.Add(6*time.Second)).State != StateClosed {
		t.Fatal("candidate policy must not trip when no single cause reaches 60%%")
	}

	cand2 := NewGate(CandidateAvailabilityConfig())
	for i := 0; i < 5; i++ {
		v := VerdictPass
		c := ""
		if i < 3 {
			v = VerdictFail
			c = "rate_limited"
		}
		cand2.Record(fmt.Sprintf("c2-%d", i), Outcome{Verdict: v, Cause: c}, base.Add(time.Duration(i)*time.Second))
	}
	if cand2.Peek(base.Add(6*time.Second)).State != StateOpen {
		t.Fatal("candidate policy must trip when 3/5 (60%%) share same cause")
	}
}

func TestHalfOpenSingleComparableProbeAndGradualRecovery(t *testing.T) {
	now := time.Date(2026, 6, 4, 8, 0, 0, 0, time.UTC)
	cfg := DefaultQualityConfig()
	cfg.Mode = ModeEnforce
	g := NewGate(cfg)

	prePermit, _ := g.TryAcquire(Request{TaskID: "pre-task", AttemptID: "a1", Comparable: true}, now)

	g.Record("trip-now", Outcome{
		Verdict:       VerdictFail,
		Cause:         "logic_failure",
		TripImmediate: true,
	}, now.Add(time.Second))
	if g.Peek(now.Add(2*time.Second)).State != StateOpen {
		t.Fatal("gate must be open")
	}

	g.Finish(prePermit, Outcome{Verdict: VerdictPass}, now.Add(3*time.Second))
	if g.Peek(now.Add(3*time.Second)).State != StateOpen {
		t.Fatal("pre-open receipt must not close newly opened gate")
	}

	halfAt := now.Add(time.Second + 30*time.Minute)
	for i := 0; i < 5; i++ {
		d := g.Peek(halfAt)
		if d.State != StateHalfOpen || !d.Allowed {
			t.Fatalf("read-only Peek must not consume probe, iter %d: %+v", i, d)
		}
		dChk := g.Check(Request{TaskID: "plan-only", Comparable: true}, halfAt)
		if !dChk.Allowed {
			t.Fatal("read-only Check must not consume probe")
		}
	}

	_, dNonComp := g.TryAcquire(Request{TaskID: "simple-math", Comparable: false}, halfAt)
	if dNonComp.Allowed || dNonComp.Reason != "probe_not_comparable" {
		t.Fatalf("non-comparable task must not claim quality probe, got %+v", dNonComp)
	}

	var wg sync.WaitGroup
	var granted atomic.Int32
	var winningPermit Permit
	var winMu sync.Mutex
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p, d := g.TryAcquire(Request{
				TaskID:     fmt.Sprintf("race-%d", idx),
				AttemptID:  "a1",
				Comparable: true,
			}, halfAt)
			if d.Allowed && p.Probe {
				granted.Add(1)
				winMu.Lock()
				winningPermit = p
				winMu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if granted.Load() != 1 {
		t.Fatalf("expected exactly 1 winning probe under contention, got %d", granted.Load())
	}

	g.Release(winningPermit, halfAt.Add(time.Second))
	if !g.Check(Request{TaskID: "after-release", Comparable: true}, halfAt.Add(time.Second)).Allowed {
		t.Fatal("Release must free probe lease immediately")
	}

	pUnk, _ := g.TryAcquire(Request{TaskID: "unk-task", AttemptID: "a1", Comparable: true}, halfAt.Add(2*time.Second))
	g.Finish(pUnk, Outcome{}, halfAt.Add(3*time.Second))
	if d := g.Peek(halfAt.Add(3 * time.Second)); d.State != StateHalfOpen || !d.Allowed || d.RecoverCount != 0 {
		t.Fatalf("missing evidence (zero VerdictUnknown) must release probe without recovery, got %+v", d)
	}

	pTimeout, _ := g.TryAcquire(Request{TaskID: "hang-task", AttemptID: "a1", Comparable: true}, halfAt.Add(4*time.Second))
	afterTimeout := halfAt.Add(4*time.Second + 30*time.Minute)
	if d := g.Peek(afterTimeout); d.State != StateHalfOpen || !d.Allowed {
		t.Fatalf("hung probe must expire after ProbeTimeout, got %+v", d)
	}

	p1, d1 := g.TryAcquire(Request{TaskID: "rec-1", AttemptID: "a1", Comparable: true}, afterTimeout)
	if !p1.Probe || d1.TrafficRatio != 0.25 {
		t.Fatalf("expected stage 1 probe with TrafficRatio=0.25, got %+v", d1)
	}

	g.Finish(pTimeout, Outcome{Verdict: VerdictPass}, afterTimeout.Add(time.Second))
	if g.Peek(afterTimeout.Add(time.Second)).RecoverCount != 0 {
		t.Fatal("timed-out probe late receipt must not advance recovery")
	}

	dAfter1 := g.Finish(p1, Outcome{Verdict: VerdictPass, VerifyVersion: "v1"}, afterTimeout.Add(2*time.Second))
	if dAfter1.State != StateHalfOpen || dAfter1.RecoverCount != 1 || dAfter1.TrafficRatio != 0.50 {
		t.Fatalf("expected RecoverCount=1 and TrafficRatio=0.50, got %+v", dAfter1)
	}

	_, dDupTask := g.TryAcquire(Request{TaskID: "rec-1", AttemptID: "a2", Comparable: true}, afterTimeout.Add(3*time.Second))
	if dDupTask.Allowed || dDupTask.Reason != "probe_duplicate_task" {
		t.Fatalf("same TaskID must not satisfy multiple independent recovery passes, got %+v", dDupTask)
	}

	p2, _ := g.TryAcquire(Request{TaskID: "rec-2", AttemptID: "a1", Comparable: true}, afterTimeout.Add(4*time.Second))
	dAfter2 := g.Finish(p2, Outcome{Verdict: VerdictPass, VerifyVersion: "v1"}, afterTimeout.Add(5*time.Second))
	if dAfter2.RecoverCount != 2 || dAfter2.TrafficRatio != 0.75 {
		t.Fatalf("expected RecoverCount=2 and TrafficRatio=0.75, got %+v", dAfter2)
	}

	pCancel, _ := g.TryAcquire(Request{TaskID: "rec-cancel", AttemptID: "a1", Comparable: true}, afterTimeout.Add(6*time.Second))
	dCancel := g.Finish(pCancel, Outcome{Verdict: VerdictCancel}, afterTimeout.Add(7*time.Second))
	if dCancel.State != StateHalfOpen || dCancel.RecoverCount != 2 {
		t.Fatalf("canceled probe must release lease and keep prior valid passes, got %+v", dCancel)
	}

	pFail, _ := g.TryAcquire(Request{TaskID: "rec-fail", AttemptID: "a1", Comparable: true}, afterTimeout.Add(8*time.Second))
	tFail := afterTimeout.Add(10 * time.Second)
	dReopen := g.Finish(pFail, Outcome{Verdict: VerdictFail, Cause: "regression"}, tFail)
	if dReopen.State != StateOpen || dReopen.RecoverCount != 0 || dReopen.RetryAfter != time.Hour {
		t.Fatalf("probe failure must reset RecoverCount and double cooldown to 1h, got %+v", dReopen)
	}

	expectedBackoffs := []time.Duration{2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour}
	cur := tFail.Add(time.Hour)
	for idx, wantCD := range expectedBackoffs {
		p, _ := g.TryAcquire(Request{TaskID: fmt.Sprintf("bf-%d", idx), AttemptID: "a1", Comparable: true}, cur)
		d := g.Finish(p, Outcome{Verdict: VerdictFail, Cause: "regression"}, cur.Add(time.Second))
		if d.RetryAfter != wantCD {
			t.Fatalf("backoff step %d: want %v, got %v", idx+2, wantCD, d.RetryAfter)
		}
		cur = cur.Add(time.Second + wantCD)
	}

	for step := 1; step <= 3; step++ {
		p, d := g.TryAcquire(Request{
			TaskID:     fmt.Sprintf("final-pass-%d", step),
			AttemptID:  "a1",
			Comparable: true,
		}, cur)
		if !p.Probe || !d.Allowed {
			t.Fatalf("recovery pass %d must acquire probe: %+v", step, d)
		}
		cur = cur.Add(time.Second)
		dDone := g.Finish(p, Outcome{Verdict: VerdictPass, VerifyVersion: "v1"}, cur)
		if step < 3 && (dDone.State != StateHalfOpen || dDone.RecoverCount != step) {
			t.Fatalf("step %d expected half-open count %d, got %+v", step, step, dDone)
		}
		if step == 3 && (dDone.State != StateClosed || dDone.TrafficRatio != 1.0 || dDone.BackoffStep != 0) {
			t.Fatalf("3rd independent pass must close gate and reset backoff, got %+v", dDone)
		}
	}

	g.Finish(prePermit, Outcome{Verdict: VerdictFail, Cause: "stale", TripImmediate: true}, cur.Add(time.Second))
	if g.Peek(cur.Add(time.Second)).State != StateClosed {
		t.Fatal("stale generation failure after recovery must be ignored")
	}

	b := NewDefault()
	k1 := ScopeNetwork("global")
	k2 := ScopeModel("acp", "carbon-medium")
	b.Record(k1, "n1", Outcome{Verdict: VerdictFail, Cause: "net", RetryAfter: 10 * time.Second, TripImmediate: true}, cur)
	b.Record(k2, "m1", Outcome{Verdict: VerdictFail, Cause: "500", RetryAfter: 60 * time.Second, TripImmediate: true}, cur)
	tHalfK1 := cur.Add(15 * time.Second)
	permits, dChain := b.TryAcquireAll([]Key{k1, k2}, Request{TaskID: "chain-1", Comparable: true}, tHalfK1)
	if dChain.Allowed || len(permits) != 0 {
		t.Fatal("TryAcquireAll must fail when k2 is open")
	}
	if !b.Peek(k1, tHalfK1).Allowed {
		t.Fatal("TryAcquireAll failure on k2 must release probe reservation on half-open k1")
	}

	dupGate := NewGate(DefaultAvailabilityConfig())
	dupOut := Outcome{Verdict: VerdictFail, Cause: "server_5xx", TaskID: "t-dup", AttemptID: "a1", VerifyVersion: "v1"}
	for i := 0; i < 5; i++ {
		dupGate.Record("t-dup", dupOut, cur.Add(time.Duration(i)*time.Second))
	}
	dupGate.Record("t-other", Outcome{Verdict: VerdictFail, Cause: "server_5xx", AttemptID: "a1", VerifyVersion: "v1"}, cur.Add(6*time.Second))
	if dupGate.Peek(cur.Add(7*time.Second)).State != StateClosed {
		t.Fatal("deduplicated event receipts must not trip 3-hit threshold")
	}
}

func TestSnapshotPersistenceClockRollbackAndCorruption(t *testing.T) {
	t0 := time.Date(2026, 6, 5, 14, 0, 0, 0, time.UTC)
	b := NewDefault()
	b.SetKindMode(KindQuality, ModeEnforce)

	availKey := ScopeQuotaGroup("acp", "pro")
	qualKey := ScopeQuality("acp", "carbon-medium", "complex", "")

	b.Record(availKey, "a1", Outcome{
		Verdict:       VerdictFail,
		Cause:         "rate_limited",
		RetryAfter:    120 * time.Second,
		TripImmediate: true,
	}, t0)
	b.Record(qualKey, "q0", Outcome{
		Verdict:       VerdictFail,
		Cause:         "bad_output",
		TripImmediate: true,
	}, t0)

	tHalfQual := t0.Add(30 * time.Minute)
	pQ1, _ := b.TryAcquire(qualKey, Request{TaskID: "q-pass-1", AttemptID: "a1", Comparable: true}, tHalfQual)
	b.Finish(pQ1, Outcome{Verdict: VerdictPass}, tHalfQual.Add(time.Second))
	_, _ = b.TryAcquire(qualKey, Request{TaskID: "q-inflight-crash", AttemptID: "a1", Comparable: true}, tHalfQual.Add(2*time.Second))

	b.Record(availKey, "a2", Outcome{
		Verdict:       VerdictFail,
		Cause:         "rate_limited",
		RetryAfter:    90 * time.Second,
		TripImmediate: true,
	}, tHalfQual)

	saveAt := tHalfQual.Add(10 * time.Second)
	raw, err := b.MarshalSnapshot(saveAt)
	if err != nil {
		t.Fatalf("MarshalSnapshot failed: %v", err)
	}

	b2 := NewDefault()
	b2.SetKindMode(KindQuality, ModeEnforce)
	restoreAt := saveAt.Add(30 * time.Second)
	if err := b2.UnmarshalSnapshot(raw, restoreAt); err != nil {
		t.Fatalf("UnmarshalSnapshot failed: %v", err)
	}

	dAvail := b2.Peek(availKey, restoreAt)
	if dAvail.State != StateOpen || dAvail.RetryAfter != 50*time.Second {
		t.Fatalf("expected 50s remaining cooldown after 10s+30s elapsed, got %+v", dAvail)
	}

	dQual := b2.Peek(qualKey, restoreAt)
	if dQual.State != StateHalfOpen || !dQual.Allowed || dQual.RecoverCount != 1 {
		t.Fatalf("crashed in-flight probe must not deadlock half-open and must keep RecoverCount=1, got %+v", dQual)
	}
	if dDup := b2.Check(qualKey, Request{TaskID: "q-pass-1", Comparable: true}, restoreAt); dDup.Allowed {
		t.Fatal("restored RecoverTasks must still reject duplicate task ID")
	}

	bRollback := NewDefault()
	rolledBackNow := saveAt.Add(-24 * time.Hour)
	if err := bRollback.UnmarshalSnapshot(raw, rolledBackNow); err != nil {
		t.Fatalf("UnmarshalSnapshot on clock rollback failed: %v", err)
	}
	dRolled := bRollback.Peek(availKey, rolledBackNow)
	if dRolled.State != StateOpen || dRolled.RetryAfter > 80*time.Second || dRolled.RetryAfter <= 0 {
		t.Fatalf("clock rollback must clamp remaining deadline without adding 24h, got %+v", dRolled)
	}

	rt := NewGate(DefaultAvailabilityConfig())
	rt.Record("rt-1", Outcome{Verdict: VerdictFail, Cause: "500", TripImmediate: true}, t0)
	rtRewound := t0.Add(-5 * time.Hour)
	dRewound := rt.Peek(rtRewound)
	if dRewound.RetryAfter > 30*time.Minute {
		t.Fatalf("runtime backward clock jump must clamp RetryAfter <= MaxCooldown, got %v", dRewound.RetryAfter)
	}

	corruptPayloads := [][]byte{
		nil,
		[]byte("not-json"),
		[]byte(`{"version":99,"gates":[]}`),
		[]byte(`{"version":1,"gates":[{"key":{"kind":"unknown","scope":"x"},"open":true}]}`),
		[]byte(`{"version":1,"gates":[{"key":{"kind":"availability","scope":""},"open":true}]}`),
		[]byte(`{"version":1,"gates":[{"key":{"kind":"availability","scope":"x"},"open":true,"remaining_ms":-5}]}`),
		[]byte(`{"version":1,"gates":[{"key":{"kind":"availability","scope":"x"},"open":false,"remaining_ms":50}]}`),
	}
	for idx, bad := range corruptPayloads {
		bBad := NewDefault()
		bBad.Record(availKey, "pre", Outcome{Verdict: VerdictFail, Cause: "500", TripImmediate: true}, t0)
		if err := bBad.UnmarshalSnapshot(bad, t0); err == nil {
			t.Fatalf("payload %d expected error on corrupt snapshot", idx)
		}
		if d := bBad.Peek(availKey, t0); d.State != StateClosed || !d.Allowed {
			t.Fatalf("payload %d must fall back to clean closed static policy on corruption, got %+v", idx, d)
		}
	}
}
