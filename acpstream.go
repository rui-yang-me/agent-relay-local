package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const maxACPStreamBytes = 1 << 20

var (
	errNilStream      = errors.New("nil stream")
	errStreamDone     = errors.New("stream already finished")
	errInvalidSession = errors.New("invalid session id")
	errInvalidUpdate  = errors.New("invalid session update")
	errOutputLimit    = errors.New("output limit exceeded")
	errInvalidResult  = errors.New("invalid finish result")
	errStopReason     = errors.New("unexpected stop reason")
	errEmptyOutput    = errors.New("empty stream output")
)

type acpStream struct {
	sid string
	buf strings.Builder
	err error
}

func unmarshalObject(raw json.RawMessage, dst any) bool {
	b := bytes.TrimSpace(raw)
	return len(b) >= 2 && b[0] == '{' && b[len(b)-1] == '}' && json.Unmarshal(b, dst) == nil
}

func (s *acpStream) fail(err error) error {
	s.err = err
	return err
}

func (s *acpStream) add(sid string, params json.RawMessage) error {
	if s == nil {
		return errNilStream
	}
	if s.err != nil {
		return s.err
	}
	if strings.TrimSpace(sid) == "" || (s.sid != "" && s.sid != sid) {
		return s.fail(errInvalidSession)
	}
	s.sid = sid
	var p struct {
		SessionID string `json:"sessionId"`
		Update    *struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
		} `json:"update"`
	}
	if !unmarshalObject(params, &p) || strings.TrimSpace(p.SessionID) == "" || p.Update == nil || p.Update.SessionUpdate == "" {
		return s.fail(errInvalidUpdate)
	}
	if p.SessionID != sid {
		return nil
	}
	switch p.Update.SessionUpdate {
	case "tool_call", "tool_call_update":
		return s.fail(errACPDenied)
	case "agent_message_chunk":
		var c struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		}
		if !unmarshalObject(p.Update.Content, &c) || c.Type == "" || (c.Type == "text" && c.Text == nil) {
			return s.fail(errInvalidUpdate)
		}
		if c.Type == "text" {
			if len(*c.Text) > maxACPStreamBytes-s.buf.Len() {
				return s.fail(errOutputLimit)
			}
			s.buf.WriteString(*c.Text)
		}
	}
	return nil
}

func (s *acpStream) finish(result json.RawMessage) (string, error) {
	if s == nil {
		return "", errNilStream
	}
	if s.err != nil {
		return "", s.err
	}
	var r struct {
		StopReason string `json:"stopReason"`
	}
	if !unmarshalObject(result, &r) || r.StopReason == "" {
		return "", s.fail(errInvalidResult)
	}
	if r.StopReason != "end_turn" {
		return "", s.fail(errStopReason)
	}
	out := s.buf.String()
	if strings.TrimSpace(out) == "" {
		return "", s.fail(errEmptyOutput)
	}
	s.err = errStreamDone
	return out, nil
}
