package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	guardianStartTimeout  = 15 * time.Second
	guardianCleanTimeout  = 14 * time.Second
	guardianStatusTimeout = 6 * time.Second
	guardianPollInterval  = 50 * time.Millisecond
)

type guardianRecord struct {
	pid      int
	cwd      string
	hasInput bool
}

type guardianEnv struct {
	binPath    string
	binPaths   []string
	homeDir    string
	relayHome  string
	tmpDir     string
	fakeDir    string
	fakeAgy    string
	workDir    string
	recordFile string

	jobID    string
	terminal bool
	fakePID  int
}

func guardianTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return realDir
	}
	return dir
}

func guardianShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func guardianNewEnv(t *testing.T) *guardianEnv {
	t.Helper()
	rawBin := integrationBuildBinary(t)
	binPath := rawBin
	binPaths := []string{rawBin}
	if realBin, err := filepath.EvalSymlinks(rawBin); err == nil && realBin != rawBin {
		binPath = realBin
		binPaths = append(binPaths, realBin)
	}

	homeDir := guardianTempDir(t)
	relayHome := guardianTempDir(t)
	tmpDir := guardianTempDir(t)
	fakeDir := guardianTempDir(t)
	workDir := guardianTempDir(t)
	stateDir := guardianTempDir(t)

	recordFile := filepath.Join(stateDir, "fake-agy.record")
	fakeAgy := filepath.Join(fakeDir, "agy")

	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
  models)
    printf 'gemini-4-neon-high\n'
    exit 0
    ;;
  usage)
    printf '%%s\n' '{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.9,"reset_time":"2030-01-01T00:00:00Z"},{"window":"5h","remaining_fraction":0.9,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}'
    exit 0
    ;;
  acp)
    read -r init || exit 1
    echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
    read -r new || exit 1
    echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"guardian","models":{"currentModelId":"gemini-4-neon-high"}}}'
    read -r prompt || exit 1
    case "$prompt" in *session/prompt*test*) ;; *) exit 1;; esac
    ;;
esac
has_input=0
if [ -f input.json ]; then
  has_input=1
fi
cwd=$(pwd -P)
tmp=%s.$$
printf '%%s\n%%s\n%%s\n' "$$" "$cwd" "$has_input" > "$tmp"
/bin/mv "$tmp" %s
if [ "$1" != "acp" ] && [ "$has_input" != "1" ]; then
  printf 'missing input.json in %%s\n' "$cwd" >&2
  exit 1
fi
exec /bin/sleep 20
`, guardianShellQuote(recordFile+".tmp"), guardianShellQuote(recordFile))

	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	env := &guardianEnv{
		binPath:    binPath,
		binPaths:   binPaths,
		homeDir:    homeDir,
		relayHome:  relayHome,
		tmpDir:     tmpDir,
		fakeDir:    fakeDir,
		fakeAgy:    fakeAgy,
		workDir:    workDir,
		recordFile: recordFile,
	}
	t.Cleanup(env.cleanup)
	return env
}

func (e *guardianEnv) environ() []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+4)
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") ||
			strings.HasPrefix(kv, "RELAY_HOME=") ||
			strings.HasPrefix(kv, "HOME=") ||
			strings.HasPrefix(kv, "TMPDIR=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	filtered = append(filtered,
		"PATH="+e.fakeDir,
		"RELAY_HOME="+e.relayHome,
		"HOME="+e.homeDir,
		"TMPDIR="+e.tmpDir,
	)
	return filtered
}

func (e *guardianEnv) run(timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.binPath, args...)
	cmd.Dir = e.workDir
	cmd.Env = e.environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (e *guardianEnv) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, err := e.run(integrationCmdTimeout, args...)
	if err != nil {
		t.Fatalf("command %q failed: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, stdout, stderr)
	}
	return stdout
}

func (e *guardianEnv) isFakeRunning(pid int) bool {
	return guardianProcessRunning(pid, func(args string) bool {
		return strings.Contains(args, "/bin/sleep") || strings.Contains(args, e.fakeAgy)
	})
}

func (e *guardianEnv) cleanup() {
	if e.jobID != "" && !e.terminal {
		_, _, _ = e.run(3*time.Second, "cancel", e.jobID)
	}
	if e.fakePID > 0 && e.isFakeRunning(e.fakePID) {
		_ = syscall.Kill(e.fakePID, syscall.SIGKILL)
	}
	if pids, err := guardianFindWorkerPIDs(e.binPaths); err == nil && len(pids) > 0 {
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			pids, err = guardianFindWorkerPIDs(e.binPaths)
			if err != nil || len(pids) == 0 {
				break
			}
			time.Sleep(guardianPollInterval)
		}
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
		killDeadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(killDeadline) {
			pids, err = guardianFindWorkerPIDs(e.binPaths)
			if err != nil || len(pids) == 0 {
				break
			}
			time.Sleep(guardianPollInterval)
		}
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func guardianParseRecord(t *testing.T, content string) guardianRecord {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) < 3 {
		t.Fatalf("unexpected fake agy record format: %q", content)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid fake agy pid %q in record %q: %v", lines[0], content, err)
	}
	cwd := strings.TrimSpace(lines[1])
	if cwd == "" || !filepath.IsAbs(cwd) {
		t.Fatalf("invalid fake agy cwd %q in record %q", cwd, content)
	}
	return guardianRecord{
		pid:      pid,
		cwd:      cwd,
		hasInput: strings.TrimSpace(lines[2]) == "1",
	}
}

func guardianIsSubdir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func guardianMatchesWorker(cmdLine string, binPaths []string) bool {
	for _, bp := range binPaths {
		want := bp + " _worker"
		if cmdLine == want || strings.HasPrefix(cmdLine, want+" ") {
			return true
		}
	}
	return false
}

func guardianFindWorkerPIDs(binPaths []string) ([]int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-e", "-w", "-w", "-o", "pid=", "-o", "stat=", "-o", "args=").Output()
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var pids []int
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		sp := strings.IndexAny(line, " \t")
		if sp < 0 {
			continue
		}
		pid, err := strconv.Atoi(line[:sp])
		if err != nil || pid <= 0 || pid == self {
			continue
		}
		rest := strings.TrimSpace(line[sp:])
		sp2 := strings.IndexAny(rest, " \t")
		if sp2 < 0 {
			continue
		}
		stat := rest[:sp2]
		if strings.HasPrefix(stat, "Z") {
			continue
		}
		args := strings.TrimSpace(rest[sp2:])
		if guardianMatchesWorker(args, binPaths) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func guardianProcessRunning(pid int, match func(args string) bool) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-w", "-w", "-o", "stat=", "-o", "args=").Output()
	if err != nil {
		return false
	}
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		sp := strings.IndexAny(line, " \t")
		if sp < 0 {
			continue
		}
		stat := line[:sp]
		if strings.EqualFold(stat, "STAT") {
			continue
		}
		if strings.HasPrefix(stat, "Z") {
			return false
		}
		args := strings.TrimSpace(line[sp:])
		return match(args)
	}
	return false
}

func (e *guardianEnv) submitAndWaitFake(t *testing.T, cli bool) (integrationJob, guardianRecord, time.Time) {
	t.Helper()
	args := []string{"submit"}
	if cli {
		args = append(args, "-transport", "cli")
	}
	submitOut := e.mustRun(t, append(args, "-model", "gemini-4-neon-high", "test")...)
	job := integrationDecodeJob(t, submitOut, "")
	e.jobID = job.ID

	deadline := time.Now().Add(guardianStartTimeout)
	var rec guardianRecord
	for ticks := 0; ; ticks++ {
		if data, err := os.ReadFile(e.recordFile); err == nil {
			rec = guardianParseRecord(t, string(data))
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read fake agy record %s: %v", e.recordFile, err)
		}
		if ticks > 0 && ticks%5 == 0 {
			if stOut, _, err := e.run(3*time.Second, "status", job.ID); err == nil {
				st := integrationDecodeJob(t, stOut, "")
				if integrationIsTerminal(st.State) {
					e.terminal = true
					t.Fatalf("job %s reached terminal state %q before fake agy started (message=%q)", job.ID, st.State, st.Message)
				}
			}
		}
		if time.Now().After(deadline) {
			stOut, stErr, _ := e.run(3*time.Second, "status", job.ID)
			t.Fatalf("timed out waiting for fake agy to start for job %s; status stdout=%q stderr=%q", job.ID, stOut, stErr)
		}
		time.Sleep(guardianPollInterval)
	}

	e.fakePID = rec.pid
	if rec.hasInput != cli {
		t.Fatalf("cli=%v input.json present=%v", cli, rec.hasInput)
	}
	if !guardianIsSubdir(e.tmpDir, rec.cwd) && !guardianIsSubdir(e.relayHome, rec.cwd) {
		t.Fatalf("fake agy cwd %q is not a private temp subdir under TMPDIR (%q) or RELAY_HOME (%q)", rec.cwd, e.tmpDir, e.relayHome)
	}

	startedAt := time.Now()
	sleepDeadline := time.Now().Add(3 * time.Second)
	for {
		if guardianProcessRunning(rec.pid, func(args string) bool {
			return strings.Contains(args, "/bin/sleep")
		}) {
			break
		}
		if time.Now().After(sleepDeadline) {
			t.Fatalf("fake agy pid %d did not enter /bin/sleep 20", rec.pid)
		}
		time.Sleep(guardianPollInterval)
	}

	return job, rec, startedAt
}

func TestGuardianIntegration(t *testing.T) {
	t.Run("DefaultACP", func(t *testing.T) { testGuardianTransport(t, false) })
	t.Run("ExplicitCLI", func(t *testing.T) { testGuardianTransport(t, true) })
}
func testGuardianTransport(t *testing.T, cli bool) {
	t.Run("KillWorker", func(t *testing.T) {
		env := guardianNewEnv(t)
		job, rec, startedAt := env.submitAndWaitFake(t, cli)

		var workerPID int
		workerDeadline := time.Now().Add(5 * time.Second)
		for {
			pids, err := guardianFindWorkerPIDs(env.binPaths)
			if err != nil {
				t.Fatalf("locate worker via /bin/ps: %v", err)
			}
			if len(pids) == 1 {
				workerPID = pids[0]
				break
			}
			if time.Now().After(workerDeadline) {
				t.Fatalf("expected 1 test worker process for %q, found %v", env.binPath, pids)
			}
			time.Sleep(guardianPollInterval)
		}

		if workerPID == rec.pid {
			t.Fatalf("worker pid %d unexpectedly matches fake agy pid", workerPID)
		}

		if err := syscall.Kill(workerPID, syscall.SIGKILL); err != nil {
			t.Fatalf("SIGKILL worker %d: %v", workerPID, err)
		}

		cleanDeadline := startedAt.Add(guardianCleanTimeout)
		for {
			workerAlive := guardianProcessRunning(workerPID, func(args string) bool {
				return guardianMatchesWorker(args, env.binPaths)
			})
			fakeAlive := env.isFakeRunning(rec.pid)
			_, statErr := os.Stat(rec.cwd)
			dirGone := errors.Is(statErr, os.ErrNotExist)
			if !workerAlive && !fakeAlive && dirGone {
				break
			}
			if time.Now().After(cleanDeadline) {
				t.Fatalf("guardian did not clean up in time after worker SIGKILL: workerAlive=%v fakeAlive=%v dirGone=%v (statErr=%v)", workerAlive, fakeAlive, dirGone, statErr)
			}
			time.Sleep(guardianPollInterval)
		}

		statusDeadline := time.Now().Add(guardianStatusTimeout)
		for {
			finalJob := integrationDecodeJob(t, env.mustRun(t, "status", job.ID), "")
			if finalJob.ID != job.ID {
				t.Fatalf("status returned mismatched id: got %q, want %q", finalJob.ID, job.ID)
			}
			if finalJob.State == "interrupted" {
				env.terminal = true
				break
			}
			if integrationIsTerminal(finalJob.State) {
				env.terminal = true
				t.Fatalf("expected status interrupted after worker SIGKILL, got %q (message=%q)", finalJob.State, finalJob.Message)
			}
			if time.Now().After(statusDeadline) {
				t.Fatalf("timed out waiting for job %s to become interrupted; last state=%q message=%q", job.ID, finalJob.State, finalJob.Message)
			}
			time.Sleep(guardianPollInterval)
		}
	})

	t.Run("CancelRunning", func(t *testing.T) {
		env := guardianNewEnv(t)
		job, rec, startedAt := env.submitAndWaitFake(t, cli)

		cancelOut := env.mustRun(t, "cancel", job.ID)
		canceled := integrationDecodeJob(t, cancelOut, "")
		if canceled.ID != job.ID {
			t.Fatalf("cancel returned mismatched id: got %q, want %q", canceled.ID, job.ID)
		}
		if !canceled.Cancel && canceled.State != "canceled" {
			t.Fatalf("expected cancel flag true or state canceled, got state=%q cancel=%v", canceled.State, canceled.Cancel)
		}

		cleanDeadline := startedAt.Add(guardianCleanTimeout)
		for {
			fakeAlive := env.isFakeRunning(rec.pid)
			_, statErr := os.Stat(rec.cwd)
			dirGone := errors.Is(statErr, os.ErrNotExist)
			lastJob := integrationDecodeJob(t, env.mustRun(t, "status", job.ID), "")
			if lastJob.ID != job.ID {
				t.Fatalf("status returned mismatched id: got %q, want %q", lastJob.ID, job.ID)
			}
			if integrationIsTerminal(lastJob.State) && lastJob.State != "canceled" {
				env.terminal = true
				t.Fatalf("expected status canceled, got %q (message=%q)", lastJob.State, lastJob.Message)
			}
			if !fakeAlive && dirGone && lastJob.State == "canceled" {
				env.terminal = true
				break
			}
			if time.Now().After(cleanDeadline) {
				t.Fatalf("cancel did not clean up in time: fakeAlive=%v dirGone=%v (statErr=%v) state=%q message=%q", fakeAlive, dirGone, statErr, lastJob.State, lastJob.Message)
			}
			time.Sleep(guardianPollInterval)
		}
	})
}
