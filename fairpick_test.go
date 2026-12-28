package main

import (
	"reflect"
	"testing"
)

func TestFairPickerEmptyAndReset(t *testing.T) {
	var p fairPicker
	if got := p.pick(nil); got != "" {
		t.Fatalf("nil weights: got %q", got)
	}
	if got := p.pick(map[string]int{}); got != "" {
		t.Fatalf("empty weights: got %q", got)
	}
	_ = p.pick(map[string]int{"a": 4, "b": 2})
	if got := p.pick(nil); got != "" || len(p.cur) != 0 {
		t.Fatalf("expected cleared state, got %q cur=%v", got, p.cur)
	}
}

func TestFairPickerExact422AndSmoothness(t *testing.T) {
	var p fairPicker
	w := map[string]int{"a": 4, "b": 2, "c": 2}
	counts := map[string]int{}
	seq := make([]string, 0, 8)
	for range 8 {
		k := p.pick(w)
		seq = append(seq, k)
		counts[k]++
	}
	if counts["a"] != 4 || counts["b"] != 2 || counts["c"] != 2 {
		t.Fatalf("expected 4:2:2, got %v (seq=%v)", counts, seq)
	}
	want := []string{"a", "b", "c", "a", "a", "b", "c", "a"}
	if !reflect.DeepEqual(seq, want) {
		t.Fatalf("unexpected sequence: got %v want %v", seq, want)
	}
}

func TestFairPickerEqualWeightsRoundRobin(t *testing.T) {
	var p fairPicker
	w := map[string]int{"p3": 3, "p1": 3, "p2": 3}
	want := []string{"p1", "p2", "p3", "p1", "p2", "p3"}
	for i, exp := range want {
		if got := p.pick(w); got != exp {
			t.Fatalf("step %d: got %q want %q", i, got, exp)
		}
	}
}

func TestFairPickerIdleBorrowAndDynamicNoStarvation(t *testing.T) {
	var p fairPicker
	full := map[string]int{"a": 8, "b": 1, "c": 1}
	idleA := map[string]int{"b": 1, "c": 1}

	for range 20 {
		_ = p.pick(full)
	}

	got1 := p.pick(idleA)
	got2 := p.pick(idleA)
	if !((got1 == "b" && got2 == "c") || (got1 == "c" && got2 == "b")) {
		t.Fatalf("idle borrow failed: got %q, %q", got1, got2)
	}
	if _, exists := p.cur["a"]; exists {
		t.Fatalf("stale project state retained: %v", p.cur)
	}

	withNew := map[string]int{"a": 8, "b": 1, "c": 1, "d": 1}
	seen := map[string]int{}
	for range 11 {
		seen[p.pick(withNew)]++
	}
	for k, w := range withNew {
		if seen[k] != w {
			t.Fatalf("starvation or skew for %s: got %d want %d (all=%v)", k, seen[k], w, seen)
		}
	}
}

func TestFairPickerRejoinCleanState(t *testing.T) {
	var p fairPicker
	for range 5 {
		_ = p.pick(map[string]int{"x": 8, "y": 1})
	}
	_ = p.pick(map[string]int{"y": 1})
	if _, ok := p.cur["x"]; ok {
		t.Fatalf("removed key x still in state: %v", p.cur)
	}
	counts := map[string]int{}
	w := map[string]int{"x": 2, "y": 2}
	for range 4 {
		counts[p.pick(w)]++
	}
	if counts["x"] != 2 || counts["y"] != 2 {
		t.Fatalf("rejoined project unbalanced: %v", counts)
	}
}
