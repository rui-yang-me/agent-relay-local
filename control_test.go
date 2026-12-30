package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func controlledJob(t *testing.T, alias string) Job {
	t.Helper()
	j, e := Submit(Request{Workspace: t.TempDir(), Alias: alias, Transport: "acp", Prompt: "example", Batch: "same", Kind: "standard"})
	queueTestNoErr(t, e)
	return j
}
func TestControlScoped(t *testing.T) {
	home := lockedTestHome(t)
	a, b := controlledJob(t, "a"), controlledJob(t, "b")
	t.Setenv("RELAY_PROJECT", "a")
	_, err := runControl(ControlRequest{Action: "pause", Batch: "same"})
	queueTestNoErr(t, err)
	if aa, _ := Get(a.ID); !aa.Mail.Paused {
		t.Fatal("pause")
	}
	if bb, _ := Get(b.ID); bb.Mail.Paused {
		t.Fatal("leak")
	}
	for _, key := range []string{"one", "two", "two"} {
		_, e := runControl(ControlRequest{Action: "send", ID: a.ID, Key: key, Text: "example " + key})
		queueTestNoErr(t, e)
	}
	jobs, e := queueReadHot(home)
	queueTestNoErr(t, e)
	if pending(jobs[0]) != 2 {
		t.Fatal(jobs)
	}
	_, e = runControl(ControlRequest{Action: "resume", Project: "a"})
	queueTestNoErr(t, e)
	log := fakeACP(t, "ok")
	for i := 0; i < 3; i++ {
		jobs, e = queueReadHot(home)
		queueTestNoErr(t, e)
		for k := range jobs {
			if jobs[k].ID == a.ID {
				if jobs[k].Mail.Paused || jobs[k].State != "queued" {
					t.Fatal(jobs[k])
				}
				jobs[k].State = "running"
			}
		}
		queueTestNoErr(t, queueWriteJobs(home, jobs))
		queueRunJob(t.Context(), home, a.ID, a.Request, make(chan string, 1))
	}
	raw, _ := os.ReadFile(log)
	j, e := Get(a.ID)
	queueTestNoErr(t, e)
	if strings.Count(string(raw), "prompt") != 3 || strings.Count(string(raw), "load") != 2 || j.State != "succeeded" || j.Mail.Messages[1].State != "delivered" {
		t.Fatalf("%s %+v", raw, j)
	}
}
func TestControlStop(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{{"confirmed", "queued"}, {"cancel", "interrupted"}, {"user", "canceled"}} {
		t.Run(tc.mode, func(t *testing.T) {
			h := lockedTestHome(t)
			log := fakeACP(t, tc.mode)
			j := controlledJob(t, "a")
			j.State = "running"
			queueTestNoErr(t, queueWriteJobs(h, []Job{j}))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan string, 1)
			go queueRunJob(ctx, h, j.ID, j.Request, done)
			deadline := time.Now().Add(10 * time.Second)
			for {
				b, _ := os.ReadFile(log)
				if strings.Contains(string(b), "prompt") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("no prompt")
				}
				time.Sleep(time.Millisecond * 10)
			}
			_, e := runControl(ControlRequest{Action: "send", Mode: "steer", ID: j.ID, Text: "example instead", Key: "change"})
			queueTestNoErr(t, e)
			if tc.mode == "user" {
				_, e = Cancel(j.ID)
				queueTestNoErr(t, e)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("orphan")
			}
			got, e := Get(j.ID)
			queueTestNoErr(t, e)
			if got.State != tc.want || (tc.mode == "confirmed") != (pending(got) == 1) {
				t.Fatal(got)
			}
		})
	}
}
func TestControlCancelRace(t *testing.T) {
	h := lockedTestHome(t)
	j := controlledJob(t, "a")
	r := j.Request
	r.Depends = []string{j.ID}
	child, e := Submit(r)
	queueTestNoErr(t, e)
	r.Depends = []string{child.ID}
	grand, e := Submit(r)
	queueTestNoErr(t, e)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			_, _ = runControl(ControlRequest{Action: "send", ID: j.ID, Key: fmt.Sprint(i), Text: "example"})
		})
	}
	_, e = Cancel(j.ID)
	queueTestNoErr(t, e)
	wg.Wait()
	a, _ := Get(j.ID)
	b, _ := Get(grand.ID)
	if pending(a) != 0 || !a.Cancel || b.State != "blocked" {
		t.Fatal(a, b)
	}
	if _, e = runControl(ControlRequest{Action: "send", ID: j.ID, Key: "late", Text: "example"}); e == nil {
		t.Fatal("late accepted")
	}
	rj, e := Retry(j.ID)
	queueTestNoErr(t, e)
	if len(rj.Mail.Messages) != 0 {
		t.Fatal("resurrected")
	}
	rj.State = "running"
	_, _ = rj.Mail.Add("new", "example", "queue", "")
	rj.Mail.Take()
	queueTestNoErr(t, queueWriteJobs(h, []Job{rj}))
	jobs, _ := queueReadHot(h)
	queueMarkInterrupted(jobs, time.Now())
	if jobs[0].Mail.Messages[0].State != "unknown" || jobs[0].State != "interrupted" {
		t.Fatal(jobs)
	}
}
func TestControlMCP(t *testing.T) {
	lockedTestHome(t)
	j := controlledJob(t, "a")
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"relay_control","arguments":{"action":"send","id":"%s","key":"x","text":"secret-test-body"}}}`, j.ID)
	var b bytes.Buffer
	queueTestNoErr(t, MCP(strings.NewReader(req+"\n"), &b))
	if !strings.Contains(b.String(), "pending") || strings.Contains(b.String(), "secret-test-body") {
		t.Fatal(b.String())
	}
}

func TestControlFairTen(t *testing.T) {
	now := time.Now()
	s := scheduler{remaining: .85, sampled: now}
	jobs := scheduleJobs(5, "a", "b")
	done := 0
	for round, limit := range []int{4, 4, 2} {
		counts := startSet(t, &s, nil, jobs, now)
		if counts["a"] != limit/2 || counts["b"] != limit/2 {
			t.Fatal(round, counts)
		}
		for i := range jobs {
			if jobs[i].State == "running" {
				jobs[i].State = "succeeded"
				done++
			}
		}
	}
	if done != 10 {
		t.Fatal(done)
	}
}

func TestControlRejectBadAck(t *testing.T) {
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}`,
		`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled"}}`,
		`{"jsonrpc":"2.0","id":4,"result":{"sessionId":"wrong","stopReason":"cancelled"}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","stopReason":"cancelled"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"session/request_permission","params":{}}`,
	} {
		lines := make(chan acpLineResult, 1)
		lines <- acpLineResult{line: []byte(line)}
		close(lines)
		r := acpRPC{lines: lines, send: func(context.Context, any) error { return nil }}
		if confirmACPStop(&r, "a") {
			t.Fatal(line)
		}
	}
}

func TestControlLateResult(t *testing.T) {
	h := lockedTestHome(t)
	j := controlledJob(t, "a")
	j.State = "running"
	j.Session = "a"
	j.Phase = "acp_streaming"
	queueTestNoErr(t, queueWriteJobs(h, []Job{j}))
	_, err := runControl(ControlRequest{ID: j.ID, Action: "send", Mode: "queue", Key: "q", Text: "example"})
	queueTestNoErr(t, err)
	_, err = runControl(ControlRequest{ID: j.ID, Action: "send", Mode: "steer", Key: "urgent", Text: "do not continue"})
	if err == nil {
		t.Fatal("silent steer queue")
	}
	c, e := Cancel(j.ID)
	queueTestNoErr(t, e)
	if c.State != "running" || !c.Cancel || pending(c) != 0 || len(c.Mail.Messages) != 1 {
		t.Fatal(c)
	}
	c.State = "succeeded"
	c.Output = "late"
	completeTurn(&c, true)
	if c.State != "canceled" || c.Output != "" {
		t.Fatal("cancel overwritten")
	}
}

func TestControlPausedRecoveryAndClear(t *testing.T) {
	h := lockedTestHome(t)
	j := controlledJob(t, "a")
	j.Session = "a"
	j.State = queueStateSucceeded
	j.Output = "last known good"
	j.Mail.Paused = true
	_, err := j.Mail.Add("x", "example", "queue", "")
	queueTestNoErr(t, err)
	completeTurn(&j, false)
	queueTestNoErr(t, queueWriteJobs(h, []Job{j}))
	jobs, err := queueReadHot(h)
	queueTestNoErr(t, err)
	if queueMarkInterrupted(jobs, time.Now()) || !jobs[0].Mail.Paused || pending(jobs[0]) != 1 {
		t.Fatal("paused queue lost")
	}
	now := time.Now()
	s := scheduler{remaining: .8, sampled: now}
	if s.next(jobs, nil, nil, now) != -1 {
		t.Fatal("paused job started")
	}
	_, err = runControl(ControlRequest{Action: "clear", ID: j.ID})
	queueTestNoErr(t, err)
	got, err := Get(j.ID)
	queueTestNoErr(t, err)
	if got.State != "succeeded" || got.Output != j.Output || pending(got) != 0 {
		t.Fatal(got)
	}
}

func TestControlSameJobCompletionRace(t *testing.T) {
	h := lockedTestHome(t)
	for range 10 {
		j := controlledJob(t, "race")
		j.State = "running"
		j.Session = "a"
		j.Phase = "acp_streaming"
		queueTestNoErr(t, queueWriteJobs(h, []Job{j}))
		result := make(chan error, 1)
		go func() {
			result <- queueWithFileLock(h, func() error {
				jobs, e := queueReadHot(h)
				if e != nil {
					return e
				}
				for i := range jobs {
					if jobs[i].ID == j.ID {
						jobs[i].State = "succeeded"
						jobs[i].Output = "answer"
						completeTurn(&jobs[i], false)
					}
				}
				return queueWriteJobs(h, jobs)
			})
		}()
		_, cancelErr := Cancel(j.ID)
		queueTestNoErr(t, <-result)
		done, e := Get(j.ID)
		queueTestNoErr(t, e)
		if cancelErr == nil && (done.State != "canceled" || done.Output != "") {
			t.Fatal(done)
		}
		if cancelErr != nil && (done.State != "succeeded" || done.Output != "answer") {
			t.Fatal(done)
		}
	}
}
