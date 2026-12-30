package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type verifyPlan struct {
	Image, Format, Marker, Task string
	Files, Targets, Build, Test []string
	Rounds                      int
}

func feedbackForPlan(p repoPlan, j repoJob, log string) string {
	if p.generic {
		return neutralFeedback(log)
	}
	return repoFeedback(j, log)
}

var localCI = regexp.MustCompile(`^([.]gitlab-ci|[.]github/workflows/[a-zA-Z0-9_][-a-zA-Z0-9_.]*)[.]ya?ml$`)
var protectedInput = regexp.MustCompile(`(?i)(^|/)(\.|test[s_./]|spec[s_./]|makefile|dockerfile|package(-lock)?\.json|go\.(mod|sum)|pom.xml|build\.|cargo\.|pyproject\.|cmakelists)|(_test|\.test|\.spec|test)\.[^/]+$|\.(ya?ml|toml|lock|sh)$`)

func (p verifyPlan) validate() error {
	if len(p.Files) > 256 || len(p.Task) > 16000 || !isoImage.MatchString(p.Image) || len(p.Files) == 0 || len(p.Build) == 0 || len(p.Test) == 0 || p.Rounds < 0 || p.Rounds > 2 || !slices.Contains([]string{"go", "unittest", "pytest", "tap", "marker"}, p.Format) {
		return errors.New("require pinned checker, files, build, test and proof format")
	}
	if p.Format == "marker" && (strings.TrimSpace(p.Marker) == "" || strings.ContainsAny(p.Marker, "\r\n")) {
		return errors.New("missing test marker")
	}
	if p.Task != "" && strings.TrimSpace(p.Task) == "" {
		return errors.New("empty task")
	}
	if (len(p.Targets) == 0) != (strings.TrimSpace(p.Task) == "") || cliContainsSecret(p.Task) {
		return errors.New("provide task and targets together")
	}
	seen := map[string]bool{}
	for _, f := range p.Files {
		if cleanRel(f) != f || f == "" || seen[f] || strings.Contains(f, "\\") {
			return errors.New("invalid or duplicate snapshot file")
		}
		seen[f] = true
	}
	for _, f := range p.Targets {
		if !seen[f] || protectedInput.MatchString(f) {
			return errors.New("invalid or protected target")
		}
		delete(seen, f)
	}
	for _, a := range [][]string{p.Build, p.Test} {
		if len(a) > 128 || a[0] == "" || strings.HasPrefix(a[0], "-") || strings.Contains(a[0], "/") && !strings.HasPrefix(a[0], "./") || strings.Contains(a[0], "..") || slices.Contains([]string{"sh", "bash", "zsh", "dash", "env", "sudo", "docker", "ssh"}, filepath.Base(a[0])) {
			return errors.New("invalid program")
		}
		for _, v := range a {
			if len(v) > 2048 || strings.ContainsAny(v, "\x00\n\r") || cliContainsSecret(v) {
				return errors.New("invalid argument")
			}
		}
	}
	return nil
}
func genericCheck(ctx context.Context, p verifyPlan, dir string) (string, bool, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range p.Files {
		b, e := os.ReadFile(filepath.Join(dir, f))
		if e != nil {
			return "", false, e
		}
		if e = tw.WriteHeader(&tar.Header{Name: "src/" + f, Mode: 0600, Size: int64(len(b))}); e != nil {
			return "", false, e
		}
		if _, e = tw.Write(b); e != nil {
			return "", false, e
		}
	}
	if err := tw.Close(); err != nil {
		return "", false, err
	}
	raw, _ := json.Marshal([][]string{p.Build, p.Test})
	log, ok, e := isoRun(ctx, p.Image, &buf, []string{"verify", string(raw)})
	if e != nil {
		return "", false, e
	}
	if cliContainsSecret(log) {
		return "", false, errors.New("sensitive output blocked")
	}
	if ok {
		if err := checkProof(p.Format, log, p.Marker); err != nil {
			return "", false, err
		}
		return "", true, nil
	}
	_, body, _ := strings.Cut(log, "\n")
	if strings.TrimSpace(body) == "" || infraLog.MatchString(body) {
		return "", false, errors.New("missing diagnostic or environment failure")
	}
	return log, false, nil
}

var infraLog = regexp.MustCompile(`(?i)no space left|permission denied|out of memory|network is unreachable|command not found|no module named|cannot find module|connection refused|timed out|not found in registry|no tests (ran|collected)|unable to resolve`)

func cliVerify(args []string, w io.Writer) error {
	root, e := os.Getwd()
	if e != nil {
		return e
	}
	if len(args) > 1 && args[0] == "-suggest" {
		real, e := filepath.EvalSymlinks(root)
		if e != nil {
			return e
		}
		files := map[string]string{}
		budget := cliMaxFilesBytes
		for _, name := range args[1:] {
			rel, parts, err := cliValidateRelPath(name)
			if err != nil {
				if !localCI.MatchString(name) {
					return err
				}
				rel, parts = name, strings.Split(name, "/")
			}
			if rel != name || cliIsSensitivePath(parts) {
				return errors.New("invalid discovery path")
			}
			data, err := cliReadSafeWorkspaceFile(root, real, rel, parts, budget)
			if err != nil {
				return err
			}
			budget -= len(data)
			files[name] = string(data)
		}
		return json.NewEncoder(w).Encode(discoverChecks(files))
	}
	if len(args) != 1 {
		return errors.New("verify requires a local JSON plan")
	}
	f, e := os.Open(args[0])
	if e != nil {
		return e
	}
	defer f.Close()
	var p verifyPlan
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if e = dec.Decode(&p); e != nil {
		return e
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("trailing plan data")
	}
	if e = p.validate(); e != nil {
		return e
	}
	spans := map[string]span{}
	base, e := cliLoadWorkspaceFiles(root, p.Files, spans)
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "relay-verified-")
	if e != nil {
		return e
	}
	if len(p.Targets) == 0 {
		defer os.RemoveAll(dir)
	} else {
		fmt.Fprintln(w, "candidate", dir)
	}
	for f, s := range spans {
		path := filepath.Join(dir, f)
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		if e = os.WriteFile(path, []byte(base[s.Start:s.End]), 0600); e != nil {
			return e
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 45*time.Minute)
	defer stop()
	ctx, v := withValidation(ctx)
	unchanged := func() error {
		now, err := cliLoadWorkspaceFiles(root, p.Files, nil)
		if err != nil || now != base {
			return errors.New("source changed")
		}
		return ctx.Err()
	}
	check := func() (string, bool, error) { return genericCheck(ctx, p, dir) }
	var guide []byte
	if len(p.Targets) > 0 {
		guide, e = isoGuide()
		if e != nil {
			return e
		}
	}
	ask := func(c context.Context, out io.Writer, j repoJob, msg string) (map[string]string, error) {
		return isoAsk(c, out, root, dir, j.Files, j.Targets, msg, j.Task, guide)
	}
	if p.Rounds == 0 {
		p.Rounds = 2
	}
	plan := repoPlan{generic: true, CheckOnly: len(p.Targets) == 0, Rounds: p.Rounds, Jobs: []repoJob{{Name: "verify", Task: p.Task, Files: p.Files, Targets: p.Targets}}}
	return v.finish(runRepoLoop(ctx, w, plan, dir, check, unchanged, ask))
}
