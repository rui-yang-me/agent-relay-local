package main

import "testing"

func TestCheckProof(t *testing.T) {
	tests := []struct {
		name    string
		format  string
		log     string
		marker  string
		wantErr bool
	}{
		{"go pass", "go", "=== RUN   TestOK\n--- PASS: TestOK (0.00s)\nPASS\nok  \texample.com/p\t0.001s\n", "", false},
		{"go empty", "go", "", "", true},
		{"go no tests", "go", "testing: warning: no tests to run\nPASS\nok  \texample.com/p\t0.001s\n", "", true},
		{"go no test files", "go", "?   \texample.com/p\t[no test files]\n", "", true},
		{"go skip", "go", "=== RUN   TestSkip\n--- SKIP: TestSkip (0.00s)\nPASS\nok  \texample.com/p\t0.001s\n", "", true},
		{"go fail", "go", "=== RUN   TestFail\n--- FAIL: TestFail (0.00s)\nFAIL\nexit status 1\n", "", true},
		{"go subtest pass only", "go", "=== RUN   TestOK\n--- PASS: TestOK (0.00s)\n", "", true},
		{"go indented pass only", "go", "=== RUN   TestOK\n  PASS\n", "", true},
		{"unittest pass", "unittest", "..\n----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nOK\n", "", false},
		{"unittest empty", "unittest", "", "", true},
		{"unittest no tests", "unittest", "----------------------------------------------------------------------\nRan 0 tests in 0.000s\n\nOK\n", "", true},
		{"unittest skip", "unittest", ".s\n----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nOK (skipped=1)\n", "", true},
		{"unittest fail", "unittest", ".F\n----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nFAILED (failures=1)\n", "", true},
		{"unittest error", "unittest", ".E\n----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nFAILED (errors=1)\n", "", true},
		{"pytest pass", "pytest", "======================== 2 passed in 0.05s =========================\n", "", false},
		{"pytest empty", "pytest", "", "", true},
		{"pytest no tests", "pytest", "======================= no tests ran in 0.01s ======================\n", "", true},
		{"pytest skip", "pytest", "================= 1 passed, 1 skipped in 0.05s =====================\n", "", true},
		{"pytest fail", "pytest", "================== 1 failed, 1 passed in 0.05s =====================\n", "", true},
		{"pytest error", "pytest", "================== 1 passed, 1 error in 0.05s ======================\n", "", true},
		{"tap pass", "tap", "TAP version 13\n# Subtest: ok\nok 1 - ok\n1..1\n# tests 1\n# suites 0\n# pass 1\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n# duration_ms 1.0\n", "", false},
		{"tap empty", "tap", "", "", true},
		{"tap no tests", "tap", "TAP version 13\n1..0\n# tests 0\n# suites 0\n# pass 0\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n# duration_ms 1.0\n", "", true},
		{"tap skip", "tap", "TAP version 13\nok 1 - ok\nok 2 - skip # SKIP\n1..2\n# tests 2\n# suites 0\n# pass 1\n# fail 0\n# cancelled 0\n# skipped 1\n# todo 0\n# duration_ms 1.0\n", "", true},
		{"tap todo", "tap", "TAP version 13\nok 1 - ok\nok 2 - todo # TODO\n1..2\n# tests 2\n# suites 0\n# pass 1\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 1\n# duration_ms 1.0\n", "", true},
		{"tap cancelled", "tap", "TAP version 13\nok 1 - ok\nnot ok 2 - cancel\n1..2\n# tests 2\n# suites 0\n# pass 1\n# fail 0\n# cancelled 1\n# skipped 0\n# todo 0\n# duration_ms 1.0\n", "", true},
		{"tap fail", "tap", "TAP version 13\nok 1 - ok\nnot ok 2 - fail\n1..2\n# tests 2\n# suites 0\n# pass 1\n# fail 1\n# cancelled 0\n# skipped 0\n# todo 0\n# duration_ms 1.0\n", "", true},
		{"marker pass", "marker", "head\nPROOF_OK\ntail\n", "PROOF_OK", false},
		{"marker single line", "marker", "PROOF_OK", "PROOF_OK", false},
		{"marker empty log", "marker", "", "PROOF_OK", true},
		{"marker empty marker", "marker", "head\n\ntail\n", "", true},
		{"marker whitespace marker", "marker", "head\n   \ntail\n", "   ", true},
		{"marker substring", "marker", "prefix PROOF_OK suffix\n", "PROOF_OK", true},
		{"marker prefix match", "marker", "PROOF_OK_EXTRA\n", "PROOF_OK", true},
		{"unknown format", "unknown", "PASS\n", "", true},
		{"empty format", "", "PASS\n", "", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProof(tc.format, tc.log, tc.marker)
			if (err != nil) != tc.wantErr {
				t.Fatalf("checkProof(%q, %q, %q) err = %v, wantErr %v", tc.format, tc.log, tc.marker, err, tc.wantErr)
			}
		})
	}
}
