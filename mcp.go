package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	mcpMaxLineBytes = 256 << 10

	mcpProtocolVersion20250618 = "2025-06-18"
	mcpProtocolVersion20251125 = "2025-11-25"

	mcpServerName    = "agent-relay-local"
	mcpServerVersion = "0.1.0"

	mcpErrParse          = -32700
	mcpErrInvalidRequest = -32600
	mcpErrMethodNotFound = -32601
	mcpErrInvalidParams  = -32602
	mcpErrInternal       = -32603
)

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpEmptyResult struct{}

type mcpInitializeResult struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    mcpCapabilities `json:"capabilities"`
	ServerInfo      mcpServerInfo   `json:"serverInfo"`
}

type mcpCapabilities struct {
	Tools *mcpToolsCapability `json:"tools,omitempty"`
}

type mcpToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

type mcpServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type mcpToolsListResult struct {
	Tools []mcpTool `json:"tools"`
}

type mcpTool struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	InputSchema mcpToolSchema `json:"inputSchema"`
}

type mcpToolSchema struct {
	Type                 string                   `json:"type"`
	Properties           map[string]mcpSchemaProp `json:"properties"`
	Required             []string                 `json:"required,omitempty"`
	AdditionalProperties bool                     `json:"additionalProperties"`
}

type mcpSchemaProp struct {
	Type        string         `json:"type"`
	Description string         `json:"description,omitempty"`
	Enum        []string       `json:"enum,omitempty"`
	MinLength   int            `json:"minLength,omitempty"`
	Items       *mcpSchemaProp `json:"items,omitempty"`
}

type mcpToolCallResult struct {
	Content []mcpContent `json:"content"`
	IsError bool         `json:"isError,omitempty"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpJobSummary struct {
	JobDiagnostics
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Kind    string    `json:"kind,omitempty"`
	Model   string    `json:"model,omitempty"`
	Demo    bool      `json:"demo,omitempty"`
	Depends []string  `json:"depends,omitempty"`
	Message string    `json:"message,omitempty"`
	Cancel  bool      `json:"cancel,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

type mcpJobResult struct {
	JobDiagnostics
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Kind    string    `json:"kind,omitempty"`
	Model   string    `json:"model,omitempty"`
	Demo    bool      `json:"demo,omitempty"`
	Depends []string  `json:"depends,omitempty"`
	Message string    `json:"message,omitempty"`
	Output  string    `json:"output"`
	Cancel  bool      `json:"cancel,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

type mcpJobList struct {
	Jobs []mcpJobSummary `json:"jobs"`
}

func MCP(in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("mcp: nil reader or writer")
	}
	br := bufio.NewReaderSize(in, 4096)
	for {
		line, tooLong, eof, err := mcpReadLine(br, mcpMaxLineBytes)
		if err != nil {
			return err
		}
		if tooLong {
			if err := mcpWriteResponse(out, mcpRPCErrorResponse(nil, mcpErrInvalidRequest, "request too large")); err != nil {
				return err
			}
			if eof {
				return nil
			}
			continue
		}
		if len(bytes.TrimSpace(line)) > 0 {
			resp := mcpHandleLine(line)
			if resp != nil {
				if err := mcpWriteResponse(out, resp); err != nil {
					return err
				}
			}
		}
		if eof {
			return nil
		}
	}
}

func mcpReadLine(br *bufio.Reader, limit int) ([]byte, bool, bool, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong && len(chunk) > 0 {
			if len(buf)+len(chunk) > limit+2 {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == nil {
			line := bytes.TrimRight(buf, "\r\n")
			if !tooLong && len(line) > limit {
				tooLong = true
				line = nil
			}
			return line, tooLong, false, nil
		}
		if errors.Is(err, io.EOF) {
			line := bytes.TrimRight(buf, "\r\n")
			if !tooLong && len(line) > limit {
				tooLong = true
				line = nil
			}
			if len(line) == 0 && !tooLong {
				return nil, false, true, nil
			}
			return line, tooLong, true, nil
		}
		return nil, false, false, err
	}
}

func mcpWriteResponse(out io.Writer, resp *mcpResponse) error {
	if resp == nil {
		return nil
	}
	data, err := json.Marshal(resp)
	if err != nil {
		fallback := mcpRPCErrorResponse(resp.ID, mcpErrInternal, "internal error")
		data, err = json.Marshal(fallback)
		if err != nil {
			return err
		}
	}
	data = append(data, '\n')
	_, err = out.Write(data)
	return err
}

func mcpHandleLine(line []byte) *mcpResponse {
	if !json.Valid(line) {
		return mcpRPCErrorResponse(nil, mcpErrParse, "parse error")
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return mcpRPCErrorResponse(nil, mcpErrInvalidRequest, "invalid request")
	}
	fields, err := mcpDecodeObject(trimmed)
	if err != nil {
		return mcpRPCErrorResponse(nil, mcpErrInvalidRequest, "invalid request")
	}

	rawID, hasID := fields["id"]
	var respID json.RawMessage
	if hasID {
		if !mcpValidRPCID(rawID) {
			return mcpRPCErrorResponse(nil, mcpErrInvalidRequest, "invalid request id")
		}
		respID = bytes.TrimSpace(rawID)
	}

	rawVersion, ok := fields["jsonrpc"]
	if !ok {
		return mcpRPCErrorResponse(respID, mcpErrInvalidRequest, "missing jsonrpc version")
	}
	version, err := mcpDecodeString(rawVersion)
	if err != nil || version != "2.0" {
		return mcpRPCErrorResponse(respID, mcpErrInvalidRequest, "unsupported jsonrpc version")
	}

	rawMethod, ok := fields["method"]
	if !ok {
		return mcpRPCErrorResponse(respID, mcpErrInvalidRequest, "missing method")
	}
	method, err := mcpDecodeString(rawMethod)
	if err != nil || strings.TrimSpace(method) == "" {
		return mcpRPCErrorResponse(respID, mcpErrInvalidRequest, "invalid method")
	}

	if !hasID {
		return nil
	}

	rawParams, hasParams := fields["params"]
	switch method {
	case "initialize":
		return mcpHandleInitialize(respID, rawParams, hasParams)
	case "ping":
		return mcpHandlePing(respID, rawParams, hasParams)
	case "tools/list":
		return mcpHandleToolsList(respID, rawParams, hasParams)
	case "tools/call":
		return mcpHandleToolsCall(respID, rawParams, hasParams)
	default:
		return mcpRPCErrorResponse(respID, mcpErrMethodNotFound, "method not found")
	}
}

func mcpHandleInitialize(id json.RawMessage, rawParams json.RawMessage, hasParams bool) *mcpResponse {
	if !hasParams || mcpIsNull(rawParams) {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "missing params")
	}
	params, err := mcpDecodeObject(rawParams)
	if err != nil {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "params must be an object")
	}
	rawVer, ok := params["protocolVersion"]
	if !ok {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "missing protocolVersion")
	}
	ver, err := mcpDecodeString(rawVer)
	if err != nil || strings.TrimSpace(ver) == "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid protocolVersion")
	}
	if rawCaps, ok := params["capabilities"]; ok {
		if _, err := mcpDecodeObject(rawCaps); err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "capabilities must be an object")
		}
	}
	if rawClient, ok := params["clientInfo"]; ok {
		if _, err := mcpDecodeObject(rawClient); err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "clientInfo must be an object")
		}
	}
	if rawMeta, ok := params["_meta"]; ok {
		if _, err := mcpDecodeObject(rawMeta); err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "_meta must be an object")
		}
	}

	negotiated := mcpProtocolVersion20251125
	switch ver {
	case mcpProtocolVersion20250618:
		negotiated = mcpProtocolVersion20250618
	case mcpProtocolVersion20251125:
		negotiated = mcpProtocolVersion20251125
	}

	return mcpRPCResultResponse(id, mcpInitializeResult{
		ProtocolVersion: negotiated,
		Capabilities: mcpCapabilities{
			Tools: &mcpToolsCapability{ListChanged: false},
		},
		ServerInfo: mcpServerInfo{
			Name:    mcpServerName,
			Version: mcpServerVersion,
		},
	})
}

func mcpHandlePing(id json.RawMessage, rawParams json.RawMessage, hasParams bool) *mcpResponse {
	if hasParams && !mcpIsNull(rawParams) {
		if _, err := mcpDecodeObject(rawParams); err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "params must be an object")
		}
	}
	return mcpRPCResultResponse(id, &mcpEmptyResult{})
}

func mcpHandleToolsList(id json.RawMessage, rawParams json.RawMessage, hasParams bool) *mcpResponse {
	if hasParams && !mcpIsNull(rawParams) {
		params, err := mcpDecodeObject(rawParams)
		if err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "params must be an object")
		}
		for k := range params {
			switch k {
			case "cursor", "_meta":
			default:
				return mcpRPCErrorResponse(id, mcpErrInvalidParams, fmt.Sprintf("unknown param %q", k))
			}
		}
		if rawCursor, ok := params["cursor"]; ok {
			if _, err := mcpDecodeString(rawCursor); err != nil {
				return mcpRPCErrorResponse(id, mcpErrInvalidParams, "cursor must be a string")
			}
		}
		if rawMeta, ok := params["_meta"]; ok {
			if _, err := mcpDecodeObject(rawMeta); err != nil {
				return mcpRPCErrorResponse(id, mcpErrInvalidParams, "_meta must be an object")
			}
		}
	}
	return mcpRPCResultResponse(id, mcpToolsListResult{
		Tools: mcpToolDefinitions(),
	})
}

func mcpHandleToolsCall(id json.RawMessage, rawParams json.RawMessage, hasParams bool) *mcpResponse {
	if !hasParams || mcpIsNull(rawParams) {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "missing params")
	}
	params, err := mcpDecodeObject(rawParams)
	if err != nil {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "params must be an object")
	}
	for k := range params {
		switch k {
		case "name", "arguments", "_meta":
		default:
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, fmt.Sprintf("unknown param %q", k))
		}
	}
	if rawMeta, ok := params["_meta"]; ok {
		if _, err := mcpDecodeObject(rawMeta); err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "_meta must be an object")
		}
	}
	rawName, ok := params["name"]
	if !ok {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "missing tool name")
	}
	name, err := mcpDecodeString(rawName)
	if err != nil || strings.TrimSpace(name) == "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid tool name")
	}

	var args map[string]json.RawMessage
	if rawArgs, ok := params["arguments"]; ok && !mcpIsNull(rawArgs) {
		args, err = mcpDecodeObject(rawArgs)
		if err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "arguments must be an object")
		}
	} else {
		args = map[string]json.RawMessage{}
	}

	switch name {
	case "relay_control":
		return mcpControl(id, args)
	case "relay_policy":
		return mcpPolicy(id, args)
	case "relay_submit":
		return mcpCallSubmit(id, args)
	case "relay_status":
		return mcpCallStatus(id, args)
	case "relay_result":
		return mcpCallResult(id, args)
	case "relay_cancel":
		return mcpCallCancel(id, args)
	case "relay_retry":
		return mcpCallRetry(id, args)
	case "relay_list":
		return mcpCallList(id, args)
	default:
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "unknown tool")
	}
}

func mcpCallSubmit(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	for k := range args {
		switch k {
		case "prompt", "demo", "kind", "model", "depends", "format", "transport", "continue", "project", "batch", "mode", "batch_max", "weight", "snapshot", "targets":
		default:
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, fmt.Sprintf("unknown argument %q", k))
		}
	}
	rawPrompt, ok := args["prompt"]
	if !ok {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "missing required argument \"prompt\"")
	}
	prompt, err := mcpDecodeString(rawPrompt)
	if err != nil || strings.TrimSpace(prompt) == "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "argument \"prompt\" must be a non-empty string")
	}

	req := Request{
		Transport: defaultTransport,
		Prompt:    prompt,
		Kind:      "auto",
	}

	if e := schedulingArgs(&req, args); e != nil {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, e.Error())
	}
	if raw, ok := args["continue"]; ok {
		v, e := mcpDecodeString(raw)
		if e != nil || !queueValidID(v) {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid continue")
		}
		req.Continue = v
	}
	if raw, ok := args["transport"]; ok {
		v, e := mcpDecodeString(raw)
		if e != nil || !validTransport(v) || v == "" {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid transport")
		}
		req.Transport = v
	}
	if raw, ok := args["format"]; ok {
		v, e := mcpDecodeString(raw)
		if e != nil || !validFormat(v) {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid delivery format")
		}
		req.Format = v
	}
	if rawDemo, ok := args["demo"]; ok {
		demo, err := mcpDecodeBool(rawDemo)
		if err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "argument \"demo\" must be a boolean")
		}
		req.Demo = demo
	}
	if rawKind, ok := args["kind"]; ok {
		kind, err := mcpDecodeString(rawKind)
		if err != nil || !validKind(kind) {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "argument \"kind\" must be auto, light, standard, multi, design or complex")
		}
		req.Kind = kind
	}
	if rawModel, ok := args["model"]; ok {
		model, err := mcpDecodeString(rawModel)
		if err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "argument \"model\" must be a string")
		}
		req.Model = model
	}
	if rawDepends, ok := args["depends"]; ok {
		depends, err := mcpDecodeStringSlice(rawDepends)
		if err != nil {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "argument \"depends\" must be an array of non-empty strings")
		}
		req.Depends = depends
	}

	ws, err := mcpWorkspaceDir()
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult("failed to resolve workspace"))
	}
	req.Workspace = ws

	job, err := Submit(req)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpToJobSummary(job)))
}

func mcpCallStatus(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	jobID, errMsg := mcpDecodeSingleIDArg(args)
	if errMsg != "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, errMsg)
	}
	job, err := Get(jobID)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpToJobSummary(job)))
}

func mcpCallResult(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	jobID, errMsg := mcpDecodeSingleIDArg(args)
	if errMsg != "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, errMsg)
	}
	job, err := Get(jobID)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	if job.State == "succeeded" && job.Output == "" {
		return mcpRPCResultResponse(id, mcpErrorResult("result expired or unavailable"))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpToJobResult(job)))
}

func mcpCallCancel(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	jobID, errMsg := mcpDecodeSingleIDArg(args)
	if errMsg != "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, errMsg)
	}
	job, err := Cancel(jobID)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpToJobSummary(job)))
}

func mcpCallRetry(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	jobID, errMsg := mcpDecodeSingleIDArg(args)
	if errMsg != "" {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, errMsg)
	}
	job, err := Retry(jobID)
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpToJobSummary(job)))
}

func mcpCallList(id json.RawMessage, args map[string]json.RawMessage) *mcpResponse {
	for k := range args {
		if k != "project" {
			return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid list argument")
		}
	}
	scope, e := mcpScope(args)
	if e != nil {
		return mcpRPCErrorResponse(id, mcpErrInvalidParams, "invalid project")
	}
	jobs, err := List()
	if err != nil {
		return mcpRPCResultResponse(id, mcpErrorResult(err.Error()))
	}
	summaries := make([]mcpJobSummary, 0, len(jobs))
	for _, job := range jobs {
		if sameProject(scope, job.Request) {
			summaries = append(summaries, mcpToJobSummary(job))
		}
	}
	return mcpRPCResultResponse(id, mcpJSONResult(mcpJobList{Jobs: summaries}))
}

func mcpDecodeSingleIDArg(args map[string]json.RawMessage) (string, string) {
	for k := range args {
		if k != "id" && k != "project" {
			return "", fmt.Sprintf("unknown argument %q", k)
		}
	}
	rawID, ok := args["id"]
	if !ok {
		return "", "missing required argument \"id\""
	}
	jobID, err := mcpDecodeString(rawID)
	if err != nil || strings.TrimSpace(jobID) == "" {
		return "", "argument \"id\" must be a non-empty string"
	}
	scope, e := mcpScope(args)
	if e != nil {
		return "", "invalid project"
	}
	job, e := Get(jobID)
	if e != nil || !sameProject(scope, job.Request) {
		return "", "job unavailable in this project"
	}
	return jobID, ""
}

func mcpToolDefinitions() []mcpTool {
	idSchema := mcpToolSchema{
		Type: "object",
		Properties: map[string]mcpSchemaProp{
			"project": {Type: "string", Description: "Project alias when supplied at submit"},
			"id": {
				Type:        "string",
				Description: "Job ID.",
				MinLength:   1,
			},
		},
		Required:             []string{"id"},
		AdditionalProperties: false,
	}
	return []mcpTool{mcpPolicyTool(),
		{
			Name:        "relay_submit",
			Description: "Submit a relay job asynchronously for the current workspace and return its job ID.",
			InputSchema: mcpToolSchema{
				Type: "object",
				Properties: map[string]mcpSchemaProp{
					"project": {Type: "string", Description: "Shared project alias"},
					"batch":   {Type: "string"}, "mode": {Type: "string", Enum: []string{"auto", "performance", "economy", "background"}},
					"batch_max": {Type: "integer"}, "weight": {Type: "integer"}, "snapshot": {Type: "boolean", Description: "Independent isolated inputs; permit same workspace parallelism"},
					"targets": {Type: "array", Items: &mcpSchemaProp{Type: "string"}, Description: "Relative file reservations only; never reads content"},
					"prompt": {
						Type:        "string",
						Description: "Task prompt text.",
						MinLength:   1,
					},
					"demo": {
						Type:        "boolean",
						Description: "Run in demo mode without invoking an external provider.",
					},
					"continue":  {Type: "string", Description: "Previous Relay job ID in the same workspace, requires transport acp."},
					"transport": {Type: "string", Description: "Execution transport. Default auto. Tries ACP first, falls back to CLI only on confirmed incompatibility before prompt submission.", Enum: []string{"cli", "acp", "auto"}},
					"format":    {Type: "string", Description: "Required result format. Validates without running generated code.", Enum: []string{"text", "json", "go"}},
					"kind": {
						Type:        "string",
						Description: "Job complexity. Defaults to auto based on task description.",
						Enum:        []string{"auto", "light", "standard", "multi", "design", "complex"},
					},
					"model": {
						Type:        "string",
						Description: "Optional preferred model name.",
					},
					"depends": {
						Type:        "array",
						Description: "Optional list of dependency job IDs.",
						Items: &mcpSchemaProp{
							Type:      "string",
							MinLength: 1,
						},
					},
				},
				Required:             []string{"prompt"},
				AdditionalProperties: false,
			},
		},
		{
			Name:        "relay_status",
			Description: "Get the current status metadata of a relay job by ID.",
			InputSchema: idSchema,
		},
		{
			Name:        "relay_result",
			Description: "Get the status and output result of a relay job by ID.",
			InputSchema: idSchema,
		},
		{
			Name: "relay_control", Description: "Send a keyed follow-up, inspect receipts, clear pending messages, pause after current turn, resume or cancel. Explicit steer stops the current ACP turn; no silent queue fallback.", InputSchema: controlSchema(),
		}, {
			Name:        "relay_cancel",
			Description: "Request cancellation of a relay job by ID.",
			InputSchema: idSchema,
		},
		{
			Name:        "relay_retry",
			Description: "Retry a relay job by ID.",
			InputSchema: idSchema,
		},
		{
			Name:        "relay_list",
			Description: "List relay jobs with status metadata.",
			InputSchema: mcpToolSchema{
				Type:                 "object",
				Properties:           map[string]mcpSchemaProp{"project": {Type: "string"}},
				AdditionalProperties: false,
			},
		},
	}
}

func mcpToJobSummary(job Job) mcpJobSummary {
	return mcpJobSummary{
		JobDiagnostics: diagnostics(job), ID: job.ID,
		State:   displayState(job),
		Kind:    job.Request.Kind,
		Model:   job.Model,
		Demo:    job.Request.Demo,
		Depends: job.Request.Depends,
		Message: job.Message,
		Cancel:  job.Cancel,
		Created: job.Created,
		Updated: job.Updated,
	}
}

func mcpToJobResult(job Job) mcpJobResult {
	if !releaseOK(job) {
		job.Output = ""
	}
	return mcpJobResult{
		JobDiagnostics: diagnostics(job), ID: job.ID,
		State:   displayState(job),
		Kind:    job.Request.Kind,
		Model:   job.Model,
		Demo:    job.Request.Demo,
		Depends: job.Request.Depends,
		Message: job.Message,
		Output:  job.Output,
		Cancel:  job.Cancel,
		Created: job.Created,
		Updated: job.Updated,
	}
}

func mcpTextResult(text string) mcpToolCallResult {
	return mcpToolCallResult{
		Content: []mcpContent{{Type: "text", Text: text}},
	}
}

func mcpJSONResult(v any) mcpToolCallResult {
	data, err := json.Marshal(v)
	if err != nil {
		return mcpErrorResult("failed to encode result")
	}
	return mcpTextResult(string(data))
}

func mcpErrorResult(msg string) mcpToolCallResult {
	if msg == "" {
		msg = "tool execution failed"
	}
	return mcpToolCallResult{
		Content: []mcpContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func mcpRPCResultResponse(id json.RawMessage, result any) *mcpResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &mcpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
}

func mcpRPCErrorResponse(id json.RawMessage, code int, msg string) *mcpResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &mcpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &mcpRPCError{
			Code:    code,
			Message: msg,
		},
	}
}

func mcpWorkspaceDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(wd)
}

func mcpDecodeObject(data []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("duplicate key %q", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		fields[key] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, errors.New("expected end of object")
	}
	return fields, nil
}

func mcpDecodeString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", errors.New("expected string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", err
	}
	return s, nil
}

func mcpDecodeBool(raw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, nil
	}
	return false, errors.New("expected boolean")
}

func mcpDecodeStringSlice(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("expected array")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, err := mcpDecodeString(item)
		if err != nil || strings.TrimSpace(s) == "" {
			return nil, errors.New("expected non-empty string element")
		}
		out = append(out, s)
	}
	return out, nil
}

func mcpValidRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	if trimmed[0] == '"' {
		return true
	}
	if trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9') {
		return true
	}
	return false
}

func mcpIsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
