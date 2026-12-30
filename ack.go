package main

import (
	"bytes"
	"context"
	"encoding/json"
	"time"
)

const (
	acpStopConfirmTimeout        = 3 * time.Second
	acpStopConfirmMaxBytes int64 = 1 << 20
	acpStopPromptID        int64 = 4
)

func acpConfirmJSONString(raw json.RawMessage) (string, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) < 2 || b[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return "", false
	}
	return s, true
}

func confirmACPStop(r *acpRPC, sid string) bool {
	if r == nil || r.send == nil || r.lines == nil || sid == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), acpStopConfirmTimeout)
	defer cancel()

	cancelReq := map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]string{"sessionId": sid},
	}
	if err := r.send(ctx, cancelReq); err != nil || ctx.Err() != nil {
		return false
	}

	var cancelBytes int64
	for {
		select {
		case <-ctx.Done():
			return false
		case item, ok := <-r.lines:
			if ctx.Err() != nil || !ok || item.err != nil {
				return false
			}
			lineBytes := int64(len(item.line))
			if r.totalBytes < 0 || r.totalBytes > acpMaxTrafficBytes || lineBytes > acpMaxTrafficBytes-r.totalBytes {
				r.totalBytes = acpMaxTrafficBytes + 1
				return false
			}
			r.totalBytes += lineBytes
			if lineBytes > acpStopConfirmMaxBytes-cancelBytes {
				return false
			}
			cancelBytes += lineBytes

			t := bytes.TrimSpace(item.line)
			var msg acpRPCMessage
			if len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &msg) != nil || msg.JSONRPC != "2.0" {
				return false
			}

			rawID := bytes.TrimSpace(msg.ID)
			hasID := acpHasID(msg.ID) && acpHasValue(rawID)
			if hasID && rawID[0] != '"' && rawID[0] != '-' && (rawID[0] < '0' || rawID[0] > '9') {
				return false
			}
			hasRes, hasErr := acpHasValue(msg.Result), msg.Error != nil

			if msg.Method != "" {
				p := bytes.TrimSpace(msg.Params)
				if hasID || len(rawID) > 0 || hasRes || hasErr || msg.Method != "session/update" || len(p) == 0 || p[0] != '{' {
					return false
				}
				var params map[string]json.RawMessage
				if json.Unmarshal(p, &params) != nil || params == nil {
					return false
				}
				rawSID, ok := params["sessionId"]
				if !ok {
					return false
				}
				msgSID, ok := acpConfirmJSONString(rawSID)
				if !ok || msgSID != sid {
					return false
				}
				continue
			}

			res := bytes.TrimSpace(msg.Result)
			if !hasID || acpHasValue(msg.Params) || !hasRes || hasErr || !acpIDMatches(msg.ID, acpStopPromptID) || !bytes.Equal(rawID, []byte("4")) || len(res) == 0 || res[0] != '{' {
				return false
			}
			var resultObj map[string]json.RawMessage
			if json.Unmarshal(res, &resultObj) != nil || resultObj == nil {
				return false
			}
			if rawSID, ok := resultObj["sessionId"]; ok {
				resSID, ok := acpConfirmJSONString(rawSID)
				if !ok || resSID != sid {
					return false
				}
			}
			rawReason, ok := resultObj["stopReason"]
			if !ok {
				return false
			}
			reason, ok := acpConfirmJSONString(rawReason)
			return ok && reason == "cancelled"
		}
	}
}
