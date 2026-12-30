package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestRepoSnapshotBoundary(t *testing.T) {
	d := t.TempDir()
	git := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = d
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatal(e, string(b))
		}
	}
	git("init", "-q")
	write := func(p, s string) {
		if e := os.WriteFile(filepath.Join(d, p), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("a.go", "before")
	write(".env", "blocked")
	if err := os.Symlink("a.go", filepath.Join(d, "alias")); err != nil {
		t.Fatal(err)
	}
	git("add", "-f", "a.go", ".env", "alias")
	write("a.go", "working")
	write("other", "untracked")
	dest := filepath.Join(t.TempDir(), "src")
	f, h, e := repoSnapshot(context.Background(), d, dest)
	if e != nil || !slices.Equal(f, []string{"a.go"}) {
		t.Fatal(f, e)
	}
	b, e := os.ReadFile(filepath.Join(dest, "a.go"))
	if e != nil || string(b) != "working" {
		t.Fatal(e)
	}
	write("a.go", "changed")
	_, next, e := repoSnapshot(context.Background(), d, "")
	if e != nil || h == next {
		t.Fatal("stale snapshot", e)
	}
}
func TestRepoOwnership(t *testing.T) {
	a := repoJob{Name: "l2", Targets: []string{"os/lidar.go"}, Files: []string{"os/lidar.go"}, Tests: []string{"TestDevice"}, Task: "fix"}
	b := repoJob{Name: "cfg", Targets: []string{"os/config.go"}, Files: []string{"os/config.go"}, Tests: []string{"TestModes"}, Task: "fix"}
	jobs := []repoJob{a, b}
	paths := []string{"os/lidar.go", "os/config.go"}
	if err := validateRepoJobs(jobs, paths); err != nil {
		t.Fatal(err)
	}
	bad := b
	bad.Files = a.Files
	bad.Targets = a.Targets
	if validateRepoJobs([]repoJob{a, bad}, paths) == nil {
		t.Fatal("target overlap")
	}
	ids, err := failedOwners(jobs, "--- FAIL: TestModes/mixed (0.01s)\n--- FAIL: TestModes (0.01s)")
	if err != nil || !slices.Equal(ids, []int{1}) {
		t.Fatal(ids, err)
	}
	if _, e := failedOwners(jobs, "--- FAIL: TestUnknown (0.01s)"); e == nil {
		t.Fatal("unknown ownership")
	}
	msg := repoFeedback(a, "=== RUN   TestDevice\n    device error\n--- FAIL: TestDevice (0s)\n=== RUN   TestModes\n    other message")
	if !strings.Contains(msg, "device error") || strings.Contains(msg, "other message") {
		t.Fatal(msg)
	}
}
func TestRepoLockedCaches(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "go.sum"), []byte("../bad v1.0.0 h1:x\n../bad v1.0.0/go.mod h1:x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := repoGoProxy(d, d); e == nil {
		t.Fatal("unsafe module path")
	}
	if err := os.WriteFile(filepath.Join(d, "package-lock.json"), []byte(`{"packages":{"node_modules/x":{"integrity":"sha512-not-valid"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := repoNpm(d, d); e == nil {
		t.Fatal("invalid npm hash")
	}
}

func TestRepoRepairOnlyOwner(t *testing.T) {
	dir := t.TempDir()
	plan := repoPlan{Rounds: 2, Jobs: []repoJob{
		{Name: "one", Targets: []string{"a.go"}, Tests: []string{"TestA"}},
		{Name: "two", Targets: []string{"b.go"}, Tests: []string{"TestB"}},
	}}
	checks := 0
	check := func() (string, bool, error) {
		checks++
		if checks == 2 {
			return "=== RUN   TestB\n    bad value\n--- FAIL: TestB (0.0s)", false, nil
		}
		return "ok", true, nil
	}
	var calls sync.Map
	ask := func(ctx context.Context, w io.Writer, j repoJob, msg string) (map[string]string, error) {
		_, again := calls.LoadOrStore(j.Name, true)
		if again && (j.Name != "two" || !strings.Contains(msg, "bad value")) {
			return nil, errors.New("wrong task or feedback")
		}
		return map[string]string{j.Targets[0]: fmt.Sprintf("package sample\nconst V = %t\n", again)}, nil
	}
	if err := runRepoLoop(context.Background(), io.Discard, plan, dir, check, func() error { return nil }, ask); err != nil {
		t.Fatal(err)
	}
	for file, v := range map[string]string{"a.go": "false", "b.go": "true"} {
		b, e := os.ReadFile(filepath.Join(dir, file))
		if e != nil || !strings.Contains(string(b), v) || checks != 3 {
			t.Fatal(file, e, checks)
		}
	}
}

// Exercise real offline compiles with deterministic deliveries; no provider calls.
func TestRepoRepairContainer(t *testing.T) {
	image := os.Getenv("RELAY_TEST_IMAGE")
	if image == "" {
		t.Skip("requires repo image")
	}
	dir := t.TempDir()
	src := map[string]string{
		"go.mod":     "module injected\ngo 1.27\n",
		"logic/a.go": "package logic\nconst A=0",
		"logic/b.go": "package logic\nconst B=0",
		"logic/check_test.go": `package logic
import "testing"
func TestA(t *testing.T){ if A!=1{t.Error("expected A=1")} }
func TestB(t *testing.T){ if B!=2{t.Error("expected B=2")} }`,
	}
	if e := os.Mkdir(filepath.Join(dir, "logic"), 0700); e != nil {
		t.Fatal(e)
	}
	var files []string
	for f, b := range src {
		files = append(files, f)
		if e := os.WriteFile(filepath.Join(dir, f), []byte(b), 0600); e != nil {
			t.Fatal(e)
		}
	}
	plan := repoPlan{Rounds: 2, Jobs: []repoJob{
		{Name: "A", Targets: []string{"logic/a.go"}, Tests: []string{"TestA"}},
		{Name: "B", Targets: []string{"logic/b.go"}, Tests: []string{"TestB"}},
	}}
	counters := [2]int{}
	check := func() (string, bool, error) {
		return repoCheck(context.Background(), image, dir, files, nil, []string{"go", "./logic", "TestA|TestB"})
	}
	ask := func(ctx context.Context, w io.Writer, j repoJob, msg string) (map[string]string, error) {
		i := int(j.Name[0] - 'A')
		counters[i]++
		if !strings.Contains(msg, "expected "+j.Name+"=") {
			return nil, fmt.Errorf("missing feedback %s", msg)
		}
		return map[string]string{j.Targets[0]: fmt.Sprintf("package logic\nconst %s=%d", j.Name, counters[i])}, nil
	}
	if e := runRepoLoop(context.Background(), io.Discard, plan, dir, check, func() error { return nil }, ask); e != nil {
		t.Fatal(e)
	}
	if counters != [2]int{1, 2} {
		t.Fatal(counters)
	}
}

func TestRepoNodeOwner(t *testing.T) {
	jobs := []repoJob{{Name: "js", Files: []string{"x.js"}, Targets: []string{"x.js"}, Task: "fix"}}
	if err := validateRepoJobs(jobs, []string{"x.js"}); err != nil {
		t.Fatal(err)
	}
	idx, e := failedOwners(jobs, "/work/src/src/x.js:3\nSyntaxError")
	if e != nil || !slices.Equal(idx, []int{0}) {
		t.Fatal(idx, e)
	}
}
