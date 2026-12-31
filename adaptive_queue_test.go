package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestCandidateExecutionThroughQueue(t *testing.T) {
	h := t.TempDir()
	t.Setenv("RELAY_HOME", h)
	t.Setenv("RELAY_QUALITY_MODE", "")
	if err := os.Unsetenv("RELAY_QUALITY_MODE"); err != nil {
		t.Fatal(err)
	}
	acpWriteFakeAgy(t, `#!/bin/sh
case "$1" in
 models) echo 'gemini-helium-high Helium';echo 'gemini-4-neon-medium Neon';;
 usage) echo '`+providerTestUsageJSON(.8, .8)+`';;
 *) echo '{"status":"SUCCESS","response":"candidate"}';;
esac`)
	n := time.Now().UTC()
	r := Request{Kind: "standard", Format: "text", Workspace: t.TempDir(), Project: "candidate", Transport: "cli", Prompt: "example", managed: true}
	j := Job{ID: "abcdef123456789123456789", Request: r, State: "running", Created: n, Updated: n, Evidence: newReceipt(r, "abcdef123456789123456789")}
	k := qualityScope(j, "gemini-helium-high")
	row := &qualityRow{}
	row.updateGate(&Receipt{Task: "old", CheckedAt: n, Verdict: "fail"}, true)
	stTestNoErr(t, storeAtomic(qualityPath(h, k), qualityBook{1, map[string]*qualityRow{k: row}}))
	stTestNoErr(t, queueWriteJobs(h, []Job{j}))
	queueRunJob(context.WithValue(context.Background(), dispatchGateKey{}, &scheduler{}), h, j.ID, r, make(chan string, 1))
	s, ok, e := storeQueueReadSummaryIfExists(h, j.ID)
	if !ok || e != nil || s.Model != "gemini-4-neon-medium" || s.State != "succeeded" || s.Evidence.Decision != "quality_fallback" {
		t.Fatal(ok, e, s.State, s.Model, s.Failure, s.Message)
	}
}
