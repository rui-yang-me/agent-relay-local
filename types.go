package main

import "time"

type Request struct {
	Targets   map[string]span `json:"targets,omitempty"`
	Format    string          `json:"format,omitempty"`
	Prompt    string          `json:"prompt"`
	Workspace string          `json:"workspace"`
	Kind      string          `json:"kind"`
	Model     string          `json:"model"`
	Demo      bool            `json:"demo"`
	Depends   []string        `json:"depends"`
}

type RelayUsage struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Total  int64 `json:"total_tokens"`
}

type Job struct {
	Phase    string      `json:"phase,omitempty"`
	PhaseAt  time.Time   `json:"phase_at,omitzero"`
	Failure  string      `json:"failure,omitempty"`
	FailedAt string      `json:"failed_at,omitempty"`
	ID       string      `json:"id"`
	Request  Request     `json:"request"`
	State    string      `json:"state"`
	Model    string      `json:"model"`
	Message  string      `json:"message"`
	Output   string      `json:"output"`
	Usage    *RelayUsage `json:"usage,omitempty"`
	Created  time.Time   `json:"created"`
	Updated  time.Time   `json:"updated"`
	Cancel   bool        `json:"cancel"`
}

type Choice struct {
	Model     string  `json:"model"`
	Remaining float64 `json:"remaining"`
	Reset     string  `json:"reset"`
}
