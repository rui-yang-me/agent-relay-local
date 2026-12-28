package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestACPRPCCall(t *testing.T) {
	ln := func(s string) acpLineResult { return acpLineResult{line: []byte(s)} }
	run := func(id int, method string, params any, items ...acpLineResult) (json.RawMessage, []acpRPCMessage, []string, error) {
		ch := make(chan acpLineResult, len(items))
		for _, it := range items {
			ch <- it
		}
		close(ch)
		var sent []acpRPCMessage
		var upd []string
		res, err := (&acpRPC{lines: ch, onUpdate: func(p json.RawMessage) error { upd = append(upd, string(p)); return nil }, send: func(_ context.Context, v any) error {
			b, err := json.Marshal(v)
			var m acpRPCMessage
			_ = json.Unmarshal(b, &m)
			sent = append(sent, m)
			return err
		}}).call(context.Background(), id, method, params)
		return res, sent, upd, err
	}
	if res, sent, upd, err := run(7, "session/prompt", map[string]any{}, ln(`{"jsonrpc":"2.0","method":"session/update","params":{"seq":1}}`), ln(`{"jsonrpc":"2.0","id":7,"result":{"stopReason":"end_turn"}}`)); err != nil || string(res) != `{"stopReason":"end_turn"}` || len(upd) != 1 || len(sent) != 1 || string(sent[0].Params) != `{}` {
		t.Fatalf("success mismatch: res=%s err=%v upd=%v sent=%+v", res, err, upd, sent)
	}
	if _, out, _, e := run(1, "initialize", nil, ln(`{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{}}`)); e == nil || len(out) != 2 || string(out[1].ID) != `"p1"` || string(out[1].Result) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("permission reject mismatch: out=%+v err=%v", out, e)
	}
	if _, out, _, e := run(1, "initialize", nil, ln(`{"jsonrpc":"2.0","id":3,"method":"fs/read_text_file","params":{}}`)); e == nil || errors.Is(e, errACPUnsupported) || len(out) != 2 || out[1].Error == nil || out[1].Error.Code != -32601 {
		t.Fatalf("tool reject mismatch: out=%+v err=%v", out, e)
	}
	if _, _, _, e := run(1, "session/load", nil, ln(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"SECRET"}}`)); !errors.Is(e, errACPUnsupported) || strings.Contains(e.Error(), "SECRET") {
		t.Fatalf("want sanitized errACPUnsupported, got %v", e)
	}
	for _, tc := range []acpLineResult{
		ln(`SECRET_RAW`), ln(`[]`), ln(`null`), {err: errors.New("SECRET_IO")}, ln(`{"jsonrpc":"1.0","id":1,"result":{}}`), ln(`{"jsonrpc":"2.0","id":1}`),
		ln(`{"jsonrpc":"2.0","id":1,"result":null}`), ln(`{"jsonrpc":"2.0","id":2,"result":{}}`), ln(`{"jsonrpc":"2.0","id":"1","result":{}}`), ln(`{"jsonrpc":"2.0","method":"fs/write_text_file","params":{}}`),
		ln(`{"jsonrpc":"2.0","id":1,"method":"session/update","result":{}}`), ln(`{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":-1,"message":"SECRET"}}`), ln(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"SECRET"}}`),
	} {
		if _, _, _, e := run(1, "initialize", nil, tc); e == nil || strings.Contains(e.Error(), "SECRET") {
			t.Fatalf("want sanitized error, got %v", e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, e := (&acpRPC{send: func(context.Context, any) error { go cancel(); return nil }, lines: make(chan acpLineResult)}).call(ctx, 9, "session/prompt", nil); !errors.Is(e, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", e)
	}
	big := ln(`{"jsonrpc":"2.0","method":"session/update","params":{"x":"` + strings.Repeat("a", 16<<20) + `"}}`)
	if _, _, _, e := run(1, "session/prompt", nil, big, big); e == nil {
		t.Fatal("expected traffic limit error")
	}
}
