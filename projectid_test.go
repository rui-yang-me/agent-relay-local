package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestValidGroup(t *testing.T) {
	valid := []string{"a", "1", "proj_1.2-x", "项目名称_01.a-b", strings.Repeat("中", 64)}
	for _, s := range valid {
		if !validGroup(s) {
			t.Errorf("validGroup(%q) = false, want true", s)
		}
	}
	invalid := []string{"", ".", "..", "-a", "_a", ".a", "a b", "a/b", "a:b", strings.Repeat("中", 65), "\xff"}
	for _, s := range invalid {
		if validGroup(s) {
			t.Errorf("validGroup(%q) = true, want false", s)
		}
	}
}

func TestIdentifyProjectAlias(t *testing.T) {
	got, err := identifyProject("", "项目_1.0-a")
	if err != nil || got != "alias:项目_1.0-a" {
		t.Fatalf("got %q, %v; want alias:项目_1.0-a", got, err)
	}
	if _, err := identifyProject("", "-bad"); err == nil {
		t.Fatal("expected error for invalid alias")
	}
	if _, err := identifyProject("", ""); err == nil {
		t.Fatal("expected error for empty workspace")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = cleanGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestIdentifyProjectGitAndWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	repo := filepath.Join(base, "secret-repo")
	sub := filepath.Join(repo, "sub", "dir")
	wt := filepath.Join(base, "wt1")
	link := filepath.Join(base, "repo-link")

	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-m", "init")
	runGit(t, repo, "worktree", "add", wt, "-b", "wt1")

	t.Setenv("GIT_DIR", filepath.Join(base, "bogus.git"))
	t.Setenv("GIT_COMMON_DIR", filepath.Join(base, "bogus.git"))
	t.Setenv("GIT_WORK_TREE", base)

	re := regexp.MustCompile(`^git:[0-9a-f]{32}$`)
	want, err := identifyProject(repo, "")
	if err != nil || !re.MatchString(want) {
		t.Fatalf("repo key = %q, %v", want, err)
	}
	if strings.Contains(want, "secret-repo") {
		t.Fatalf("key leaked path: %q", want)
	}
	for name, p := range map[string]string{"subdir": sub, "worktree": wt} {
		if got, err := identifyProject(p, ""); err != nil || got != want {
			t.Fatalf("%s key = %q, %v; want %q", name, got, err, want)
		}
	}
	if err := os.Symlink(repo, link); err == nil {
		if got, err := identifyProject(link, ""); err != nil || got != want {
			t.Fatalf("symlink key = %q, %v; want %q", got, err, want)
		}
	}

	plain := filepath.Join(base, "plain-dir")
	plainLink := filepath.Join(base, "plain-link")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	dirRe := regexp.MustCompile(`^dir:[0-9a-f]{32}$`)
	dirKey, err := identifyProject(plain, "")
	if err != nil || !dirRe.MatchString(dirKey) {
		t.Fatalf("plain key = %q, %v", dirKey, err)
	}
	if strings.Contains(dirKey, "plain-dir") {
		t.Fatalf("dir key leaked path: %q", dirKey)
	}
	if err := os.Symlink(plain, plainLink); err == nil {
		if got, err := identifyProject(plainLink, ""); err != nil || got != dirKey {
			t.Fatalf("plain symlink key = %q, %v; want %q", got, err, dirKey)
		}
	}
}
