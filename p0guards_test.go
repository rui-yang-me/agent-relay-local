package main

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShareQueryCoalesceAndNoCache(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	run := func(context.Context) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return []byte("v1"), nil
	}

	const n = 3
	results := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = shareQuery(context.Background(), "models/usage", run)
		}(i)
	}

	<-started
	other, err := shareQuery(context.Background(), "models/other", func(context.Context) ([]byte, error) {
		return []byte("other"), nil
	})
	if err != nil || !bytes.Equal(other, []byte("other")) {
		t.Fatalf("distinct key got (%q, %v)", other, err)
	}

	waitForReaders(t, "models/usage", 3)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced call, got %d", got)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil || !bytes.Equal(results[i], []byte("v1")) {
			t.Fatalf("caller %d got (%q, %v)", i, results[i], errs[i])
		}
	}

	seq, err := shareQuery(context.Background(), "models/usage", func(context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("v2"), nil
	})
	if err != nil || !bytes.Equal(seq, []byte("v2")) || calls.Load() != 2 {
		t.Fatalf("sequential call unexpectedly cached: (%q, %v), calls=%d", seq, err, calls.Load())
	}

	boom := errors.New("backend failure")
	errStarted := make(chan struct{})
	errRelease := make(chan struct{})
	var errCalls atomic.Int32
	errCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, e := shareQuery(context.Background(), "models/err", func(context.Context) ([]byte, error) {
				if errCalls.Add(1) == 1 {
					close(errStarted)
					<-errRelease
				}
				return nil, boom
			})
			errCh <- e
		}()
	}
	<-errStarted
	waitForReaders(t, "models/err", 2)
	close(errRelease)
	for i := 0; i < 2; i++ {
		if e := <-errCh; !errors.Is(e, boom) {
			t.Fatalf("expected %v, got %v", boom, e)
		}
	}
	if got := errCalls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced error call, got %d", got)
	}

	okRes, err := shareQuery(context.Background(), "models/err", func(context.Context) ([]byte, error) {
		return []byte("recovered"), nil
	})
	if err != nil || !bytes.Equal(okRes, []byte("recovered")) {
		t.Fatalf("error was cached or recovery failed: (%q, %v)", okRes, err)
	}
}

func TestShareQueryCancelNotCached(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	run := func(rctx context.Context) ([]byte, error) {
		calls.Add(1)
		close(started)
		select {
		case <-rctx.Done():
			return nil, rctx.Err()
		case <-release:
			return []byte("live"), nil
		}
	}

	type res struct {
		data []byte
		err  error
	}
	keepCh := make(chan res, 1)
	go func() {
		b, e := shareQuery(context.Background(), "shared-cancel", run)
		keepCh <- res{b, e}
	}()
	<-started

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelCh := make(chan error, 1)
	go func() {
		_, e := shareQuery(cancelCtx, "shared-cancel", run)
		cancelCh <- e
	}()
	waitForReaders(t, "shared-cancel", 2)
	cancel()

	if err := <-cancelCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter expected context.Canceled, got %v", err)
	}

	close(release)
	kept := <-keepCh
	if kept.err != nil || !bytes.Equal(kept.data, []byte("live")) {
		t.Fatalf("surviving waiter got (%q, %v)", kept.data, kept.err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 shared run, got %d", got)
	}

	soloStarted := make(chan struct{})
	soloRelease := make(chan struct{})
	soloDone := make(chan struct{})
	soloCtx, soloCancel := context.WithCancel(context.Background())
	soloErrCh := make(chan error, 1)
	go func() {
		_, e := shareQuery(soloCtx, "solo-cancel", func(rctx context.Context) ([]byte, error) {
			close(soloStarted)
			defer close(soloDone)
			select {
			case <-rctx.Done():
				return nil, rctx.Err()
			case <-soloRelease:
				return []byte("old"), nil
			}
		})
		soloErrCh <- e
	}()

	<-soloStarted
	soloCancel()
	if err := <-soloErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("solo cancel expected context.Canceled, got %v", err)
	}
	close(soloRelease)
	<-soloDone

	fresh, err := shareQuery(context.Background(), "solo-cancel", func(context.Context) ([]byte, error) {
		return []byte("fresh"), nil
	})
	if err != nil || !bytes.Equal(fresh, []byte("fresh")) {
		t.Fatalf("post-cancel call got (%q, %v)", fresh, err)
	}
}

func TestOutageGateGuardAndRecovery(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	var gDup outageGate
	if !gDup.allow(t0) {
		t.Fatal("zero-value outageGate should allow initially")
	}
	for i := 0; i < 3; i++ {
		ts := t0.Add(time.Duration(i) * time.Second)
		gDup.start("same-task", ts)
		gDup.finish("same-task", "network_timeout", ts)
	}
	if !gDup.allow(t0.Add(5 * time.Second)) {
		t.Fatal("duplicate task IDs must not trip cooldown")
	}

	var gMixed outageGate
	mixedCodes := []string{"network_unavailable", "network_timeout", "rate_limited"}
	for i, c := range mixedCodes {
		ts := t0.Add(time.Duration(i) * time.Second)
		id := "mix-" + c
		gMixed.start(id, ts)
		gMixed.finish(id, c, ts)
	}
	if !gMixed.allow(t0.Add(5 * time.Second)) {
		t.Fatal("mixed error codes must not trip cooldown")
	}

	var gOther outageGate
	for i, id := range []string{"o1", "o2", "o3"} {
		ts := t0.Add(time.Duration(i) * time.Second)
		gOther.start(id, ts)
		gOther.finish(id, "invalid_request", ts)
	}
	if !gOther.allow(t0.Add(5 * time.Second)) {
		t.Fatal("non-outage error codes must not trip cooldown")
	}

	var gWindow outageGate
	for i, off := range []time.Duration{0, 15 * time.Second, 31 * time.Second} {
		id := string(rune('a' + i))
		ts := t0.Add(off)
		gWindow.start(id, ts)
		gWindow.finish(id, "network_unavailable", ts)
	}
	if !gWindow.allow(t0.Add(32 * time.Second)) {
		t.Fatal("failures spanning more than 30s must not trip cooldown")
	}

	for _, code := range mixedCodes {
		var g outageGate
		g.start("t1", t0)
		g.finish("t1", code, t0)
		g.start("t2", t0.Add(10*time.Second))
		g.finish("t2", code, t0.Add(10*time.Second))
		if !g.allow(t0.Add(20 * time.Second)) {
			t.Fatalf("%s: tripped early after 2 tasks", code)
		}

		tripAt := t0.Add(25 * time.Second)
		g.start("t3", tripAt)
		g.finish("t3", code, tripAt)

		if g.allow(tripAt.Add(time.Second)) || g.allow(tripAt.Add(59*time.Second)) {
			t.Fatalf("%s: expected 60s cooldown block", code)
		}

		probe1At := tripAt.Add(61 * time.Second)
		if !g.allow(probe1At) || !g.allow(probe1At) {
			t.Fatalf("%s: allow must be read-only and true after cooldown", code)
		}
		g.start("probe-1", probe1At)
		if g.allow(probe1At.Add(100 * time.Millisecond)) {
			t.Fatalf("%s: concurrent request allowed while single probe in flight", code)
		}

		probe1End := probe1At.Add(time.Second)
		g.finish("probe-1", code, probe1End)
		if g.allow(probe1End.Add(time.Second)) || g.allow(probe1End.Add(59*time.Second)) {
			t.Fatalf("%s: failed probe must re-enter 60s cooldown", code)
		}

		probe2At := probe1End.Add(61 * time.Second)
		if !g.allow(probe2At) {
			t.Fatalf("%s: expected probe window after second cooldown", code)
		}
		g.start("probe-2", probe2At)
		if g.allow(probe2At.Add(100 * time.Millisecond)) {
			t.Fatalf("%s: second probe must remain single-flight", code)
		}

		probe2End := probe2At.Add(time.Second)
		g.finish("probe-2", "", probe2End)

		normalAt := probe2End.Add(time.Second)
		if !g.allow(normalAt) {
			t.Fatalf("%s: gate should open after empty-code probe success", code)
		}
		g.start("norm-1", normalAt)
		if !g.allow(normalAt.Add(100 * time.Millisecond)) {
			t.Fatalf("%s: normal traffic should allow concurrency after recovery", code)
		}
		g.finish("norm-1", "", normalAt.Add(200*time.Millisecond))
	}
}

func TestDirectRoute(t *testing.T) {
	avail := map[string]struct{}{
		"gemini-helium-medium": {},
		"gemini-carbon-medium": {},
	}

	model, reason := directRoute(avail, "light", "", "gemini-carbon-medium", 0.95)
	if model != "gemini-helium-medium" || reason == "" {
		t.Fatalf("expected gemini-helium-medium with reason, got (%q, %q)", model, reason)
	}

	if got, _ := directRoute(avail, "light", "gemini-carbon-medium", "gemini-carbon-medium", 0.95); got != "gemini-carbon-medium" {
		t.Fatalf("explicit model must stay unchanged, got %q", got)
	}

	noHelium := map[string]struct{}{"gemini-carbon-medium": {}}
	if got, _ := directRoute(noHelium, "light", "", "gemini-carbon-medium", 0.95); got != "gemini-carbon-medium" {
		t.Fatalf("missing target model must stay unchanged, got %q", got)
	}
	if got, _ := directRoute(nil, "light", "", "gemini-carbon-medium", 0.95); got != "gemini-carbon-medium" {
		t.Fatalf("nil available set must stay unchanged, got %q", got)
	}

	if got, _ := directRoute(avail, "light", "", "gemini-carbon-medium", 0); got != "gemini-carbon-medium" {
		t.Fatalf("exhausted quota must stay unchanged, got %q", got)
	}

	if got, _ := directRoute(avail, "heavy", "", "gemini-carbon-medium", 0.95); got != "gemini-carbon-medium" {
		t.Fatalf("non-light kind must stay unchanged, got %q", got)
	}
}

func waitForReaders(t *testing.T, key string, n int) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		defaultQueryGroup.mu.Lock()
		matched := false
		for k, c := range defaultQueryGroup.calls {
			if k.key == key && c.waiters == n {
				matched = true
			}
		}
		defaultQueryGroup.mu.Unlock()
		if matched {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("readers did not join", key)
}
