package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

type repoJob struct {
	Name           string
	Files, Targets []string
	Task           string
	Tests          []string
}

var (
	nameRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	testNameRe    = regexp.MustCompile(`^Test[A-Za-z0-9_]+$`)
	failTestRe    = regexp.MustCompile(`^\s*---\s+FAIL:\s+(\S+)`)
	nodeFailureRe = regexp.MustCompile(`^/work/src/src/([^:]+\.js):[0-9]+$`)
	compileRe     = regexp.MustCompile(`^((?:[A-Za-z]:)?[^\s:]+\.[A-Za-z0-9]+):\d+(?::\d+)?:\s`)
	testFileRe    = regexp.MustCompile(`(^|/)__tests__/|(_test|\.(test|spec))\.(go|js|ts)$`)
	allowedExt    = map[string]bool{".go": true, ".js": true}
)

func cleanRel(p string) string {
	if c := path.Clean(strings.ReplaceAll(p, "\\", "/")); p != "" && p == strings.TrimSpace(p) && !strings.HasSuffix(p, "/") && !strings.HasSuffix(p, "\\") && (len(p) < 2 || p[1] != ':') && c != "." && c != ".." && !strings.HasPrefix(c, "/") && !strings.HasPrefix(c, "../") {
		return c
	}
	return ""
}

func validateRepoJobs(jobs []repoJob, tracked []string) error {
	if len(jobs) < 1 || len(jobs) > 8 {
		return fmt.Errorf("jobs count must be 1..8, got %d", len(jobs))
	}
	snap, seen := map[string]bool{}, map[string]bool{}
	for _, p := range tracked {
		snap[cleanRel(p)] = true
	}
	delete(snap, "")
	for _, j := range jobs {
		if !nameRe.MatchString(j.Name) || seen["n:"+j.Name] || strings.TrimSpace(j.Task) == "" || len(j.Files) == 0 || len(j.Targets) == 0 {
			return fmt.Errorf("invalid job %q", j.Name)
		}
		seen["n:"+j.Name] = true
		files := make(map[string]bool, len(j.Files))
		for _, f := range j.Files {
			c := cleanRel(f)
			if c != f || !snap[c] {
				return fmt.Errorf("job %q: file %q not in snapshot", j.Name, f)
			}
			files[c] = true
		}
		for _, t := range j.Targets {
			c := cleanRel(t)
			if c != t || !files[c] || !allowedExt[strings.ToLower(path.Ext(c))] || testFileRe.MatchString(strings.ToLower(c)) || seen["p:"+c] {
				return fmt.Errorf("job %q: invalid target %q", j.Name, t)
			}
			seen["p:"+c] = true
		}
		for _, tn := range j.Tests {
			if !testNameRe.MatchString(tn) || seen["t:"+tn] {
				return fmt.Errorf("job %q: invalid test %q", j.Name, tn)
			}
			seen["t:"+tn] = true
		}
	}
	return nil
}

func failedOwners(jobs []repoJob, log string) ([]int, error) {
	owners, failed, out, sawFail, sawCompile := map[string]int{}, make([]bool, len(jobs)), []int(nil), false, false
	own := func(k string, i int) {
		if p := owners[k]; p != 0 && p != i+1 {
			i = -2
		}
		owners[k] = i + 1
	}
	for i, j := range jobs {
		for _, tn := range j.Tests {
			own("t:"+tn, i)
		}
		for _, t := range j.Targets {
			own("f:"+cleanRel(t), i)
		}
	}
	delete(owners, "f:")
	for _, raw := range strings.Split(log, "\n") {
		line, key := strings.TrimRight(raw, "\r"), ""
		if m := failTestRe.FindStringSubmatch(line); m != nil {
			key, sawFail = "t:"+strings.SplitN(m[1], "/", 2)[0], true
		} else if m := nodeFailureRe.FindStringSubmatch(line); m != nil {
			key, sawFail = "f:"+cleanRel(m[1]), true
		} else if m := compileRe.FindStringSubmatch(line); m != nil {
			key, sawFail, sawCompile = "f:"+cleanRel(m[1]), true, true
		} else if line == "FAIL" || strings.HasPrefix(line, "FAIL\t") || strings.HasPrefix(line, "FAIL ") || strings.HasPrefix(line, "panic:") || strings.HasPrefix(line, "fatal error:") {
			if (strings.HasSuffix(line, "[build failed]") || strings.HasSuffix(line, "[setup failed]")) && !sawCompile {
				return nil, fmt.Errorf("unattributable failure: %s", line)
			}
			sawFail, sawCompile = true, false
		}
		if key != "" {
			if owners[key] <= 0 {
				return nil, fmt.Errorf("cannot attribute failure: %s", strings.TrimSpace(line))
			}
			failed[owners[key]-1] = true
		}
	}
	for i, f := range failed {
		if f {
			out = append(out, i)
		}
	}
	if sawFail && len(out) == 0 {
		return nil, fmt.Errorf("failure in log cannot be attributed")
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no failed owner")
	}
	return out, nil
}
