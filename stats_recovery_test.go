package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreRecordIdempotentLastID(t *testing.T) {
	home := t.TempDir()
	first := Job{
		ID:    "a1b2c3d4e5f60001",
		State: "succeeded",
		Model: "test-model",
		Usage: &RelayUsage{Input: 10, Output: 20, Total: 30},
	}
	if err := storeRecord(home, first); err != nil {
		t.Fatalf("first storeRecord: %v", err)
	}
	if err := storeRecord(home, first); err != nil {
		t.Fatalf("duplicate storeRecord: %v", err)
	}

	readStats := func() retentionStats {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, retentionStatsFile))
		if err != nil {
			t.Fatalf("read stats: %v", err)
		}
		var st retentionStats
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("unmarshal stats: %v", err)
		}
		return st
	}
	countLogs := func() int {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, "logs", retentionLogActiveFile))
		if err != nil {
			t.Fatalf("read log: %v", err)
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	st := readStats()
	if st.LastID != first.ID {
		t.Fatalf("last_id = %q, want %q", st.LastID, first.ID)
	}
	ms := st.Models["test-model"]
	if ms == nil {
		t.Fatalf("missing model stats")
	}
	if ms.Total != 1 || ms.Succeeded != 1 || ms.InputTokens != 10 || ms.OutputTokens != 20 || ms.TotalTokens != 30 || ms.UsageKnown != 1 || ms.UsageUnknown != 0 {
		t.Fatalf("unexpected stats after duplicate: %+v", *ms)
	}
	if got := countLogs(); got != 1 {
		t.Fatalf("log lines = %d, want 1", got)
	}

	second := Job{
		ID:    "a1b2c3d4e5f60002",
		State: "failed",
		Model: "test-model",
		Usage: &RelayUsage{Input: 5, Output: 7, Total: 12},
	}
	if err := storeRecord(home, second); err != nil {
		t.Fatalf("second storeRecord: %v", err)
	}

	st = readStats()
	if st.LastID != second.ID {
		t.Fatalf("last_id = %q, want %q", st.LastID, second.ID)
	}
	ms = st.Models["test-model"]
	if ms == nil {
		t.Fatalf("missing model stats after second")
	}
	if ms.Total != 2 || ms.Succeeded != 1 || ms.InputTokens != 15 || ms.OutputTokens != 27 || ms.TotalTokens != 42 || ms.UsageKnown != 2 || ms.UsageUnknown != 0 {
		t.Fatalf("unexpected stats after second: %+v", *ms)
	}
	if got := countLogs(); got != 2 {
		t.Fatalf("log lines = %d, want 2", got)
	}
}

func TestRetentionRecordDiskBytesPendingHistory(t *testing.T) {
	home := t.TempDir()
	id := "a1b2c3d4e5f60001"
	artData := []byte(`{"id":"a1b2c3d4e5f60001","state":"succeeded"}`)
	if err := os.MkdirAll(filepath.Join(home, "artifacts"), 0o700); err != nil {
		t.Fatalf("mkdir artifacts: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "artifacts", id+".json"), artData, 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	root, exists, err := retentionOpenHome(home, false)
	if err != nil || !exists {
		t.Fatalf("open home: exists=%v err=%v", exists, err)
	}
	defer root.Close()

	j := Job{ID: id, State: "succeeded", Model: "test-model"}
	artOnly := retentionRecordDiskBytes(root, j)
	if artOnly <= int64(len(artData)) {
		t.Fatalf("artOnly bytes = %d, want > %d", artOnly, len(artData))
	}

	histData := []byte(`{"id":"a1b2c3d4e5f60001","state":"succeeded","model":"test-model"}`)
	if err := os.MkdirAll(filepath.Join(home, "history"), 0o700); err != nil {
		t.Fatalf("mkdir history: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "history", id+".json"), histData, 0o600); err != nil {
		t.Fatalf("write history: %v", err)
	}

	both := retentionRecordDiskBytes(root, j)
	wantBoth := int64(len(artData) + len(histData))
	if both != wantBoth {
		t.Fatalf("both bytes = %d, want %d", both, wantBoth)
	}
}
