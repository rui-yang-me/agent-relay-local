package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	MailboxModeAuto  = "auto"
	MailboxModeQueue = "queue"
	MailboxModeSteer = "steer"

	LetterStatePending    = "pending"
	LetterStateSending    = "sending"
	LetterStateSent       = "sent"
	LetterStateCanceled   = "canceled"
	LetterStateSuperseded = "superseded"

	mailboxMaxKeyBytes   = 256
	mailboxMaxTextBytes  = 32 * 1024
	mailboxMaxPending    = 64
	mailboxMaxMessages   = 256
	mailboxMaxTotalBytes = 256 * 1024
)

var (
	ErrNilMailbox          = errors.New("mailbox is nil")
	ErrMailboxKeyRequired  = errors.New("mailbox letter key is required")
	ErrMailboxKeyTooLong   = errors.New("mailbox letter key exceeds limit")
	ErrMailboxTextRequired = errors.New("mailbox letter text is required")
	ErrMailboxTextTooLong  = errors.New("mailbox letter text exceeds limit")
	ErrMailboxInvalidMode  = errors.New("mailbox letter mode must be auto, queue, or steer")
	ErrMailboxKeyConflict  = errors.New("mailbox letter key conflicts with existing letter")
	ErrMailboxReplaceSelf  = errors.New("mailbox letter cannot replace itself")
	ErrMailboxReplaceMiss  = errors.New("mailbox replace target key not found")
	ErrMailboxReplaceState = errors.New("mailbox replace target is not pending")
	ErrMailboxPendingLimit = errors.New("mailbox pending letter limit exceeded")
	ErrMailboxCapacity     = errors.New("mailbox capacity limit exceeded")
)

type Mailbox struct {
	Messages []Letter `json:"messages"`
	Paused   bool     `json:"paused"`
	Steering bool     `json:"steering"`
	Next     uint64   `json:"next"`
}

type Letter struct {
	Seq     uint64 `json:"seq"`
	Key     string `json:"key"`
	Text    string `json:"text"`
	Mode    string `json:"mode"`
	State   string `json:"state"`
	Replace string `json:"replace,omitempty"`
}

func (m *Mailbox) Add(key, text, mode, replace string) (Letter, error) {
	if m == nil {
		return Letter{}, ErrNilMailbox
	}

	if !utf8.ValidString(key) || !utf8.ValidString(text) || !utf8.ValidString(replace) {
		return Letter{}, errors.New("invalid UTF-8")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Letter{}, ErrMailboxKeyRequired
	}
	if len(key) > mailboxMaxKeyBytes {
		return Letter{}, fmt.Errorf("%w: max %d bytes", ErrMailboxKeyTooLong, mailboxMaxKeyBytes)
	}

	if strings.TrimSpace(text) == "" {
		return Letter{}, ErrMailboxTextRequired
	}
	if len(text) > mailboxMaxTextBytes {
		return Letter{}, fmt.Errorf("%w: max %d bytes", ErrMailboxTextTooLong, mailboxMaxTextBytes)
	}

	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = MailboxModeAuto
	}
	switch mode {
	case MailboxModeAuto, MailboxModeQueue, MailboxModeSteer:
	default:
		return Letter{}, fmt.Errorf("%w: %q", ErrMailboxInvalidMode, mode)
	}

	replace = strings.TrimSpace(replace)
	if len(replace) > mailboxMaxKeyBytes {
		return Letter{}, fmt.Errorf("%w: replace key max %d bytes", ErrMailboxKeyTooLong, mailboxMaxKeyBytes)
	}

	for _, existing := range m.Messages {
		if existing.Key == key {
			if existing.Text == text && existing.Mode == mode && existing.Replace == replace {
				return existing, nil
			}
			return Letter{}, fmt.Errorf("%w: %q", ErrMailboxKeyConflict, key)
		}
	}

	replaceIdx := -1
	if replace != "" {
		if replace == key {
			return Letter{}, fmt.Errorf("%w: %q", ErrMailboxReplaceSelf, key)
		}
		for i := range m.Messages {
			if m.Messages[i].Key == replace {
				replaceIdx = i
				break
			}
		}
		if replaceIdx < 0 {
			return Letter{}, fmt.Errorf("%w: %q", ErrMailboxReplaceMiss, replace)
		}
		if m.Messages[replaceIdx].State != LetterStatePending {
			return Letter{}, fmt.Errorf("%w: %q is %q", ErrMailboxReplaceState, replace, m.Messages[replaceIdx].State)
		}
	}

	if len(m.Messages) >= mailboxMaxMessages {
		return Letter{}, fmt.Errorf("%w: max %d messages", ErrMailboxCapacity, mailboxMaxMessages)
	}

	pendingCount := 0
	totalBytes := 0
	for _, msg := range m.Messages {
		totalBytes += len(msg.Text)
		if msg.State == LetterStatePending {
			pendingCount++
		}
	}
	nextPending := pendingCount + 1
	if replaceIdx >= 0 {
		nextPending--
	}
	if nextPending > mailboxMaxPending {
		return Letter{}, fmt.Errorf("%w: max %d pending", ErrMailboxPendingLimit, mailboxMaxPending)
	}
	if totalBytes+len(text) > mailboxMaxTotalBytes {
		return Letter{}, fmt.Errorf("%w: max %d bytes", ErrMailboxCapacity, mailboxMaxTotalBytes)
	}

	seq := m.nextSeq()
	m.Next = seq + 1

	if replaceIdx >= 0 {
		m.Messages[replaceIdx].State = LetterStateSuperseded
	}

	letter := Letter{
		Seq:     seq,
		Key:     key,
		Text:    text,
		Mode:    mode,
		State:   LetterStatePending,
		Replace: replace,
	}
	m.Messages = append(m.Messages, letter)
	return letter, nil
}

func (m *Mailbox) Clear() {
	if m == nil {
		return
	}
	for i := range m.Messages {
		if m.Messages[i].State == LetterStatePending {
			m.Messages[i].State = LetterStateCanceled
		}
	}
}

func (m *Mailbox) Take() *Letter {
	if m == nil || m.Paused {
		return nil
	}
	best := -1
	for i := range m.Messages {
		if m.Messages[i].State != LetterStatePending {
			continue
		}
		if best < 0 || m.Messages[i].Seq < m.Messages[best].Seq {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	m.Messages[best].State = LetterStateSending
	return &m.Messages[best]
}

func (m *Mailbox) nextSeq() uint64 {
	next := m.Next
	for _, msg := range m.Messages {
		if msg.Seq >= next {
			next = msg.Seq + 1
		}
	}
	if next == 0 {
		return 1
	}
	return next
}
