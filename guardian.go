package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	guardianArgFlag       = "--relay-internal-guardian"
	guardianEnvKey        = "RELAY_INTERNAL_GUARDIAN"
	guardianModeModels    = "models"
	guardianModeUsage     = "usage"
	guardianModeExec      = "exec"
	guardianModeACP       = "acp"
	guardianTmpDirName    = "tmp"
	guardianTmpPrefix     = "relay-exec-"
	guardianTmpLockName   = ".lock"
	guardianTmpMarkerName = ".relay-tmp-meta"
	guardianTmpMagic      = "agent-relay-exec-tmp-v1"
)

var guardianTmpExpire = 5 * time.Minute

type guardianSpec struct {
	mode  string
	model string
}

type guardianStatus struct {
	Hint     string `json:"hint,omitempty"`
	Kind     string `json:"kind"`
	ExitCode int    `json:"exit_code,omitempty"`
}

type guardianTmpMarker struct {
	Magic     string `json:"magic"`
	DirName   string `json:"dir_name"`
	UID       int    `json:"uid"`
	CreatedAt int64  `json:"created_at"`
}

type guardianFileID struct {
	dev uint64
	ino uint64
}

type guardianTempLease struct {
	home         string
	name         string
	dir          string
	lockFile     *os.File
	overrideHome bool
	handedOff    bool
}

func init() {
	if len(os.Args) >= 2 && os.Args[1] == guardianArgFlag && os.Getenv(guardianEnvKey) == "1" {
		os.Exit(guardianRun(os.Args[2:]))
	}
}

func (l *guardianTempLease) cleanupIfOwned() {
	if l == nil || l.handedOff {
		return
	}
	if l.dir != "" {
		_ = os.RemoveAll(l.dir)
	}
	if l.lockFile != nil {
		_ = l.lockFile.Close()
		l.lockFile = nil
	}
}

func guardianParseSpec(args []string) (guardianSpec, error) {
	if len(args) == 1 && args[0] == "models" {
		return guardianSpec{mode: guardianModeModels}, nil
	}
	if len(args) == 2 && args[0] == "usage" && args[1] == "--json" {
		return guardianSpec{mode: guardianModeUsage}, nil
	}
	if len(args) == 10 &&
		args[0] == "--sandbox" &&
		args[1] == "--disable-slash-commands" &&
		args[2] == "--model" &&
		guardianValidModel(args[3]) &&
		args[4] == "--print-timeout" &&
		args[5] == "0" &&
		args[6] == "--output-format" &&
		args[7] == "json" &&
		args[8] == "-p" &&
		args[9] == providerExecInstruction {
		return guardianSpec{mode: guardianModeExec, model: args[3]}, nil
	}
	return guardianSpec{}, errors.New("unsupported agy command")
}

func guardianValidModel(model string) bool {
	return model != "" && strings.TrimSpace(model) == model && !strings.HasPrefix(model, "-") && !strings.ContainsAny(model, " \t\r\n")
}

func guardianTempHome() (string, func(), bool, error) {
	if rawHome := os.Getenv("RELAY_HOME"); strings.TrimSpace(rawHome) != "" {
		h, err := queueHomeDir()
		if err != nil {
			return "", nil, false, err
		}
		absHome, err := filepath.Abs(h)
		if err != nil {
			return "", nil, false, err
		}
		return absHome, nil, absHome != rawHome, nil
	}
	h, err := queueHomeDir()
	if err != nil {
		return "", nil, false, err
	}
	if guardianIsGoTest() && !guardianPathWithin(os.TempDir(), h) {
		tmpHome, err := os.MkdirTemp("", "agent-relay-test-home-*")
		if err != nil {
			return "", nil, false, err
		}
		if err := os.Chmod(tmpHome, 0o700); err != nil {
			_ = os.RemoveAll(tmpHome)
			return "", nil, false, err
		}
		cleanup := func() {
			_ = os.Remove(filepath.Join(tmpHome, guardianTmpDirName))
			_ = os.Remove(tmpHome)
		}
		return tmpHome, cleanup, true, nil
	}
	return h, nil, false, nil
}

func guardianIsGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func guardianCreateTemp(home string, overrideHome bool) (*guardianTempLease, error) {
	tmpRoot := filepath.Join(home, guardianTmpDirName)
	if rootInfo, err := os.Lstat(tmpRoot); err == nil {
		if !guardianIsOwnedDir(rootInfo) {
			return nil, errors.New("invalid temporary root directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(tmpRoot, 0o700); err != nil {
			return nil, err
		}
		rootInfo, err := os.Lstat(tmpRoot)
		if err != nil || !guardianIsOwnedDir(rootInfo) {
			return nil, errors.New("invalid temporary root directory")
		}
		_ = os.Chmod(tmpRoot, 0o700)
	} else {
		return nil, err
	}

	var name, dirPath string
	for attempt := 0; attempt < 8; attempt++ {
		cand, err := guardianRandomTmpName()
		if err != nil {
			return nil, err
		}
		p := filepath.Join(tmpRoot, cand)
		err = os.Mkdir(p, 0o700)
		if err == nil {
			name = cand
			dirPath = p
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if dirPath == "" {
		return nil, errors.New("failed to allocate temporary directory")
	}

	lockPath := filepath.Join(dirPath, guardianTmpLockName)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(dirPath)
		return nil, err
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		_ = lockFile.Close()
		_ = os.RemoveAll(dirPath)
		return nil, err
	}

	marker := guardianTmpMarker{
		Magic:     guardianTmpMagic,
		DirName:   name,
		UID:       os.Getuid(),
		CreatedAt: time.Now().UnixNano(),
	}
	markerBytes, err := json.Marshal(marker)
	if err != nil {
		_ = os.RemoveAll(dirPath)
		_ = lockFile.Close()
		return nil, err
	}
	markerPath := filepath.Join(dirPath, guardianTmpMarkerName)
	mf, err := os.OpenFile(markerPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(dirPath)
		_ = lockFile.Close()
		return nil, err
	}
	_, writeErr := mf.Write(markerBytes)
	closeErr := mf.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.RemoveAll(dirPath)
		_ = lockFile.Close()
		return nil, errors.New("failed to write temporary marker")
	}

	return &guardianTempLease{
		home:         home,
		name:         name,
		dir:          dirPath,
		lockFile:     lockFile,
		overrideHome: overrideHome,
	}, nil
}

func guardianRandomTmpName() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return guardianTmpPrefix + hex.EncodeToString(raw[:]), nil
}

func guardianRunAgy(ctx context.Context, dir string, maxOut int, lease *guardianTempLease, spec guardianSpec) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, errors.New("agy execution failed")
	}

	keepR, keepW, err := os.Pipe()
	if err != nil {
		return nil, errors.New("agy execution failed")
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		_ = keepR.Close()
		_ = keepW.Close()
		return nil, errors.New("agy execution failed")
	}
	defer statusR.Close()

	var closeKeepOnce sync.Once
	closeKeep := func() {
		closeKeepOnce.Do(func() {
			_ = keepW.Close()
		})
	}
	defer closeKeep()

	gArgs := []string{guardianArgFlag, spec.mode}
	if spec.mode == guardianModeExec {
		gArgs = append(gArgs, spec.model)
		if lease != nil {
			gArgs = append(gArgs, lease.name)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := providerLimitedBuffer{limit: maxOut, onLimit: cancel}
	gcmd := exec.Command(exe, gArgs...)
	gcmd.Dir = dir
	gcmd.Stdout = &out
	gcmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	gcmd.ExtraFiles = []*os.File{keepR, statusW}
	if lease != nil && lease.lockFile != nil {
		gcmd.ExtraFiles = append(gcmd.ExtraFiles, lease.lockFile)
	}

	env := guardianFilterEnv(os.Environ(), guardianEnvKey)
	if lease != nil && lease.overrideHome {
		env = guardianFilterEnv(env, "RELAY_HOME")
		env = append(env, "RELAY_HOME="+lease.home)
	}
	env = append(env, guardianEnvKey+"=1")
	gcmd.Env = env

	if err := gcmd.Start(); err != nil {
		_ = keepR.Close()
		_ = statusW.Close()
		return nil, errors.New("agy execution failed")
	}
	_ = keepR.Close()
	_ = statusW.Close()
	if lease != nil {
		lease.handedOff = true
		if lease.lockFile != nil {
			_ = lease.lockFile.Close()
			lease.lockFile = nil
		}
	}

	waitDone := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-runCtx.Done():
			closeKeep()
		case <-waitDone:
		}
	}()

	waitErr := gcmd.Wait()
	close(waitDone)
	<-watchDone
	closeKeep()

	if lease != nil {
		if _, statErr := os.Lstat(lease.dir); statErr == nil {
			tmpRoot := filepath.Join(lease.home, guardianTmpDirName)
			if rootInfo, err := os.Lstat(tmpRoot); err == nil && guardianIsOwnedDir(rootInfo) {
				_ = guardianCleanOneTemp(tmpRoot, lease.name, time.Now(), true)
			}
		}
	}

	statusBytes, _ := io.ReadAll(io.LimitReader(statusR, 1024))

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if out.overflow {
		return nil, errProviderOutputTooLarge
	}

	var st guardianStatus
	if len(statusBytes) > 0 && json.Unmarshal(statusBytes, &st) == nil {
		switch st.Kind {
		case "ok":
			if waitErr == nil {
				return out.buf.Bytes(), nil
			}
		case "not_found":
			return nil, exec.ErrNotFound
		case "exit":
			return nil, &providerExit{code: st.ExitCode, hint: st.Hint}
		}
	}
	return nil, errors.New("agy execution failed")
}

func guardianRun(args []string) int {
	_ = os.Unsetenv(guardianEnvKey)

	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	hasTmpLease := (len(args) == 3 && args[0] == guardianModeExec) ||
		(len(args) == 2 && args[0] == guardianModeACP)
	if hasTmpLease {
		syscall.CloseOnExec(5)
	}

	keepR := os.NewFile(3, "guardian-keepalive")
	statusW := os.NewFile(4, "guardian-status")
	defer keepR.Close()
	defer statusW.Close()

	if !guardianIsPipe(keepR) || !guardianIsPipe(statusW) {
		return 1
	}

	var (
		agyArgs   []string
		tmpName   string
		passStdin bool
	)
	switch {
	case len(args) == 1 && args[0] == guardianModeModels:
		agyArgs = []string{"models"}
	case len(args) == 1 && args[0] == guardianModeUsage:
		agyArgs = []string{"usage", "--json"}
	case len(args) == 2 && args[0] == guardianModeACP:
		if !guardianIsValidTmpName(args[1]) {
			guardianWriteStatus(statusW, guardianStatus{Kind: "invalid"})
			return 1
		}
		agyArgs = []string{"acp", "--sandbox", "--include-default-customizations=false"}
		tmpName = args[1]
		passStdin = true
	case (len(args) == 2 || len(args) == 3) && args[0] == guardianModeExec:
		model := args[1]
		if !guardianValidModel(model) {
			guardianWriteStatus(statusW, guardianStatus{Kind: "invalid"})
			return 1
		}
		agyArgs = []string{
			"--sandbox", "--disable-slash-commands",
			"--model", model,
			"--print-timeout", "0",
			"--output-format", "json",
			"-p", providerExecInstruction,
		}
		if len(args) == 3 {
			tmpName = args[2]
		}
	default:
		guardianWriteStatus(statusW, guardianStatus{Kind: "invalid"})
		return 1
	}

	var tmpDir string
	if tmpName != "" {
		lockFile, verifiedDir, dirID, err := guardianOpenVerifiedTemp(tmpName)
		if err != nil {
			guardianWriteStatus(statusW, guardianStatus{Kind: "invalid"})
			return 1
		}
		tmpDir = verifiedDir
		defer func() {
			guardianCleanupVerifiedTemp(tmpDir, dirID)
			_ = lockFile.Close()
		}()
	}

	keepEOF := make(chan struct{})
	go func() {
		var buf [1]byte
		for {
			_, err := keepR.Read(buf[:])
			if err != nil {
				close(keepEOF)
				return
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	select {
	case <-keepEOF:
		guardianWriteStatus(statusW, guardianStatus{Kind: "canceled"})
		return 1
	case <-sigCh:
		guardianWriteStatus(statusW, guardianStatus{Kind: "canceled"})
		return 1
	default:
	}

	agyCmd := exec.Command("agy", agyArgs...)
	if tmpDir != "" {
		agyCmd.Dir = tmpDir
	}
	if passStdin {
		agyCmd.Stdin = os.Stdin
	}
	agyCmd.Stdout = os.Stdout
	// Bound stderr and never persist raw output. Descendants may inherit the pipe.
	stderr := &providerLimitedBuffer{limit: 8192}
	if !passStdin {
		agyCmd.Stderr = stderr
		agyCmd.WaitDelay = 500 * time.Millisecond
	}
	agyCmd.Env = guardianFilterEnv(os.Environ(), guardianEnvKey)
	agyCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := agyCmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			guardianWriteStatus(statusW, guardianStatus{Kind: "not_found"})
			return 127
		}
		guardianWriteStatus(statusW, guardianStatus{Kind: "start_err"})
		return 1
	}
	if passStdin {
		_ = os.Stdin.Close()
		_ = os.Stdout.Close()
	}

	pgid := agyCmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- agyCmd.Wait()
	}()

	select {
	case <-keepEOF:
		guardianKillGroup(pgid)
		<-waitCh
		guardianWriteStatus(statusW, guardianStatus{Kind: "canceled"})
		return 1
	case <-sigCh:
		guardianKillGroup(pgid)
		<-waitCh
		guardianWriteStatus(statusW, guardianStatus{Kind: "canceled"})
		return 1
	case err := <-waitCh:
		guardianKillGroup(pgid)
		if err == nil {
			guardianWriteStatus(statusW, guardianStatus{Kind: "ok"})
			return 0
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			guardianWriteStatus(statusW, guardianStatus{Kind: "exit", ExitCode: code, Hint: exitHint(stderr.buf.String())})
			if code > 0 && code <= 255 {
				return code
			}
			return 1
		}
		guardianWriteStatus(statusW, guardianStatus{Kind: "start_err"})
		return 1
	}
}

func guardianOpenVerifiedTemp(tmpName string) (*os.File, string, guardianFileID, error) {
	if !guardianIsValidTmpName(tmpName) {
		return nil, "", guardianFileID{}, errors.New("invalid temp dir name")
	}
	lockFile := os.NewFile(5, "guardian-lock")
	if lockFile == nil {
		return nil, "", guardianFileID{}, errors.New("missing lock file")
	}
	lockFstat, err := lockFile.Stat()
	if err != nil || !guardianIsOwnedRegular(lockFstat) {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid lock file")
	}
	lockFID, ok := guardianStatID(lockFstat)
	if !ok {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid lock stat")
	}

	home, err := queueHomeDir()
	if err != nil {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, err
	}
	if !filepath.IsAbs(home) {
		absHome, err := filepath.Abs(home)
		if err != nil {
			_ = lockFile.Close()
			return nil, "", guardianFileID{}, err
		}
		home = absHome
	}
	tmpRoot := filepath.Join(home, guardianTmpDirName)
	rootInfo, err := os.Lstat(tmpRoot)
	if err != nil || !guardianIsOwnedDir(rootInfo) {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid tmp root")
	}

	tmpDir := filepath.Join(tmpRoot, tmpName)
	dirInfo, err := os.Lstat(tmpDir)
	if err != nil || !guardianIsOwnedDir(dirInfo) {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid tmp dir")
	}
	dirID, ok := guardianStatID(dirInfo)
	if !ok {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid tmp dir stat")
	}

	lockPath := filepath.Join(tmpDir, guardianTmpLockName)
	lockLstat, err := os.Lstat(lockPath)
	if err != nil || !guardianIsOwnedRegular(lockLstat) {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid lock path")
	}
	lockLID, ok := guardianStatID(lockLstat)
	if !ok || lockLID != lockFID {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("lock identity mismatch")
	}

	markerPath := filepath.Join(tmpDir, guardianTmpMarkerName)
	if _, _, ok := guardianReadVerifiedMarker(markerPath, tmpName); !ok {
		_ = lockFile.Close()
		return nil, "", guardianFileID{}, errors.New("invalid temp marker")
	}

	return lockFile, tmpDir, dirID, nil
}

func guardianCleanupVerifiedTemp(tmpDir string, expectedID guardianFileID) {
	if tmpDir == "" {
		return
	}
	info, err := os.Lstat(tmpDir)
	if err != nil || !guardianIsOwnedDir(info) {
		return
	}
	id, ok := guardianStatID(info)
	if !ok || id != expectedID {
		return
	}
	_ = os.RemoveAll(tmpDir)
}

func cleanRelayTemps(home string) error {
	home = strings.TrimSpace(home)
	if home == "" {
		return errors.New("relay home is empty")
	}
	tmpRoot := filepath.Join(home, guardianTmpDirName)
	rootInfo, err := os.Lstat(tmpRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !guardianIsOwnedDir(rootInfo) {
		return nil
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	now := time.Now()
	var firstErr error
	for _, entry := range entries {
		name := entry.Name()
		if !guardianIsValidTmpName(name) {
			continue
		}
		if err := guardianCleanOneTemp(tmpRoot, name, now, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func guardianCleanOneTemp(tmpRoot, name string, now time.Time, ignoreExpire bool) error {
	entryPath := filepath.Join(tmpRoot, name)
	dirInfo, err := os.Lstat(entryPath)
	if err != nil || !guardianIsOwnedDir(dirInfo) {
		return nil
	}
	dirID, ok := guardianStatID(dirInfo)
	if !ok {
		return nil
	}

	markerPath := filepath.Join(entryPath, guardianTmpMarkerName)
	if _, err := os.Lstat(markerPath); err != nil {
		return nil
	}

	lockPath := filepath.Join(entryPath, guardianTmpLockName)
	lockLstat, err := os.Lstat(lockPath)
	if err != nil || !guardianIsOwnedRegular(lockLstat) {
		return nil
	}
	lockLID, ok := guardianStatID(lockLstat)
	if !ok {
		return nil
	}

	lockFile, err := os.OpenFile(lockPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer lockFile.Close()

	lockFstat, err := lockFile.Stat()
	if err != nil || !guardianIsOwnedRegular(lockFstat) {
		return nil
	}
	lockFID, ok := guardianStatID(lockFstat)
	if !ok || lockFID != lockLID {
		return nil
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil
	}

	marker, markerInfo, ok := guardianReadVerifiedMarker(markerPath, name)
	if !ok {
		return nil
	}
	if !ignoreExpire {
		ref := dirInfo.ModTime()
		if mt := markerInfo.ModTime(); mt.Before(ref) {
			ref = mt
		}
		if ct := time.Unix(0, marker.CreatedAt); ct.Before(ref) {
			ref = ct
		}
		if now.Sub(ref) < guardianTmpExpire {
			return nil
		}
	}

	dirInfo2, err := os.Lstat(entryPath)
	if err != nil || !guardianIsOwnedDir(dirInfo2) {
		return nil
	}
	dirID2, ok := guardianStatID(dirInfo2)
	if !ok || dirID2 != dirID {
		return nil
	}
	if err := os.RemoveAll(entryPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func guardianReadVerifiedMarker(markerPath, expectedName string) (guardianTmpMarker, os.FileInfo, bool) {
	f, err := os.OpenFile(markerPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return guardianTmpMarker{}, nil, false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !guardianIsOwnedRegular(info) || info.Size() <= 0 || info.Size() > 4096 {
		return guardianTmpMarker{}, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return guardianTmpMarker{}, nil, false
	}
	var m guardianTmpMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return guardianTmpMarker{}, nil, false
	}
	if m.Magic != guardianTmpMagic || m.DirName != expectedName || m.UID != os.Getuid() || m.CreatedAt <= 0 {
		return guardianTmpMarker{}, nil, false
	}
	return m, info, true
}

func guardianIsValidTmpName(name string) bool {
	if !strings.HasPrefix(name, guardianTmpPrefix) {
		return false
	}
	suffix := name[len(guardianTmpPrefix):]
	if len(suffix) != 32 {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func guardianIsOwnedDir(info os.FileInfo) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid())
}

func guardianIsOwnedRegular(info os.FileInfo) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid())
}

func guardianStatID(info os.FileInfo) (guardianFileID, bool) {
	if info == nil {
		return guardianFileID{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return guardianFileID{}, false
	}
	return guardianFileID{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}

func guardianIsPipe(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeNamedPipe != 0
}

func guardianKillGroup(pgid int) {
	if pgid <= 0 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

func guardianWriteStatus(w *os.File, st guardianStatus) {
	if w == nil {
		return
	}
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	_, _ = w.Write(data)
}

func guardianFilterEnv(env []string, dropKey string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && k == dropKey {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func guardianPathWithin(base, target string) bool {
	base = guardianEvalPrefix(base)
	target = guardianEvalPrefix(target)
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func guardianEvalPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	cur := abs
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
