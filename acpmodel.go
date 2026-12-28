package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
)

var (
	errACPInvalidJSON      = errors.New("acp: invalid session response")
	errACPInvalidSessionID = errors.New("acp: invalid session id")
	errACPModelUnavailable = errors.New("acp: model unavailable")
)

type acpModelInfo struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

type acpModelsState struct {
	AvailableModels []acpModelInfo `json:"availableModels"`
	CurrentModelID  string         `json:"currentModelId"`
}

type acpSessionNewResult struct {
	SessionID string          `json:"sessionId"`
	Models    *acpModelsState `json:"models"`
}

func acpSessionModel(raw json.RawMessage, want string) (sid string, needSet bool, err error) {
	var res *acpSessionNewResult
	if uerr := json.Unmarshal(raw, &res); uerr != nil || res == nil {
		return "", false, errACPInvalidJSON
	}
	if res.SessionID == "" || strings.TrimSpace(res.SessionID) != res.SessionID || strings.ContainsFunc(res.SessionID, unicode.IsControl) {
		return "", false, errACPInvalidSessionID
	}
	if strings.TrimSpace(want) == "" || res.Models == nil {
		return "", false, errACPModelUnavailable
	}
	if res.Models.CurrentModelID == want {
		return res.SessionID, false, nil
	}
	if slices.ContainsFunc(res.Models.AvailableModels, func(m acpModelInfo) bool {
		return m.ModelID == want
	}) {
		return res.SessionID, true, nil
	}
	return "", false, errACPModelUnavailable
}
