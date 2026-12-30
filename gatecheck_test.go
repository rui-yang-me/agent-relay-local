package main

import "testing"

func TestVerifyTestNames(t *testing.T) {
	tests := []struct {
		name    string
		log     string
		names   []string
		wantErr bool
	}{
		{"empty_names_nil", "", nil, false},
		{"empty_names_fail_log", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\nFAIL\n", []string{}, false},
		{"single_exact_pass", "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\n", []string{"TestA"}, false},
		{"multi_pass_with_subtest", "=== RUN   TestB\n=== RUN   TestB/sub\n--- PASS: TestB/sub (0.00s)\n--- PASS: TestB (1.23s)\n=== RUN   TestA\n--- PASS: TestA (0.05s)\nPASS\n", []string{"TestA", "TestB"}, false},
		{"subtest_only", "=== RUN   TestA\n=== RUN   TestA/sub\n--- PASS: TestA/sub (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"indented_subtest_only", "=== RUN   TestA\n=== RUN   TestA/sub\n    --- PASS: TestA/sub (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"skipped", "=== RUN   TestA\n--- SKIP: TestA (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"failed", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\nFAIL\n", []string{"TestA"}, true},
		{"pass_and_fail_same_test", "=== RUN   TestA\n--- PASS: TestA (0.00s)\n--- FAIL: TestA (0.00s)\nFAIL\n", []string{"TestA"}, true},
		{"pass_and_skip_same_test", "=== RUN   TestA\n--- PASS: TestA (0.00s)\n--- SKIP: TestA (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"no_match_other_test", "=== RUN   TestOther\n--- PASS: TestOther (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"missing_one_of_two", "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\n", []string{"TestA", "TestB"}, true},
		{"prefix_name_spoof", "=== RUN   TestAB\n--- PASS: TestAB (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"regex_meta_name", "=== RUN   TestXA\n--- PASS: TestXA (0.00s)\nPASS\n", []string{"Test.A"}, true},
		{"empty_log", "", []string{"TestA"}, true},
		{"spoof_test_log_prefix", "=== RUN   TestA\n    a_test.go:10: --- PASS: TestA (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"spoof_leading_space", "=== RUN   TestA\n --- PASS: TestA (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"spoof_line_prefix", "=== RUN   TestA\nINFO: --- PASS: TestA (0.00s)\nPASS\n", []string{"TestA"}, true},
		{"spoof_trailing_text", "=== RUN   TestA\n--- PASS: TestA (0.00s) fake\nPASS\n", []string{"TestA"}, true},
		{"spoof_missing_duration", "=== RUN   TestA\n--- PASS: TestA\nPASS\n", []string{"TestA"}, true},
		{"spoof_bad_duration", "=== RUN   TestA\n--- PASS: TestA (abc)\nPASS\n", []string{"TestA"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyTestNames(tc.log, tc.names)
			if (err != nil) != tc.wantErr {
				t.Fatalf("verifyTestNames(%q, %v) err = %v, wantErr = %v", tc.log, tc.names, err, tc.wantErr)
			}
		})
	}
}
