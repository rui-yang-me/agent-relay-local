package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

var archiveRecoveryBaseTime = time.Now().UTC().Truncate(time.Second).Add(-time.Hour)

func archiveRecoveryJob(id, state, prompt, output string, seq int) Job {
	return Job{
		ID:      id,
		State:   state,
		Created: archiveRecoveryBaseTime.Add(time.Duration(seq) * time.Second),
		Request: Request{Prompt: prompt},
		Output:  output,
	}
}

func archiveRecoveryRecordFiles(t *testing.T, home string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		if top == storeQueueLegacyFile || top == storeQueueActiveFile || top == storeQueueHistoryDir || top == storeQueueArtifactsDir {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", home, err)
	}
	sort.Strings(files)
	return files
}

func archiveRecoveryNormalizeJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = archiveRecoveryNormalizeJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = archiveRecoveryNormalizeJSON(val)
		}
		return out
	case string:
		if _, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return "<ts>"
		}
		return x
	default:
		return v
	}
}

func archiveRecoveryAssertStatsEqual(t *testing.T, wantHome, gotHome string) {
	t.Helper()
	wantFiles := archiveRecoveryRecordFiles(t, wantHome)
	gotFiles := archiveRecoveryRecordFiles(t, gotHome)
	if len(wantFiles) == 0 {
		t.Fatalf("expected storeRecord to persist stats under %s", wantHome)
	}
	if !reflect.DeepEqual(wantFiles, gotFiles) {
		t.Fatalf("stats files mismatch: want %v, got %v", wantFiles, gotFiles)
	}
	for _, rel := range wantFiles {
		wantRaw, err := os.ReadFile(filepath.Join(wantHome, rel))
		if err != nil {
			t.Fatalf("read want %s: %v", rel, err)
		}
		gotRaw, err := os.ReadFile(filepath.Join(gotHome, rel))
		if err != nil {
			t.Fatalf("read got %s: %v", rel, err)
		}
		if bytes.Equal(wantRaw, gotRaw) {
			continue
		}
		var wantVal, gotVal any
		if err1 := json.Unmarshal(wantRaw, &wantVal); err1 == nil {
			if err2 := json.Unmarshal(gotRaw, &gotVal); err2 == nil {
				if reflect.DeepEqual(archiveRecoveryNormalizeJSON(wantVal), archiveRecoveryNormalizeJSON(gotVal)) {
					continue
				}
			}
		}
		t.Fatalf("stats mismatch for %s:\nwant: %s\ngot:  %s", rel, string(wantRaw), string(gotRaw))
	}
}

func TestArchiveJobOrderArtifactRecordThenHistory(t *testing.T) {
	probeHome := t.TempDir()
	sample := archiveRecoveryJob("a0000001", queueStateSucceeded, "orig-prompt", "orig-output", 1)
	if err := storeAtomic(filepath.Join(probeHome, storeQueueArtifactsDir, sample.ID+".json"), sample); err != nil {
		t.Fatalf("probe write artifact: %v", err)
	}
	if err := storeRecord(probeHome, sample); err != nil {
		t.Fatalf("probe storeRecord: %v", err)
	}
	recordFiles := archiveRecoveryRecordFiles(t, probeHome)
	if len(recordFiles) == 0 {
		t.Fatalf("expected storeRecord to write at least one file")
	}

	home := t.TempDir()
	for _, rel := range recordFiles {
		if err := os.MkdirAll(filepath.Join(home, rel), 0o700); err != nil {
			t.Fatalf("block %s: %v", rel, err)
		}
	}

	if err := storeQueueArchiveJob(home, sample, 1); err == nil {
		t.Fatalf("expected storeQueueArchiveJob to fail when storeRecord fails")
	}

	art, ok, err := storeQueueReadArtifactIfExists(home, sample.ID)
	if err != nil || !ok {
		t.Fatalf("expected artifact written before storeRecord, ok=%v err=%v", ok, err)
	}
	if art.Output != "orig-output" || art.Request.Prompt != "orig-prompt" {
		t.Fatalf("unexpected artifact body: %+v", art)
	}

	histExists, err := storeQueueHistoryExists(home, sample.ID)
	if err != nil {
		t.Fatalf("check history: %v", err)
	}
	if histExists {
		t.Fatalf("history must not be published before storeRecord succeeds")
	}

	for _, rel := range recordFiles {
		if err := os.RemoveAll(filepath.Join(home, rel)); err != nil {
			t.Fatalf("unblock %s: %v", rel, err)
		}
	}

	overwrite := archiveRecoveryJob(sample.ID, queueStateFailed, "new-prompt", "new-output", 2)
	if err := storeQueueArchiveJob(home, overwrite, 2); err != nil {
		t.Fatalf("replay storeQueueArchiveJob: %v", err)
	}

	histExists, err = storeQueueHistoryExists(home, sample.ID)
	if err != nil || !histExists {
		t.Fatalf("expected history after replay, exists=%v err=%v", histExists, err)
	}
	art, ok, err = storeQueueReadArtifactIfExists(home, sample.ID)
	if err != nil || !ok {
		t.Fatalf("read artifact after replay: ok=%v err=%v", ok, err)
	}
	if art.State != queueStateSucceeded || art.Output != "orig-output" || art.Request.Prompt != "orig-prompt" {
		t.Fatalf("existing artifact body was overwritten: %+v", art)
	}
	archiveRecoveryAssertStatsEqual(t, probeHome, home)
}

func TestMigrationRecovery60JobsAt17th(t *testing.T) {
	jobs := make([]Job, 60)
	for i := range jobs {
		id := fmt.Sprintf("a%07d", i+1)
		jobs[i] = archiveRecoveryJob(id, queueStateSucceeded, fmt.Sprintf("prompt-%d", i+1), fmt.Sprintf("out-%d", i+1), i+1)
	}

	refHome := t.TempDir()
	if err := storeAtomic(filepath.Join(refHome, storeQueueLegacyFile), queueStore{Jobs: jobs}); err != nil {
		t.Fatalf("write ref legacy: %v", err)
	}
	if err := storeQueueEnsureMigrated(refHome); err != nil {
		t.Fatalf("migrate ref: %v", err)
	}

	for _, record17BeforeCrash := range []bool{false, true} {
		name := "before_record"
		if record17BeforeCrash {
			name = "after_record_before_history"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if err := storeAtomic(filepath.Join(home, storeQueueLegacyFile), queueStore{Jobs: jobs}); err != nil {
				t.Fatalf("write legacy: %v", err)
			}
			for i := 0; i < 16; i++ {
				if err := storeQueueArchiveJob(home, jobs[i], int64(i+1)); err != nil {
					t.Fatalf("archive job %d: %v", i+1, err)
				}
			}
			if err := storeAtomic(filepath.Join(home, storeQueueArtifactsDir, jobs[16].ID+".json"), jobs[16]); err != nil {
				t.Fatalf("write 17th artifact: %v", err)
			}
			if record17BeforeCrash {
				if err := storeRecord(home, jobs[16]); err != nil {
					t.Fatalf("record 17th job: %v", err)
				}
			}

			if err := storeQueueEnsureMigrated(home); err != nil {
				t.Fatalf("recover migration: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(home, storeQueueLegacyFile)); !os.IsNotExist(err) {
				t.Fatalf("expected legacy queue removed, err=%v", err)
			}
			got, err := queueReadJobs(home)
			if err != nil {
				t.Fatalf("read migrated jobs: %v", err)
			}
			if len(got) != 60 {
				t.Fatalf("expected 60 jobs, got %d", len(got))
			}
			archiveRecoveryAssertStatsEqual(t, refHome, home)
		})
	}
}

func TestReadActiveRecoversInterruptedArchive(t *testing.T) {
	for _, recordBeforeCrash := range []bool{false, true} {
		name := "artifact_only"
		if recordBeforeCrash {
			name = "artifact_and_record"
		}
		t.Run(name, func(t *testing.T) {
			refHome := t.TempDir()
			doneArt := archiveRecoveryJob("a0000001", queueStateSucceeded, "orig-prompt", "orig-output", 1)
			if err := storeAtomic(filepath.Join(refHome, storeQueueArtifactsDir, doneArt.ID+".json"), doneArt); err != nil {
				t.Fatalf("ref write artifact: %v", err)
			}
			if err := storeRecord(refHome, doneArt); err != nil {
				t.Fatalf("ref storeRecord: %v", err)
			}

			home := t.TempDir()
			staleActive := archiveRecoveryJob("a0000001", queueStateRunning, "orig-prompt", "", 1)
			otherActive := archiveRecoveryJob("a0000002", queueStateQueued, "other-prompt", "", 2)
			if err := storeAtomic(filepath.Join(home, storeQueueActiveFile), queueStore{Jobs: []Job{staleActive, otherActive}}); err != nil {
				t.Fatalf("write active: %v", err)
			}
			if err := storeAtomic(filepath.Join(home, storeQueueArtifactsDir, doneArt.ID+".json"), doneArt); err != nil {
				t.Fatalf("write artifact: %v", err)
			}
			if recordBeforeCrash {
				if err := storeRecord(home, doneArt); err != nil {
					t.Fatalf("pre-crash storeRecord: %v", err)
				}
			}

			if err := os.MkdirAll(filepath.Join(home, storeQueueHistoryDir), 0o700); err != nil {
				t.Fatalf("mkdir history: %v", err)
			}
			sentinel := filepath.Join(home, storeQueueHistoryDir, "sentinel.txt")
			if err := os.WriteFile(sentinel, []byte("skip"), 0o600); err != nil {
				t.Fatalf("write sentinel: %v", err)
			}

			hot, err := queueReadHot(home, doneArt.ID)
			if err != nil {
				t.Fatalf("queueReadHot: %v", err)
			}
			histExists, err := storeQueueHistoryExists(home, doneArt.ID)
			if err != nil || !histExists {
				t.Fatalf("expected history published by ReadActive, exists=%v err=%v", histExists, err)
			}
			if len(hot) != 2 || hot[0].ID != doneArt.ID || hot[0].State != queueStateSucceeded {
				t.Fatalf("expected terminal job without redispatch, got %+v", hot)
			}
			if hot[0].Output != "orig-output" || hot[0].Request.Prompt != "orig-prompt" {
				t.Fatalf("unexpected terminal body: %+v", hot[0])
			}
			if hot[1].ID != otherActive.ID || hot[1].State != queueStateQueued {
				t.Fatalf("expected other active job preserved, got %+v", hot[1])
			}
			archiveRecoveryAssertStatsEqual(t, refHome, home)

			if _, err := storeQueueReadActive(home); err != nil {
				t.Fatalf("second storeQueueReadActive: %v", err)
			}
			archiveRecoveryAssertStatsEqual(t, refHome, home)

			overwrite := archiveRecoveryJob(doneArt.ID, queueStateFailed, "bad-prompt", "bad-output", 1)
			if err := queueWriteJobs(home, []Job{overwrite, otherActive}); err != nil {
				t.Fatalf("queueWriteJobs: %v", err)
			}
			art, ok, err := storeQueueReadArtifactIfExists(home, doneArt.ID)
			if err != nil || !ok {
				t.Fatalf("read artifact after write: ok=%v err=%v", ok, err)
			}
			if art.State != queueStateSucceeded || art.Output != "orig-output" || art.Request.Prompt != "orig-prompt" {
				t.Fatalf("artifact overwritten after archive: %+v", art)
			}
			sum, ok, err := storeQueueReadSummaryIfExists(home, doneArt.ID)
			if err != nil || !ok || sum.State != queueStateSucceeded {
				t.Fatalf("unexpected summary after write: ok=%v err=%v sum=%+v", ok, err, sum)
			}
			remaining, err := storeQueueReadActive(home)
			if err != nil {
				t.Fatalf("read remaining active: %v", err)
			}
			if len(remaining) != 1 || remaining[0].ID != otherActive.ID {
				t.Fatalf("expected only %s in active.json, got %+v", otherActive.ID, remaining)
			}
		})
	}
}

func TestEnsureMigratedRefusesLosingLegacyActive(t *testing.T) {
	home := t.TempDir()
	doneJob := archiveRecoveryJob("a0000001", queueStateSucceeded, "p1", "o1", 1)
	sharedActive := archiveRecoveryJob("a0000002", queueStateQueued, "p2", "", 2)
	legacyOnly := archiveRecoveryJob("a0000003", queueStateQueued, "p3", "", 3)

	if err := storeAtomic(filepath.Join(home, storeQueueLegacyFile), queueStore{Jobs: []Job{doneJob, sharedActive, legacyOnly}}); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	if err := storeAtomic(filepath.Join(home, storeQueueActiveFile), queueStore{Jobs: []Job{sharedActive}}); err != nil {
		t.Fatalf("write active: %v", err)
	}

	if err := storeQueueEnsureMigrated(home); err == nil {
		t.Fatalf("expected migration error when legacy has unarchived active job missing from active.json")
	}
	if _, err := os.Lstat(filepath.Join(home, storeQueueLegacyFile)); err != nil {
		t.Fatalf("expected legacy queue preserved on refusal: %v", err)
	}
	histExists, err := storeQueueHistoryExists(home, doneJob.ID)
	if err != nil {
		t.Fatalf("check history: %v", err)
	}
	if histExists {
		t.Fatalf("expected no partial history written when migration is refused")
	}
	active, err := storeQueueReadActive(home)
	if err != nil {
		t.Fatalf("read active: %v", err)
	}
	if len(active) != 1 || active[0].ID != sharedActive.ID {
		t.Fatalf("expected existing active unchanged, got %+v", active)
	}

	if err := storeAtomic(filepath.Join(home, storeQueueActiveFile), queueStore{Jobs: []Job{sharedActive, legacyOnly}}); err != nil {
		t.Fatalf("update active: %v", err)
	}
	if err := storeQueueEnsureMigrated(home); err != nil {
		t.Fatalf("expected migration to succeed when active.json matches legacy active jobs: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, storeQueueLegacyFile)); !os.IsNotExist(err) {
		t.Fatalf("expected legacy queue removed after migration, err=%v", err)
	}
	histExists, err = storeQueueHistoryExists(home, doneJob.ID)
	if err != nil || !histExists {
		t.Fatalf("expected terminal legacy job archived, exists=%v err=%v", histExists, err)
	}
}
