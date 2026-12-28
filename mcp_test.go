package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

type mcpTestResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestMcpTestOffline(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	wsJSON, err := json.Marshal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"mcp-test","version":"0.1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":4,"method":"unknown/method","params":{}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"relay_submit","arguments":{"prompt":"noop","workspace":` + string(wsJSON) + `,"kind":"standard","demo":true,"file":"/etc/passwd"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := MCP(strings.NewReader(in), &out); err != nil {
		t.Fatalf("MCP error: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("want 5 responses, got %d:\n%s", len(lines), out.String())
	}
	resps := make([]mcpTestResp, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &resps[i]); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i+1, err)
		}
		if resps[i].JSONRPC != "2.0" || resps[i].ID != i+1 {
			t.Fatalf("line %d bad envelope: jsonrpc=%q id=%d", i+1, resps[i].JSONRPC, resps[i].ID)
		}
	}

	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if resps[0].Error != nil || json.Unmarshal(resps[0].Result, &initRes) != nil || initRes.ProtocolVersion != "2025-06-18" {
		t.Fatalf("bad initialize response: %s", lines[0])
	}
	var pingRes map[string]any
	if resps[1].Error != nil || json.Unmarshal(resps[1].Result, &pingRes) != nil || pingRes == nil {
		t.Fatalf("bad ping response: %s", lines[1])
	}
	var listRes struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if resps[2].Error != nil || json.Unmarshal(resps[2].Result, &listRes) != nil {
		t.Fatalf("bad tools/list response: %s", lines[2])
	}
	tools := map[string]bool{}
	for _, tool := range listRes.Tools {
		tools[tool.Name] = true
	}
	for _, want := range []string{"relay_submit", "relay_list", "relay_status", "relay_result", "relay_cancel", "relay_retry"} {
		if !tools[want] {
			t.Fatalf("tools/list missing %q: %s", want, lines[2])
		}
	}
	if resps[3].Error == nil || resps[3].Error.Code == 0 {
		t.Fatalf("expected error for unknown method: %s", lines[3])
	}
	if resps[4].Error != nil {
		if resps[4].Error.Code == 0 {
			t.Fatalf("expected non-zero error code: %s", lines[4])
		}
	} else {
		var callRes struct {
			IsError bool `json:"isError"`
		}
		if err := json.Unmarshal(resps[4].Result, &callRes); err != nil || !callRes.IsError {
			t.Fatalf("expected relay_submit file arg rejection: %s", lines[4])
		}
	}
}
