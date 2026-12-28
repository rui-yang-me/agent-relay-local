package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stTestNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func stTestHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "relay-home")
	t.Setenv("RELAY_HOME", home)
	got, err := queueHomeDir()
	stTestNoErr(t, err)
	stTestNoErr(t, os.MkdirAll(got, 0o700))
	return got
}

func stTestJob(id, ws, prompt, state, out string, ts time.Time, deps ...string) Job {
	req := Request{Prompt: prompt, Workspace: ws, Kind: queueKindStandard, Depends: deps}
	return Job{ID: id, Request: req, State: state, Output: out, Created: ts, Updated: ts}
}

func stTestReadJSON(t *testing.T, path string, dst any) {
	t.Helper()
	data, err := os.ReadFile(path)
	stTestNoErr(t, err)
	stTestNoErr(t, json.Unmarshal(data, dst))
}

func stTestExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func stTestChtimes(t *testing.T, home string, jobs ...Job) {
	t.Helper()
	for _, j := range jobs {
		for _, dir := range []string{"history", "artifacts"} {
			if p := filepath.Join(home, dir, j.ID+".json"); stTestExists(t, p) {
				stTestNoErr(t, os.Chtimes(p, j.Updated, j.Updated))
			}
		}
	}
}

func TestStorageMigrateHotGetAccept(t *testing.T) {
	// Keep the migration fixture queued. List and Get otherwise wake a real worker.
	home, ws, base := lockedTestHome(t), t.TempDir(), time.Now().UTC().Truncate(time.Second)
	stTestNoErr(t, storeAtomic(filepath.Join(home, "queue.json"), queueStore{Jobs: []Job{
		stTestJob("done1", ws, "secret-in-1", queueStateSucceeded, "out-done-1", base),
		stTestJob("done2", ws, "secret-in-2", queueStateSucceeded, "out-done-2", base.Add(time.Minute)),
		stTestJob("q1", ws, "active-in-1", queueStateQueued, "", base.Add(2*time.Minute), "done1"),
	}}))
	all, err := List()
	stTestNoErr(t, err)
	if len(all) != 3 || all[0].ID != "done1" || all[2].ID != "q1" {
		t.Fatalf("List() = %+v, want 3 jobs in order", all)
	}
	var active queueStore
	stTestReadJSON(t, filepath.Join(home, "active.json"), &active)
	if len(active.Jobs) != 1 || active.Jobs[0].ID != "q1" || active.Jobs[0].Request.Prompt != "active-in-1" {
		t.Fatalf("active.json = %+v, want only q1", active.Jobs)
	}
	var sum Job
	stTestReadJSON(t, filepath.Join(home, "history", "done1.json"), &sum)
	if sum.Request.Prompt != "" || sum.Output != "" {
		t.Fatalf("history summary kept body: %+v", sum)
	}
	hot, err := queueReadHot(home)
	stTestNoErr(t, err)
	seenActive, seenDep := false, false
	for _, j := range hot {
		if j.ID == "q1" {
			seenActive = j.Request.Prompt == "active-in-1"
		} else {
			seenDep = seenDep || j.ID == "done1"
			if j.Request.Prompt != "" || j.Output != "" {
				t.Fatalf("hot set contains terminal body for %s: %+v", j.ID, j)
			}
		}
	}
	if !seenActive || !seenDep {
		t.Fatalf("hot set missing active or dependency: %+v", hot)
	}
	got, err := Get("done1")
	stTestNoErr(t, err)
	if got.Request.Prompt != "secret-in-1" || got.Output != "out-done-1" {
		t.Fatalf("Get(done1) = %+v, want full body", got)
	}
	stTestNoErr(t, storeAccept(home, "done1"))
	got, err = Get("done1")
	stTestNoErr(t, err)
	if got.Request.Prompt != "" || got.Output != "out-done-1" {
		t.Fatalf("accepted Get(done1) = %+v, want empty prompt and preserved output", got)
	}
	if _, err := Retry("done1"); err == nil {
		t.Fatal("Retry(done1) succeeded after accept, want error")
	}
}

func TestStorageRetentionGC(t *testing.T) {
	home, ws := stTestHome(t), t.TempDir()
	base, secret := time.Now().UTC().Truncate(time.Second), "TOP-SECRET-PROMPT-987654"
	gc1 := stTestJob("gc1", ws, secret, queueStateInterrupted, "gc-out-1", base)
	stTestNoErr(t, queueWriteJobs(home, []Job{gc1}))
	stTestChtimes(t, home, gc1)
	if !stTestExists(t, filepath.Join(home, "artifacts", "gc1.json")) || !stTestExists(t, filepath.Join(home, "history", "gc1.json")) {
		t.Fatal("expected archived artifact and history for gc1")
	}
	stTestNoErr(t, storeCollect(home, nil, base.Add(8*24*time.Hour), true))
	if stTestExists(t, filepath.Join(home, "artifacts", "gc1.json")) || !stTestExists(t, filepath.Join(home, "history", "gc1.json")) {
		t.Fatal("expected 7d GC to remove artifact and keep history")
	}
	if _, err := Retry("gc1"); err == nil {
		t.Fatal("Retry(gc1) succeeded after artifact GC, want error")
	}
	stTestNoErr(t, storeCollect(home, nil, base.Add(91*24*time.Hour), true))
	if stTestExists(t, filepath.Join(home, "history", "gc1.json")) {
		t.Fatal("history summary still exists after 90d GC")
	}
	stTestReadJSON(t, filepath.Join(home, "stats.json"), new(map[string]any))
	stTestNoErr(t, filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), secret) {
			t.Fatalf("prompt leaked in %s", filepath.Base(path))
		}
		return err
	}))
}

func TestStorageCollectLimit(t *testing.T) {
	home, ws, base := stTestHome(t), t.TempDir(), time.Now().UTC().Truncate(time.Second)
	jobs := []Job{
		stTestJob("dep1", ws, "dep-in", queueStateSucceeded, "dep-out", base),
		stTestJob("old1", ws, "o1", queueStateSucceeded, strings.Repeat("a", 12*1024), base.Add(time.Minute)),
		stTestJob("old2", ws, "o2", queueStateSucceeded, strings.Repeat("b", 12*1024), base.Add(2*time.Minute)),
		stTestJob("new1", ws, "n1", queueStateSucceeded, strings.Repeat("c", 12*1024), base.Add(3*time.Minute)),
		stTestJob("act1", ws, "keep-active", queueStateQueued, "", base.Add(4*time.Minute), "dep1"),
	}
	stTestNoErr(t, queueWriteJobs(home, jobs))
	stTestChtimes(t, home, jobs[:4]...)
	stTestNoErr(t, storeCollectLimit(home, jobs[4:], base.Add(time.Hour), 18*1024))
	if stTestExists(t, filepath.Join(home, "artifacts", "old1.json")) || stTestExists(t, filepath.Join(home, "artifacts", "old2.json")) ||
		!stTestExists(t, filepath.Join(home, "artifacts", "new1.json")) || !stTestExists(t, filepath.Join(home, "history", "dep1.json")) {
		t.Fatal("limit GC did not evict old artifacts while keeping newest artifact and dependency")
	}
	hot, err := queueReadHot(home)
	stTestNoErr(t, err)
	gotAct, gotDep := false, false
	for _, j := range hot {
		gotAct = gotAct || (j.ID == "act1" && j.Request.Prompt == "keep-active")
		gotDep = gotDep || (j.ID == "dep1" && j.State == queueStateSucceeded)
	}
	if !gotAct || !gotDep {
		t.Fatalf("active or dependency damaged after limit GC: %+v", hot)
	}
}
