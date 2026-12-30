package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var testResultLine = regexp.MustCompile(`^--- (PASS|FAIL|SKIP): (\S+) \([0-9]+\.[0-9]{2}s\)$`)

func verifyTestNames(log string, names []string) error {
	if len(names) == 0 {
		return nil
	}

	passed := make(map[string]bool)
	failed := make(map[string]bool)
	skipped := make(map[string]bool)

	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimSuffix(line, "\r")
		m := testResultLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		switch m[1] {
		case "PASS":
			passed[m[2]] = true
		case "FAIL":
			failed[m[2]] = true
		case "SKIP":
			skipped[m[2]] = true
		}
	}

	for _, name := range names {
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return errors.New("invalid test name")
		}
		if failed[name] {
			return fmt.Errorf("test failed: %s", name)
		}
		if skipped[name] {
			return fmt.Errorf("test skipped: %s", name)
		}
		if !passed[name] {
			return fmt.Errorf("missing passed test: %s", name)
		}
	}
	return nil
}
