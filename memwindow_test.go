package main

import (
	"testing"
	"time"
)

const testMiB = uint64(1 << 20)

func TestMemoryWindowInitialAndLevels(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	step := 15 * time.Second

	t.Run("first_normal_allows_8_with_nonzero_outs", func(t *testing.T) {
		var w memoryWindow
		if got := w.sample(base, 1, 512*testMiB, true); got != 8 {
			t.Fatalf("first normal sample = %d, want 8", got)
		}
		if got := w.sample(base.Add(step), 1, 512*testMiB, true); got != 8 {
			t.Fatalf("second normal sample = %d, want 8", got)
		}
	})

	t.Run("first_warning_starts_at_2_then_ramps_on_normal", func(t *testing.T) {
		var w memoryWindow
		if got := w.sample(base, 2, 100*testMiB, true); got != 2 {
			t.Fatalf("initial warning sample = %d, want 2", got)
		}
		wants := []int{4, 6, 8, 8}
		for i, want := range wants {
			now := base.Add(time.Duration(i+1) * step)
			if got := w.sample(now, 1, 100*testMiB, true); got != want {
				t.Fatalf("normal ramp step %d = %d, want %d", i+1, got, want)
			}
		}
	})

	t.Run("first_critical_starts_at_1_then_ramps_on_normal", func(t *testing.T) {
		var w memoryWindow
		if got := w.sample(base, 4, 100*testMiB, true); got != 1 {
			t.Fatalf("initial critical sample = %d, want 1", got)
		}
		wants := []int{3, 5, 7, 8, 8}
		for i, want := range wants {
			now := base.Add(time.Duration(i+1) * step)
			if got := w.sample(now, 1, 100*testMiB, true); got != want {
				t.Fatalf("recovery step %d = %d, want %d", i+1, got, want)
			}
		}
	})
}

func TestMemoryWindowWarningThresholdsAndSlidingWindow(t *testing.T) {
	base := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	step := 15 * time.Second

	t.Run("under_64mib_waits_60s_then_ramps_to_6", func(t *testing.T) {
		var w memoryWindow
		startOuts := 32 * testMiB
		deltas := []uint64{0, 16 * testMiB, 32 * testMiB, 48 * testMiB}
		for i, d := range deltas {
			now := base.Add(time.Duration(i) * step)
			if got := w.sample(now, 2, startOuts+d, true); got != 2 {
				t.Fatalf("t=%ds (<60s) cap = %d, want 2", i*15, got)
			}
		}
		under64 := startOuts + 64*testMiB - 1
		if got := w.sample(base.Add(4*step), 2, under64, true); got != 4 {
			t.Fatalf("t=60s (<64MiB) cap = %d, want 4", got)
		}
		if got := w.sample(base.Add(5*step), 2, under64, true); got != 6 {
			t.Fatalf("t=75s (<64MiB) cap = %d, want 6", got)
		}
		if got := w.sample(base.Add(6*step), 2, under64, true); got != 6 {
			t.Fatalf("t=90s (<64MiB) cap = %d, want 6", got)
		}
	})

}
func TestHostRecovery(t *testing.T) {
	for _, tc := range []struct {
		m    uint64
		want int
	}{{63, 6}, {64, 4}, {255, 4}, {256, 2}} {
		var w memoryWindow
		now := time.Unix(0, 0)
		for i := 0; i < 6; i++ {
			w.sample(now, 2, 0, true)
			now = now.Add(15 * time.Second)
		}
		if w.sample(now, 2, tc.m<<20, true) != tc.want {
			t.Fatal(tc)
		}
		if w.sample(now.Add(time.Second), 4, 0, false) != 1 {
			t.Fatal("critical")
		}
		if w.sample(now.Add(2*time.Second), 1, 0, true) != 1 {
			t.Fatal("early ramp")
		}
	}
}
func TestSwapRead(t *testing.T) {
	h := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n"
	l := "Swapouts:   42.\n"
	if n, ok := parseSwapOut(h + l); !ok || n != 42*16384 {
		t.Fatal(n)
	}
	for _, bad := range []string{h, l, h + h + l, h + l + l, h + "Swapouts: 18446744073709551615."} {
		if _, ok := parseSwapOut(bad); ok {
			t.Fatal(bad)
		}
	}
}
func TestSwapReset(t *testing.T) {
	for _, gap := range []int{15, 31} {
		var w memoryWindow
		for i := 0; i < 6; i++ {
			w.sample(time.Unix(int64(i*15), 0), 2, 100, true)
		}
		if got := w.sample(time.Unix(int64(75+gap), 0), 2, uint64(gap*4), true); got != 2 {
			t.Fatal(got)
		}
	}
}
