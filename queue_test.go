package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func queueTestNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func queueTestHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "relay-home")
	t.Setenv("RELAY_HOME", home)
	got, err := queueHomeDir()
	queueTestNoErr(t, err)
	return got
}

func queueTestAssertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	queueTestNoErr(t, err)
	if got := st.Mode().Perm(); got != want {
		t.Fatalf("%s perm = %#o, want %#o", filepath.Base(path), got, want)
	}
}

func TestQueueRecoverInterruptedAndBlocked(t *testing.T) {
	home := queueTestHome(t)
	ws, ts := t.TempDir(), time.Unix(1700000000, 0).UTC()
	queueTestNoErr(t, queueWriteJobs(home, []Job{
		{ID: "run1", Request: Request{Prompt: "a", Workspace: ws, Kind: queueKindStandard}, State: queueStateRunning, Created: ts, Updated: ts},
		{ID: "dep1", Request: Request{Prompt: "b", Workspace: ws, Kind: queueKindStandard, Depends: []string{"run1"}}, State: queueStateQueued, Created: ts, Updated: ts},
		{ID: "dep2", Request: Request{Prompt: "c", Workspace: ws, Kind: queueKindStandard, Depends: []string{"dep1"}}, State: queueStateQueued, Created: ts, Updated: ts},
	}))
	got, err := List()
	queueTestNoErr(t, err)
	saved, err := queueReadJobs(home)
	queueTestNoErr(t, err)
	again, err := List()
	queueTestNoErr(t, err)
	want := [][2]string{
		{queueStateInterrupted, "worker exited unexpectedly"},
		{queueStateBlocked, "dependency run1 interrupted"},
		{queueStateBlocked, "dependency dep1 blocked"},
	}
	for _, jobs := range [][]Job{got, saved, again} {
		if len(jobs) != len(want) {
			t.Fatalf("len(jobs) = %d, want %d", len(jobs), len(want))
		}
		for i, w := range want {
			if jobs[i].State != w[0] || jobs[i].Message != w[1] {
				t.Fatalf("job[%d] = (%s, %q), want (%s, %q)", i, jobs[i].State, jobs[i].Message, w[0], w[1])
			}
		}
	}
	lock, err := queueTryLockWorker(home)
	if err != nil || lock == nil {
		t.Fatalf("worker.lock held unexpectedly: lock=%v err=%v", lock, err)
	}
	_ = lock.Close()
}

func TestQueueInvalidDepends(t *testing.T) {
	home, ws := queueTestHome(t), t.TempDir()
	for _, deps := range [][]string{{""}, {"-bad"}, {"_bad"}, {"../escape"}, {strings.Repeat("a", 65)}, {"missing1"}} {
		if _, err := Submit(Request{Prompt: "p", Workspace: ws, Depends: deps}); err == nil {
			t.Fatalf("Submit(%v) succeeded, want error", deps)
		}
	}
	if jobs, err := queueReadJobs(home); err != nil || len(jobs) != 0 {
		t.Fatalf("queueReadJobs = (%d, %v), want empty", len(jobs), err)
	}
}

func TestQueueNormalizeWorkspace(t *testing.T) {
	base := t.TempDir()
	ws, link, file := filepath.Join(base, "repo"), filepath.Join(base, "repo-link"), filepath.Join(base, "file.txt")
	queueTestNoErr(t, os.MkdirAll(filepath.Join(ws, "sub"), 0o755))
	queueTestNoErr(t, os.Symlink(ws, link))
	queueTestNoErr(t, os.WriteFile(file, []byte("x"), 0o600))
	cwd, err := os.Getwd()
	queueTestNoErr(t, err)
	rel, err := filepath.Rel(cwd, ws)
	queueTestNoErr(t, err)
	want, err := queueNormalizeWorkspace(ws)
	queueTestNoErr(t, err)
	for _, raw := range []string{" " + ws + "/./sub/.. ", link, link + "/./sub/..", rel} {
		if got, err := queueNormalizeWorkspace(raw); err != nil || got != want {
			t.Fatalf("queueNormalizeWorkspace(%q) = (%q, %v), want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{file, filepath.Join(base, "missing")} {
		if _, err := queueNormalizeWorkspace(bad); err == nil {
			t.Fatalf("queueNormalizeWorkspace(%q) succeeded, want error", bad)
		}
	}
}

func TestQueueFilePermissions(t *testing.T) {
	home := queueTestHome(t)
	queueTestNoErr(t, queueWriteJobs(home, []Job{}))
	_, err := List()
	queueTestNoErr(t, err)
	queueTestAssertPerm(t, home, 0o700)
	for _, name := range []string{"active.json", "queue.lock", "worker.lock"} {
		queueTestAssertPerm(t, filepath.Join(home, name), 0o600)
	}
}
