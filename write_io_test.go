package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteIOActiveSkipChangeAndSymlink(t *testing.T) {
	home := t.TempDir()
	activePath := filepath.Join(home, storeQueueActiveFile)
	job := Job{
		ID:      "a1b2c3d4e5f60708",
		State:   queueStateQueued,
		Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	job.Request.Prompt = "ping"

	if err := queueWriteJobs(home, []Job{job}); err != nil {
		t.Fatalf("initial queueWriteJobs: %v", err)
	}
	data, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatalf("read active.json: %v", err)
	}
	if len(data) == 0 || bytes.IndexByte(data, '\n') != len(data)-1 {
		t.Fatalf("expected compact json with trailing newline, got %q", data)
	}
	past := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(activePath, past, past); err != nil {
		t.Fatalf("chtimes active.json: %v", err)
	}
	before, err := os.Lstat(activePath)
	if err != nil {
		t.Fatalf("lstat before: %v", err)
	}
	if before.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600, got %o", before.Mode().Perm())
	}

	if err := queueWriteJobs(home, []Job{job}); err != nil {
		t.Fatalf("unchanged queueWriteJobs: %v", err)
	}
	afterSame, err := os.Lstat(activePath)
	if err != nil {
		t.Fatalf("lstat after unchanged: %v", err)
	}
	if !os.SameFile(before, afterSame) || !afterSame.ModTime().Equal(before.ModTime()) {
		t.Fatalf("expected unchanged active.json not to be rewritten")
	}

	job.State = queueStateRunning
	if err := queueWriteJobs(home, []Job{job}); err != nil {
		t.Fatalf("changed queueWriteJobs: %v", err)
	}
	afterChange, err := os.Lstat(activePath)
	if err != nil {
		t.Fatalf("lstat after change: %v", err)
	}
	if os.SameFile(before, afterChange) || !afterChange.ModTime().After(before.ModTime()) {
		t.Fatalf("expected changed active.json to be rewritten")
	}
	if afterChange.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 after rewrite, got %o", afterChange.Mode().Perm())
	}
	changedData, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatalf("read changed active.json: %v", err)
	}
	if len(changedData) == 0 || bytes.IndexByte(changedData, '\n') != len(changedData)-1 {
		t.Fatalf("expected compact json with trailing newline after change, got %q", changedData)
	}

	targetPath := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(targetPath, changedData, 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Remove(activePath); err != nil {
		t.Fatalf("remove active.json: %v", err)
	}
	if err := os.Symlink(targetPath, activePath); err != nil {
		t.Fatalf("symlink active.json: %v", err)
	}
	if err := queueWriteJobs(home, []Job{job}); err == nil {
		t.Fatalf("expected error on symlink active.json with identical target")
	}
	job.State = queueStateQueued
	if err := queueWriteJobs(home, []Job{job}); err == nil {
		t.Fatalf("expected error on symlink active.json with changed job")
	}
	gotTarget, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if !bytes.Equal(gotTarget, changedData) {
		t.Fatalf("symlink target was modified")
	}

	if err := os.Remove(activePath); err != nil {
		t.Fatalf("remove symlink: %v", err)
	}
	if err := os.Mkdir(activePath, 0o700); err != nil {
		t.Fatalf("mkdir active.json: %v", err)
	}
	if err := queueWriteJobs(home, []Job{job}); err == nil {
		t.Fatalf("expected error on non-regular active.json")
	}
}

func TestWriteIOHotPollNoRewrite(t *testing.T) {
	home := t.TempDir()
	job := Job{
		ID:      "b1b2c3d4e5f60708",
		State:   queueStateQueued,
		Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	job.Request.Prompt = "poll"

	if err := queueWriteJobs(home, []Job{job}); err != nil {
		t.Fatalf("initial queueWriteJobs: %v", err)
	}
	activePath := filepath.Join(home, storeQueueActiveFile)
	past := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(activePath, past, past); err != nil {
		t.Fatalf("chtimes active.json: %v", err)
	}
	before, err := os.Lstat(activePath)
	if err != nil {
		t.Fatalf("lstat before poll: %v", err)
	}

	for i := 0; i < 100; i++ {
		hot, err := queueReadHot(home)
		if err != nil {
			t.Fatalf("poll %d queueReadHot: %v", i, err)
		}
		if len(hot) != 1 || hot[0].ID != job.ID {
			t.Fatalf("poll %d unexpected hot jobs: %+v", i, hot)
		}
		if err := queueWriteJobs(home, hot); err != nil {
			t.Fatalf("poll %d queueWriteJobs: %v", i, err)
		}
	}

	after, err := os.Lstat(activePath)
	if err != nil {
		t.Fatalf("lstat after poll: %v", err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("active.json was rewritten during 100 unchanged polls")
	}
}
