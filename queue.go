package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	queueStateQueued      = "queued"
	queueStateRunning     = "running"
	queueStateSucceeded   = "succeeded"
	queueStateFailed      = "failed"
	queueStateBlocked     = "blocked"
	queueStateInterrupted = "interrupted"
	queueStateCanceled    = "canceled"

	queueKindStandard = "standard"
	queueKindComplex  = "complex"

	queueMaxPromptBytes    = 128 * 1024
	queueMaxConcurrency    = 8
	queuePollInterval      = 100 * time.Millisecond
	queueWorkerIdleTimeout = 3 * time.Second
	queueWorkerLockFDEnv   = "RELAY_WORKER_LOCK_FD"
)

type queueStore struct {
	Jobs []Job `json:"jobs"`
}

type queueDispatch struct {
	id  string
	req Request
}

func Submit(r Request) (Job, error) {
	if !validTransport(r.Transport) {
		return Job{}, errTransport
	}
	if !validRequestFormat(r) {
		return Job{}, errors.New("invalid delivery format")
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return Job{}, errors.New("prompt must not be empty")
	}
	if len(r.Prompt) > queueMaxPromptBytes {
		return Job{}, fmt.Errorf("prompt exceeds %d bytes", queueMaxPromptBytes)
	}
	r.Kind = resolveKind(r.Kind, r.Prompt)
	if !validKind(r.Kind) {
		return Job{}, fmt.Errorf("invalid kind %q", r.Kind)
	}
	if e := prepareProject(&r); e != nil {
		return Job{}, e
	}
	deps, err := queueNormalizeDepends(r.Depends)
	if err != nil {
		return Job{}, err
	}
	r.Depends = deps

	var created Job
	err = queueWithState(true, false, r.Depends, func(home string, jobs *[]Job, now time.Time) (bool, error) {
		if e := resolveContinuation(home, &r); e != nil {
			return false, e
		}
		byID := make(map[string]struct{}, len(*jobs))
		for i := range *jobs {
			other := (*jobs)[i]
			for _, dep := range r.Depends {
				if other.ID == dep && !releaseOK(other) {
					return false, errors.New("dependency not verified")
				}
				if other.ID == dep && !sameProject(other.Request, r) {
					return false, errors.New("dependency belongs to another project")
				}
			}
			if r.Batch != "" && other.Request.Batch == r.Batch && sameProject(other.Request, r) && storeQueueIsActiveState(other.State) && (r.BatchMax != other.Request.BatchMax || r.Mode != other.Request.Mode || r.Weight != other.Request.Weight) {
				return false, errors.New("active batch has different policy")
			}
			byID[other.ID] = struct{}{}
		}
		for _, dep := range r.Depends {
			if _, ok := byID[dep]; !ok {
				return false, fmt.Errorf("dependency %s not found", dep)
			}
		}
		id, err := queueNewID(byID)
		if err != nil {
			return false, err
		}
		job := Job{
			Evidence: newReceipt(r, id), ID: id,
			Request: queueCloneRequest(r),
			State:   queueStateQueued,
			Created: now,
			Updated: now,
		}
		if r.managed {
			job.Verification = "pending"
		}
		*jobs = append(*jobs, job)
		queuePropagateBlocked(*jobs, now)
		created = queueCloneJob((*jobs)[len(*jobs)-1])
		return true, nil
	})
	if err != nil {
		return Job{}, err
	}
	return created, nil
}

func Get(id string) (Job, error) {
	if !queueValidID(id) {
		return Job{}, fmt.Errorf("invalid job id %q", id)
	}
	var out Job
	err := queueWithState(false, false, []string{id}, func(_ string, jobs *[]Job, now time.Time) (bool, error) {
		for i := range *jobs {
			if (*jobs)[i].ID == id {
				out = queueCloneJob((*jobs)[i])
				return false, nil
			}
		}
		return false, fmt.Errorf("job %s not found", id)
	})
	if err != nil {
		return Job{}, err
	}
	return out, nil
}

func List() ([]Job, error) {
	var out []Job
	err := queueWithState(false, true, nil, func(_ string, jobs *[]Job, now time.Time) (bool, error) {
		out = make([]Job, len(*jobs))
		for i := range *jobs {
			out[i] = queueCloneJob((*jobs)[i])
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func Cancel(id string) (Job, error) {
	if !queueValidID(id) {
		return Job{}, fmt.Errorf("invalid job id %q", id)
	}
	var out Job
	err := queueWithState(false, false, []string{id}, func(_ string, jobs *[]Job, now time.Time) (bool, error) {
		for i := range *jobs {
			if (*jobs)[i].ID != id {
				continue
			}
			job := &(*jobs)[i]
			switch job.State {
			case queueStateQueued:
				requestCancel(job)
				job.Updated = now
				queuePropagateBlocked(*jobs, now)
				out = queueCloneJob(*job)
				return true, nil
			case queueStateRunning:
				requestCancel(job)
				job.Updated = now
				out = queueCloneJob(*job)
				return true, nil
			case queueStateCanceled:
				out = queueCloneJob(*job)
				return false, nil
			default:
				return false, fmt.Errorf("cannot cancel job %s in state %s", id, job.State)
			}
		}
		return false, fmt.Errorf("job %s not found", id)
	})
	if err != nil {
		return Job{}, err
	}
	return out, nil
}

func Retry(id string) (Job, error) {
	if !queueValidID(id) {
		return Job{}, fmt.Errorf("invalid job id %q", id)
	}
	var created Job
	err := queueWithState(true, false, []string{id}, func(home string, jobs *[]Job, now time.Time) (bool, error) {
		byID := make(map[string]struct{}, len(*jobs))
		idx := -1
		for i := range *jobs {
			byID[(*jobs)[i].ID] = struct{}{}
			if (*jobs)[i].ID == id {
				idx = i
			}
		}
		if idx < 0 {
			return false, fmt.Errorf("job %s not found", id)
		}
		orig := (*jobs)[idx]
		for _, m := range orig.Mail.Messages {
			if m.Mode == "steer" {
				return false, errors.New("submit a fresh task with corrected instructions")
			}
		}
		if orig.Request.Continue != "" {
			return false, errors.New("continue explicitly from latest ACP job instead of retrying a follow-up")
		}
		switch orig.State {
		case queueStateFailed, queueStateInterrupted, queueStateBlocked, queueStateCanceled:
		default:
			return false, fmt.Errorf("cannot retry job %s in state %s", id, orig.State)
		}
		if strings.TrimSpace(orig.Request.Prompt) == "" {
			return false, fmt.Errorf("cannot retry job %s: prompt unavailable", id)
		}
		var missing []string
		needDep := make(map[string]struct{})
		for _, dep := range orig.Request.Depends {
			if _, ok := byID[dep]; ok {
				continue
			}
			if _, seen := needDep[dep]; seen {
				continue
			}
			needDep[dep] = struct{}{}
			missing = append(missing, dep)
		}
		if len(missing) > 0 {
			extra, err := queueReadHot(home, missing...)
			if err != nil {
				return false, err
			}
			for i := range extra {
				if _, want := needDep[extra[i].ID]; !want {
					continue
				}
				if _, ok := byID[extra[i].ID]; ok {
					continue
				}
				byID[extra[i].ID] = struct{}{}
				*jobs = append(*jobs, extra[i])
			}
		}
		newID, err := queueNewID(byID)
		if err != nil {
			return false, err
		}
		job := Job{
			Evidence: retryReceipt(orig), ID: newID,
			Request: queueCloneRequest(orig.Request),
			State:   queueStateQueued,
			Created: now,
			Updated: now,
		}
		if orig.Verification != "" {
			return false, errors.New("rerun the isolated verification plan instead")
		}
		*jobs = append(*jobs, job)
		queuePropagateBlocked(*jobs, now)
		created = queueCloneJob((*jobs)[len(*jobs)-1])
		return true, nil
	})
	if err != nil {
		return Job{}, err
	}
	return created, nil
}

func Worker() error {
	home, err := queueHomeDir()
	if err != nil {
		return err
	}
	workerLock, acquired, err := queueAcquireWorkerLock(home)
	if err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	defer func() {
		if workerLock != nil {
			_ = queueFlock(int(workerLock.Fd()), syscall.LOCK_UN)
			_ = workerLock.Close()
		}
	}()

	if err := queueWithFileLock(home, func() error {
		jobs, err := queueReadHot(home)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		c1 := queueMarkInterrupted(jobs, now)
		c2 := queuePropagateBlocked(jobs, now)
		if c1 || c2 {
			return queueWriteJobs(home, jobs)
		}
		return nil
	}); err != nil {
		return err
	}

	sched := scheduler{events: make(chan observation, queueMaxConcurrency*4)}
	sched.restore(home)
	active := make(map[string]context.CancelFunc)
	sched.active = active
	doneCh := make(chan string, queueMaxConcurrency)
	ticker := time.NewTicker(queuePollInterval)
	defer ticker.Stop()

	var idleSince time.Time
	for {
		for {
			select {
			case id := <-doneCh:
				if fn, ok := active[id]; ok {
					fn()
					delete(active, id)
				}
			default:
				goto drained
			}
		}
	drained:
		sched.sample()

		var toStart []queueDispatch
		shouldExit := false

		err := queueWithFileLock(home, func() error {
			jobs, err := queueReadHot(home)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			changed := false

			byID := make(map[string]int, len(jobs))

			for i := range jobs {
				byID[jobs[i].ID] = i
				if jobs[i].State == queueStateRunning {
					cancelFn, ok := active[jobs[i].ID]
					if !ok {
						jobs[i].State = queueStateInterrupted
						jobs[i].Message = "worker failed to save job result"
						jobs[i].abandon()
						jobs[i].Updated = now
						changed = true
						continue
					}

					if jobs[i].Cancel || jobs[i].Mail.Steering {
						cancelFn()
					}
				}
			}
			if queuePropagateBlocked(jobs, now) {
				changed = true
			}

			if err := sched.update(home, now, jobs); err != nil {
				return err
			}
			book, policyErr := loadPolicies(home)
			for i := range jobs {
				if jobs[i].State == queueStateQueued && jobs[i].Cancel {
					jobs[i].State = queueStateCanceled
					jobs[i].Message = "canceled"
					jobs[i].Updated = now
					changed = true
				}
			}
			for policyErr == nil && len(active)+len(toStart) < queueMaxConcurrency {
				i := sched.next(jobs, byID, book, now)
				if i < 0 {
					break
				}
				if jobs[i].Stages == nil {
					jobs[i].Stages = waitSplit(jobs[i], jobs, byID, now)
				}
				sched.telemetry.finish(&jobs[i], now)
				sched.beginGate(jobs[i], now)
				jobs[i].State = queueStateRunning
				jobs[i].Phase, jobs[i].PhaseAt = "models", now
				jobs[i].Updated = now

				changed = true
				toStart = append(toStart, queueDispatch{
					id:  jobs[i].ID,
					req: queueCloneRequest(dispatchRequest(jobs[i])),
				})
			}

			if len(active)+len(toStart) >= queueMaxConcurrency {
				for _, j := range jobs {
					if j.State == queueStateQueued {
						sched.telemetry.mark(j.ID, "global", now)
					}
				}
			}
			if changed {
				queuePropagateBlocked(jobs, now)
				if err := queueWriteJobs(home, jobs); err != nil {
					return err
				}
			}

			if len(active) > 0 || len(toStart) > 0 || (policyErr == nil && queueHasQueued(jobs) && (book.hasExpiry(now) || sched.cooling(now) || qualityWaiting(jobs, now))) {
				idleSince = time.Time{}
				return nil
			}
			if idleSince.IsZero() {
				idleSince = time.Now()
				return nil
			}
			if time.Since(idleSince) >= queueWorkerIdleTimeout {
				_ = queueFlock(int(workerLock.Fd()), syscall.LOCK_UN)
				_ = workerLock.Close()
				workerLock = nil
				shouldExit = true
			}
			return nil
		})
		if err != nil {
			for _, cancelFn := range active {
				cancelFn()
			}
			for len(active) > 0 {
				delete(active, <-doneCh)
			}
			return err
		}
		if shouldExit {
			return nil
		}

		for _, d := range toStart {
			ctx, cancel := context.WithCancel(context.Background())
			active[d.id] = cancel
			go queueRunJob(context.WithValue(context.WithValue(ctx, schedulerKey{}, sched.events), dispatchGateKey{}, &sched), home, d.id, d.req, doneCh)
		}

		select {
		case id := <-doneCh:
			if fn, ok := active[id]; ok {
				fn()
				delete(active, id)
			}
		case <-ticker.C:
		}
	}
}

func queueWithState(strictWake bool, all bool, ids []string, fn func(home string, jobs *[]Job, now time.Time) (bool, error)) error {
	home, err := queueHomeDir()
	if err != nil {
		return err
	}
	return queueWithFileLock(home, func() error {
		var (
			jobs []Job
			err  error
		)
		if all {
			jobs, err = queueReadJobs(home)
		} else {
			jobs, err = queueReadHot(home, ids...)
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		workerLock, err := queueTryLockWorker(home)
		if err != nil {
			return err
		}
		reconciled := false
		if workerLock != nil {
			if queueMarkInterrupted(jobs, now) {
				reconciled = true
			}
			if queuePropagateBlocked(jobs, now) {
				reconciled = true
			}
		}
		modified, fnErr := fn(home, &jobs, now)
		wrote := false
		if reconciled || (fnErr == nil && modified) {
			if err := queueWriteJobs(home, jobs); err != nil {
				if workerLock != nil {
					_ = workerLock.Close()
				}
				return err
			}
			wrote = true
		}
		if !wrote {
			_ = storeCollect(home, queueActiveJobs(jobs), now, false)
		}
		var wakeErr error
		if workerLock != nil {
			if queueHasQueued(jobs) {
				wakeErr = queueSpawnWorker(workerLock)
			}
			_ = workerLock.Close()
		}
		if fnErr != nil {
			return fnErr
		}
		if strictWake && wakeErr != nil {
			return wakeErr
		}
		return nil
	})
}

func queueRunJob(ctx context.Context, home, id string, req Request, doneCh chan<- string) {
	var delay time.Duration
	defer func() {
		doneCh <- id
	}()

	var (
		finalState     string
		finalModel     string
		finalMsg       string
		finalOut       string
		finalUsage     *RelayUsage
		failure, stage string
		used           string
		fallback       bool
		acpj           acpJob
		executionMS    int64
		clock          stageClock
	)

	func() {
		defer func() {
			if r := recover(); r != nil {
				finalState = queueStateFailed
				finalMsg = "worker panic"
				failure = "worker_panic"
			}
		}()
		defer func() {
			if !req.Demo && (ctx.Err() != nil || finalState == queueStateQueued) {
				sendObservation(ctx, observation{id: id, channel: req.Transport, model: finalModel, aborted: true})
			} else if !req.Demo {
				if failure == "rate_limited" || failure == failureCodeModelUnavailable || failure == failureCodeQuotaLow {
					invalidatePreflight()
				}
				sendObservation(ctx, observation{id: id, channel: req.Transport, model: finalModel, wait: delay, code: failure, success: finalState == queueStateSucceeded, limited: failure == "rate_limited", latency: time.Duration(executionMS) * time.Millisecond, group: groupFor(req)})
			}
		}()
		stage = "models"
		clock.enter(stage, time.Now())
		var info selection
		choice, err := selectWithProgress(context.WithValue(ctx, selectionKey{}, &info), queueCloneRequest(req), func(next string) error {
			stage = next
			clock.enter(stage, time.Now())
			if err := markPhase(home, id, next); err != nil {
				return errors.New("failed to save phase")
			}
			return nil
		})
		if err != nil {
			finalState = queueStateBlocked
			finalModel = choice.Model
			if finalModel == "" {
				finalModel = req.Model
			}
			failure = diagnoseError(err)
			var rl *retryDelay
			if errors.As(err, &rl) {
				delay = rl.d
			}
			finalMsg = err.Error()
			return
		}
		if ctx.Err() != nil {
			finalState = queueStateCanceled
			finalMsg = "canceled"
			return
		}
		if !req.Demo {
			sendObservation(ctx, observation{quota: choice.Remaining})
		}
		model := choice.Model
		if model == "" {
			model = req.Model
		}
		finalModel = model
		canceled := false
		if err := queueWithFileLock(home, func() error {
			jobs, err := queueReadHot(home)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			for i := range jobs {
				if jobs[i].ID != id {
					continue
				}
				if jobs[i].Cancel || ctx.Err() != nil || jobs[i].State != queueStateRunning {
					canceled = true
					return nil
				}
				// A lower live quota can arrive while several model lookups are in flight.
				// Return surplus work to the queue before sending any user input.
				if !req.Demo {
					executing := 0
					for _, other := range jobs {
						if other.ID != id && other.State == queueStateRunning && other.Model != "" && other.Phase != "models" && other.Phase != "quota" && !other.Request.Demo {
							executing++
						}
					}
					if executing >= quotaCap(choice.Remaining) {
						jobs[i].State = queueStateQueued
						jobs[i].Phase = ""
						jobs[i].PhaseAt = time.Time{}
						addTimes(&jobs[i], clock.finish(time.Now()))
						jobs[i].Updated = now
						finalState = queueStateQueued
						canceled = true
						return queueWriteJobs(home, jobs)
					}
				}
				if jobs[i].NextTurn && pending(jobs[i]) == 0 {
					if jobs[i].Output != "" {
						jobs[i].State = queueStateSucceeded
						jobs[i].Message = ""
					} else {
						jobs[i].State = queueStateCanceled
						requestCancel(&jobs[i])
					}
					jobs[i].Updated = now
					canceled = true
					return queueWriteJobs(home, jobs)
				}
				if jobs[i].NextTurn && jobs[i].Mail.Paused {
					jobs[i].State = queueStateQueued
					jobs[i].Phase = "queued"
					finalState = queueStateQueued
					return queueWriteJobs(home, jobs)
				}
				if e := checkSelection(ctx, home, &jobs[i], info, &choice, now); e != nil {
					if !errors.Is(e, errQualityWait) {
						return e
					}
					if jobs[i].Evidence == nil {
						jobs[i].Evidence = newReceipt(req, id)
					}
					jobs[i].Evidence.RetryAfter = now.Add(time.Minute)
					jobs[i].State = queueStateQueued
					jobs[i].Phase = "queued"
					jobs[i].Updated = now
					finalState = queueStateQueued
					canceled = true
					return queueWriteJobs(home, jobs)
				}
				model = choice.Model
				finalModel = model
				if jobs[i].NextTurn {
					m := jobs[i].Mail.Take()
					if m == nil || jobs[i].Session == "" {
						return errContinuation
					}
					jobs[i].Output = ""
					req.Prompt = m.Text
					req.Transport = "acp"
					acpj.resume = jobs[i].Session
				} else if req.Continue != "" {
					prev, ok, e := storeQueueReadSummaryIfExists(home, req.Continue)
					if e != nil || !ok || prev.Job.Session == "" || !sameProject(prev.Job.Request, req) || prev.Job.Request.Workspace != req.Workspace || req.Transport != "acp" {
						return errContinuation
					}
					acpj.resume = prev.Job.Session
				}
				if model != "" {
					jobs[i].Phase, jobs[i].PhaseAt = "executing", now
					if r := jobs[i].Evidence; r != nil {
						r.Features.ModelTier = modelKey(model).Thinking
						r.Features = r.Features.Normalize()
					}
					jobs[i].Model = model
					jobs[i].Updated = now
					return queueWriteJobs(home, jobs)
				}
				return nil
			}
			canceled = true
			return nil
		}); err != nil {
			finalState = queueStateFailed
			finalMsg = "failed to persist job state before execution"
			return
		}
		if finalState == queueStateQueued {
			return
		}
		if canceled || ctx.Err() != nil {
			finalState = queueStateCanceled
			finalMsg = "canceled"
			return
		}
		stage = "executing"
		clock.enter(stage, time.Now())
		acpj.checkpoint = func(sid string) error { return saveACPSession(home, id, sid) }
		execCtx := context.WithValue(withRelayUsage(ctx, &finalUsage), acpJobKey{}, &acpj)
		epoch := observedEpoch(model)
		execStart := time.Now()
		out, transport, fellBack, err := executeRouted(execCtx, queueCloneRequest(req), choice, func(next string) error {
			stage = next
			clock.enter(stage, time.Now())
			return markPhase(home, id, next)
		})
		executionMS = time.Since(execStart).Milliseconds()
		used, fallback = transport, fellBack
		if err != nil {
			finalState = queueStateFailed
			finalModel = model
			failure = diagnoseError(err)
			var rl *retryDelay
			if errors.As(err, &rl) {
				delay = rl.d
			}
			if errors.Is(err, errACPInterrupted) {
				finalState = queueStateInterrupted
			}
			finalMsg = err.Error()
			return
		}
		stage = "validating"
		clock.enter(stage, time.Now())
		if err := checkDelivery(req, out); err != nil {
			finalState = queueStateFailed
			failure = "invalid_delivery"
			finalMsg = err.Error()
			return
		}
		finalState = queueStateSucceeded
		finalModel = model
		verifiedModel(model, epoch)
		finalOut = out
	}()

	_ = queueWithFileLock(home, func() error {
		jobs, err := queueReadHot(home)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		found := false
		for i := range jobs {
			if jobs[i].ID != id {
				continue
			}
			if jobs[i].State != queueStateRunning {
				return nil
			}
			found = true
			if finalState != queueStateSucceeded || jobs[i].Cancel || ctx.Err() != nil {
				releaseQuality(home, jobs[i])
			}
			jobs[i].UsedTransport, jobs[i].Fallback = used, fallback
			jobs[i].Recovered = acpj.recovered
			jobs[i].ExecutionMS += executionMS
			addTimes(&jobs[i], clock.finish(time.Now()))
			if jobs[i].Cancel || (ctx.Err() == context.Canceled && !jobs[i].Mail.Steering) {
				jobs[i].State = queueStateCanceled
				jobs[i].Cancel = true
				jobs[i].Message = "canceled"
				jobs[i].Output = ""
			} else {
				jobs[i].State = finalState
				jobs[i].Model = finalModel
				jobs[i].Message = finalMsg
				if failure != "" {
					jobs[i].Failure, jobs[i].FailedAt = failure, stage
				}
				jobs[i].Output = finalOut
			}
			completeTurn(&jobs[i], acpj.stopped)
			if finalUsage != nil {
				u := *finalUsage
				if prev := jobs[i].Usage; prev != nil {
					u.Input += prev.Input
					u.Output += prev.Output
					u.Total += prev.Total
				}
				jobs[i].Usage = &u
			}
			jobs[i].Updated = now
			break
		}
		if !found {
			return nil
		}
		queuePropagateBlocked(jobs, now)
		return queueWriteJobs(home, jobs)
	})
}

func queueHomeDir() (string, error) {
	home := strings.TrimSpace(os.Getenv("RELAY_HOME"))
	if home == "" {
		u, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(u, ".agent-relay-local")
	}
	home = filepath.Clean(home)
	st, err := os.Lstat(home)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			return "", err
		}
		st, err = os.Lstat(home)
		if err != nil {
			return "", err
		}
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("relay home %q must not be a symlink", home)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("relay home %q is not a directory", home)
	}
	if st.Mode().Perm()&0o022 != 0 {
		return "", fmt.Errorf("relay home %q must not be group- or world-writable", home)
	}
	return home, nil
}

func queueNormalizeWorkspace(ws string) (string, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		ws = cwd
	}
	abs, err := filepath.Abs(ws)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("invalid workspace: %w", err)
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("invalid workspace: %w", err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("workspace %q is not a directory", real)
	}
	return real, nil
}

func queueNormalizeDepends(depends []string) ([]string, error) {
	deps := make([]string, 0, len(depends))
	seen := make(map[string]struct{}, len(depends))
	for _, dep := range depends {
		if !queueValidID(dep) {
			return nil, fmt.Errorf("invalid dependency id %q", dep)
		}
		if _, dup := seen[dep]; dup {
			continue
		}
		seen[dep] = struct{}{}
		deps = append(deps, dep)
	}
	return deps, nil
}

func queueValidID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !alnum {
			return false
		}
		if !alnum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func queueNewID(existing map[string]struct{}) (string, error) {
	var b [12]byte
	for i := 0; i < 16; i++ {
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		id := hex.EncodeToString(b[:])
		if _, dup := existing[id]; !dup {
			return id, nil
		}
	}
	return "", errors.New("failed to generate unique job id")
}

func queueCloneRequest(r Request) Request {
	r.Claims = append([]string(nil), r.Claims...)
	r.Targets = maps.Clone(r.Targets)
	if r.Depends != nil {
		deps := make([]string, len(r.Depends))
		copy(deps, r.Depends)
		r.Depends = deps
	}
	return r
}

func queueCloneJob(j Job) Job {
	if j.Evidence != nil {
		e := *j.Evidence
		j.Evidence = &e
	}
	j.Mail.Messages = append([]Letter(nil), j.Mail.Messages...)
	j.Request = queueCloneRequest(j.Request)
	if j.Usage != nil {
		u := *j.Usage
		j.Usage = &u
	}
	return j
}

func queueWithFileLock(home string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(home, "queue.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := queueFlock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() {
		_ = queueFlock(int(f.Fd()), syscall.LOCK_UN)
	}()
	return fn()
}

func queueTryLockWorker(home string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(home, "worker.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := queueFlock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func queueAcquireWorkerLock(home string) (*os.File, bool, error) {
	lockPath := filepath.Join(home, "worker.lock")
	if raw := os.Getenv(queueWorkerLockFDEnv); raw != "" {
		_ = os.Unsetenv(queueWorkerLockFDEnv)
		if fd, err := strconv.Atoi(raw); err == nil && fd >= 3 {
			f := os.NewFile(uintptr(fd), lockPath)
			if f != nil {
				fi1, err1 := f.Stat()
				fi2, err2 := os.Stat(lockPath)
				if err1 == nil && err2 == nil && os.SameFile(fi1, fi2) {
					if err := queueFlock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
						syscall.CloseOnExec(int(f.Fd()))
						return f, true, nil
					}
				}
				_ = f.Close()
			}
		}
	}
	f, err := queueTryLockWorker(home)
	if err != nil || f == nil {
		return nil, false, err
	}
	return f, true, nil
}

func queueSpawnWorker(workerLock *os.File) error {
	if os.Getenv(queueWorkerLockFDEnv) != "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "_worker")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{workerLock}
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, queueWorkerLockFDEnv+"=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, queueWorkerLockFDEnv+"=3")
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func queueFlock(fd int, how int) error {
	for {
		err := syscall.Flock(fd, how)
		if err != syscall.EINTR {
			return err
		}
	}
}

func queueActiveJobs(jobs []Job) []Job {
	active := make([]Job, 0, len(jobs))
	for i := range jobs {
		if jobs[i].State == queueStateQueued || jobs[i].State == queueStateRunning {
			active = append(active, jobs[i])
		}
	}
	return active
}

func queueMarkInterrupted(jobs []Job, now time.Time) bool {
	changed := false
	for i := range jobs {
		if jobs[i].State == queueStateRunning {
			jobs[i].State = queueStateInterrupted
			jobs[i].Message = "worker exited unexpectedly"
			jobs[i].abandon()
			jobs[i].Updated = now
			changed = true
		}
	}
	return changed
}

func queuePropagateBlocked(jobs []Job, now time.Time) bool {
	byID := make(map[string]int, len(jobs))
	for i := range jobs {
		byID[jobs[i].ID] = i
	}
	changed := false
	for {
		step := false
		for i := range jobs {
			if jobs[i].State != queueStateQueued {
				continue
			}
			for _, depID := range jobs[i].Request.Depends {
				idx, ok := byID[depID]
				if !ok {
					jobs[i].State = queueStateBlocked
					jobs[i].abandon()
					jobs[i].Message = fmt.Sprintf("dependency %s missing", depID)
					jobs[i].Updated = now
					step = true
					changed = true
					break
				}
				st := jobs[idx].State
				if st == queueStateFailed || st == queueStateBlocked || st == queueStateInterrupted || st == queueStateCanceled {
					jobs[i].State = queueStateBlocked
					jobs[i].abandon()
					jobs[i].Message = fmt.Sprintf("dependency %s %s", depID, st)
					jobs[i].Updated = now
					step = true
					changed = true
					break
				}
			}
		}
		if !step {
			break
		}
	}
	return changed
}

func queueDepsSucceeded(jobs []Job, byID map[string]int, deps []string) bool {
	for _, depID := range deps {
		idx, ok := byID[depID]
		if !ok || !releaseOK(jobs[idx]) || jobs[idx].State != queueStateSucceeded {
			return false
		}
	}
	return true
}

func queueHasQueued(jobs []Job) bool {
	for i := range jobs {
		if jobs[i].State == queueStateQueued {
			return true
		}
	}
	return false
}
