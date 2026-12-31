package main

import "time"

type Request struct {
	fileCount   int
	managed     bool
	ProjectRoot string   `json:"project_root,omitempty"`
	Project     string   `json:"project,omitempty"`
	Alias       string   `json:"alias,omitempty"`
	Batch       string   `json:"batch,omitempty"`
	BatchMax    int      `json:"batch_max,omitempty"`
	Mode        string   `json:"mode,omitempty"`
	Weight      int      `json:"weight,omitempty"`
	Snapshot    bool     `json:"snapshot,omitempty"`
	Claims      []string `json:"claims,omitempty"`

	Continue  string          `json:"continue,omitempty"`
	Transport string          `json:"transport,omitempty"`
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
	Evidence *Receipt `json:"assessment,omitempty"`

	WaitMS       map[string]int64 `json:"wait_ms,omitempty"`
	Capacity     []capacityChange `json:"capacity_changes,omitempty"`
	Verification string           `json:"verification,omitempty"`
	Stages       map[string]int64 `json:"stages_ms,omitempty"`
	AcceptedAt   time.Time        `json:"accepted_at,omitzero"`

	Mail     Mailbox `json:"mail,omitzero"`
	NextTurn bool    `json:"next_turn,omitempty"`

	ExecutionMS   int64       `json:"execution_ms,omitempty"`
	Session       string      `json:"acp_session,omitempty"`
	Recovered     bool        `json:"session_reloaded,omitempty"`
	UsedTransport string      `json:"used_transport,omitempty"`
	Fallback      bool        `json:"fallback,omitempty"`
	Phase         string      `json:"phase,omitempty"`
	PhaseAt       time.Time   `json:"phase_at,omitzero"`
	Failure       string      `json:"failure,omitempty"`
	FailedAt      string      `json:"failed_at,omitempty"`
	ID            string      `json:"id"`
	Request       Request     `json:"request"`
	State         string      `json:"state"`
	Model         string      `json:"model"`
	Message       string      `json:"message"`
	Output        string      `json:"output"`
	Usage         *RelayUsage `json:"usage,omitempty"`
	Created       time.Time   `json:"created"`
	Updated       time.Time   `json:"updated"`
	Cancel        bool        `json:"cancel"`
}

type Choice struct {
	Project string `json:"project,omitempty"`
	Mode    string `json:"mode,omitempty"`

	Transport string  `json:"transport,omitempty"`
	Model     string  `json:"model"`
	Remaining float64 `json:"remaining"`
	Reset     string  `json:"reset"`
}
