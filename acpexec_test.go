package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Simulate a real stdio process and verify the boundary across the guardian.
func fakeACP(t *testing.T, mode string) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "events")
	t.Setenv("ACP_EVENTS", log)
	t.Setenv("ACP_CASE", mode)
	acpWriteFakeAgy(t, `#!/bin/sh
set -eu
case "$1" in
 models) echo 'gemini-4-neon-high Neon';exit 0;;
 usage) echo '`+providerTestUsageJSON(.8, .8)+`';exit 0;;
 acp) test "$2" = --sandbox;test "$3" = --include-default-customizations=false;;
 *) echo cli >> "$ACP_EVENTS";echo '{"status":"SUCCESS","response":"cli"}';exit 0;;
esac
if test "$ACP_CASE" = early && ! test -s "$ACP_EVENTS"; then
 read -r init
 echo dropped >> "$ACP_EVENTS"
 exit 1
fi
echo init >> "$ACP_EVENTS"
read -r init
case "$ACP_CASE" in
 unsupported) echo '{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"secret"}}';exit 0;;
 auth) echo '{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"secret"}}';exit 0;;
esac
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
read -r new
case "$new" in
 *session/load*)
 echo load >> "$ACP_EVENTS"
 echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"OLD"}}}}'
 ;;
 *session/new*) ;;
 *) exit 1;; esac
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"a","models":{"currentModelId":"other","availableModels":[{"modelId":"gemini-4-neon-high"}]}}}'
read -r model
case "$model" in *session/set_model*gemini-4-neon-high*) ;; *) exit 1;; esac
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
read -r prompt
case "$prompt" in *session/prompt*example*) ;; *) exit 1;; esac
echo prompt >> "$ACP_EVENTS"
case "$ACP_CASE" in
 confirmed|user) read -r cancel;case "$cancel" in *session/cancel*) echo '{"jsonrpc":"2.0","id":4,"result":{"stopReason":"cancelled"}}';;esac;exit 0;;
 cancel) read -r cancel; case "$cancel" in *session/cancel*)echo canceled >> "$ACP_EVENTS";;esac;exit 0;;
 unsupportedLate) echo '{"jsonrpc":"2.0","id":4,"error":{"code":-32601,"message":"secret"}}';exit 0;;
 permission) echo '{"jsonrpc":"2.0","id":11,"method":"session/request_permission","params":{"sessionId":"a"}}';read -r denial;exit 0;;
esac
echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"secret"}}}}'
echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello "}}}}'
test "$ACP_CASE" != disconnect || exit 3
echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"world"}}}}'
echo '{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn","usage":{"inputTokens":2,"outputTokens":3,"totalTokens":5}}}'
`)
	return log
}

func TestACPExecutionBoundary(t *testing.T) {
	for _, tc := range []struct {
		mode, transport, want string
		fallback              bool
	}{
		{"early", "auto", "hello world", false}, {"ok", "acp", "hello world", false}, {"ok", "auto", "hello world", false},
		{"unsupported", "auto", "cli", true}, {"unsupported", "acp", "", false},
		{"auth", "auto", "", false}, {"permission", "auto", "", false},
		{"disconnect", "auto", "", false}, {"unsupportedLate", "auto", "", false},
	} {
		t.Run(tc.mode+tc.transport, func(t *testing.T) {
			home := lockedTestHome(t)
			log := fakeACP(t, tc.mode)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var usage *RelayUsage
			var stages []string
			text, used, fallback, err := executeRouted(withRelayUsage(ctx, &usage), Request{Transport: tc.transport, Prompt: "example"}, Choice{Model: "gemini-4-neon-high"}, func(s string) error { stages = append(stages, s); return nil })
			if text != tc.want || (err != nil) != (tc.want == "") || fallback != tc.fallback || (used == "cli") != tc.fallback {
				t.Fatalf("text=%q used=%s fallback=%v err=%v", text, used, fallback, err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatal("raw error leaked")
			}
			if tc.mode == "disconnect" && !errors.Is(err, errACPInterrupted) {
				t.Fatal("lost ambiguous completion")
			}
			if tc.mode == "ok" && (usage == nil || usage.Total != 5 || strings.Join(stages, ",") != "acp_setup,acp_prompt,acp_streaming") {
				t.Fatalf("usage or stages %v %v", usage, stages)
			}
			b, err := os.ReadFile(log)
			queueTestNoErr(t, err)
			if strings.Count(string(b), "prompt")+strings.Count(string(b), "cli") > 1 {
				t.Fatal("replayed prompt")
			}
			if files, _ := os.ReadDir(filepath.Join(home, "tmp")); len(files) > 0 {
				t.Fatal("temporary files remain")
			}
		})
	}
}

func TestACPCancelNotification(t *testing.T) {
	lockedTestHome(t)
	log := fakeACP(t, "cancel")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Execute(ctx, Request{Transport: "auto", Prompt: "example"}, Choice{Model: "gemini-4-neon-high"})
		done <- err
	}()
	for {
		b, _ := os.ReadFile(log)
		if strings.Contains(string(b), "prompt") {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("unexpected completion %v", err)
		case <-ctx.Done():
			t.Fatal("prompt not sent")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cancel blocked")
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "canceled") || strings.Contains(string(b), "cli") {
		t.Fatalf("bad cancel log %s", b)
	}
}

func TestTransportParsing(t *testing.T) {
	if _, e := cliParseRequestArgs("submit", []string{"-transport", "other", "x"}, nil, true); e == nil {
		t.Fatal("invalid transport")
	}
	if mcpCallSubmit(json.RawMessage("1"), map[string]json.RawMessage{"prompt": json.RawMessage(`"x"`), "transport": json.RawMessage(`"other"`)}).Error == nil {
		t.Fatal("invalid mcp transport")
	}
}

func TestACPQueueTransportViews(t *testing.T) {
	for _, tc := range []struct {
		mode, used string
		fallback   bool
	}{{"ok", "acp", false}, {"unsupported", "cli", true}} {
		t.Run(tc.mode, func(t *testing.T) {
			home := lockedTestHome(t)
			fakeACP(t, tc.mode)
			res := mcpCallSubmit(json.RawMessage("1"), map[string]json.RawMessage{"prompt": json.RawMessage(`"example"`), "kind": json.RawMessage(`"light"`)})
			if res.Error != nil {
				t.Fatal(res.Error)
			}
			jobs, e := queueReadHot(home)
			queueTestNoErr(t, e)
			if len(jobs) != 1 {
				t.Fatalf("queue size %d", len(jobs))
			}
			jobs[0].State = queueStateRunning
			queueTestNoErr(t, queueWriteJobs(home, jobs))
			j := jobs[0]
			queueRunJob(t.Context(), home, j.ID, j.Request, make(chan string, 1))
			got, e := Get(j.ID)
			queueTestNoErr(t, e)
			if got.State != "succeeded" {
				t.Fatalf("state=%s failure=%s %s", got.State, got.Failure, got.Message)
			}
			for _, view := range []any{cliToJobView(got), mcpToJobSummary(got), mcpToJobResult(got)} {
				b, e := json.Marshal(view)
				queueTestNoErr(t, e)
				var d JobDiagnostics
				queueTestNoErr(t, json.Unmarshal(b, &d))
				if d.UsedTransport != tc.used || d.Transport != "auto" || d.Fallback != tc.fallback {
					t.Fatalf("wrong transport %s", b)
				}
			}
		})
	}
}

func TestCLITransportDefaultAndOverrides(t *testing.T) {
	for _, cmd := range []string{"plan", "submit"} {
		for _, v := range []string{"", "auto", "acp", "cli"} {
			args := []string{"example"}
			want := v
			if v == "" {
				want = "auto"
			} else {
				args = append([]string{"-transport", v}, args...)
			}
			r, e := cliParseRequestArgs(cmd, args, strings.NewReader(""), true)
			if e != nil || r.Transport != want {
				t.Fatalf("%s %q got %s, %v", cmd, v, r.Transport, e)
			}
		}
	}
}
