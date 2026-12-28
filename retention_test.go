package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeRetentionTestRecord(t *testing.T, dir, id, state string, updated time.Time) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".json")
	raw := fmt.Sprintf("{\"id\":%q,\"state\":%q,\"updated\":%q}\n", id, state, updated.UTC().Format(time.RFC3339))
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRetentionTerminalStatesAndProtection(t *testing.T) {
	for _, state := range []string{"succeeded", "failed", "blocked", "interrupted", "canceled"} {
		if !retentionIsTerminal(state) {
			t.Fatalf("expected terminal state %q", state)
		}
		if !retentionIsValidState(state) {
			t.Fatalf("expected valid state %q", state)
		}
	}
	for _, state := range []string{"queued", "running"} {
		if retentionIsTerminal(state) {
			t.Fatalf("expected non-terminal state %q", state)
		}
		if !retentionIsValidState(state) {
			t.Fatalf("expected valid state %q", state)
		}
	}
	for _, state := range []string{"", "done", "completed", "success", "error", "cancelled", "foreign"} {
		if retentionIsTerminal(state) || retentionIsValidState(state) {
			t.Fatalf("expected foreign state %q to be rejected", state)
		}
	}

	home := t.TempDir()
	artDir := filepath.Join(home, "artifacts")
	histDir := filepath.Join(home, "history")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	oldArt := now.Add(-8 * 24 * time.Hour)
	oldHist := now.Add(-100 * 24 * time.Hour)

	blockedArt := writeRetentionTestRecord(t, artDir, "a1b2c3d4e5f60001", "blocked", oldArt)
	interruptedArt := writeRetentionTestRecord(t, artDir, "a1b2c3d4e5f60002", "interrupted", oldArt)
	queuedArt := writeRetentionTestRecord(t, artDir, "a1b2c3d4e5f60003", "queued", oldArt)
	foreignArt := writeRetentionTestRecord(t, artDir, "a1b2c3d4e5f60004", "foreign", oldHist)
	foreignHist := writeRetentionTestRecord(t, histDir, "a1b2c3d4e5f60005", "done", oldHist)

	target := writeRetentionTestRecord(t, t.TempDir(), "a1b2c3d4e5f60006", "succeeded", oldHist)
	artLink := filepath.Join(artDir, "a1b2c3d4e5f60006.json")
	if err := os.Symlink(target, artLink); err != nil {
		t.Fatal(err)
	}
	histLink := filepath.Join(histDir, "a1b2c3d4e5f60006.json")
	if err := os.Symlink(target, histLink); err != nil {
		t.Fatal(err)
	}

	if err := storeCollectLimit(home, nil, now, retentionMaxBytes); err != nil {
		t.Fatalf("storeCollectLimit failed: %v", err)
	}

	for _, removed := range []string{blockedArt, interruptedArt} {
		if _, err := os.Lstat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, err=%v", removed, err)
		}
	}
	for _, kept := range []string{queuedArt, foreignArt, foreignHist, artLink, histLink, target} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("expected %s to remain, err=%v", kept, err)
		}
	}
}

func TestRetentionLogsLimitForeignSymlinkAndPerms(t *testing.T) {
	home := filepath.Join(t.TempDir(), "relay-home")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	var j Job
	j.ID = "a1b2c3d4e5f60010"
	j.State = "failed"
	j.Model = ""
	j.Request.Model = "arbitrary-user-model"
	j.Updated = now
	if err := storeRecord(home, j); err != nil {
		t.Fatalf("storeRecord failed: %v", err)
	}

	homeInfo, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if homeInfo.Mode().Perm() != 0o700 {
		t.Fatalf("home perm = %o, want 0700", homeInfo.Mode().Perm())
	}
	logsDir := filepath.Join(home, "logs")
	logsInfo, err := os.Stat(logsDir)
	if err != nil {
		t.Fatal(err)
	}
	if logsInfo.Mode().Perm() != 0o700 {
		t.Fatalf("logs perm = %o, want 0700", logsInfo.Mode().Perm())
	}
	activeLog := filepath.Join(logsDir, retentionLogActiveFile)
	logInfo, err := os.Stat(activeLog)
	if err != nil {
		t.Fatal(err)
	}
	if logInfo.Mode().Perm() != 0o600 {
		t.Fatalf("relay.log perm = %o, want 0600", logInfo.Mode().Perm())
	}

	logData, err := os.ReadFile(activeLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "arbitrary-user-model") || !strings.Contains(string(logData), `"model":"unknown"`) {
		t.Fatalf("unexpected log model content: %s", string(logData))
	}
	statsData, err := os.ReadFile(filepath.Join(home, retentionStatsFile))
	if err != nil {
		t.Fatal(err)
	}
	var stats retentionStats
	if err := json.Unmarshal(statsData, &stats); err != nil {
		t.Fatal(err)
	}
	if _, bad := stats.Models["arbitrary-user-model"]; bad {
		t.Fatalf("stats recorded arbitrary request model")
	}
	if stats.Models["unknown"] == nil || stats.Models["unknown"].Total != 1 {
		t.Fatalf("expected unknown model stats, got %+v", stats.Models)
	}

	root, ok, err := retentionOpenHome(home, false)
	if err != nil || !ok {
		t.Fatalf("retentionOpenHome failed: ok=%v err=%v", ok, err)
	}
	defer root.Close()

	rotatedRel, err := retentionNextRotatedLog(root)
	if err != nil {
		t.Fatal(err)
	}
	if !retentionIsOwnLog(filepath.Base(rotatedRel)) {
		t.Fatalf("expected rotated log %q to be recognized", rotatedRel)
	}
	for _, badName := range []string{
		"relay-custom.log",
		"relay-20260101T000000Z-000001.log",
		"relay-20260101T000000.000000000Z-123.log",
		"relay-20260101T000000.000000000Z-abc123.log",
		"other.log",
	} {
		if retentionIsOwnLog(badName) {
			t.Fatalf("expected foreign log %q to be rejected", badName)
		}
	}

	oldOwn1 := filepath.Join(logsDir, "relay-20260101T000000.000000000Z-000001.log")
	oldOwn2 := filepath.Join(logsDir, "relay-20260101T000001.000000000Z-000002.log")
	foreignLog := filepath.Join(logsDir, "relay-custom.log")
	payload := bytes.Repeat([]byte("a"), 1024)
	for i, p := range []string{oldOwn1, oldOwn2, foreignLog} {
		if err := os.WriteFile(p, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(time.Duration(i-5) * time.Hour)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	linkTarget := filepath.Join(t.TempDir(), "keep.log")
	if err := os.WriteFile(linkTarget, bytes.Repeat([]byte("b"), 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	logLink := filepath.Join(logsDir, "relay-20260101T000002.000000000Z-000003.log")
	if err := os.Symlink(linkTarget, logLink); err != nil {
		t.Fatal(err)
	}

	limit := int64(len(logData)) + 1200
	_, total, err := retentionTrimLogs(root, limit)
	if err != nil {
		t.Fatalf("retentionTrimLogs failed: %v", err)
	}
	if total > limit {
		t.Fatalf("remaining own logs %d exceed limit %d", total, limit)
	}
	if _, err := os.Lstat(oldOwn1); !os.IsNotExist(err) {
		t.Fatalf("expected oldest rotated log to be trimmed, err=%v", err)
	}
	for _, kept := range []string{oldOwn2, activeLog, foreignLog, logLink, linkTarget} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("expected %s to remain, err=%v", kept, err)
		}
	}
}

func TestRetentionDiskBytesAndShouldCollect(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	id := "a1b2c3d4e5f60020"
	histDir := filepath.Join(home, "history")
	artDir := filepath.Join(home, "artifacts")
	if err := os.MkdirAll(histDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	histBytes := bytes.Repeat([]byte("h"), 4096)
	artBytes := bytes.Repeat([]byte("a"), 8192)
	if err := os.WriteFile(filepath.Join(histDir, id+".json"), histBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, id+".json"), artBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var j Job
	j.ID = id
	j.State = "succeeded"
	j.Model = "bad model\nname"
	j.Updated = now
	if err := storeRecord(home, j); err != nil {
		t.Fatalf("storeRecord failed: %v", err)
	}

	statsRaw, err := os.ReadFile(filepath.Join(home, retentionStatsFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(statsRaw), "bad model") || !strings.Contains(string(statsRaw), `"unknown"`) {
		t.Fatalf("unexpected stats for invalid model: %s", string(statsRaw))
	}
	var stats retentionStats
	if err := json.Unmarshal(statsRaw, &stats); err != nil {
		t.Fatal(err)
	}
	if stats.WrittenBytes < int64(len(histBytes)+len(artBytes)) {
		t.Fatalf("WrittenBytes = %d, want >= %d", stats.WrittenBytes, len(histBytes)+len(artBytes))
	}
	if _, err := os.Lstat(filepath.Join(home, retentionStateFile)); !os.IsNotExist(err) {
		t.Fatalf("expected gc.json not to be created by storeRecord, err=%v", err)
	}

	writeState := func(lastBytes, pendingBytes, lastWrittenBytes int64) {
		t.Helper()
		b, err := json.Marshal(retentionState{
			LastGC:           now.Add(-time.Minute),
			LastBytes:        lastBytes,
			PendingBytes:     pendingBytes,
			LastWrittenBytes: lastWrittenBytes,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, retentionStateFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeState(1200, 0, stats.WrittenBytes)
	shouldRun, err := retentionShouldCollect(home, now, 1000)
	if err != nil || shouldRun {
		t.Fatalf("full with no new writes: shouldRun=%v err=%v, want false", shouldRun, err)
	}

	writeState(900, 200, stats.WrittenBytes)
	shouldRun, err = retentionShouldCollect(home, now, 1000)
	if err != nil || !shouldRun {
		t.Fatalf("exceeding limit with legacy pending writes: shouldRun=%v err=%v, want true", shouldRun, err)
	}

	writeState(900, 0, stats.WrittenBytes-200)
	shouldRun, err = retentionShouldCollect(home, now, 1000)
	if err != nil || !shouldRun {
		t.Fatalf("exceeding limit with new writes: shouldRun=%v err=%v, want true", shouldRun, err)
	}

	writeState(1200, 10, stats.WrittenBytes)
	shouldRun, err = retentionShouldCollect(home, now, 1000)
	if err != nil || !shouldRun {
		t.Fatalf("over limit with legacy pending writes: shouldRun=%v err=%v, want true", shouldRun, err)
	}

	writeState(1200, 0, stats.WrittenBytes-10)
	shouldRun, err = retentionShouldCollect(home, now, 1000)
	if err != nil || !shouldRun {
		t.Fatalf("over limit with new writes: shouldRun=%v err=%v, want true", shouldRun, err)
	}
}

func TestRetentionWatermarkNoGCRewriteCompatAndDedup(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	if err := storeCollectLimit(home, nil, now, retentionMaxBytes); err != nil {
		t.Fatalf("initial storeCollectLimit failed: %v", err)
	}
	gcPath := filepath.Join(home, retentionStateFile)
	statsPath := filepath.Join(home, retentionStatsFile)
	logPath := filepath.Join(home, "logs", retentionLogActiveFile)

	gcBeforeInfo, err := os.Stat(gcPath)
	if err != nil {
		t.Fatal(err)
	}
	gcBeforeRaw, err := os.ReadFile(gcPath)
	if err != nil {
		t.Fatal(err)
	}

	readStats := func(path string) retentionStats {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var s retentionStats
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	var j1 Job
	j1.ID = "a1b2c3d4e5f60031"
	j1.State = "succeeded"
	j1.Model = "gpt-5"
	j1.Updated = now.Add(time.Second)
	if err := storeRecord(home, j1); err != nil {
		t.Fatalf("storeRecord j1 failed: %v", err)
	}
	stats1Raw, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	stats1 := readStats(statsPath)
	if stats1.WrittenBytes <= 0 {
		t.Fatalf("WrittenBytes = %d, want > 0", stats1.WrittenBytes)
	}

	if err := storeRecord(home, j1); err != nil {
		t.Fatalf("duplicate storeRecord j1 failed: %v", err)
	}
	statsDupRaw, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stats1Raw, statsDupRaw) {
		t.Fatalf("duplicate ID changed stats.json:\nbefore=%s\nafter=%s", stats1Raw, statsDupRaw)
	}
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if lines := bytes.Count(logRaw, []byte{'\n'}); lines != 1 {
		t.Fatalf("log lines after duplicate ID = %d, want 1", lines)
	}

	limit := stats1.WrittenBytes*2 + 100
	shouldRun, err := retentionShouldCollect(home, now.Add(time.Minute), limit)
	if err != nil || shouldRun {
		t.Fatalf("after 1 record: shouldRun=%v err=%v, want false", shouldRun, err)
	}

	for i, id := range []string{"a1b2c3d4e5f60032", "a1b2c3d4e5f60033"} {
		var j Job
		j.ID = id
		j.State = "failed"
		j.Model = "gpt-5"
		j.Updated = now.Add(time.Duration(i+2) * time.Second)
		if err := storeRecord(home, j); err != nil {
			t.Fatalf("storeRecord %s failed: %v", id, err)
		}
	}

	gcAfterInfo, err := os.Stat(gcPath)
	if err != nil {
		t.Fatal(err)
	}
	gcAfterRaw, err := os.ReadFile(gcPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gcBeforeInfo, gcAfterInfo) || !bytes.Equal(gcBeforeRaw, gcAfterRaw) {
		t.Fatalf("gc.json was modified during storeRecord calls")
	}

	shouldRun, err = retentionShouldCollect(home, now.Add(time.Minute), limit)
	if err != nil || !shouldRun {
		t.Fatalf("after 3 records exceeding limit: shouldRun=%v err=%v, want true", shouldRun, err)
	}

	if err := storeCollectLimit(home, nil, now.Add(2*time.Minute), retentionMaxBytes); err != nil {
		t.Fatalf("storeCollectLimit failed: %v", err)
	}
	statsFinal := readStats(statsPath)
	gcFinalRaw, err := os.ReadFile(gcPath)
	if err != nil {
		t.Fatal(err)
	}
	var gcFinal retentionState
	if err := json.Unmarshal(gcFinalRaw, &gcFinal); err != nil {
		t.Fatal(err)
	}
	if gcFinal.PendingBytes != 0 || gcFinal.LastWrittenBytes != statsFinal.WrittenBytes {
		t.Fatalf("gc state = %+v, want PendingBytes=0 LastWrittenBytes=%d", gcFinal, statsFinal.WrittenBytes)
	}
	shouldRun, err = retentionShouldCollect(home, now.Add(3*time.Minute), retentionMaxBytes)
	if err != nil || shouldRun {
		t.Fatalf("right after GC: shouldRun=%v err=%v, want false", shouldRun, err)
	}

	legacyHome := t.TempDir()
	legacyStats := fmt.Sprintf(`{"updated":%q,"last_id":"a1b2c3d4e5f60040","models":{"gpt-5":{"total":1,"succeeded":1}}}`, now.Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(legacyHome, retentionStatsFile), []byte(legacyStats), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyGC := fmt.Sprintf(`{"last_gc":%q,"last_bytes":0,"pending_bytes":%d}`, now.Format(time.RFC3339), retentionWriteTriggerBytes-1)
	if err := os.WriteFile(filepath.Join(legacyHome, retentionStateFile), []byte(legacyGC), 0o600); err != nil {
		t.Fatal(err)
	}
	shouldRun, err = retentionShouldCollect(legacyHome, now.Add(time.Minute), retentionMaxBytes)
	if err != nil || shouldRun {
		t.Fatalf("legacy below trigger: shouldRun=%v err=%v, want false", shouldRun, err)
	}

	var jNew Job
	jNew.ID = "a1b2c3d4e5f60041"
	jNew.State = "canceled"
	jNew.Model = "gpt-5"
	jNew.Updated = now.Add(time.Minute)
	if err := storeRecord(legacyHome, jNew); err != nil {
		t.Fatalf("storeRecord on legacy home failed: %v", err)
	}
	shouldRun, err = retentionShouldCollect(legacyHome, now.Add(2*time.Minute), retentionMaxBytes)
	if err != nil || !shouldRun {
		t.Fatalf("legacy pending + new stats delta should trigger: shouldRun=%v err=%v, want true", shouldRun, err)
	}

	if err := storeCollectLimit(legacyHome, nil, now.Add(2*time.Minute), retentionMaxBytes); err != nil {
		t.Fatalf("legacy storeCollectLimit failed: %v", err)
	}
	shouldRun, err = retentionShouldCollect(legacyHome, now.Add(3*time.Minute), retentionMaxBytes)
	if err != nil || shouldRun {
		t.Fatalf("after legacy GC: shouldRun=%v err=%v, want false", shouldRun, err)
	}

	if err := os.WriteFile(filepath.Join(legacyHome, retentionStatsFile), []byte(legacyStats), 0o600); err != nil {
		t.Fatal(err)
	}
	shouldRun, err = retentionShouldCollect(legacyHome, now.Add(3*time.Minute), retentionMaxBytes)
	if err != nil || !shouldRun {
		t.Fatalf("stats counter rollback should trigger: shouldRun=%v err=%v, want true", shouldRun, err)
	}
}
