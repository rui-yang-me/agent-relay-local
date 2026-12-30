package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

type ControlReceipt struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Paused   bool     `json:"paused"`
	Stopping bool     `json:"stopping"`
	Cancel   bool     `json:"cancel_requested"`
	Messages []Letter `json:"messages,omitempty"`
}

func dispatchRequest(j Job) Request {
	r := j.Request
	if j.NextTurn {
		r.Transport = "acp"
		if r.Model == "" {
			r.Model = j.Model
		}
	}
	return r
}

func pending(j Job) int {
	n := 0
	for _, m := range j.Mail.Messages {
		if m.State == "pending" {
			n++
		}
	}
	return n
}

func (j *Job) finishLetter(state string) {
	for i, m := range j.Mail.Messages {
		if m.State == "sending" {
			j.Mail.Messages[i].State = state
		}
	}
}

func (j *Job) abandon() {
	j.Mail.Clear()
	j.Mail.Steering = false
	j.Mail.Paused = false
	j.finishLetter("unknown")
	if j.Cancel {
		j.State = queueStateCanceled
		j.Message = "canceled"
	}
}

func requestCancel(j *Job) {
	j.Cancel = true
	j.Mail.Clear()
	j.Mail.Steering = false
	j.Mail.Paused = false
	if j.State == queueStateQueued {
		j.Output = ""
		j.State = queueStateCanceled
		j.Message = "canceled"
	}
}

func runControl(c ControlRequest) (any, error) {
	if err := validateControlTarget(c.Project, c.Batch, c.ID); err != nil {
		return nil, err
	}
	if c.ID != "" && (!queueValidID(c.ID) || c.Batch != "" || c.Project != "") {
		return nil, errors.New("use one job id or a scoped selector")
	}
	if c.ID == "" && (c.Project == "" && c.Batch == "" || c.Batch != "" && !validGroup(c.Batch)) {
		return nil, errors.New("explicit project or batch required")
	}
	if c.Action == "send" && c.ID == "" {
		return nil, errors.New("send requires one job")
	}
	if c.Action != "send" && (c.Text != "" || c.Key != "" || c.Replace != "" || c.Mode != "" && c.Mode != "auto") {
		return nil, errors.New("unexpected message options")
	}
	var ids []string
	project := ""
	if c.ID != "" {
		ids = []string{c.ID}
	} else {
		root := os.Getenv("RELAY_PROJECT_ROOT")
		if root == "" {
			root = "."
		}
		alias := c.Project
		if alias == "" || alias == "here" {
			alias = os.Getenv("RELAY_PROJECT")
		}
		p, err := identifyProject(root, alias)
		if err != nil {
			return nil, err
		}
		project = p
	}
	var out []ControlReceipt
	err := queueWithState(true, false, ids, func(_ string, jobs *[]Job, now time.Time) (bool, error) {
		changed := false
		work := append([]Job(nil), (*jobs)...)
		for i := range work {
			j := &work[i]
			if c.ID != "" {
				if j.ID != c.ID {
					continue
				}
			} else if projectOf(j.Request) != project || c.Batch != "" && j.Request.Batch != c.Batch || !storeQueueIsActiveState(j.State) {
				continue
			}
			*j = queueCloneJob(*j)
			edit := false
			if c.Action != "messages" && (!storeQueueIsActiveState(j.State) || j.Cancel) {
				if c.ID == "" {
					continue
				}
				return false, errors.New("job is terminal or cancellation requested")
			}
			switch c.Action {
			case "send":
				if !releaseOK(*j) {
					return false, errors.New("isolated validation locks the task scope")
				}
				if j.Request.Demo || j.Request.Transport != "acp" && !(j.Request.Transport == "auto" && j.Session != "") {
					return false, errors.New("send requires ACP, no CLI fallback")
				}
				for _, o := range work {
					if o.Request.Continue == j.ID && storeQueueIsActiveState(o.State) {
						return false, errContinuation
					}
				}
				if c.Mode == "" {
					c.Mode = "auto"
				}
				before := j.Mail.Next
				_, err := j.Mail.Add(c.Key, c.Text, c.Mode, c.Replace)
				if err != nil {
					return false, err
				}
				edit = before != j.Mail.Next
				if edit && c.Mode == "steer" {
					if j.State != queueStateRunning || j.Session == "" || j.Mail.Paused || j.Mail.Steering || pending(*j) != 1 || (j.Phase != "acp_prompt" && j.Phase != "acp_streaming" && j.Phase != "acp_quiet") {
						return false, errors.New("cannot steer safely; nothing queued; cancel explicitly for urgent stop")
					}
					j.Mail.Steering = true
				} else if edit && j.Mail.Steering {
					return false, errors.New("stop pending; wait for acknowledgement")
				}
			case "clear":
				if j.Mail.Steering {
					return false, errors.New("cannot clear correction during stop")
				}
				edit = pending(*j) > 0
				j.Mail.Clear()
				if edit && j.NextTurn && j.State == queueStateQueued {
					if j.Output != "" {
						j.State = queueStateSucceeded
						j.Message = ""
						j.Mail.Paused = false
						j.NextTurn = false
					} else {
						requestCancel(j)
					}
				}
			case "pause", "resume":
				pause := c.Action == "pause"
				edit = j.Mail.Paused != pause
				j.Mail.Paused = pause
			case "cancel":
				requestCancel(j)
				edit = true
			case "messages":
			default:
				return false, errors.New("invalid control action")
			}
			if edit {
				changed = true
				j.Updated = now
			}
			msgs := append([]Letter(nil), j.Mail.Messages...)
			for k := range msgs {
				msgs[k].Text = ""
			}
			out = append(out, ControlReceipt{j.ID, j.State, j.Mail.Paused, j.Mail.Steering, j.Cancel, msgs})
		}
		if len(out) == 0 {
			return false, errors.New("no matching tasks")
		}
		if changed {
			queuePropagateBlocked(work, now)
			*jobs = work
		}
		return changed, nil
	})
	return out, err
}

// The guardian has already waited for the ACP process at this point.
func completeTurn(j *Job, ack bool) {
	if j.Cancel {
		j.abandon()
		j.Output = ""
		return
	}
	if j.Mail.Steering {
		j.Mail.Steering = false
		if !ack || j.Session == "" || pending(*j) == 0 {
			j.State = queueStateInterrupted
			j.Message = "stop not confirmed; no automatic resend"
			j.Output = ""
			j.abandon()
			return
		}
		j.finishLetter("stopped")
	} else if j.State == queueStateSucceeded {
		j.finishLetter("delivered")
		if pending(*j) == 0 {
			return
		}
		if j.Session == "" {
			j.State = queueStateInterrupted
			j.Message = "session unavailable"
			j.abandon()
			return
		}
	} else {
		j.abandon()
		return
	}
	if ack {
		j.Output = ""
	}
	j.State = queueStateQueued
	j.NextTurn = true
	j.Message = fmt.Sprintf("pending messages: %d", pending(*j))
	j.Phase = "queued"
	j.Failure = ""
	j.FailedAt = ""
}

func controlSchema() mcpToolSchema {
	p := map[string]mcpSchemaProp{}
	for _, k := range []string{"action", "project", "batch", "id", "mode", "key", "replace", "text"} {
		p[k] = mcpSchemaProp{Type: "string"}
	}
	p["action"] = mcpSchemaProp{Type: "string", Enum: []string{"send", "pause", "resume", "cancel", "messages", "clear"}}
	return mcpToolSchema{Type: "object", Properties: p, Required: []string{"action"}}
}
func mcpControl(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	var c ControlRequest
	dst := map[string]*string{"action": &c.Action, "project": &c.Project, "batch": &c.Batch, "id": &c.ID, "mode": &c.Mode, "key": &c.Key, "replace": &c.Replace, "text": &c.Text}
	for k, v := range args {
		s, e := mcpDecodeString(v)
		if dst[k] == nil || e != nil || strings.TrimSpace(s) == "" {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid control argument")
		}
		*dst[k] = s
	}
	out, err := runControl(c)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(out))
}
