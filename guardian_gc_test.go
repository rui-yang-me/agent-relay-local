package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanRelayTemps(t *testing.T) {
	home := t.TempDir()
	tmpRoot := filepath.Join(home, guardianTmpDirName)
	oldTime := time.Now().Add(-guardianTmpExpire - time.Minute)

	expiredUnlocked, err := guardianCreateTemp(home, false)
	if err != nil {
		t.Fatalf("create expired unlocked lease: %v", err)
	}
	backdateLeaseDir(t, expiredUnlocked.dir, oldTime)
	releaseLeaseLock(t, expiredUnlocked)

	expiredLocked, err := guardianCreateTemp(home, false)
	if err != nil {
		t.Fatalf("create expired locked lease: %v", err)
	}
	t.Cleanup(func() {
		releaseLeaseLock(t, expiredLocked)
	})
	backdateLeaseDir(t, expiredLocked.dir, oldTime)

	freshUnlocked, err := guardianCreateTemp(home, false)
	if err != nil {
		t.Fatalf("create fresh unlocked lease: %v", err)
	}
	releaseLeaseLock(t, freshUnlocked)

	badNameDir := filepath.Join(tmpRoot, "relay-exec-impostor")
	if err := os.Mkdir(badNameDir, 0o700); err != nil {
		t.Fatalf("mkdir badNameDir: %v", err)
	}
	if err := os.Chtimes(badNameDir, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes badNameDir: %v", err)
	}

	spoofName, err := guardianRandomTmpName()
	if err != nil {
		t.Fatalf("random spoof name: %v", err)
	}
	spoofDir := filepath.Join(tmpRoot, spoofName)
	createExpiredFakeLeaseDir(t, spoofDir, "wrong-"+spoofName, oldTime)

	externalDir := filepath.Join(t.TempDir(), "external-target")
	symlinkName, err := guardianRandomTmpName()
	if err != nil {
		t.Fatalf("random symlink name: %v", err)
	}
	createExpiredFakeLeaseDir(t, externalDir, symlinkName, oldTime)
	externalFile := filepath.Join(externalDir, "keep.txt")
	if err := os.WriteFile(externalFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write externalFile: %v", err)
	}
	if err := os.Chtimes(externalDir, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes externalDir: %v", err)
	}
	symlinkPath := filepath.Join(tmpRoot, symlinkName)
	if err := os.Symlink(externalDir, symlinkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	outsideFile := filepath.Join(home, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}

	if err := cleanRelayTemps(home); err != nil {
		t.Fatalf("cleanRelayTemps: %v", err)
	}

	assertPathRemoved(t, expiredUnlocked.dir)
	assertPathExists(t, expiredLocked.dir)
	assertPathExists(t, freshUnlocked.dir)
	assertPathExists(t, badNameDir)
	assertPathExists(t, spoofDir)
	assertSymlinkExists(t, symlinkPath)
	assertPathExists(t, externalDir)
	assertPathExists(t, externalFile)
	assertPathExists(t, outsideFile)

	releaseLeaseLock(t, expiredLocked)
	if err := cleanRelayTemps(home); err != nil {
		t.Fatalf("second cleanRelayTemps: %v", err)
	}

	assertPathRemoved(t, expiredLocked.dir)
	assertPathExists(t, freshUnlocked.dir)
	assertPathExists(t, badNameDir)
	assertPathExists(t, spoofDir)
	assertSymlinkExists(t, symlinkPath)
	assertPathExists(t, externalDir)
	assertPathExists(t, externalFile)
	assertPathExists(t, outsideFile)
}

func backdateLeaseDir(t *testing.T, dir string, ts time.Time) {
	t.Helper()
	markerPath := filepath.Join(dir, guardianTmpMarkerName)
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var m guardianTmpMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal marker: %v", err)
	}
	m.CreatedAt = ts.UnixNano()
	updated, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal marker: %v", err)
	}
	if err := os.WriteFile(markerPath, updated, 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := os.Chtimes(markerPath, ts, ts); err != nil {
		t.Fatalf("chtimes marker: %v", err)
	}
	if err := os.Chtimes(dir, ts, ts); err != nil {
		t.Fatalf("chtimes dir: %v", err)
	}
}

func createExpiredFakeLeaseDir(t *testing.T, dir, markerDirName string, ts time.Time) {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	lockPath := filepath.Join(dir, guardianTmpLockName)
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("write fake lock: %v", err)
	}
	marker := guardianTmpMarker{
		Magic:     guardianTmpMagic,
		DirName:   markerDirName,
		UID:       os.Getuid(),
		CreatedAt: ts.UnixNano(),
	}
	raw, err := json.Marshal(marker)
	if err != nil {
		t.Fatalf("marshal fake marker: %v", err)
	}
	markerPath := filepath.Join(dir, guardianTmpMarkerName)
	if err := os.WriteFile(markerPath, raw, 0o600); err != nil {
		t.Fatalf("write fake marker: %v", err)
	}
	if err := os.Chtimes(markerPath, ts, ts); err != nil {
		t.Fatalf("chtimes fake marker: %v", err)
	}
	if err := os.Chtimes(dir, ts, ts); err != nil {
		t.Fatalf("chtimes fake dir: %v", err)
	}
}

func releaseLeaseLock(t *testing.T, lease *guardianTempLease) {
	t.Helper()
	if lease == nil || lease.lockFile == nil {
		return
	}
	if err := lease.lockFile.Close(); err != nil {
		t.Fatalf("close lock file: %v", err)
	}
	lease.lockFile = nil
}

func assertPathRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be removed, got err=%v", path, err)
	}
}

func assertPathExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("expected %s to exist, got err=%v", path, err)
	}
}

func assertSymlinkExists(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("expected symlink %s to exist, got err=%v", path, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to be a symlink, got mode %v", path, info.Mode())
	}
}
