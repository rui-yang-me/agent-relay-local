package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestACPContinuation(t *testing.T) {
	home := lockedTestHome(t)
	log := fakeACP(t, "disconnect")
	r := Request{Prompt: "example", Transport: "acp", Kind: "light", Workspace: t.TempDir()}
	run := func(j Job) Job {
		jobs, e := queueReadHot(home)
		queueTestNoErr(t, e)
		for i := range jobs {
			if jobs[i].ID == j.ID {
				jobs[i].State = queueStateRunning
			}
		}
		queueTestNoErr(t, queueWriteJobs(home, jobs))
		queueRunJob(t.Context(), home, j.ID, j.Request, make(chan string, 1))
		got, e := Get(j.ID)
		queueTestNoErr(t, e)
		return got
	}
	j, e := Submit(r)
	queueTestNoErr(t, e)
	first := run(j)
	if first.State != queueStateInterrupted || first.Output != "" || !first.Recovered {
		t.Fatalf("recovery %+v", first)
	}
	events, e := os.ReadFile(log)
	queueTestNoErr(t, e)
	if strings.Count(string(events), "prompt") != 1 || strings.Count(string(events), "load") != 1 {
		t.Fatalf("replayed %s", events)
	}
	t.Setenv("ACP_CASE", "ok")
	r.Continue = j.ID
	bad := r
	bad.Workspace = t.TempDir()
	if _, e := Submit(bad); e == nil {
		t.Fatal("cross workspace")
	}
	bad = r
	bad.Transport = "auto"
	if _, e := Submit(bad); e == nil {
		t.Fatal("unsafe fallback")
	}
	follow, e := Submit(r)
	queueTestNoErr(t, e)
	if _, e := Submit(r); e == nil {
		t.Fatal("concurrent reuse")
	}
	got := run(follow)
	if got.State != "succeeded" || got.Output != "hello world" {
		t.Fatalf("contaminated %+v", got)
	}
	if _, e := Submit(r); e == nil {
		t.Fatal("stale parent")
	}
	r.Continue = got.ID
	if _, e := Submit(r); e != nil {
		t.Fatal(e)
	}
}

func TestACPQuietRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	lines := make(chan acpLineResult, 1)
	var changes []bool
	rpc := acpRPC{send: func(context.Context, any) error { return nil }, lines: lines, idle: 10 * time.Millisecond, onIdle: func(q bool) error {
		changes = append(changes, q)
		if q {
			lines <- acpLineResult{line: []byte(`{"jsonrpc":"2.0","id":4,"result":{}}`)}
		}
		return nil
	}}
	_, e := rpc.call(ctx, 4, "session/prompt", nil)
	queueTestNoErr(t, e)
	if len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatal(changes)
	}
}
func TestCompareJobs(t *testing.T) {
	a := Job{UsedTransport: "cli", State: "succeeded", Model: "m", Request: Request{Prompt: "PRIVATE"}, Usage: &RelayUsage{Total: 4}}
	b := a
	b.UsedTransport = "acp"
	b.Usage = &RelayUsage{Total: 2}
	c, e := compareJobs(b, a)
	queueTestNoErr(t, e)
	raw, _ := json.Marshal(c)
	if c.Delta.Total != -2 || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal(string(raw))
	}
	b.Usage = nil
	c, e = compareJobs(a, b)
	queueTestNoErr(t, e)
	if c.Delta != nil {
		t.Fatal("unknown charged as zero")
	}
	b.Fallback = true
	if _, e = compareJobs(a, b); e == nil {
		t.Fatal("compared fallback")
	}
}
