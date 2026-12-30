package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompactFailure(t *testing.T) {
	t.Run("go test failure and strip success", func(t *testing.T) {
		in := strings.Join([]string{
			"=== RUN   TestPass",
			"--- PASS: TestPass (0.00s)",
			"ok  \texample.com/ok\t0.01s",
			"=== RUN   TestFail",
			"    foo_test.go:12: got 1, want 2",
			"--- FAIL: TestFail (0.01s)",
			"FAIL",
		}, "\n")
		got := compactFailure(in, 1024)
		for _, want := range []string{"foo_test.go:12: got 1, want 2", "--- FAIL: TestFail"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
		for _, drop := range []string{"TestPass", "--- PASS:", "ok  \texample.com/ok"} {
			if strings.Contains(got, drop) {
				t.Fatalf("unexpected %q in %q", drop, got)
			}
		}
	})
	t.Run("compile error and strip success", func(t *testing.T) {
		in := strings.Join([]string{
			"# example.com/broken",
			"./main.go:10:5: undefined: missingSym",
			"./main.go:12:1: syntax error: unexpected }, expecting )",
			"PASS",
			"ok  \texample.com/good\t0.00s",
		}, "\n")
		got := compactFailure(in, 1024)
		for _, want := range []string{"./main.go:10:5: undefined: missingSym", "./main.go:12:1: syntax error: unexpected }, expecting )"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
		for _, drop := range []string{"example.com/good", "PASS"} {
			if strings.Contains(got, drop) {
				t.Fatalf("unexpected %q in %q", drop, got)
			}
		}
	})
	t.Run("deduplicates lines", func(t *testing.T) {
		in := "./a.go:5:2: undefined: dupSym\n./a.go:5:2: undefined: dupSym\n--- FAIL: TestDup (0.00s)\n--- FAIL: TestDup (0.00s)"
		got := compactFailure(in, 1024)
		for _, s := range []string{"undefined: dupSym", "--- FAIL: TestDup"} {
			if n := strings.Count(got, s); n != 1 {
				t.Fatalf("count(%q)=%d in %q, want 1", s, n, got)
			}
		}
	})
	t.Run("utf8 byte limit", func(t *testing.T) {
		in := "--- FAIL: TestUTF8 (0.00s)\n./a.go:1:1: undefined: 错误信息测试中文边界\n"
		full := compactFailure(in, 1024)
		if !utf8.ValidString(full) || !strings.Contains(full, "错误信息测试中文边界") {
			t.Fatalf("unexpected full output: %q", full)
		}
		for limit := 1; limit < len(full); limit++ {
			got := compactFailure(in, limit)
			if len(got) > limit || !utf8.ValidString(got) {
				t.Fatalf("limit=%d len=%d valid=%v got=%q", limit, len(got), utf8.ValidString(got), got)
			}
		}
	})
}
