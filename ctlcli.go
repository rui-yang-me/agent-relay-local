package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

type ControlRequest struct {
	Action  string `json:"action"`
	Project string `json:"project,omitempty"`
	Batch   string `json:"batch,omitempty"`
	ID      string `json:"id,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Key     string `json:"key,omitempty"`
	Replace string `json:"replace,omitempty"`
	Text    string `json:"text,omitempty"`
}

func controlCLI(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("missing control action: expected one of send, pause, resume, cancel, messages, clear")
	}

	action := strings.TrimSpace(args[0])
	switch action {
	case "send", "pause", "resume", "cancel", "messages", "clear":
	default:
		return fmt.Errorf("unknown control action %q: expected one of send, pause, resume, cancel, messages, clear", action)
	}

	var req ControlRequest
	req.Action = action

	fs := flag.NewFlagSet("control "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&req.Project, "project", "", "target project (use here for current project)")
	fs.StringVar(&req.Batch, "batch", "", "target batch")
	fs.StringVar(&req.ID, "id", "", "target job id")
	fs.StringVar(&req.Mode, "mode", "", "control mode")
	fs.StringVar(&req.Key, "key", "", "message key")
	fs.StringVar(&req.Replace, "replace", "", "replace existing message")

	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	req.Project = strings.TrimSpace(req.Project)
	req.Batch = strings.TrimSpace(req.Batch)
	req.ID = strings.TrimSpace(req.ID)
	req.Mode = strings.TrimSpace(req.Mode)
	req.Key = strings.TrimSpace(req.Key)
	req.Replace = strings.TrimSpace(req.Replace)

	if strings.EqualFold(req.Project, "here") {
		req.Project = "here"
	}

	if err := validateControlTarget(req.Project, req.Batch, req.ID); err != nil {
		return err
	}

	rest := fs.Args()
	if action == "send" {
		if len(rest) == 0 {
			return errors.New("send requires a single message text positional argument")
		}
		if len(rest) > 1 {
			return errors.New("send accepts only one positional text argument")
		}
		req.Text = strings.TrimSpace(rest[0])
		if req.Text == "" {
			return errors.New("send message text cannot be empty")
		}
	} else {
		if len(rest) > 0 {
			return fmt.Errorf("%s does not accept positional arguments", action)
		}
		if req.Replace != "" {
			return fmt.Errorf("-replace is only supported for send, not %s", action)
		}
	}

	res, err := runControl(req)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(res)
}

func validateControlTarget(project, batch, id string) error {
	targets := 0
	if project != "" {
		targets++
	}
	if batch != "" {
		targets++
	}
	if id != "" {
		targets++
	}
	if targets == 0 {
		return errors.New("control target required: specify -project, -batch, or -id (use -project here for current project)")
	}
	if targets > 1 && id != "" {
		return errors.New("ambiguous control target: specify only one of -project, -batch, or -id")
	}

	if project != "" {
		switch strings.ToLower(project) {
		case ".", "./", "current":
			return fmt.Errorf("ambiguous project %q: use -project here for current project", project)
		case "*", "all":
			return fmt.Errorf("ambiguous project %q: specify a concrete project or -project here", project)
		}
	}
	if batch != "" {
		switch strings.ToLower(batch) {
		case "*", "all":
			return fmt.Errorf("ambiguous batch %q: specify a concrete batch", batch)
		}
	}
	if id != "" {
		switch strings.ToLower(id) {
		case "*", "all":
			return fmt.Errorf("ambiguous id %q: specify a concrete job id", id)
		}
	}
	return nil
}
