package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func acpWriteFakeAgy(t *testing.T, script string) string {
	t.Helper()
	binDir := t.TempDir()
	agyPath := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return agyPath
}

func acpWaitPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			s := strings.TrimSpace(string(data))
			if s != "" {
				pid, convErr := strconv.Atoi(s)
				if convErr == nil && pid > 0 {
					return pid
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for pid file %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func acpAssertProcessDead(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d still alive after ProbeACP returned (kill err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProbeACPSuccess(t *testing.T) {
	dataDir := t.TempDir()
	pwdFile := filepath.Join(dataDir, "pwd.txt")
	reqFile := filepath.Join(dataDir, "req.jsonl")
	t.Setenv("ACP_TEST_PWD_FILE", pwdFile)
	t.Setenv("ACP_TEST_REQ_FILE", reqFile)

	acpWriteFakeAgy(t, `#!/bin/sh
set -eu
if [ "${1:-}" != "acp" ]; then
  printf 'unexpected arg: %s\n' "${1:-}" >&2
  exit 2
fi
pwd > "$ACP_TEST_PWD_FILE"
printf 'stderr noise Authorization: Bearer stderr-secret-token\n' >&2
IFS= read -r line1 || exit 1
printf '%s\n' "$line1" >> "$ACP_TEST_REQ_FILE"
printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/progress","params":{"step":"init"}}'
printf '%s\n' '{"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{"kind":"exec"}}'
IFS= read -r line2 || exit 1
printf '%s\n' "$line2" >> "$ACP_TEST_REQ_FILE"
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"antigravity","title":"Antigravity","version":"2.1.0"},"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true,"audio":false,"embeddedContext":true},"mcpCapabilities":{"http":true,"sse":false}},"authMethods":[{"id":"oauth","token":"ya29.hidden-auth-token"}],"_meta":{"secret":"sk-hidden-meta-12345678"}}}'
while IFS= read -r extra; do
  printf '%s\n' "$extra" >> "$ACP_TEST_REQ_FILE"
done
`)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	out, err := ProbeACP(context.Background())
	if err != nil {
		t.Fatalf("ProbeACP returned error: %v", err)
	}

	for _, forbidden := range []string{
		"stderr-secret-token",
		"ya29.hidden-auth-token",
		"sk-hidden-meta-12345678",
		"authMethods",
		"_meta",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("summary leaked forbidden content %q: %s", forbidden, out)
		}
	}

	var got acpSummary
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal summary %q: %v", out, err)
	}
	if got.Version != 1 {
		t.Fatalf("version = %d, want 1", got.Version)
	}
	if got.Agent.Name != "antigravity" || got.Agent.Title != "Antigravity" || got.Agent.Version != "2.1.0" {
		t.Fatalf("unexpected agent info: %+v", got.Agent)
	}
	if !got.LoadSession {
		t.Fatalf("loadSession = false, want true")
	}
	if !got.Prompt.Image || got.Prompt.Audio || !got.Prompt.EmbeddedContext {
		t.Fatalf("unexpected prompt caps: %+v", got.Prompt)
	}
	if !got.MCP.HTTP || got.MCP.SSE {
		t.Fatalf("unexpected mcp caps: %+v", got.MCP)
	}

	pwdRaw, err := os.ReadFile(pwdFile)
	if err != nil {
		t.Fatalf("read pwd file: %v", err)
	}
	runDir := strings.TrimSpace(string(pwdRaw))
	if runDir == "" || runDir == cwd {
		t.Fatalf("expected isolated temp dir, got %q (cwd=%q)", runDir, cwd)
	}
	if _, err := os.Stat(runDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp dir %q to be removed, stat err=%v", runDir, err)
	}

	reqRaw, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read req file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(reqRaw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 stdin lines (initialize + permission rejection), got %d: %q", len(lines), string(reqRaw))
	}

	var initReq struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  struct {
			ProtocolVersion    int            `json:"protocolVersion"`
			ClientCapabilities map[string]any `json:"clientCapabilities"`
			ClientInfo         acpClientInfo  `json:"clientInfo"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &initReq); err != nil {
		t.Fatalf("unmarshal initialize request: %v", err)
	}
	if initReq.JSONRPC != "2.0" || initReq.ID != 1 || initReq.Method != "initialize" {
		t.Fatalf("unexpected initialize header: %+v", initReq)
	}
	if initReq.Params.ProtocolVersion != 1 {
		t.Fatalf("protocolVersion = %d, want 1", initReq.Params.ProtocolVersion)
	}
	if initReq.Params.ClientCapabilities == nil || len(initReq.Params.ClientCapabilities) != 0 {
		t.Fatalf("clientCapabilities = %#v, want empty object", initReq.Params.ClientCapabilities)
	}
	if initReq.Params.ClientInfo.Name == "" || initReq.Params.ClientInfo.Version == "" {
		t.Fatalf("clientInfo missing name or version: %+v", initReq.Params.ClientInfo)
	}

	var permResp acpRPCMessage
	if err := json.Unmarshal([]byte(lines[1]), &permResp); err != nil {
		t.Fatalf("unmarshal permission rejection: %v", err)
	}
	if permResp.JSONRPC != "2.0" || string(permResp.ID) != `"perm-1"` || permResp.Error == nil {
		t.Fatalf("expected json-rpc error rejecting perm-1, got: %s", lines[1])
	}
}

func TestProbeACPErrorResponse(t *testing.T) {
	t.Run("rpc_error", func(t *testing.T) {
		acpWriteFakeAgy(t, `#!/bin/sh
printf 'stderr-secret-abc\n' >&2
IFS= read -r _ || true
printf '%s\n' '{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"auth failed Authorization: Bearer super-secret-xyz"}}'
`)

		out, err := ProbeACP(context.Background())
		if err == nil {
			t.Fatalf("expected error, got output %q", out)
		}
		if !strings.Contains(err.Error(), "-32002") {
			t.Fatalf("expected error code -32002 in %q", err.Error())
		}
		for _, secret := range []string{"super-secret-xyz", "stderr-secret-abc"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret %q: %q", secret, err.Error())
			}
		}
	})

	t.Run("invalid_json", func(t *testing.T) {
		acpWriteFakeAgy(t, `#!/bin/sh
printf 'stderr-secret-def\n' >&2
printf 'not-valid-json-token=leak\n'
exit 1
`)

		out, err := ProbeACP(context.Background())
		if err == nil {
			t.Fatalf("expected error, got output %q", out)
		}
		for _, secret := range []string{"stderr-secret-def", "not-valid-json-token=leak"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked raw content %q: %q", secret, err.Error())
			}
		}
	})

	t.Run("eof_without_response", func(t *testing.T) {
		acpWriteFakeAgy(t, `#!/bin/sh
printf 'stderr-secret-ghi\n' >&2
exit 1
`)

		out, err := ProbeACP(context.Background())
		if err == nil {
			t.Fatalf("expected error, got output %q", out)
		}
		if strings.Contains(err.Error(), "stderr-secret-ghi") {
			t.Fatalf("error leaked stderr: %q", err.Error())
		}
	})
}

func TestProbeACPTimeoutAndCancel(t *testing.T) {
	t.Run("context_timeout", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid.txt")
		t.Setenv("ACP_TEST_PID_FILE", pidFile)

		acpWriteFakeAgy(t, `#!/bin/sh
printf '%s\n' "$$" > "$ACP_TEST_PID_FILE.tmp" && mv "$ACP_TEST_PID_FILE.tmp" "$ACP_TEST_PID_FILE"
IFS= read -r _ || true
sleep 30
`)

		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := ProbeACP(ctx)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("ProbeACP took too long to time out: %v", elapsed)
		}
		if data, readErr := os.ReadFile(pidFile); readErr == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil {
				acpAssertProcessDead(t, pid)
			}
		}
	})

	t.Run("context_cancel", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid.txt")
		t.Setenv("ACP_TEST_PID_FILE", pidFile)

		acpWriteFakeAgy(t, `#!/bin/sh
printf '%s\n' "$$" > "$ACP_TEST_PID_FILE.tmp" && mv "$ACP_TEST_PID_FILE.tmp" "$ACP_TEST_PID_FILE"
IFS= read -r _ || true
printf '%s\n' '{"jsonrpc":"2.0","method":"acp/ready"}'
sleep 30
`)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan error, 1)
		go func() {
			_, err := ProbeACP(ctx)
			done <- err
		}()

		pid := acpWaitPIDFile(t, pidFile, 2*time.Second)
		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("ProbeACP did not return promptly after cancel")
		}

		acpAssertProcessDead(t, pid)
	})

	t.Run("default_timeout", func(t *testing.T) {
		origTimeout := acpProbeTimeout
		acpProbeTimeout = 200 * time.Millisecond
		defer func() {
			acpProbeTimeout = origTimeout
		}()

		pidFile := filepath.Join(t.TempDir(), "pid.txt")
		t.Setenv("ACP_TEST_PID_FILE", pidFile)

		acpWriteFakeAgy(t, `#!/bin/sh
printf '%s\n' "$$" > "$ACP_TEST_PID_FILE.tmp" && mv "$ACP_TEST_PID_FILE.tmp" "$ACP_TEST_PID_FILE"
sleep 30
`)

		start := time.Now()
		_, err := ProbeACP(context.Background())
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("ProbeACP took too long under default timeout: %v", elapsed)
		}
		if data, readErr := os.ReadFile(pidFile); readErr == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil {
				acpAssertProcessDead(t, pid)
			}
		}
	})
}
