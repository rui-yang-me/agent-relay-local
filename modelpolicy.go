package main

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"strings"
)

const (
	directPolicyEnv     = "RELAY_MODEL_POLICY"
	directPolicyMaxSize = 16 << 10

	directReasonDefaultV1       = "default_v1"
	directReasonPolicyV1        = "policy_v1"
	directReasonExplicit        = "explicit_model"
	directReasonProtectedKind   = "protected_kind"
	directReasonUnsupportedKind = "unsupported_kind"
	directReasonLowQuota        = "low_quota"
	directReasonInvalidPolicy   = "invalid_policy"
	directReasonUnavailable     = "unavailable"
)

type directPolicy struct {
	light    []string
	standard []string
}

func directDefaultPolicy() directPolicy {
	return directPolicy{
		light:    []string{"gemini-helium-medium"},
		standard: []string{"gemini-helium-high", "gemini-4-neon-medium"},
	}
}

func directRoute(available map[string]struct{}, kind, explicit, actual string, rem float64) (model, reason string) {
	if strings.TrimSpace(explicit) != "" {
		return actual, directReasonExplicit
	}
	kind = strings.TrimSpace(kind)
	switch kind {
	case "complex", "design":
		return actual, directReasonProtectedKind
	case "light", "standard":
	default:
		return actual, directReasonUnsupportedKind
	}
	if math.IsNaN(rem) || math.IsInf(rem, 0) || rem <= 0.10 {
		return actual, directReasonLowQuota
	}

	if rem <= conserveAt {
		if kind == "light" {
			if _, ok := available["gemini-helium-medium"]; ok {
				return "gemini-helium-medium", directReasonLowQuota
			}
		}
		return actual, directReasonLowQuota
	}
	policy, custom, ok := directLoadPolicy()
	if !ok {
		return actual, directReasonInvalidPolicy
	}

	candidates := policy.standard
	if kind == "light" {
		candidates = policy.light
	}
	for _, id := range candidates {
		if !directAllowedModel(id) {
			continue
		}
		if _, ok := available[id]; ok {
			if custom {
				return id, directReasonPolicyV1
			}
			return id, directReasonDefaultV1
		}
	}
	return actual, directReasonUnavailable
}

func directLoadPolicy() (directPolicy, bool, bool) {
	raw := os.Getenv(directPolicyEnv)
	if raw == "" {
		return directDefaultPolicy(), false, true
	}
	p, ok := directParsePolicy(raw)
	if !ok {
		return directPolicy{}, true, false
	}
	return p, true, true
}

func directParsePolicy(raw string) (directPolicy, bool) {
	if len(raw) > directPolicyMaxSize {
		return directPolicy{}, false
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return directPolicy{}, false
	}

	var (
		p            directPolicy
		seenVersion  bool
		seenLight    bool
		seenStandard bool
	)

	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return directPolicy{}, false
		}
		key, ok := ktok.(string)
		if !ok {
			return directPolicy{}, false
		}
		switch key {
		case "version":
			if seenVersion {
				return directPolicy{}, false
			}
			vtok, err := dec.Token()
			if err != nil {
				return directPolicy{}, false
			}
			num, ok := vtok.(json.Number)
			if !ok || string(num) != "1" {
				return directPolicy{}, false
			}
			seenVersion = true
		case "light":
			if seenLight {
				return directPolicy{}, false
			}
			list, ok := directParseModelList(dec)
			if !ok {
				return directPolicy{}, false
			}
			p.light = list
			seenLight = true
		case "standard":
			if seenStandard {
				return directPolicy{}, false
			}
			list, ok := directParseModelList(dec)
			if !ok {
				return directPolicy{}, false
			}
			p.standard = list
			seenStandard = true
		default:
			return directPolicy{}, false
		}
	}

	tok, err = dec.Token()
	if err != nil || tok != json.Delim('}') {
		return directPolicy{}, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return directPolicy{}, false
	}
	if !seenVersion || !seenLight || !seenStandard {
		return directPolicy{}, false
	}
	return p, true
}

func directParseModelList(dec *json.Decoder) ([]string, bool) {
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil, false
	}
	seen := make(map[string]struct{})
	var list []string
	for dec.More() {
		etok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		id, ok := etok.(string)
		if !ok || !directAllowedModel(id) {
			return nil, false
		}
		if _, dup := seen[id]; dup {
			return nil, false
		}
		seen[id] = struct{}{}
		list = append(list, id)
	}
	tok, err = dec.Token()
	if err != nil || tok != json.Delim(']') {
		return nil, false
	}
	return list, true
}

func directAllowedModel(id string) bool {
	switch id {
	case "gemini-4-neon-medium", "gemini-4-neon-high",
		"gemini-4-hydrogen-medium", "gemini-4-hydrogen-high",
		"gemini-helium-medium", "gemini-helium-high":
		return true
	default:
		return false
	}
}
