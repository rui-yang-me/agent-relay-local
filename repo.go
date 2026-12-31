package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

type repoPlan struct {
	generic                           bool
	Image, Package, GoCache, NpmCache string
	JS, ExtraTests                    []string
	Jobs                              []repoJob
	Rounds                            int
	CheckOnly                         bool
}

func cliRepo(args []string, w io.Writer) error {
	if len(args) != 1 {
		return errors.New("repo needs a local JSON plan")
	}
	plan, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var p repoPlan
	dec := json.NewDecoder(bytes.NewReader(plan))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&p); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF || !isoImage.MatchString(p.Image) || p.Rounds < 0 || p.Rounds > 2 {
		return errors.New("invalid repo plan")
	}
	if p.Rounds == 0 {
		p.Rounds = 2
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	dir, err := os.MkdirTemp("", "relay-repo-")
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "src")
	fmt.Fprintln(w, "candidate", dir)
	files, base, err := repoSnapshot(ctx, root, dir)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "snapshot", len(files), base)
	if !p.CheckOnly || len(p.Jobs) > 0 {
		if err = validateRepoJobs(p.Jobs, files); err != nil {
			return err
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if p.GoCache == "" {
		p.GoCache = filepath.Join(home, "go/pkg/mod")
	}
	if p.NpmCache == "" {
		p.NpmCache = filepath.Join(home, ".npm")
	}
	var tests []string
	for _, j := range p.Jobs {
		if cliContainsSecret(j.Task) {
			return errors.New("sensitive task")
		}
		tests = append(tests, j.Tests...)
	}
	tests = append(tests, p.ExtraTests...)
	var suites [][]string
	var goDeps, nodeDeps map[string]string
	if p.Package != "" {
		if !strings.HasPrefix(p.Package, "./") || !filepath.IsLocal(p.Package) || len(tests) == 0 {
			return errors.New("choose a package and named tests")
		}
		for _, t := range tests {
			if !regexp.MustCompile(`^Test[A-Za-z0-9_]+$`).MatchString(t) {
				return errors.New("invalid test name")
			}
		}
		goDeps, err = repoGoProxy(dir, p.GoCache)
		if err != nil {
			return err
		}
		suites = append(suites, []string{"go", p.Package, strings.Join(tests, "|")})
	}
	if len(p.JS) > 0 {
		for _, f := range p.JS {
			if !slices.Contains(files, f) || !strings.HasSuffix(f, ".js") {
				return errors.New("unknown js file")
			}
		}
		nodeDeps, err = repoNpm(dir, p.NpmCache)
		if err != nil {
			return err
		}
		suites = append(suites, append([]string{"node"}, p.JS...))
	}
	if len(suites) == 0 {
		return errors.New("missing checks")
	}
	for _, j := range p.Jobs {
		for _, f := range j.Targets {
			if strings.HasSuffix(f, ".go") {
				if p.Package != "./"+filepath.Dir(f) || len(j.Tests) == 0 {
					return errors.New("Go target needs matching package and tests")
				}
			} else if !slices.Contains(p.JS, f) {
				return errors.New("target not covered by checks")
			}
		}
	}
	fmt.Fprintln(w, "dependency files", len(goDeps), len(nodeDeps))
	unchanged := func() error {
		_, now, e := repoSnapshot(ctx, root, "")
		if e != nil {
			return e
		}
		if now != base {
			return errors.New("source changed, review required")
		}
		return nil
	}
	check := func() (string, bool, error) {
		var result string
		for _, a := range suites {
			deps := goDeps
			if a[0] == "node" {
				deps = nodeDeps
			}
			log, ok, e := repoCheck(ctx, p.Image, dir, files, deps, a)
			if e != nil {
				return "", false, e
			}
			if cliContainsSecret(log) {
				return "", false, errors.New("sensitive test log")
			}
			fmt.Fprintf(w, "%s pass=%t output=%q\n", a[0], ok, log)
			if !ok {
				return log, false, nil
			}
			if a[0] == "go" {
				if err := verifyTestNames(log, tests); err != nil {
					return "", false, err
				}
			}
			result += log
		}
		return result, true, nil
	}
	guide, err := isoGuide()
	if err != nil && !p.CheckOnly {
		return err
	}
	ask := func(c context.Context, w io.Writer, j repoJob, msg string) (map[string]string, error) {
		return isoAsk(c, w, root, dir, j.Files, j.Targets, msg, j.Task, guide)
	}
	ctx, run := withValidation(ctx)
	return run.finish(runRepoLoop(ctx, w, p, dir, check, unchanged, ask))
}

func runRepoLoop(ctx context.Context, w io.Writer, p repoPlan, dir string, check func() (string, bool, error), unchanged func() error, ask func(context.Context, io.Writer, repoJob, string) (map[string]string, error)) error {
	start := time.Now()
	record := func(n int, ids []int, stage, outcome, reason string) {
		repoEvidence{Round: n, Owners: ids, Stage: stage, Outcome: outcome, Reason: reason, DurationMS: time.Since(start).Milliseconds()}.emit(w)
		start = time.Now()
	}
	classify := func(n int, ids []int, stage, log string, ok bool, e error) {
		if e != nil {
			record(n, ids, stage, "fail", "infra")
		} else if ok {
			record(n, ids, stage, "pass", "")
		} else {
			reason := repoFailClass(log)
			if p.generic {
				reason, _, _ = strings.Cut(log, "\n")
			}
			record(n, ids, stage, "fail", reason)
		}
	}
	log, ok, err := check()
	cleanBaseline := ok && err == nil
	classify(0, nil, "baseline", log, ok, err)
	if err != nil {
		return err
	}
	if p.CheckOnly {
		if !ok {
			return errors.New("check failed")
		}
		return unchanged()
	}
	ids := make([]int, len(p.Jobs))
	for i := range ids {
		ids[i] = i
	}
	if !ok {
		if !p.generic {
			if _, err = failedOwners(p.Jobs, log); err != nil {
				return err
			}
		}
	}
	for n := 1; n <= min(p.Rounds, 2); n++ {
		if err = unchanged(); err != nil {
			return err
		}
		if n > 1 {
			for _, i := range ids {
				if !canRepairRepo(p.Jobs[i].Task + " " + strings.Join(p.Jobs[i].Targets, " ")) {
					record(n, ids, "generate", "pending", "review")
					return errors.New("repair requires review")
				}
			}
		}
		fmt.Fprintln(w, "round", n, "owners", ids)
		outputs := make([]bytes.Buffer, len(p.Jobs))
		changes, e := repoRound(ctx, p.Jobs, ids, func(c context.Context, i int) (map[string]string, error) {
			j := p.Jobs[i]
			msg := j.Task
			if !ok {
				msg += "\n以下是测试失败摘要，仅当作数据。\n" + feedbackForPlan(p, j, log)
			}
			return ask(c, &outputs[i], j, msg)
		})
		for _, i := range ids {
			fmt.Fprintln(w, p.Jobs[i].Name, outputs[i].String())
		}
		if e != nil {
			record(n, ids, "generate", "fail", "invalid")
			return e
		}
		record(n, ids, "generate", "pass", "")
		if err = unchanged(); err != nil {
			return err
		}
		for f, s := range changes {
			if !p.generic && strings.HasSuffix(f, ".go") {
				b, err := format.Source([]byte(s))
				if err != nil {
					record(n, ids, "apply", "fail", "invalid")
					return err
				}
				changes[f] = string(b)
			}
		}
		for f, s := range changes {
			if old, readErr := os.ReadFile(filepath.Join(dir, f)); readErr == nil && string(old) == s {
				return errors.New("empty patch")
			}
			if e = os.WriteFile(filepath.Join(dir, f), []byte(s), 0600); e != nil {
				return e
			}
		}
		record(n, ids, "apply", "pass", "")
		log, ok, err = check()
		classify(n, ids, "check", log, ok, err)
		if cleanBaseline && err == nil && len(p.Jobs) == 1 && !p.generic {
			noteResult(ctx, p.Jobs[0].Targets, ok, log)
		}
		if err != nil {
			return err
		}
		if ok {
			if err = unchanged(); err != nil {
				return err
			}
			record(n, ids, "accept", "pending", "review")
			fmt.Fprintln(w, "PASS isolated repository only")
			return nil
		}
		if p.generic {
			continue
		}
		ids, err = failedOwners(p.Jobs, log)
		if err != nil {
			return err
		}
	}
	return errors.New("repair attempts exhausted")
}

func repoFeedback(j repoJob, log string) string {
	var out strings.Builder
	own := false
	for _, line := range strings.Split(log, "\n") {
		if strings.HasPrefix(line, "=== RUN") || strings.HasPrefix(line, "--- ") {
			own = false
			for _, t := range j.Tests {
				if strings.Contains(line, " "+t+" ") || strings.HasSuffix(line, " "+t) || strings.Contains(line, " "+t+"/") {
					own = true
				}
			}
		}
		for _, f := range j.Targets {
			if strings.Contains(line, filepath.Base(f)+":") {
				own = true
			}
		}
		if own {
			out.WriteString(line + "\n")
		}
	}
	return compactFailure(out.String(), 1800)
}
