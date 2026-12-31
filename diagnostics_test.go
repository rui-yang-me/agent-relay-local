package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRelayDeliveryLifecycle(t *testing.T) {
	for _, tc := range []struct{ format, output, state string }{
		{"json", `{"ok":true}`, "succeeded"}, {"json", `{"ok":true,"ok":false}`, "failed"},
		{"go", "package main\nfunc f() {}", "succeeded"}, {"go", "looks good", "failed"},
		{"", "ordinary text", "succeeded"},
	} {
		t.Run(tc.format+"-"+tc.state, func(t *testing.T) {
			home := lockedTestHome(t)
			raw, _ := json.Marshal(map[string]any{"status": "SUCCESS", "response": tc.output, "usage": map[string]int{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5}})
			log := providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: providerTestModels, usageOut: providerTestUsageJSON(.9, .9), execOut: string(raw)})
			job, err := Submit(Request{Format: tc.format, Prompt: "private test prompt", Workspace: t.TempDir()})
			queueTestNoErr(t, err)
			jobs, err := queueReadHot(home)
			queueTestNoErr(t, err)
			jobs[0].State = queueStateRunning
			queueTestNoErr(t, queueWriteJobs(home, jobs))
			queueRunJob(t.Context(), home, job.ID, job.Request, make(chan string, 1))
			got, err := Get(job.ID)
			queueTestNoErr(t, err)
			if got.State != tc.state || got.Request.Format != tc.format || got.Usage == nil || got.Usage.Total != 5 {
				t.Fatalf("unexpected status %+v", got)
			}
			if got.State == "failed" {
				if got.Failure != "invalid_delivery" || got.FailedAt != "validating" || got.Output != "" {
					t.Fatalf("invalid failure %+v", got)
				}
				if err := storeAccept(home, got.ID); err == nil {
					t.Fatal("invalid delivery accepted")
				}
			} else if got.Output != tc.output {
				t.Fatal("wrong output")
			}
			for _, view := range []any{cliToJobView(got), mcpToJobSummary(got), mcpToJobResult(got)} {
				b, err := json.Marshal(view)
				queueTestNoErr(t, err)
				if strings.Contains(string(b), "private test prompt") || !strings.Contains(string(b), `"phase":"`+tc.state+`"`) {
					t.Fatalf("bad diagnostics %s", b)
				}
			}
			b, err := os.ReadFile(log)
			queueTestNoErr(t, err)
			if strings.Count(string(b), "--sandbox") != 1 {
				t.Fatalf("unexpected execution count: %s", b)
			}
		})
	}
}

func TestRelayQueryRecoveryAndRedaction(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("RELAY_CALLS", filepath.Join(dir, "calls"))
	queueTestNoErr(t, os.WriteFile(filepath.Join(dir, "agy"), []byte(`#!/bin/sh
if [ ! -f "$RELAY_CALLS" ]; then
 echo first > "$RELAY_CALLS"
 echo "connection reset by peer" >&2
 exit 1
fi
if [ "$1" = models ]; then echo ok;exit 0;fi
echo denied >> "$RELAY_CALLS"
echo "unauthenticated secret-should-never-leak" >&2
exit 3
`), 0700))
	b, err := providerRunQuery(t.Context(), "models")
	if err != nil || strings.TrimSpace(string(b)) != "ok" {
		t.Fatalf("query did not recover %v", err)
	}
	_, err = providerRunQuery(t.Context(), "usage", "--json")
	if err == nil || diagnoseError(err) != "auth" || strings.Contains(err.Error(), "secret") {
		t.Fatalf("bad diagnostic %v", err)
	}
	b, err = os.ReadFile(os.Getenv("RELAY_CALLS"))
	queueTestNoErr(t, err)
	if string(b) != "first\ndenied\n" {
		t.Fatal("permanent error retried")
	}
}

func TestRelayOptions(t *testing.T) {
	r, err := cliParseRequestArgs("submit", []string{"-format", "go", "code"}, nil, true)
	if err != nil || r.Format != "go" {
		t.Fatal(err)
	}
	if _, err := Submit(Request{Prompt: "x", Format: "shell"}); err == nil {
		t.Fatal("invalid format")
	}
	bad := mcpCallSubmit(json.RawMessage("1"), map[string]json.RawMessage{"prompt": json.RawMessage(`"x"`), "format": json.RawMessage(`"shell"`)})
	if bad.Error == nil {
		t.Fatal("invalid MCP format")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := providerRunQuery(ctx, "models"); err != context.Canceled {
		t.Fatal(err)
	}
	j := Job{State: "running", Phase: "quota", Created: time.Now(), PhaseAt: time.Now()}
	if cliToJobView(j).Progress.Phase != "quota" || mcpToJobSummary(j).Progress.Phase != "quota" {
		t.Fatal("phase missing")
	}
}

func lockedTestHome(t *testing.T) string {
	t.Helper()
	home := queueTestHome(t)
	lock, err := queueTryLockWorker(home)
	if err != nil || lock == nil {
		t.Fatalf("unable to isolate worker: %v", err)
	}
	t.Cleanup(func() { lock.Close() })
	return home
}

func TestFailureStageAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name, stage, code      string
		models, quota, execute int
		calls                  int
	}{
		{"model_query", "models", "exec_failed", 3, 0, 0, 1},
		{"usage_query", "quota", "exec_failed", 0, 1, 0, 2},
		{"inference", "executing", "exec_failed", 0, 0, 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := lockedTestHome(t)
			log := providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: providerTestModels, usageOut: providerTestUsageJSON(.91, .95), modelsExit: tc.models, usageExit: tc.quota, execExit: tc.execute})
			j, err := Submit(Request{Prompt: "task"})
			queueTestNoErr(t, err)
			j.State = queueStateRunning
			queueTestNoErr(t, queueWriteJobs(home, []Job{j}))
			queueRunJob(t.Context(), home, j.ID, j.Request, make(chan string, 1))
			got, err := Get(j.ID)
			queueTestNoErr(t, err)
			if got.Failure != tc.code || got.FailedAt != tc.stage {
				t.Fatalf("bad diagnostic %+v", got)
			}
			raw, err := os.ReadFile(log)
			queueTestNoErr(t, err)
			// 模型和额度并行。前者失败时后者可能已发出，但绝不允许推理或重发。
			if tc.name == "model_query" {
				rest := strings.Replace(string(raw), "models\n", "", 1)
				if rest != "" && rest != "usage --json\n" || rest == string(raw) {
					t.Fatalf("unexpected calls %s", raw)
				}
			} else if strings.Count(string(raw), "\n") != tc.calls {
				t.Fatalf("unexpected calls %s", raw)
			}
		})
	}
}
