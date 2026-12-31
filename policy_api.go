package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"
)

func mcpPolicyTool() mcpTool {
	props := map[string]mcpSchemaProp{}
	for _, s := range []string{"intent", "project", "mode", "ttl", "action"} {
		props[s] = mcpSchemaProp{Type: "string"}
	}
	for _, s := range []string{"global", "persist"} {
		props[s] = mcpSchemaProp{Type: "boolean"}
	}
	for _, s := range []string{"weight", "max", "carbon_max"} {
		props[s] = mcpSchemaProp{Type: "integer", Description: "1..8"}
	}
	return mcpTool{Name: "relay_policy", Description: "Set scheduling policy. Use action status/set/pause/resume/reset OR intent (short Chinese instruction). Default current project, TTL 2h. Explicit global or persist only on user request. Modes auto/performance/economy/background.", InputSchema: mcpToolSchema{Type: "object", Properties: props}}
}
func mcpPolicy(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	bad := func() *mcpResponse { return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid scheduling policy") }
	schema := mcpPolicyTool().InputSchema.Properties
	for k, v := range args {
		prop, ok := schema[k]
		if !ok || mcpIsNull(v) {
			return bad()
		}
		if prop.Type == "integer" && (len(v) != 1 || v[0] < '1' || v[0] > '8') {
			return bad()
		}
	}
	var p policyInput
	raw, e := json.Marshal(args)
	if e != nil || json.Unmarshal(raw, &p) != nil {
		return bad()
	}
	if p.Project == "" && !p.Global {
		p.Project = os.Getenv("RELAY_PROJECT")
	}
	ws, e := mcpWorkspaceDir()
	if e != nil {
		return bad()
	}
	result, e := policyCommand(p, ws)
	if e != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(e.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(result))
}
func schedulingArgs(r *Request, args map[string]json.RawMessage) error {
	r.ProjectRoot = os.Getenv("RELAY_PROJECT_ROOT")
	r.Alias = os.Getenv("RELAY_PROJECT")
	for k, dest := range map[string]any{"project": &r.Alias, "batch": &r.Batch, "batch_max": &r.BatchMax, "mode": &r.Mode, "weight": &r.Weight, "snapshot": &r.Snapshot, "targets": &r.Claims} {
		if raw, ok := args[k]; ok {
			if mcpIsNull(raw) || json.Unmarshal(raw, dest) != nil || k == "batch_max" && r.BatchMax == 0 || k == "weight" && r.Weight == 0 {
				return errors.New("invalid scheduling argument")
			}
		}
	}
	return nil
}

type projectCount struct {
	Assessment *projectAssessment `json:"assessment,omitempty"`
	Jobs       int                `json:"jobs"`
	Succeeded  int                `json:"succeeded"`
	Unknown    int                `json:"unknown_usage"`
	Usage      RelayUsage         `json:"usage"`
}

func projectView(args []string, out io.Writer, stats bool) error {
	fs := flag.NewFlagSet("project", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	alias := fs.String("project", os.Getenv("RELAY_PROJECT"), "project alias")
	here := fs.Bool("here", false, "current project")
	all := fs.Bool("projects", false, "group by project")
	if e := fs.Parse(args); e != nil || fs.NArg() != 0 || (*all && (!stats || *here)) || (!*all && !*here && *alias == "") {
		return errors.New("use -here or -project alias, or stats -projects")
	}
	ws, e := os.Getwd()
	if e != nil {
		return e
	}
	if parent := os.Getenv("RELAY_PROJECT_ROOT"); parent != "" {
		ws = parent
	}
	key, e := identifyProject(ws, *alias)
	if e != nil {
		return e
	}
	jobs, e := List()
	if e != nil {
		return e
	}
	sums := map[string]projectCount{}
	samples := map[string][]Job{}
	views := []cliJobView{}
	for _, j := range jobs {
		k := projectOf(j.Request)
		if !*all && key != k {
			continue
		}
		if !stats {
			views = append(views, cliToJobView(j))
			continue
		}
		if j.Request.Project != "" && !j.Request.Demo {
			samples[k] = append(samples[k], j)
		}
		if storeQueueIsActiveState(j.State) {
			continue
		}
		if j.Request.Project == "" {
			k = "legacy"
		}
		c := sums[k]
		c.Jobs++
		if displayState(j) == queueStateSucceeded {
			c.Succeeded++
		}
		if u := j.Usage; u != nil {
			c.Usage.Input += u.Input
			c.Usage.Output += u.Output
			c.Usage.Total += u.Total
		} else {
			c.Unknown++
		}
		sums[k] = c
	}
	if stats {
		for key, rows := range samples {
			c := sums[key]
			result := projectAssessmentFor(rows, time.Now())
			c.Assessment = &result
			sums[key] = c
		}
		return cliWriteJSON(out, sums)
	}
	return cliWriteJSON(out, views)
}

// Scope MCP lookups to the current project, including operations by job ID.
// Explicit aliases select a named queue; they never grant workspace file access.
func mcpScope(args map[string]json.RawMessage) (Request, error) {
	ws, e := mcpWorkspaceDir()
	if e != nil {
		return Request{}, e
	}
	r := Request{Workspace: ws, ProjectRoot: os.Getenv("RELAY_PROJECT_ROOT"), Alias: os.Getenv("RELAY_PROJECT")}
	if raw, ok := args["project"]; ok {
		alias, e := mcpDecodeString(raw)
		if e != nil || !validGroup(alias) {
			return Request{}, errors.New("invalid project")
		}
		r.Alias = alias
	}
	e = prepareProject(&r)
	return r, e
}
