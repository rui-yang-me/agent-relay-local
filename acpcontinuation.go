package main

import (
	"context"
	"errors"
	"time"
)

var errContinuation = errors.New("continue requires the latest running (queued follow-up), successful or interrupted ACP job in this workspace; use -transport acp")

// Resolve a Relay ID under the queue lock. Never take a provider session ID from a client.
func resolveContinuation(home string, r *Request) error {
	if r.Continue == "" {
		return nil
	}
	if !queueValidID(r.Continue) || r.Demo || r.Transport != "acp" {
		return errContinuation
	}
	jobs, err := queueReadJobs(home)
	if err != nil {
		return err
	}
	var p Job
	found := false
	for _, job := range jobs {
		if job.ID == r.Continue {
			p = job
			found = true
			break
		}
	}
	if !releaseOK(p) || pending(p) > 0 || p.Mail.Steering || !found || p.Session == "" || !sameProject(p.Request, *r) || p.Request.Workspace != r.Workspace || p.Cancel || (p.State != queueStateSucceeded && p.State != queueStateInterrupted && p.State != queueStateRunning) {
		return errContinuation
	}
	for _, j := range jobs {
		if j.Request.Continue == p.ID && (j.Session != "" || j.State == queueStateRunning || j.State == queueStateQueued) {
			return errContinuation
		}
	}

	if p.State == queueStateRunning {
		r.Depends, err = queueNormalizeDepends(append(r.Depends, p.ID))
		if err != nil {
			return err
		}
		if r.Model == "" {
			r.Model = p.Model
		}
	}
	return nil
}

type acpJobKey struct{}
type acpJob struct {
	resume     string
	checkpoint func(string) error
	recovered  bool
	stopped    bool
}

func saveACPSession(home, id, sid string) error {
	return queueWithFileLock(home, func() error {
		jobs, e := queueReadHot(home)
		if e != nil {
			return e
		}
		for i := range jobs {
			j := &jobs[i]
			if j.ID == id && j.State == queueStateRunning && !j.Cancel {
				j.Session = sid
				j.UsedTransport = "acp"
				j.Updated = time.Now().UTC()
				return queueWriteJobs(home, jobs)
			}
		}
		return context.Canceled
	})
}
