package main

import (
	"errors"
	"io"
)

type sample struct {
	ExecutionMS int64       `json:"execution_ms,omitempty"`
	ID          string      `json:"id"`
	Elapsed     int64       `json:"elapsed_ms"`
	Usage       *RelayUsage `json:"usage"`
}

type comparison struct {
	Model      string      `json:"model"`
	CLI        sample      `json:"cli"`
	ACP        sample      `json:"acp"`
	SameOutput bool        `json:"identical_output"`
	Delta      *RelayUsage `json:"acp_minus_cli_tokens,omitempty"`
}

// Only compare fresh, matched requests with retained inputs. Never print the prompt.
func compareJobs(a, b Job) (comparison, error) {
	if a.UsedTransport == "acp" {
		a, b = b, a
	}
	x, y := a.Request, b.Request
	if a.State != queueStateSucceeded || b.State != queueStateSucceeded || a.UsedTransport != "cli" || b.UsedTransport != "acp" || a.Fallback || b.Fallback || a.Model == "" || a.Model != b.Model || x.Prompt == "" || x.Prompt != y.Prompt || x.Format != y.Format || x.Workspace != y.Workspace || x.Continue != "" || y.Continue != "" {
		return comparison{}, errors.New("need matched successful fresh CLI and ACP jobs with retained inputs, no fallback")
	}
	c := comparison{Model: a.Model, CLI: sample{a.ExecutionMS, a.ID, progressClampMS(a.Created, a.Updated), a.Usage}, ACP: sample{b.ExecutionMS, b.ID, progressClampMS(b.Created, b.Updated), b.Usage}, SameOutput: a.Output == b.Output}
	if l, r := a.Usage, b.Usage; l != nil && r != nil {
		c.Delta = &RelayUsage{Input: r.Input - l.Input, Output: r.Output - l.Output, Total: r.Total - l.Total}
	}
	return c, nil
}

func cliCompare(args []string, w io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: relay compare CLI_ID ACP_ID")
	}
	a, e := Get(args[0])
	if e != nil {
		return e
	}
	b, e := Get(args[1])
	if e != nil {
		return e
	}
	result, e := compareJobs(a, b)
	if e != nil {
		return e
	}
	return cliWriteJSON(w, result)
}
