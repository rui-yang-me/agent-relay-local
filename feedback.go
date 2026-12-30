package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var goDiagRe = regexp.MustCompile(`(?:^|\s)[^\s:]+\.go:\d+(?::\d+)?:(?:\s|$)|(?:^|\s)(?:undefined:|cannot use |syntax error:|declared and not used|imported and not used|missing return|too many arguments|not enough arguments|cannot find package|no Go files in |can't load package:|build failed|link:|vet:)`)

func hasAnyPrefix(s string, ps ...string) bool {
	for _, p := range ps {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func compactFailure(log string, limit int) string {
	if limit <= 0 || log == "" {
		return ""
	}
	var out []string
	seen := map[string]struct{}{}
	add := func(s string) {
		if _, ok := seen[s]; !ok {
			seen[s], out = struct{}{}, append(out, s)
		}
	}
	var pending []string
	collecting := false
	pendingPkg, inFail := "", false
	for _, raw := range strings.Split(log, "\n") {
		if cliContainsSecret(raw) {
			continue
		}
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "=== RUN") {
			collecting = true
			pending = nil
		}
		if strings.HasPrefix(t, "--- ") {
			if strings.HasPrefix(t, "--- FAIL:") {
				for _, line := range pending {
					add(line)
				}
			}
			collecting = false
			pending = nil
		}
		if collecting && (strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t")) {
			pending = append(pending, t)
			continue
		}
		if t == "" || t == "PASS" || hasAnyPrefix(t, "--- PASS:", "--- SKIP:", "=== RUN", "=== PAUSE", "=== CONT", "=== NAME", "ok\t", "ok ", "?\t") {
			inFail, pendingPkg = false, ""
			continue
		}
		if len(t) > 2 && strings.HasPrefix(raw, "# ") && !strings.Contains(t[2:], "  ") {
			pendingPkg, inFail = t, false
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		isHead := t == "FAIL" || hasAnyPrefix(t, "FAIL\t", "FAIL ", "exit status ", "--- FAIL:", "panic:", "fatal error:", "runtime error:", "go: ")
		isDiag := goDiagRe.MatchString(t)
		if !isHead && !isDiag && !(inFail && indented) {
			inFail, pendingPkg = false, ""
			continue
		}
		if pendingPkg != "" {
			add(pendingPkg)
			pendingPkg = ""
		}
		add(t)
		inFail = isDiag || hasAnyPrefix(t, "--- FAIL:", "panic:", "fatal error:", "runtime error:") || (inFail && indented)
	}
	if len(out) == 0 {
		return ""
	}
	total, start := 0, len(out)
	for i := len(out) - 1; i >= 0 && total+len(out[i]) <= limit; i-- {
		total += len(out[i]) + 1
		start = i
	}
	if start == len(out) {
		s, n := out[len(out)-1], limit
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n]
	}
	return strings.Join(out[start:], "\n")
}
