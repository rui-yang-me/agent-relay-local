package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestVerifyRestrictions(t *testing.T) {
	valid := verifyPlan{Image: "sha256:" + strings.Repeat("0", 64), Files: []string{"mod.py", "test_mod.py", "Makefile"}, Targets: []string{"mod.py"}, Task: "fix function", Build: []string{"make"}, Test: []string{"python3", "-m", "unittest"}, Format: "unittest"}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*verifyPlan){
		func(p *verifyPlan) { p.Files = []string{"../mod.py"} }, func(p *verifyPlan) { p.Targets = []string{"test_mod.py"} }, func(p *verifyPlan) { p.Targets = []string{"Makefile"} }, func(p *verifyPlan) { p.Test = nil }, func(p *verifyPlan) { p.Build = []string{"sh", "-c", "true"} }, func(p *verifyPlan) { p.Image = "latest" }, func(p *verifyPlan) { p.Format = "marker" }, func(p *verifyPlan) { p.Rounds = 3 }, func(p *verifyPlan) { p.Task = "" }, func(p *verifyPlan) { p.Targets = []string{"unknown.py"} },
	} {
		p := valid
		edit(&p)
		if p.validate() == nil {
			t.Fatalf("unsafe plan %v", p)
		}
	}
}
func TestGenericFeedbackLimits(t *testing.T) {
	line := "ValueError: unexpected number"
	got := neutralFeedback(strings.Repeat("PASS\n"+line+"\n", 100) + "错误" + strings.Repeat("啊", 3000))
	if !utf8.ValidString(got) || len(got) > 1800 || strings.Count(got, line) != 1 {
		t.Fatalf("feedback %d %.60s", len(got), got)
	}
}
func TestGenericRepair(t *testing.T) {
	for _, scenario := range []string{"success", "failure", "infra", "drift"} {
		dir := t.TempDir()
		p := repoPlan{generic: true, Rounds: 2, Jobs: []repoJob{{Name: "local", Files: []string{"mod.py"}, Targets: []string{"mod.py"}, Task: "fix calculation"}}}
		calls, checks := 0, 0
		check := func() (string, bool, error) {
			checks++
			if checks == 1 {
				return "", true, nil
			}
			if scenario == "infra" {
				return "", false, errors.New("tool missing")
			}
			if scenario == "success" && checks == 3 {
				return "", true, nil
			}
			return "test\nValueError: wrong", false, nil
		}
		change := func() error {
			if scenario == "drift" && calls > 0 {
				return errors.New("changed")
			}
			return nil
		}
		ask := func(_ context.Context, _ io.Writer, j repoJob, msg string) (map[string]string, error) {
			calls++
			if calls > 1 && !strings.Contains(msg, "ValueError") {
				return nil, errors.New("missing feedback")
			}
			return map[string]string{"mod.py": strings.Repeat("a", calls)}, nil
		}
		err := runRepoLoop(context.Background(), io.Discard, p, dir, check, change, ask)
		if (err == nil) != (scenario == "success") || calls != map[string]int{"success": 2, "failure": 2, "infra": 1, "drift": 1}[scenario] {
			t.Fatal(scenario, calls, checks, err)
		}
		if _, err = os.Stat(filepath.Join(dir, "mod.py")); scenario == "drift" {
			if !os.IsNotExist(err) {
				t.Fatal("stale patch applied")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCIDiscoveryLocalOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	path := ".github/workflows/ci.yml"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("  - run: go test ./...\n  - run: npm publish\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if e := cliVerify([]string{"-suggest", path}, &out); e != nil || strings.TrimSpace(out.String()) != `["go test ./..."]` {
		t.Fatal(e, out.String())
	}
	if _, e := cliLoadWorkspaceFiles(".", []string{path}, nil); e == nil {
		t.Fatal("CI exposed to model")
	}
	if e := os.Symlink("ci.yml", ".github/workflows/alias.yml"); e != nil {
		t.Fatal(e)
	}
	if cliVerify([]string{"-suggest", ".github/workflows/alias.yml"}, io.Discard) == nil {
		t.Fatal("symlink")
	}
}
func TestRealWorldDiscovery(t *testing.T) {
	files := map[string]string{"package.json": `{"packageManager":"yarn@1.22.21","scripts":{"build":"tsc"}}`, ".github/workflows/go.yml": "run: go test -mod=readonly -v ./...", "test_budget.py": "import unittest"}
	got := strings.Join(discoverChecks(files), "\n")
	for _, s := range []string{"yarn run build", "go test -mod=readonly -v ./...", "python3 -m unittest discover"} {
		if !strings.Contains(got, s) {
			t.Fatalf("%q missing %q", got, s)
		}
	}
}
