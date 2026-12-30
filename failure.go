package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

const (
	failureCodeCanceled         = "canceled"
	failureCodeTimeout          = "timeout"
	failureCodeExecNotFound     = "exec_not_found"
	failureCodeOutputTooLarge   = "output_too_large"
	failureCodeQuotaLow         = "quota_low"
	failureCodeModelUnavailable = "model_unavailable"
	failureCodeInvalidResponse  = "invalid_response"
	failureCodePermissionDenied = "permission_denied"
	failureCodeExecFailed       = "exec_failed"
	failureCodeUnknown          = "unknown"
)

func failureCode(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.Canceled):
		return failureCodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return failureCodeTimeout
	case errors.Is(err, exec.ErrNotFound):
		return failureCodeExecNotFound
	case errors.Is(err, errProviderOutputTooLarge):
		return failureCodeOutputTooLarge
	case errors.Is(err, os.ErrPermission):
		return failureCodePermissionDenied
	}
	if code := failureCodeFromErrChain(err, 0); code != "" {
		return code
	}
	return failureCodeUnknown
}

func failureCodeFromErrChain(err error, depth int) string {
	if err == nil || depth > 32 {
		return ""
	}
	if code := failureCodeFromMessage(err.Error()); code != "" {
		return code
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return failureCodeFromErrChain(u.Unwrap(), depth+1)
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range u.Unwrap() {
			if code := failureCodeFromErrChain(child, depth+1); code != "" {
				return code
			}
		}
	}
	return ""
}

func failureCodeFromMessage(raw string) string {
	msg := strings.TrimSpace(raw)
	switch msg {
	case "model quota at or below 10% threshold", "gemini quota at or below 10% threshold":
		return failureCodeQuotaLow
	case "requested model not found",
		"no eligible gemini model available",
		"requested model must be a Gemini Neon or Carbon model",
		"requested model must be a Gemini Hydrogen, Neon or Carbon model",
		"invalid model":
		return failureCodeModelUnavailable
	case "agy response reported denied actions":
		return failureCodePermissionDenied
	case "invalid usage json", "missing requested model usage group", "duplicate model usage group",
		"usage query did not succeed",
		"duplicate Gemini Models usage group",
		"missing Gemini Models usage group",
		"unexpected usage window",
		"duplicate usage window",
		"missing remaining fraction",
		"invalid remaining fraction",
		"invalid reset time",
		"missing required usage window",
		"invalid agy json response",
		"agy response status not SUCCESS",
		"agy response contains error",
		"agy response had abnormal finished reason",
		"agy response is empty":
		return failureCodeInvalidResponse
	}
	if failureCodeIsAgyExit(msg) {
		return failureCodeExecFailed
	}
	return ""
}

func failureCodeIsAgyExit(msg string) bool {
	rest, ok := strings.CutPrefix(msg, "agy exited with code ")
	if !ok || rest == "" {
		return false
	}
	if rest[0] == '-' {
		rest = rest[1:]
		if rest == "" {
			return false
		}
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}
