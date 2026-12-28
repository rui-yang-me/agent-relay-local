package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestFailureCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil", err: nil, want: ""},
		{name: "canceled", err: context.Canceled, want: failureCodeCanceled},
		{name: "wrapped_canceled", err: fmt.Errorf("run: %w", context.Canceled), want: failureCodeCanceled},
		{name: "timeout", err: context.DeadlineExceeded, want: failureCodeTimeout},
		{name: "wrapped_timeout", err: fmt.Errorf("query: %w", context.DeadlineExceeded), want: failureCodeTimeout},
		{name: "exec_not_found", err: exec.ErrNotFound, want: failureCodeExecNotFound},
		{name: "wrapped_exec_not_found", err: fmt.Errorf("agy: %w", exec.ErrNotFound), want: failureCodeExecNotFound},
		{name: "output_too_large", err: errProviderOutputTooLarge, want: failureCodeOutputTooLarge},
		{name: "wrapped_output_too_large", err: fmt.Errorf("read: %w", errProviderOutputTooLarge), want: failureCodeOutputTooLarge},
		{name: "quota_low", err: errors.New("gemini quota at or below 10% threshold"), want: failureCodeQuotaLow},
		{name: "wrapped_quota_low", err: fmt.Errorf("select: %w", errors.New("gemini quota at or below 10% threshold")), want: failureCodeQuotaLow},
		{name: "model_not_found", err: errors.New("requested model not found"), want: failureCodeModelUnavailable},
		{name: "model_none_eligible", err: errors.New("no eligible gemini model available"), want: failureCodeModelUnavailable},
		{name: "model_disallowed", err: errors.New("requested model must be a Gemini Neon or Carbon model"), want: failureCodeModelUnavailable},
		{name: "model_family", err: errors.New("requested model must be a Gemini Hydrogen, Neon or Carbon model"), want: failureCodeModelUnavailable},
		{name: "model_invalid", err: errors.New("invalid model"), want: failureCodeModelUnavailable},
		{name: "invalid_usage_json", err: errors.New("invalid usage json"), want: failureCodeInvalidResponse},
		{name: "usage_failed", err: errors.New("usage query did not succeed"), want: failureCodeInvalidResponse},
		{name: "missing_window", err: errors.New("missing required usage window"), want: failureCodeInvalidResponse},
		{name: "invalid_exec_json", err: errors.New("invalid agy json response"), want: failureCodeInvalidResponse},
		{name: "exec_status", err: errors.New("agy response status not SUCCESS"), want: failureCodeInvalidResponse},
		{name: "exec_error_field", err: errors.New("agy response contains error"), want: failureCodeInvalidResponse},
		{name: "exec_finish_reason", err: errors.New("agy response had abnormal finished reason"), want: failureCodeInvalidResponse},
		{name: "exec_empty", err: errors.New("agy response is empty"), want: failureCodeInvalidResponse},
		{name: "denied_actions", err: errors.New("agy response reported denied actions"), want: failureCodePermissionDenied},
		{name: "os_permission", err: fmt.Errorf("open: %w", os.ErrPermission), want: failureCodePermissionDenied},
		{name: "exit_code_1", err: errors.New("agy exited with code 1"), want: failureCodeExecFailed},
		{name: "exit_code_127", err: errors.New("agy exited with code 127"), want: failureCodeExecFailed},
		{name: "wrapped_exit_code", err: fmt.Errorf("exec: %w", errors.New("agy exited with code 137")), want: failureCodeExecFailed},
		{name: "malformed_exit_code", err: errors.New("agy exited with code abc"), want: failureCodeUnknown},
		{name: "unknown_with_secret", err: errors.New("failed auth Bearer sk-secret-token-123"), want: failureCodeUnknown},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := failureCode(tc.err)
			if got != tc.want {
				t.Fatalf("failureCode(%v) = %q, want %q", tc.err, got, tc.want)
			}
			if got != "" {
				if strings.Contains(got, "secret") || strings.Contains(got, "127") || strings.Contains(got, "137") {
					t.Fatalf("failureCode leaked raw details: %q", got)
				}
				for i := 0; i < len(got); i++ {
					c := got[i]
					if (c < 'a' || c > 'z') && c != '_' {
						t.Fatalf("failureCode returned non-snake_case code %q", got)
					}
				}
			}
		})
	}
}
