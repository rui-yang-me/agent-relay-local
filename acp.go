package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

const (
	acpGracefulWait  = 150 * time.Millisecond
	acpMaxLineBytes  = 256 * 1024
	acpMaxTotalBytes = 512 * 1024
	acpMaxMessages   = 64
	acpMaxFieldRunes = 128
	acpMaxErrorRunes = 120
)

var (
	acpProbeTimeout  = 10 * time.Second
	acpSecretAuthRe  = regexp.MustCompile(`(?i)\bauthorization\s*[:=]\s*(?:(?:bearer|basic)\s+)?[^\s,;"]+`)
	acpSecretKVRe    = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[^\s,;"]+|\b(?:token|api[_-]?key|secret|password|passwd|cookie)\s*[:=]\s*[^\s,;"]+`)
	acpSecretTokenRe = regexp.MustCompile(`\b(?:ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]+|sk-[A-Za-z0-9_-]{8,}|AIza[0-9A-Za-z_-]{20,}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
)

type acpInitRequest struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int           `json:"id"`
	Method  string        `json:"method"`
	Params  acpInitParams `json:"params"`
}

type acpInitParams struct {
	ProtocolVersion    int           `json:"protocolVersion"`
	ClientCapabilities struct{}      `json:"clientCapabilities"`
	ClientInfo         acpClientInfo `json:"clientInfo"`
}

type acpClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type acpRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type acpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type acpRPCErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   acpRPCError     `json:"error"`
}

type acpInitResult struct {
	ProtocolVersion   int           `json:"protocolVersion"`
	AgentInfo         *acpAgentInfo `json:"agentInfo,omitempty"`
	AgentCapabilities acpAgentCaps  `json:"agentCapabilities"`
}

type acpAgentInfo struct {
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type acpAgentCaps struct {
	LoadSession        bool          `json:"loadSession"`
	PromptCapabilities acpPromptCaps `json:"promptCapabilities"`
	MCPCapabilities    acpMCPCaps    `json:"mcpCapabilities"`
}

type acpPromptCaps struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

type acpMCPCaps struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

type acpSummary struct {
	Version     int             `json:"version"`
	Agent       acpSummaryAgent `json:"agent"`
	LoadSession bool            `json:"loadSession"`
	Prompt      acpPromptCaps   `json:"prompt"`
	MCP         acpMCPCaps      `json:"mcp"`
}

type acpSummaryAgent struct {
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type acpLineResult struct {
	line []byte
	err  error
}

// ProbeACP performs an ACP JSON-RPC 2.0 initialize handshake against local `agy acp`
// in an isolated temporary directory and returns a concise, sanitized JSON capability summary.
func ProbeACP(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	probeCtx, cancel := context.WithTimeout(ctx, acpProbeTimeout)
	defer cancel()

	return withACP(nil, probeCtx)
}

// Both paths share the same private working directory, guardian and pipe cleanup.
// A nil run keeps the existing diagnostic probe and its stricter response limits.
type acpConversation func(string, *os.File, <-chan acpLineResult) (string, error)

func withACP(run acpConversation, probeCtx context.Context) (string, error) {
	tempHome, tempHomeCleanup, overrideHome, err := guardianTempHome()
	if err != nil {
		return "", fmt.Errorf("acp: create temp dir: %w", err)
	}
	if tempHomeCleanup != nil {
		defer tempHomeCleanup()
	}

	lease, err := guardianCreateTemp(tempHome, overrideHome)
	if err != nil {
		return "", fmt.Errorf("acp: create temp dir: %w", err)
	}
	defer lease.cleanupIfOwned()

	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("acp: start agy: %w", err)
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return "", fmt.Errorf("acp: create stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return "", fmt.Errorf("acp: create stdout pipe: %w", err)
	}
	keepR, keepW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return "", fmt.Errorf("acp: create keepalive pipe: %w", err)
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = keepR.Close()
		_ = keepW.Close()
		return "", fmt.Errorf("acp: create status pipe: %w", err)
	}

	gcmd := exec.Command(exe, guardianArgFlag, guardianModeACP, lease.name)
	gcmd.Stdin = stdinR
	gcmd.Stdout = stdoutW
	gcmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	gcmd.ExtraFiles = []*os.File{keepR, statusW, lease.lockFile}

	env := guardianFilterEnv(os.Environ(), guardianEnvKey)
	if lease.overrideHome {
		env = guardianFilterEnv(env, "RELAY_HOME")
		env = append(env, "RELAY_HOME="+lease.home)
	}
	env = append(env, guardianEnvKey+"=1")
	gcmd.Env = env

	if err := gcmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = keepR.Close()
		_ = keepW.Close()
		_ = statusR.Close()
		_ = statusW.Close()
		return "", fmt.Errorf("acp: start agy: %w", err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = keepR.Close()
	_ = statusW.Close()
	lease.handedOff = true
	if lease.lockFile != nil {
		_ = lease.lockFile.Close()
		lease.lockFile = nil
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- gcmd.Wait()
	}()

	stopRead := make(chan struct{})
	readDone := make(chan struct{})
	lineCh := make(chan acpLineResult, 1)
	go func() {
		defer close(readDone)
		reader := bufio.NewReaderSize(stdoutR, 4096)
		for {
			line, readErr := acpReadLine(reader, acpMaxLineBytes)
			select {
			case lineCh <- acpLineResult{line: line, err: readErr}:
			case <-stopRead:
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

	var cleanupOnce sync.Once
	var statusBytes []byte
	graceful := false
	cleanup := func() {
		cleanupOnce.Do(func() {
			acpCleanupGuardian(waitDone, stdinW, stdoutR, keepW, stopRead, readDone, graceful)
			statusBytes, _ = io.ReadAll(io.LimitReader(statusR, 1024))
			_ = statusR.Close()
			if _, statErr := os.Lstat(lease.dir); statErr == nil {
				tmpRoot := filepath.Join(lease.home, guardianTmpDirName)
				if rootInfo, err := os.Lstat(tmpRoot); err == nil && guardianIsOwnedDir(rootInfo) {
					_ = guardianCleanOneTemp(tmpRoot, lease.name, time.Now(), true)
				}
			}
		})
	}
	defer cleanup()
	if run != nil {
		text, err := run(lease.dir, stdinW, lineCh)
		graceful = err == nil || errors.Is(err, context.Canceled)
		return text, err
	}

	initReq := acpInitRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: acpInitParams{
			ProtocolVersion:    1,
			ClientCapabilities: struct{}{},
			ClientInfo: acpClientInfo{
				Name:    "agent-relay-local",
				Version: "0.1.0",
			},
		},
	}

	if err := acpWriteJSONLine(stdinW, initReq); err != nil && !errors.Is(err, syscall.EPIPE) {
		return "", fmt.Errorf("acp: send initialize: %w", err)
	}

	totalBytes := 0
	msgCount := 0
	for {
		if err := probeCtx.Err(); err != nil {
			return "", err
		}

		select {
		case <-probeCtx.Done():
			return "", probeCtx.Err()
		case res := <-lineCh:
			if res.err != nil {
				if errors.Is(res.err, io.EOF) {
					if err := probeCtx.Err(); err != nil {
						return "", err
					}
					cleanup()
					if startErr := acpGuardianStartError(statusBytes); startErr != nil {
						return "", startErr
					}
					return "", errors.New("acp: process exited before initialize response")
				}
				return "", res.err
			}

			totalBytes += len(res.line)
			if totalBytes > acpMaxTotalBytes {
				return "", errors.New("acp: response exceeds total size limit")
			}

			trimmed := bytes.TrimSpace(res.line)
			if len(trimmed) == 0 {
				continue
			}

			msgCount++
			if msgCount > acpMaxMessages {
				return "", errors.New("acp: too many messages before initialize response")
			}

			var msg acpRPCMessage
			if err := json.Unmarshal(trimmed, &msg); err != nil {
				return "", errors.New("acp: invalid json-rpc message")
			}
			if msg.JSONRPC != "2.0" {
				return "", errors.New("acp: unsupported json-rpc version")
			}

			if msg.Method != "" {
				if acpHasID(msg.ID) {
					if err := acpRejectRequest(stdinW, msg.ID, msg.Method); err != nil {
						return "", fmt.Errorf("acp: reject server request: %w", err)
					}
				}
				continue
			}

			if !acpIDMatches(msg.ID, 1) {
				continue
			}

			if msg.Error != nil {
				errMsg := acpSanitizeText(msg.Error.Message, acpMaxErrorRunes)
				if errMsg == "" {
					return "", fmt.Errorf("acp: initialize failed (code %d)", msg.Error.Code)
				}
				return "", fmt.Errorf("acp: initialize failed (code %d): %s", msg.Error.Code, errMsg)
			}

			summary, err := acpBuildSummary(msg.Result)
			if err != nil {
				return "", err
			}
			graceful = true
			return summary, nil
		}
	}
}

func acpReadLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(line)+len(frag) > maxBytes {
			return nil, errors.New("acp: response line exceeds size limit")
		}
		line = append(line, frag...)
		if err == nil {
			return line, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(line) > 0 {
				return line, nil
			}
			return nil, io.EOF
		}
		return nil, err
	}
}

func acpWriteJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func acpHasID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func acpIDMatches(raw json.RawMessage, want int64) bool {
	if !acpHasID(raw) {
		return false
	}
	var id int64
	if err := json.Unmarshal(bytes.TrimSpace(raw), &id); err != nil {
		return false
	}
	return id == want
}

func acpRejectRequest(w io.Writer, id json.RawMessage, method string) error {
	code := -32601
	message := "method not supported"
	if strings.Contains(strings.ToLower(method), "permission") {
		code = -32001
		message = "permission request rejected"
	}
	resp := acpRPCErrorResponse{
		JSONRPC: "2.0",
		ID:      bytes.TrimSpace(id),
		Error: acpRPCError{
			Code:    code,
			Message: message,
		},
	}
	return acpWriteJSONLine(w, resp)
}

func acpBuildSummary(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", errors.New("acp: empty initialize result")
	}

	var res acpInitResult
	if err := json.Unmarshal(trimmed, &res); err != nil {
		return "", errors.New("acp: invalid initialize result")
	}
	if res.ProtocolVersion <= 0 {
		return "", errors.New("acp: invalid protocolVersion in initialize result")
	}

	summary := acpSummary{
		Version:     res.ProtocolVersion,
		LoadSession: res.AgentCapabilities.LoadSession,
		Prompt:      res.AgentCapabilities.PromptCapabilities,
		MCP:         res.AgentCapabilities.MCPCapabilities,
	}
	if res.AgentInfo != nil {
		summary.Agent = acpSummaryAgent{
			Name:    acpSanitizeText(res.AgentInfo.Name, acpMaxFieldRunes),
			Title:   acpSanitizeText(res.AgentInfo.Title, acpMaxFieldRunes),
			Version: acpSanitizeText(res.AgentInfo.Version, acpMaxFieldRunes),
		}
	}

	out, err := json.Marshal(summary)
	if err != nil {
		return "", fmt.Errorf("acp: encode summary: %w", err)
	}
	return string(out), nil
}

func acpCleanupGuardian(
	waitDone <-chan error,
	stdinW *os.File,
	stdoutR *os.File,
	keepW *os.File,
	stopRead chan struct{},
	readDone <-chan struct{},
	graceful bool,
) {
	close(stopRead)
	_ = stdinW.Close()

	exited := false
	if graceful {
		timer := time.NewTimer(acpGracefulWait)
		select {
		case <-waitDone:
			exited = true
		case <-timer.C:
		}
		timer.Stop()
	}

	_ = keepW.Close()
	if !exited {
		<-waitDone
	}

	_ = stdoutR.Close()
	<-readDone
}

func acpGuardianStartError(statusBytes []byte) error {
	var st guardianStatus
	if len(statusBytes) == 0 || json.Unmarshal(statusBytes, &st) != nil {
		return nil
	}
	switch st.Kind {
	case "not_found":
		return fmt.Errorf("acp: start agy: %w", exec.ErrNotFound)
	case "start_err", "invalid":
		return errors.New("acp: start agy: process start failed")
	default:
		return nil
	}
}

func acpSanitizeText(s string, maxRunes int) string {
	s = acpSecretAuthRe.ReplaceAllString(s, "[redacted]")
	s = acpSecretKVRe.ReplaceAllString(s, "[redacted]")
	s = acpSecretTokenRe.ReplaceAllString(s, "[redacted]")

	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	count := 0
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if b.Len() > 0 && !lastSpace {
				if maxRunes > 0 && count >= maxRunes {
					break
				}
				b.WriteByte(' ')
				count++
				lastSpace = true
			}
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}
