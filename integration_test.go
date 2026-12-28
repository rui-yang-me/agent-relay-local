package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	integrationBuildTimeout = 60 * time.Second
	integrationCmdTimeout   = 15 * time.Second
	integrationPollTimeout  = 25 * time.Second
	integrationPollInterval = 50 * time.Millisecond
)

type integrationRequest struct {
	Prompt    string   `json:"prompt"`
	Workspace string   `json:"workspace"`
	Kind      string   `json:"kind"`
	Model     string   `json:"model"`
	Demo      bool     `json:"demo"`
	Depends   []string `json:"depends"`
}

type integrationJob struct {
	ID      string             `json:"id"`
	Request integrationRequest `json:"request"`
	State   string             `json:"state"`
	Model   string             `json:"model"`
	Message string             `json:"message"`
	Output  string             `json:"output"`
	Created time.Time          `json:"created"`
	Updated time.Time          `json:"updated"`
	Cancel  bool               `json:"cancel"`
}

type integrationEnv struct {
	binPath   string
	relayHome string
	emptyPath string
	homeDir   string
	workDir   string

	mu       sync.Mutex
	tracked  []string
	terminal map[string]bool
}

func integrationBuildBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "agent-relay-local")
	ctx, cancel := context.WithTimeout(context.Background(), integrationBuildTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	return binPath
}

func integrationNewEnv(t *testing.T, binPath string) *integrationEnv {
	t.Helper()
	env := &integrationEnv{
		binPath:   binPath,
		relayHome: t.TempDir(),
		emptyPath: t.TempDir(),
		homeDir:   t.TempDir(),
		workDir:   t.TempDir(),
		terminal:  make(map[string]bool),
	}
	t.Cleanup(func() {
		env.cleanup()
	})
	return env
}

func (e *integrationEnv) track(id string) {
	if id == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.tracked, id) {
		e.tracked = append(e.tracked, id)
	}
}

func (e *integrationEnv) markTerminal(id string) {
	if id == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.terminal[id] = true
}

func (e *integrationEnv) environ() []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+3)
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") ||
			strings.HasPrefix(kv, "RELAY_HOME=") ||
			strings.HasPrefix(kv, "HOME=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	filtered = append(filtered,
		"PATH="+e.emptyPath,
		"RELAY_HOME="+e.relayHome,
		"HOME="+e.homeDir,
	)
	return filtered
}

func (e *integrationEnv) runInDir(dir string, timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.binPath, args...)
	cmd.Dir = dir
	cmd.Env = e.environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (e *integrationEnv) run(args ...string) (string, string, error) {
	return e.runInDir(e.workDir, integrationCmdTimeout, args...)
}

func (e *integrationEnv) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, err := e.run(args...)
	if err != nil {
		t.Fatalf("command %q failed: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, stdout, stderr)
	}
	return stdout
}

func (e *integrationEnv) cleanup() {
	e.mu.Lock()
	pending := make([]string, 0, len(e.tracked))
	for _, id := range e.tracked {
		if !e.terminal[id] {
			pending = append(pending, id)
		}
	}
	e.mu.Unlock()

	if len(pending) == 0 {
		return
	}

	for _, id := range pending {
		_, _, _ = e.runInDir(e.workDir, 3*time.Second, "cancel", id)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		allDone := true
		for _, id := range pending {
			stdout, _, err := e.runInDir(e.workDir, 2*time.Second, "status", id)
			if err != nil {
				continue
			}
			var job integrationJob
			if err := json.Unmarshal(bytes.TrimSpace([]byte(stdout)), &job); err != nil {
				continue
			}
			if !integrationIsTerminal(job.State) {
				allDone = false
				break
			}
		}
		if allDone {
			return
		}
		time.Sleep(integrationPollInterval)
	}
}

func integrationIsValidState(state string) bool {
	switch state {
	case "queued", "running", "succeeded", "failed", "blocked", "interrupted", "canceled":
		return true
	default:
		return false
	}
}

func integrationIsTerminal(state string) bool {
	switch state {
	case "succeeded", "failed", "blocked", "interrupted", "canceled":
		return true
	default:
		return false
	}
}

func integrationDecodeJob(t *testing.T, rawOut, promptSentinel string) integrationJob {
	t.Helper()
	trimmed := bytes.TrimSpace([]byte(rawOut))
	if len(trimmed) == 0 {
		t.Fatalf("expected JSON job output, got empty stdout")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		t.Fatalf("invalid JSON output: %v\nraw: %s", err, trimmed)
	}
	if _, ok := raw["id"]; !ok {
		t.Fatalf("JSON missing lowercase \"id\" field: %s", trimmed)
	}
	if _, ok := raw["state"]; !ok {
		t.Fatalf("JSON missing lowercase \"state\" field: %s", trimmed)
	}

	var job integrationJob
	if err := json.Unmarshal(trimmed, &job); err != nil {
		t.Fatalf("unmarshal job failed: %v\nraw: %s", err, trimmed)
	}
	if job.ID == "" {
		t.Fatalf("job id is empty: %s", trimmed)
	}
	if job.State != strings.ToLower(job.State) || !integrationIsValidState(job.State) {
		t.Fatalf("invalid or non-lowercase job state %q: %s", job.State, trimmed)
	}
	if promptSentinel != "" && (strings.Contains(string(trimmed), promptSentinel) || strings.Contains(job.Request.Prompt, promptSentinel)) {
		t.Fatalf("job JSON leaked prompt sentinel %q: %s", promptSentinel, trimmed)
	}
	return job
}

func integrationPollTerminal(t *testing.T, env *integrationEnv, id, promptSentinel string) integrationJob {
	t.Helper()
	deadline := time.Now().Add(integrationPollTimeout)
	var last integrationJob
	for {
		stdout := env.mustRun(t, "status", id)
		last = integrationDecodeJob(t, stdout, promptSentinel)
		if last.ID != id {
			t.Fatalf("status returned mismatched id: got %q, want %q", last.ID, id)
		}
		if integrationIsTerminal(last.State) {
			env.markTerminal(id)
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for job %s to reach terminal state; last state=%q message=%q", id, last.State, last.Message)
		}
		time.Sleep(integrationPollInterval)
	}
}

func TestIntegrationCLI(t *testing.T) {
	binPath := integrationBuildBinary(t)

	t.Run("BackgroundSubmit", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		const prompt = "integration-bg-prompt-sentinel"

		submitOut := env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, prompt)
		submitted := integrationDecodeJob(t, submitOut, prompt)
		env.track(submitted.ID)
		if submitted.State != "queued" {
			t.Fatalf("expected submitted state queued, got %q", submitted.State)
		}

		done := integrationPollTerminal(t, env, submitted.ID, prompt)
		if done.State != "succeeded" {
			t.Fatalf("expected succeeded after parent exit, got %q (message=%q)", done.State, done.Message)
		}

		resOut := env.mustRun(t, "result", submitted.ID)
		trimmedRes := strings.TrimSpace(resOut)
		if trimmedRes == "" {
			t.Fatalf("expected non-empty result output for job %s", submitted.ID)
		}
		if done.Output != "" && strings.Contains(done.Output, trimmedRes) {
			t.Fatalf("status JSON leaked output: %q", done.Output)
		}
	})

	t.Run("DependencyOrder", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		const promptA = "integration-dep-prompt-a"
		const promptB = "integration-dep-prompt-b"
		const promptC = "integration-dep-prompt-c"

		jobA := integrationDecodeJob(t, env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, promptA), promptA)
		env.track(jobA.ID)
		jobB := integrationDecodeJob(t, env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, "-after", jobA.ID, promptB), promptB)
		env.track(jobB.ID)
		jobC := integrationDecodeJob(t, env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, "-after", jobA.ID+","+jobB.ID, promptC), promptC)
		env.track(jobC.ID)

		deadline := time.Now().Add(integrationPollTimeout)
		var stateA, stateB, stateC integrationJob
		for {
			stateC = integrationDecodeJob(t, env.mustRun(t, "status", jobC.ID), promptC)
			stateB = integrationDecodeJob(t, env.mustRun(t, "status", jobB.ID), promptB)
			stateA = integrationDecodeJob(t, env.mustRun(t, "status", jobA.ID), promptA)

			if (stateC.State == "running" || stateC.State == "succeeded") && (stateA.State != "succeeded" || stateB.State != "succeeded") {
				t.Fatalf("job C entered %q before dependencies succeeded (A=%q, B=%q)", stateC.State, stateA.State, stateB.State)
			}
			if (stateB.State == "running" || stateB.State == "succeeded") && stateA.State != "succeeded" {
				t.Fatalf("job B entered %q before dependency A succeeded (A=%q)", stateB.State, stateA.State)
			}

			if integrationIsTerminal(stateA.State) && integrationIsTerminal(stateB.State) && integrationIsTerminal(stateC.State) {
				env.markTerminal(jobA.ID)
				env.markTerminal(jobB.ID)
				env.markTerminal(jobC.ID)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for dependency chain: A=%q B=%q C=%q", stateA.State, stateB.State, stateC.State)
			}
			time.Sleep(integrationPollInterval)
		}

		if stateA.State != "succeeded" || stateB.State != "succeeded" || stateC.State != "succeeded" {
			t.Fatalf("expected all jobs succeeded, got A=%q B=%q C=%q", stateA.State, stateB.State, stateC.State)
		}
		if !slices.Contains(stateB.Request.Depends, jobA.ID) {
			t.Fatalf("job B depends %v missing %q", stateB.Request.Depends, jobA.ID)
		}
		if !slices.Contains(stateC.Request.Depends, jobA.ID) || !slices.Contains(stateC.Request.Depends, jobB.ID) {
			t.Fatalf("job C depends %v missing %q or %q", stateC.Request.Depends, jobA.ID, jobB.ID)
		}
		if !stateA.Updated.IsZero() && !stateB.Updated.IsZero() && stateB.Updated.Before(stateA.Updated) {
			t.Fatalf("job B updated (%v) before job A updated (%v)", stateB.Updated, stateA.Updated)
		}
		if !stateB.Updated.IsZero() && !stateC.Updated.IsZero() && stateC.Updated.Before(stateB.Updated) {
			t.Fatalf("job C updated (%v) before job B updated (%v)", stateC.Updated, stateB.Updated)
		}
		if strings.TrimSpace(env.mustRun(t, "result", jobC.ID)) == "" {
			t.Fatalf("expected non-empty result for job C %s", jobC.ID)
		}
	})

	t.Run("CancelQueued", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		const headCount = 6

		headOuts := make([]string, headCount)
		headErrs := make([]error, headCount)
		var wg sync.WaitGroup
		for i := range headCount {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				stdout, stderr, err := env.run("submit", "-demo", "-workspace", env.workDir, "integration-cancel-head")
				if err != nil {
					headErrs[idx] = err
					headOuts[idx] = stdout + stderr
					return
				}
				headOuts[idx] = stdout
			}(i)
		}
		wg.Wait()

		headIDs := make([]string, headCount)
		for i := range headCount {
			if headErrs[i] != nil {
				t.Fatalf("submit head[%d] failed: %v\n%s", i, headErrs[i], headOuts[i])
			}
			j := integrationDecodeJob(t, headOuts[i], "integration-cancel-head")
			env.track(j.ID)
			headIDs[i] = j.ID
		}

		const targetPrompt = "integration-cancel-target-prompt"
		target := integrationDecodeJob(t, env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, "-after", strings.Join(headIDs, ","), targetPrompt), targetPrompt)
		env.track(target.ID)

		cancelOut := env.mustRun(t, "cancel", target.ID)
		canceled := integrationDecodeJob(t, cancelOut, targetPrompt)
		if canceled.ID != target.ID {
			t.Fatalf("cancel returned mismatched id: got %q, want %q", canceled.ID, target.ID)
		}
		if !canceled.Cancel && canceled.State != "canceled" {
			t.Fatalf("expected cancel flag true or state canceled, got state=%q cancel=%v", canceled.State, canceled.Cancel)
		}

		finalTarget := integrationPollTerminal(t, env, target.ID, targetPrompt)
		if finalTarget.State != "canceled" {
			t.Fatalf("expected target state canceled, got %q (message=%q)", finalTarget.State, finalTarget.Message)
		}
	})

	t.Run("DependencyBlockedBlocksChild", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		const failPrompt = "integration-fail-root-prompt"
		const childPrompt = "integration-blocked-child-prompt"

		failJob := integrationDecodeJob(t, env.mustRun(t, "submit", "-workspace", env.workDir, failPrompt), failPrompt)
		env.track(failJob.ID)

		childJob := integrationDecodeJob(t, env.mustRun(t, "submit", "-demo", "-workspace", env.workDir, "-after", failJob.ID, childPrompt), childPrompt)
		env.track(childJob.ID)

		finalFail := integrationPollTerminal(t, env, failJob.ID, failPrompt)
		if finalFail.State != "blocked" {
			t.Fatalf("expected non-demo job without agy to be blocked, got %q (message=%q)", finalFail.State, finalFail.Message)
		}

		finalChild := integrationPollTerminal(t, env, childJob.ID, childPrompt)
		if finalChild.State != "blocked" {
			t.Fatalf("expected dependent job to be blocked, got %q (message=%q)", finalChild.State, finalChild.Message)
		}
	})

	t.Run("RetryNewID", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		const prompt = "integration-retry-prompt"

		orig := integrationDecodeJob(t, env.mustRun(t, "submit", "-workspace", env.workDir, prompt), prompt)
		env.track(orig.ID)

		origDone := integrationPollTerminal(t, env, orig.ID, prompt)
		if origDone.State != "blocked" {
			t.Fatalf("expected original job blocked, got %q", origDone.State)
		}

		retried := integrationDecodeJob(t, env.mustRun(t, "retry", orig.ID), prompt)
		env.track(retried.ID)
		if retried.ID == orig.ID {
			t.Fatalf("expected retry to allocate a new id, got same id %q", retried.ID)
		}

		retriedDone := integrationPollTerminal(t, env, retried.ID, prompt)
		if retriedDone.State != "blocked" {
			t.Fatalf("expected retried non-demo job to reach blocked, got %q", retriedDone.State)
		}

		origStatus := integrationDecodeJob(t, env.mustRun(t, "status", orig.ID), prompt)
		if origStatus.ID != orig.ID || origStatus.State != "blocked" {
			t.Fatalf("expected original job preserved as blocked, got id=%q state=%q", origStatus.ID, origStatus.State)
		}
	})

	t.Run("InvalidID", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		badIDs := []string{"nonexistent-job-id", "../escape-id"}
		subcmds := []string{"status", "cancel", "retry", "result"}

		for _, subcmd := range subcmds {
			for _, badID := range badIDs {
				stdout, stderr, err := env.run(subcmd, badID)
				if err == nil {
					t.Fatalf("expected %s %q to fail, succeeded with stdout=%q stderr=%q", subcmd, badID, stdout, stderr)
				}
			}
		}
	})

	t.Run("RejectOutOfBoundsFile", func(t *testing.T) {
		env := integrationNewEnv(t, binPath)
		baseDir := t.TempDir()
		wsDir := filepath.Join(baseDir, "ws")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatalf("mkdir workspace: %v", err)
		}
		const secret = "outside-workspace-secret-payload"
		if err := os.WriteFile(filepath.Join(baseDir, "x"), []byte(secret), 0o600); err != nil {
			t.Fatalf("write outside file: %v", err)
		}

		cases := [][]string{
			{"submit", "-demo", "-file", "../x", "prompt"},
			{"submit", "-demo", "-workspace", wsDir, "-file", "../x", "prompt"},
		}
		for _, args := range cases {
			stdout, stderr, err := env.runInDir(wsDir, integrationCmdTimeout, args...)
			if err == nil {
				t.Fatalf("expected %q to be rejected, succeeded with stdout=%q stderr=%q", strings.Join(args, " "), stdout, stderr)
			}
			if strings.Contains(stdout+stderr, secret) {
				t.Fatalf("command %q leaked outside file content", strings.Join(args, " "))
			}
		}
	})
}
