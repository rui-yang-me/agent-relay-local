package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeAtomicTestFile(t *testing.T, path string, mode os.FileMode, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("secret prompt\n"), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestStoreAtomicPrefixAndCleanWrite(t *testing.T) {
	if storeQueueTmpPrefix != ".relay-atomic-v1-" {
		t.Fatalf("unexpected temp prefix: %q", storeQueueTmpPrefix)
	}
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, storeQueueTmpPrefix+"*")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	tmpName := filepath.Base(tmp.Name())
	_ = tmp.Close()
	if !isRelayAtomicTempName(tmpName) {
		t.Fatalf("CreateTemp name %q did not match expected format", tmpName)
	}
	if err := os.Remove(tmp.Name()); err != nil {
		t.Fatalf("remove temp: %v", err)
	}

	target := filepath.Join(dir, "sample.json")
	if err := storeAtomic(target, map[string]string{"ok": "yes"}); err != nil {
		t.Fatalf("storeAtomic: %v", err)
	}
	assertPathExists(t, target)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), storeQueueTmpPrefix) {
			t.Fatalf("leftover temp file after storeAtomic: %q", entry.Name())
		}
	}
}

func TestCleanRelayAtomicTempsAgeAndUnfamiliarFiles(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	stale := now.Add(-6 * time.Minute)
	exactBoundary := now.Add(-5 * time.Minute)
	fresh := now.Add(-2 * time.Minute)
	future := now.Add(time.Minute)

	if err := cleanRelayAtomicTemps(filepath.Join(home, "missing"), now); err != nil {
		t.Fatalf("cleanRelayAtomicTemps missing home: %v", err)
	}

	staleHome := filepath.Join(home, ".relay-atomic-v1-1001")
	staleHist := filepath.Join(home, storeQueueHistoryDir, ".relay-atomic-v1-1002")
	staleArt := filepath.Join(home, storeQueueArtifactsDir, ".relay-atomic-v1-1003")

	freshHome := filepath.Join(home, ".relay-atomic-v1-2001")
	boundaryHist := filepath.Join(home, storeQueueHistoryDir, ".relay-atomic-v1-2002")
	futureArt := filepath.Join(home, storeQueueArtifactsDir, ".relay-atomic-v1-2003")

	legacyHome := filepath.Join(home, ".tmp-3001")
	legacyHist := filepath.Join(home, storeQueueHistoryDir, ".tmp-3002")
	legacyArt := filepath.Join(home, storeQueueArtifactsDir, ".tmp-3003")

	badPrefixEmpty := filepath.Join(home, ".relay-atomic-v1-")
	badPrefixAlpha := filepath.Join(home, ".relay-atomic-v1-123abc")
	badPrefixExt := filepath.Join(home, ".relay-atomic-v1-123.json")
	unfamiliarFile := filepath.Join(home, "active.json")
	wrongMode := filepath.Join(home, ".relay-atomic-v1-4001")
	strangerDirFile := filepath.Join(home, "stranger", ".relay-atomic-v1-5001")
	nestedHistFile := filepath.Join(home, storeQueueHistoryDir, "nested", ".relay-atomic-v1-5002")
	matchingDir := filepath.Join(home, ".relay-atomic-v1-6001")

	for _, p := range []string{staleHome, staleHist, staleArt} {
		writeAtomicTestFile(t, p, 0o600, stale)
	}
	writeAtomicTestFile(t, freshHome, 0o600, fresh)
	writeAtomicTestFile(t, boundaryHist, 0o600, exactBoundary)
	writeAtomicTestFile(t, futureArt, 0o600, future)
	for _, p := range []string{
		legacyHome, legacyHist, legacyArt,
		badPrefixEmpty, badPrefixAlpha, badPrefixExt,
		unfamiliarFile, strangerDirFile, nestedHistFile,
	} {
		writeAtomicTestFile(t, p, 0o600, stale)
	}
	writeAtomicTestFile(t, wrongMode, 0o644, stale)
	if err := os.Mkdir(matchingDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", matchingDir, err)
	}
	if err := os.Chtimes(matchingDir, stale, stale); err != nil {
		t.Fatalf("chtimes %s: %v", matchingDir, err)
	}

	fi, err := os.Lstat(staleHome)
	if err != nil {
		t.Fatalf("lstat %s: %v", staleHome, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		t.Fatalf("expected *syscall.Stat_t")
	}
	if !relayAtomicTempEligible(fi, st.Uid, now) {
		t.Fatalf("expected stale own file to be eligible")
	}
	if relayAtomicTempEligible(fi, st.Uid+1, now) {
		t.Fatalf("expected other UID file to be skipped")
	}

	if err := cleanRelayAtomicTemps(home, now); err != nil {
		t.Fatalf("cleanRelayAtomicTemps: %v", err)
	}

	for _, p := range []string{staleHome, staleHist, staleArt} {
		assertPathRemoved(t, p)
	}
	for _, p := range []string{
		freshHome, boundaryHist, futureArt,
		legacyHome, legacyHist, legacyArt,
		badPrefixEmpty, badPrefixAlpha, badPrefixExt,
		unfamiliarFile, wrongMode, strangerDirFile, nestedHistFile, matchingDir,
	} {
		assertPathExists(t, p)
	}
}

func TestCleanRelayAtomicTempsSkipsSymlinksAndHardlinks(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	stale := now.Add(-10 * time.Minute)

	validStale := filepath.Join(home, ".relay-atomic-v1-9001")
	writeAtomicTestFile(t, validStale, 0o600, stale)

	outsideFile := filepath.Join(outside, ".relay-atomic-v1-7001")
	writeAtomicTestFile(t, outsideFile, 0o600, stale)
	fileSymlink := filepath.Join(home, ".relay-atomic-v1-7001")
	if err := os.Symlink(outsideFile, fileSymlink); err != nil {
		t.Fatalf("symlink file: %v", err)
	}

	danglingSymlink := filepath.Join(home, ".relay-atomic-v1-7002")
	if err := os.Symlink(filepath.Join(outside, "missing"), danglingSymlink); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}

	hardlinkOrigin := filepath.Join(home, "keep.txt")
	writeAtomicTestFile(t, hardlinkOrigin, 0o600, stale)
	hardlinkTemp := filepath.Join(home, ".relay-atomic-v1-7003")
	if err := os.Link(hardlinkOrigin, hardlinkTemp); err != nil {
		t.Fatalf("hardlink: %v", err)
	}

	outsideHistDir := filepath.Join(outside, "hist-target")
	outsideHistFile := filepath.Join(outsideHistDir, ".relay-atomic-v1-8001")
	writeAtomicTestFile(t, outsideHistFile, 0o600, stale)
	histSymlink := filepath.Join(home, storeQueueHistoryDir)
	if err := os.Symlink(outsideHistDir, histSymlink); err != nil {
		t.Fatalf("symlink history: %v", err)
	}

	internalOtherDir := filepath.Join(home, "other")
	internalOtherFile := filepath.Join(internalOtherDir, ".relay-atomic-v1-8002")
	writeAtomicTestFile(t, internalOtherFile, 0o600, stale)
	artSymlink := filepath.Join(home, storeQueueArtifactsDir)
	if err := os.Symlink("other", artSymlink); err != nil {
		t.Fatalf("symlink artifacts: %v", err)
	}

	if err := cleanRelayAtomicTemps(home, now); err != nil {
		t.Fatalf("cleanRelayAtomicTemps: %v", err)
	}

	assertPathRemoved(t, validStale)
	for _, p := range []string{
		outsideFile, fileSymlink, danglingSymlink,
		hardlinkOrigin, hardlinkTemp,
		histSymlink, outsideHistFile,
		artSymlink, internalOtherFile,
	} {
		assertPathExists(t, p)
	}

	symlinkHomeTarget := filepath.Join(outside, "real-home")
	symlinkHomeFile := filepath.Join(symlinkHomeTarget, ".relay-atomic-v1-9002")
	writeAtomicTestFile(t, symlinkHomeFile, 0o600, stale)
	symlinkHome := filepath.Join(base, "home-link")
	if err := os.Symlink(symlinkHomeTarget, symlinkHome); err != nil {
		t.Fatalf("symlink home: %v", err)
	}
	if err := cleanRelayAtomicTemps(symlinkHome, now); err != nil {
		t.Fatalf("cleanRelayAtomicTemps on symlink home: %v", err)
	}
	assertPathExists(t, symlinkHomeFile)
}
