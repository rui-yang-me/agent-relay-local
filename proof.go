package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	reGoPass = regexp.MustCompile(`^--- PASS:\s+[^/\s]+(?:\s|$)`)
	reGoBad  = regexp.MustCompile(`^(?:\s*--- (?:SKIP|FAIL):\s+\S+|FAIL(?:\s|$))`)
	reUtRan  = regexp.MustCompile(`^Ran\s+(\d+)\s+tests?(?:\s+in\s+[\d.]+s)?$`)
	reUtBad  = regexp.MustCompile(`^(?:FAILED(?:\s|$)|OK\s*\()|\s\.\.\.\s+(?:skipped|FAIL|ERROR|unexpected success|expected failure)\b`)
	rePtSum  = regexp.MustCompile(`^=*\s*(.+?)\s+in\s+[\d.]+s(?:\s+\([^)]*\))?\s*=*$`)
	rePtItem = regexp.MustCompile(`^(\d+)\s+(passed|warning|warnings|deselected|failed|error|errors|skipped|skip|xfailed|xfail|xpassed|xpass|interrupted)$`)
	rePtBad  = regexp.MustCompile(`^(?:\S+::.+\s+(?:FAILED|ERROR|SKIPPED|XFAIL|XPASS)(?:\s|$)|(?:FAILED|ERROR|SKIPPED)\s+\[)`)
	reTapPl  = regexp.MustCompile(`^1\.\.(\d+)$`)
	reTapOK  = regexp.MustCompile(`^ok(?:\s+\d+)?(?:\s|$)`)
	reTapBad = regexp.MustCompile(`(?i)^\s*(?:not ok(?:\s|$)|bail out!|ok(?:\s+\d+)?\b.*#\s*(?:SKIP|TODO)\b)`)
	reTapSum = regexp.MustCompile(`^#\s*(tests|pass|fail|cancelled|skipped|todo)\s+(\d+)$`)
)

func checkProof(format, log, marker string) error {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(log, "\r\n", "\n"), "\r", "\n"), "\n")
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "go":
		passed := 0
		for _, raw := range lines {
			if line := strings.TrimRight(raw, " \t"); reGoBad.MatchString(line) {
				return fmt.Errorf("go: failure or skip: %s", strings.TrimSpace(line))
			} else if reGoPass.MatchString(line) {
				passed++
			}
		}
		if passed == 0 || !strings.Contains("\n"+log+"\n", "\nPASS\n") {
			return errors.New("go: no top-level PASS")
		}
	case "unittest":
		ran, ok := 0, false
		for _, raw := range lines {
			line := strings.TrimSpace(raw)
			if reUtBad.MatchString(line) {
				return fmt.Errorf("unittest: failure or skip: %s", line)
			}
			if m := reUtRan.FindStringSubmatch(line); m != nil {
				n, err := strconv.Atoi(m[1])
				if err != nil || n == 0 {
					return errors.New("unittest: zero or invalid test count")
				}
				ran, ok = ran+n, false
			} else if line == "OK" && ran > 0 {
				ok = true
			}
		}
		if ran == 0 || !ok {
			return errors.New("unittest: missing Ran N tests and OK")
		}
	case "pytest":
		return checkPytest(lines)
	case "tap":
		return checkTap(lines)
	case "marker":
		if strings.TrimSpace(marker) == "" || strings.ContainsAny(marker, "\r\n") {
			return errors.New("marker: empty or multiline marker")
		}
		for _, line := range lines {
			if line == marker {
				return nil
			}
		}
		return errors.New("marker: exact line not found")
	default:
		return fmt.Errorf("unknown format: %q", format)
	}
	return nil
}

func checkPytest(lines []string) error {
	passed := 0
next:
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if rePtBad.MatchString(line) {
			return fmt.Errorf("pytest: failure or skip: %s", line)
		}
		m := rePtSum.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m[1]), "no tests ran") {
			return errors.New("pytest: no tests ran")
		}
		lp, bad := 0, ""
		for _, part := range strings.Split(m[1], ",") {
			im := rePtItem.FindStringSubmatch(strings.TrimSpace(part))
			if im == nil {
				continue next
			}
			n, err := strconv.Atoi(im[1])
			if err != nil {
				return fmt.Errorf("pytest: invalid count: %s", part)
			}
			if im[2] == "passed" {
				lp += n
			} else if n > 0 && im[2] != "warning" && im[2] != "warnings" && im[2] != "deselected" {
				bad = im[1] + " " + im[2]
			}
		}
		if bad != "" || lp == 0 {
			return fmt.Errorf("pytest: invalid summary: %s", line)
		}
		passed += lp
	}
	if passed == 0 {
		return errors.New("pytest: no passing summary")
	}
	return nil
}

func checkTap(lines []string) error {
	var plan, topOK, tests, pass int
	var hasPlan, hasTests, hasPass bool
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t")
		if reTapBad.MatchString(line) {
			return fmt.Errorf("tap: failure or skip: %s", strings.TrimSpace(line))
		}
		if m := reTapPl.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil || n == 0 {
				return errors.New("tap: zero or invalid plan")
			}
			plan, hasPlan = plan+n, true
		} else if reTapOK.MatchString(line) {
			topOK++
		} else if m := reTapSum.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[2])
			if err != nil || ((m[1] == "tests" || m[1] == "pass") && n == 0) || (m[1] != "tests" && m[1] != "pass" && n > 0) {
				return fmt.Errorf("tap: invalid summary %s=%s", m[1], m[2])
			}
			if m[1] == "tests" {
				tests, hasTests = tests+n, true
			} else if m[1] == "pass" {
				pass, hasPass = pass+n, true
			}
		}
	}
	if topOK == 0 || (hasPlan && topOK != plan) || (hasTests && (!hasPass || pass != tests)) || (!hasPlan && !(hasTests && hasPass)) {
		return errors.New("tap: missing or inconsistent proof")
	}
	return nil
}
