package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestACPSessionModelSuccess(t *testing.T) {
	tests := []struct {
		name, raw, want, wantSID string
		wantSet                  bool
	}{
		{
			"already current",
			`{"sessionId":"s-1","models":{"currentModelId":"gemini-2.5-pro","availableModels":[{"modelId":"gemini-2.5-pro","name":"Pro"}]}}`,
			"gemini-2.5-pro", "s-1", false,
		},
		{
			"current without list",
			`{"sessionId":"s-2","models":{"currentModelId":"gemini-2.5-pro"}}`,
			"gemini-2.5-pro", "s-2", false,
		},
		{
			"needs set exact match",
			`{"sessionId":"s-3","modes":{"currentModeId":"code"},"models":{"currentModelId":"gemini-2.5-flash","availableModels":[{"modelId":"gemini-2.5-flash","name":"Flash"},{"modelId":"gemini-2.5-pro","name":"Pro"}]}}`,
			"gemini-2.5-pro", "s-3", true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sid, needSet, err := acpSessionModel(json.RawMessage(tc.raw), tc.want)
			if err != nil || sid != tc.wantSID || needSet != tc.wantSet {
				t.Fatalf("got (%q, %v, %v), want (%q, %v, nil)", sid, needSet, err, tc.wantSID, tc.wantSet)
			}
		})
	}
}

func TestACPSessionModelUnavailable(t *testing.T) {
	tests := []struct {
		name, raw, want string
	}{
		{"missing models", `{"sessionId":"s-1"}`, "gemini-2.5-pro"},
		{"null models", `{"sessionId":"s-1","models":null}`, "gemini-2.5-pro"},
		{"empty list", `{"sessionId":"s-1","models":{"currentModelId":"gemini-2.5-flash","availableModels":[]}}`, "gemini-2.5-pro"},
		{"name not id", `{"sessionId":"s-1","models":{"currentModelId":"gemini-2.5-flash","availableModels":[{"modelId":"gemini-2.5-flash","name":"gemini-2.5-pro"}]}}`, "gemini-2.5-pro"},
		{"case mismatch", `{"sessionId":"s-1","models":{"currentModelId":"gemini-2.5-flash","availableModels":[{"modelId":"gemini-2.5-pro","name":"Pro"}]}}`, "GEMINI-2.5-PRO"},
		{"prefix mismatch", `{"sessionId":"s-1","models":{"currentModelId":"gemini-2.5-flash","availableModels":[{"modelId":"gemini-2.5-pro","name":"Pro"}]}}`, "gemini-2.5"},
		{"empty want", `{"sessionId":"s-1","models":{"currentModelId":"","availableModels":[{"modelId":"","name":"Empty"}]}}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sid, needSet, err := acpSessionModel(json.RawMessage(tc.raw), tc.want)
			if !errors.Is(err, errACPModelUnavailable) || sid != "" || needSet {
				t.Fatalf("got (%q, %v, %v), want (\"\", false, errACPModelUnavailable)", sid, needSet, err)
			}
		})
	}
}

func TestACPSessionModelErrorsAndNoLeak(t *testing.T) {
	const secret = "SECRET_CANARY_98765"
	invalidJSONs := []string{
		"",
		"null",
		"[]",
		`{"sessionId":"` + secret + `"`,
		`{"sessionId":123,"extra":"` + secret + `"}`,
		`{"sessionId":"s-1","models":"` + secret + `"}`,
	}
	badSIDs := []string{
		`{"models":{"currentModelId":"` + secret + `"}}`,
		`{"sessionId":"","models":{"currentModelId":"` + secret + `"}}`,
		`{"sessionId":"   ","models":{"currentModelId":"` + secret + `"}}`,
		`{"sessionId":" ` + secret + ` "}`,
		`{"sessionId":"a\n` + secret + `"}`,
	}

	var jsonErr, sidErr error
	for _, raw := range invalidJSONs {
		sid, needSet, err := acpSessionModel(json.RawMessage(raw), secret)
		if err == nil || sid != "" || needSet || errors.Is(err, errACPModelUnavailable) || strings.Contains(err.Error(), secret) {
			t.Fatalf("invalid json %q: got (%q, %v, %v)", raw, sid, needSet, err)
		}
		jsonErr = err
	}
	for _, raw := range badSIDs {
		sid, needSet, err := acpSessionModel(json.RawMessage(raw), secret)
		if err == nil || sid != "" || needSet || errors.Is(err, errACPModelUnavailable) || errors.Is(err, jsonErr) || strings.Contains(err.Error(), secret) {
			t.Fatalf("bad sid %q: got (%q, %v, %v)", raw, sid, needSet, err)
		}
		sidErr = err
	}
	if errors.Is(jsonErr, sidErr) {
		t.Fatalf("invalid json and bad sid must return distinct errors")
	}
	_, _, err := acpSessionModel(
		json.RawMessage(`{"sessionId":"s-1","models":{"currentModelId":"cur-`+secret+`","availableModels":[{"modelId":"avail-`+secret+`","name":"name-`+secret+`"}]}}`),
		"want-"+secret,
	)
	if !errors.Is(err, errACPModelUnavailable) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unavailable err = %v", err)
	}
}
