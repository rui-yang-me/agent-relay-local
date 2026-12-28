package main

import (
	"math"
	"testing"
	"time"
)

func TestZeroValueAndModes(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cases := []struct {
		mode string
		init int
		max  int
	}{
		{"auto", 4, 8},
		{"", 4, 8},
		{"performance", 6, 8},
		{"economy", 2, 4},
		{"background", 1, 3},
	}
	for _, tc := range cases {
		var w adaptiveWindow
		if got := w.capacity(now, tc.mode, 1.0, false); got != tc.init {
			t.Fatalf("mode %q init=%d want %d", tc.mode, got, tc.init)
		}
		for range 20 {
			w.observe(now, true, false, true, 20*time.Millisecond)
		}
		if got := w.capacity(now, tc.mode, 1.0, false); got != tc.max {
			t.Fatalf("mode %q max=%d want %d", tc.mode, got, tc.max)
		}
	}
}

func TestQuotaAndPressureCaps(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var w adaptiveWindow
	w.Limit = 8
	w.mode = "performance"
	checks := []struct {
		rem  float64
		pres bool
		want int
	}{
		{0.8, false, 8},
		{0.5, false, 6},
		{0.3, false, 6},
		{0.25, false, 3},
		{0.16, false, 3},
		{0.15, false, 1},
		{0.11, false, 1},
		{0.10, false, 0},
		{0.0, false, 0},
		{math.NaN(), false, 0},
		{0.9, true, 2},
		{0.12, true, 1},
	}
	for _, c := range checks {
		if got := w.capacity(now, "performance", c.rem, c.pres); got != c.want {
			t.Fatalf("rem=%v pres=%v got=%d want=%d", c.rem, c.pres, got, c.want)
		}
	}
}

func TestAIMDCooldownMergeLatencyAndModeRegression(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var w adaptiveWindow
	_ = w.capacity(now, "auto", 1.0, false) // Limit=4

	// Non-rate-limit failure or no backlog must not grow.
	for range 4 {
		w.observe(now, true, false, false, 30*time.Millisecond)
	}
	if w.Limit != 4 {
		t.Fatalf("grew without backlog: %d", w.Limit)
	}
	w.observe(now, true, false, true, 30*time.Millisecond)
	w.observe(now, false, false, true, 30*time.Millisecond)
	for range 3 {
		w.observe(now, true, false, true, 30*time.Millisecond)
	}
	if w.Limit != 4 {
		t.Fatalf("grew across failure: %d", w.Limit)
	}

	// One full successful window with backlog grows +2 -> 6.
	w.observe(now, true, false, true, 30*time.Millisecond)
	if w.Limit != 6 {
		t.Fatalf("want 6 got %d", w.Limit)
	}

	// Severe latency degradation blocks growth.
	for range 6 {
		w.observe(now, true, false, true, 200*time.Millisecond)
	}
	if w.Limit != 6 {
		t.Fatalf("grew on severe latency: %d", w.Limit)
	}

	// Simultaneous rate limits halve once (6 -> 3) and merge during 60s cooldown.
	w.observe(now, false, true, true, 50*time.Millisecond)
	w.observe(now.Add(time.Second), false, true, true, 50*time.Millisecond)
	if w.Limit != 3 {
		t.Fatalf("concurrent limit merge failed: got %d want 3", w.Limit)
	}

	// Mode switch to performance must NOT wipe out degraded concurrency (stays 3, not 6).
	if got := w.capacity(now.Add(2*time.Second), "performance", 1.0, false); got != 3 {
		t.Fatalf("mode switch wiped degradation: got %d want 3", got)
	}

	// Cooldown blocks growth before 60s, allows +2 after 60s.
	for range 10 {
		w.observe(now.Add(59*time.Second), true, false, true, 30*time.Millisecond)
	}
	if w.Limit != 3 {
		t.Fatalf("grew during cooldown: %d", w.Limit)
	}
	after := now.Add(61 * time.Second)
	for range 3 {
		w.observe(after, true, false, true, 30*time.Millisecond)
	}
	if w.Limit != 5 {
		t.Fatalf("after cooldown want 5 got %d", w.Limit)
	}
}
