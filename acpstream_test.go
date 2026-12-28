package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestACPStreamFlowAndFiltering(t *testing.T) {
	var s acpStream
	for _, ev := range []string{
		`{"sessionId":"s1","_meta":{"k":1},"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"SECRET_THOUGHT"}}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"plan","entries":[{"content":"step"}]}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":1,"size":10}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"log","message":"SECRET_LOG"}}`,
		`{"sessionId":"s2","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"SECRET_OTHER"}}}`,
		`{"sessionId":"s2","update":{"sessionUpdate":"tool_call","content":[]}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"image","data":"SECRET_IMG"}}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello, "}}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ACP!"}}}`,
	} {
		if err := s.add("s1", json.RawMessage(ev)); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	if got, err := s.finish(json.RawMessage(`{"stopReason":"end_turn","_meta":{}}`)); err != nil || got != "Hello, ACP!" {
		t.Fatalf("got (%q, %v)", got, err)
	}
	if _, err := s.finish(json.RawMessage(`{"stopReason":"end_turn"}`)); err == nil || s.add("s1", nil) == nil {
		t.Fatal("expected post-finish error")
	}
}

func TestACPStreamErrorsAndLimits(t *testing.T) {
	okChunk := json.RawMessage(`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}`)
	for _, bad := range []string{
		`{"sessionId":"s1","update":{"sessionUpdate":"tool_call","title":"SECRET","content":[]}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"tool_call_update","title":"SECRET"}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text"}}}`,
		`{"sessionId":"","update":{"sessionUpdate":"plan"}}`,
		`{"bad":"SECRET"}`,
	} {
		var s acpStream
		_ = s.add("s1", okChunk)
		err := s.add("s1", json.RawMessage(bad))
		if _, ferr := s.finish(json.RawMessage(`{"stopReason":"end_turn"}`)); err == nil || ferr == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("bad %s: err=%v ferr=%v", bad, err, ferr)
		}
	}
	half := json.RawMessage(`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + strings.Repeat("a", 1<<19) + `"}}}`)
	var exact, over, empty acpStream
	if exact.add("s1", half) != nil || exact.add("s1", half) != nil || over.add("s1", half) != nil || over.add("s1", half) != nil {
		t.Fatal("1MiB setup failed")
	}
	if out, err := exact.finish(json.RawMessage(`{"stopReason":"end_turn"}`)); err != nil || len(out) != 1<<20 {
		t.Fatalf("exact 1MiB finish: %d %v", len(out), err)
	}
	if _, err := empty.finish(json.RawMessage(`{"stopReason":"end_turn"}`)); err == nil || over.add("s1", okChunk) == nil || (*acpStream)(nil).add("s1", okChunk) == nil {
		t.Fatal("expected empty, >1MiB, and nil-stream errors")
	}
	for _, res := range []string{`{"stopReason":"SECRET_STOP"}`, `{"stopReason":"max_tokens"}`, `{}`, `null`} {
		var s acpStream
		_ = s.add("s1", okChunk)
		if _, err := s.finish(json.RawMessage(res)); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("res %s: %v", res, err)
		}
	}
}
