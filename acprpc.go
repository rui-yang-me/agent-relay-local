package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const acpMaxTrafficBytes int64 = 32 << 20

var errACPUnsupported = errors.New("acp method not supported")

type acpRPC struct {
	send       func(context.Context, any) error
	lines      <-chan acpLineResult
	onUpdate   func(json.RawMessage) error
	totalBytes int64
	idle       time.Duration
	onIdle     func(bool) error
}

type acpOutMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

func acpHasValue(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) > 0 && !bytes.Equal(b, []byte("null"))
}

func (r *acpRPC) call(ctx context.Context, id int, method string, params any) (json.RawMessage, error) {
	if r == nil || r.send == nil || r.lines == nil || method == "" {
		return nil, errors.New("acp invalid rpc call")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rawParams json.RawMessage
	if b, err := json.Marshal(params); err != nil {
		return nil, errors.New("acp invalid request params")
	} else if !bytes.Equal(b, []byte("null")) {
		rawParams = b
	}
	if err := r.send(ctx, acpOutMsg{JSONRPC: "2.0", ID: id, Method: method, Params: rawParams}); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, io.ErrUnexpectedEOF
	}
	var alarm <-chan time.Time
	var timer *time.Timer
	quiet := false
	if r.idle > 0 && r.onIdle != nil {
		timer = time.NewTimer(r.idle)
		defer timer.Stop()
		alarm = timer.C
	}
	for {
		select {
		case <-alarm:
			if e := r.onIdle(true); e != nil {
				return nil, e
			}
			quiet = true
		case <-ctx.Done():
			return nil, ctx.Err()
		case item, ok := <-r.lines:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !ok || errors.Is(item.err, io.EOF) || errors.Is(item.err, io.ErrUnexpectedEOF) {
				return nil, io.EOF
			}
			if item.err != nil {
				if errors.Is(item.err, context.Canceled) || errors.Is(item.err, context.DeadlineExceeded) {
					return nil, item.err
				}
				return nil, errors.New("acp transport read failed")
			}
			if int64(len(item.line)) > acpMaxTrafficBytes-r.totalBytes {
				r.totalBytes = acpMaxTrafficBytes + 1
				return nil, errors.New("acp traffic limit exceeded")
			}
			r.totalBytes += int64(len(item.line))
			var msg acpRPCMessage
			if t := bytes.TrimSpace(item.line); len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &msg) != nil || msg.JSONRPC != "2.0" {
				return nil, errors.New("acp invalid rpc message")
			}
			if timer != nil {
				if quiet {
					if e := r.onIdle(false); e != nil {
						return nil, e
					}
					quiet = false
				}
				timer.Reset(r.idle)
			}
			rawID := bytes.TrimSpace(msg.ID)
			hasID := acpHasID(msg.ID) && acpHasValue(rawID)
			if hasID && rawID[0] != '"' && rawID[0] != '-' && (rawID[0] < '0' || rawID[0] > '9') {
				return nil, errors.New("acp invalid message id")
			}
			hasRes, hasErr := acpHasValue(msg.Result), msg.Error != nil
			if msg.Method != "" {
				p := bytes.TrimSpace(msg.Params)
				if hasRes || hasErr || (!hasID && (msg.Method != "session/update" || len(p) == 0 || p[0] != '{')) {
					return nil, errors.New("acp invalid server message")
				}
				if !hasID {
					if r.onUpdate != nil {
						if err := r.onUpdate(append(json.RawMessage(nil), p...)); err != nil {
							return nil, err
						}
					}
					continue
				}
				resp := acpOutMsg{JSONRPC: "2.0", ID: append(json.RawMessage(nil), rawID...), Error: &acpRPCError{Code: -32601, Message: "method not found"}}
				if msg.Method == "session/request_permission" {
					resp.Result, resp.Error = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil
				}
				_ = r.send(ctx, resp)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errACPDenied
			}
			res := bytes.TrimSpace(msg.Result)
			if !hasID || acpHasValue(msg.Params) || hasRes == hasErr || !acpIDMatches(msg.ID, int64(id)) || (hasRes && res[0] != '{') {
				return nil, errors.New("acp invalid rpc response")
			}
			if hasErr {
				if msg.Error.Code == 429 || exitHint(msg.Error.Message) == "rate_limited" {
					return nil, retryDelayError(msg.Error.Data)
				}
				if msg.Error.Code == -32601 {
					return nil, errACPUnsupported
				}
				return nil, errors.New("acp rpc error")
			}
			return append(json.RawMessage(nil), res...), nil
		}
	}
}

// Accept only a structured, positive integer duration in seconds.
type retryDelay struct{ d time.Duration }

func (*retryDelay) Error() string { return errRateLimited.Error() }
func (*retryDelay) Unwrap() error { return errRateLimited }
func retryDelayError(data json.RawMessage) error {
	var v struct {
		Seconds int64 `json:"retry_after"`
	}
	if json.Unmarshal(data, &v) != nil || v.Seconds <= 0 || v.Seconds > int64((1<<63-1)/time.Second) {
		return errRateLimited
	}
	return &retryDelay{time.Duration(v.Seconds) * time.Second}
}
