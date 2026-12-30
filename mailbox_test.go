package main

import (
	"encoding/json"
	"testing"
)

func findMailboxLetter(m *Mailbox, key string) (Letter, bool) {
	for _, l := range m.Messages {
		if l.Key == key {
			return l, true
		}
	}
	return Letter{}, false
}

func mustFindMailboxLetter(t *testing.T, m *Mailbox, key string) Letter {
	t.Helper()
	l, ok := findMailboxLetter(m, key)
	if !ok {
		t.Fatalf("expected letter with key %q in mailbox history, got %+v", key, m.Messages)
	}
	return l
}

func assertNoPendingLetters(t *testing.T, m *Mailbox) {
	t.Helper()
	for _, l := range m.Messages {
		if l.State == "pending" {
			t.Fatalf("expected no pending letters, found %+v", l)
		}
	}
}

func isValidMailboxMode(mode string) bool {
	return mode == "auto" || mode == "queue" || mode == "steer"
}

func roundTripMailboxJSON(t *testing.T, m *Mailbox) Mailbox {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal mailbox: %v", err)
	}
	var restored Mailbox
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal mailbox: %v", err)
	}
	return restored
}

func TestMailboxSequentialAppendAndTake(t *testing.T) {
	var m Mailbox
	if got := m.Take(); got != nil {
		t.Fatalf("expected nil from empty Take, got %+v", got)
	}

	l1, err := m.Add("k1", "first", "auto", "")
	if err != nil {
		t.Fatalf("add k1: %v", err)
	}
	l2, err := m.Add("k2", "second", "queue", "")
	if err != nil {
		t.Fatalf("add k2: %v", err)
	}
	l3, err := m.Add("k3", "third", "steer", "")
	if err != nil {
		t.Fatalf("add k3: %v", err)
	}

	if l1.Key != "k1" || l1.Text != "first" || l1.State != "pending" || l1.Replace != "" || !isValidMailboxMode(l1.Mode) {
		t.Fatalf("unexpected l1: %+v", l1)
	}
	if l2.Key != "k2" || l2.Text != "second" || l2.Mode != "queue" || l2.State != "pending" || l2.Replace != "" {
		t.Fatalf("unexpected l2: %+v", l2)
	}
	if l3.Key != "k3" || l3.Text != "third" || l3.Mode != "steer" || l3.State != "pending" || l3.Replace != "" {
		t.Fatalf("unexpected l3: %+v", l3)
	}
	if !(l1.Seq < l2.Seq && l2.Seq < l3.Seq) {
		t.Fatalf("expected strictly increasing seqs, got %d, %d, %d", l1.Seq, l2.Seq, l3.Seq)
	}
	if len(m.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(m.Messages))
	}

	wantOrder := []Letter{l1, l2, l3}
	for i, want := range wantOrder {
		got := m.Take()
		if got == nil {
			t.Fatalf("take[%d]: expected %q, got nil", i, want.Key)
		}
		if got.Seq != want.Seq || got.Key != want.Key || got.Text != want.Text || got.State != "sending" {
			t.Fatalf("take[%d]: unexpected letter %+v (want key=%q seq=%d state=sending)", i, *got, want.Key, want.Seq)
		}
		stored := mustFindMailboxLetter(t, &m, want.Key)
		if stored.State != "sending" {
			t.Fatalf("take[%d]: stored %q state=%q, want sending", i, want.Key, stored.State)
		}
		for _, rem := range wantOrder[i+1:] {
			remStored := mustFindMailboxLetter(t, &m, rem.Key)
			if remStored.State != "pending" {
				t.Fatalf("take[%d]: remaining %q state=%q, want pending", i, rem.Key, remStored.State)
			}
		}
	}

	if got := m.Take(); got != nil {
		t.Fatalf("expected nil after draining pending letters, got %+v", got)
	}
	if got := m.Take(); got != nil {
		t.Fatalf("expected repeated Take on drained mailbox to return nil, got %+v", got)
	}
}

func TestMailboxValidationAndDeduplication(t *testing.T) {
	var m Mailbox

	if _, err := m.Add("", "missing key", "queue", ""); err == nil {
		t.Fatal("expected error for empty key")
	}
	if _, err := m.Add("k-bad-mode", "bad mode", "invalid", ""); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if len(m.Messages) != 0 {
		t.Fatalf("expected failed adds not to mutate mailbox, got %+v", m.Messages)
	}

	l1, err := m.Add("k1", "hello", "queue", "")
	if err != nil {
		t.Fatalf("add k1: %v", err)
	}
	dup1, err := m.Add("k1", "hello", "queue", "")
	if err != nil {
		t.Fatalf("idempotent retry k1: %v", err)
	}
	if dup1.Seq != l1.Seq || dup1.Key != l1.Key || dup1.Text != l1.Text || dup1.Mode != l1.Mode || dup1.State != "pending" {
		t.Fatalf("idempotent retry mismatch: got %+v, want %+v", dup1, l1)
	}
	if len(m.Messages) != 1 {
		t.Fatalf("expected idempotent retry not to append, got %d messages", len(m.Messages))
	}

	l2, err := m.Add("k2", "auto-msg", "auto", "")
	if err != nil {
		t.Fatalf("add k2: %v", err)
	}
	dup2, err := m.Add("k2", "auto-msg", "auto", "")
	if err != nil {
		t.Fatalf("idempotent retry k2: %v", err)
	}
	if dup2.Seq != l2.Seq || dup2.Key != l2.Key || dup2.Text != l2.Text {
		t.Fatalf("idempotent auto retry mismatch: got %+v, want %+v", dup2, l2)
	}
	if len(m.Messages) != 2 {
		t.Fatalf("expected 2 messages after k2 retry, got %d", len(m.Messages))
	}

	if _, err := m.Add("k1", "different-text", "queue", ""); err == nil {
		t.Fatal("expected conflict error when same key has different text")
	}
	if _, err := m.Add("k1", "hello", "steer", ""); err == nil {
		t.Fatal("expected conflict error when same key has different mode")
	}
	if len(m.Messages) != 2 {
		t.Fatalf("expected conflict errors not to append, got %d messages", len(m.Messages))
	}
	stored1 := mustFindMailboxLetter(t, &m, "k1")
	if stored1.Text != "hello" || stored1.Mode != "queue" || stored1.State != "pending" {
		t.Fatalf("conflict mutated k1: %+v", stored1)
	}

	taken := m.Take()
	if taken == nil || taken.Key != "k1" || taken.State != "sending" {
		t.Fatalf("expected Take to return sending k1, got %+v", taken)
	}

	dupSending, err := m.Add("k1", "hello", "queue", "")
	if err != nil {
		t.Fatalf("idempotent retry on sending k1: %v", err)
	}
	if dupSending.Seq != l1.Seq || dupSending.Key != "k1" || dupSending.Text != "hello" {
		t.Fatalf("idempotent retry on sending k1 mismatch: got %+v, want seq=%d", dupSending, l1.Seq)
	}
	if len(m.Messages) != 2 {
		t.Fatalf("expected no duplicate append for sending k1, got %d messages", len(m.Messages))
	}
	if stored := mustFindMailboxLetter(t, &m, "k1"); stored.State != "sending" {
		t.Fatalf("expected k1 to stay sending, got %+v", stored)
	}

	if _, err := m.Add("k1", "mutated-while-sending", "queue", ""); err == nil {
		t.Fatal("expected conflict error for sending key with different text")
	}
	if len(m.Messages) != 2 {
		t.Fatalf("expected conflict on sending key not to append, got %d messages", len(m.Messages))
	}

	l3, err := m.Add("k3", "third", "steer", "")
	if err != nil {
		t.Fatalf("add k3: %v", err)
	}
	if l3.Seq <= l2.Seq {
		t.Fatalf("expected k3 seq (%d) > k2 seq (%d)", l3.Seq, l2.Seq)
	}
}

func TestMailboxExplicitReplace(t *testing.T) {
	var m Mailbox

	l1, err := m.Add("k1", "v1", "queue", "")
	if err != nil {
		t.Fatalf("add k1: %v", err)
	}
	l2, err := m.Add("k2", "v2", "steer", "")
	if err != nil {
		t.Fatalf("add k2: %v", err)
	}

	l3, err := m.Add("k3", "v3", "queue", "k1")
	if err != nil {
		t.Fatalf("replace k1 with k3: %v", err)
	}
	if l3.Key != "k3" || l3.Text != "v3" || l3.Mode != "queue" || l3.State != "pending" || l3.Replace != "k1" {
		t.Fatalf("unexpected replacement letter l3: %+v", l3)
	}
	if l3.Seq <= l2.Seq {
		t.Fatalf("expected l3 seq (%d) > l2 seq (%d)", l3.Seq, l2.Seq)
	}
	if len(m.Messages) != 3 {
		t.Fatalf("expected history preserved with 3 messages, got %d", len(m.Messages))
	}

	stored1 := mustFindMailboxLetter(t, &m, "k1")
	if stored1.State != "superseded" || stored1.Seq != l1.Seq || stored1.Text != "v1" {
		t.Fatalf("expected k1 superseded in history, got %+v", stored1)
	}
	if stored2 := mustFindMailboxLetter(t, &m, "k2"); stored2.State != "pending" {
		t.Fatalf("expected k2 still pending, got %+v", stored2)
	}

	dup3, err := m.Add("k3", "v3", "queue", "k1")
	if err != nil {
		t.Fatalf("idempotent retry of replace k3: %v", err)
	}
	if dup3.Seq != l3.Seq || dup3.Replace != "k1" || len(m.Messages) != 3 {
		t.Fatalf("unexpected idempotent replace retry: %+v (len=%d)", dup3, len(m.Messages))
	}
	if _, err := m.Add("k3", "other", "queue", "k1"); err == nil {
		t.Fatal("expected conflict error on replaced key with different text")
	}

	l4, err := m.Add("k4", "v4", "steer", "k3")
	if err != nil {
		t.Fatalf("chained replace k3 with k4: %v", err)
	}
	if l4.Seq <= l3.Seq || l4.State != "pending" || l4.Replace != "k3" {
		t.Fatalf("unexpected chained replacement l4: %+v", l4)
	}
	if len(m.Messages) != 4 {
		t.Fatalf("expected 4 messages in history after chained replace, got %d", len(m.Messages))
	}
	if s := mustFindMailboxLetter(t, &m, "k1"); s.State != "superseded" {
		t.Fatalf("expected k1 to remain superseded, got %+v", s)
	}
	if s := mustFindMailboxLetter(t, &m, "k3"); s.State != "superseded" {
		t.Fatalf("expected k3 to become superseded, got %+v", s)
	}

	if _, err := m.Add("k-miss", "x", "queue", "does-not-exist"); err == nil {
		t.Fatal("expected error when replacing nonexistent key")
	}
	if _, err := m.Add("k-self", "x", "queue", "k-self"); err == nil {
		t.Fatal("expected error when replacing self")
	}
	if _, err := m.Add("k-sup", "x", "queue", "k1"); err == nil {
		t.Fatal("expected error when replacing already superseded key")
	}
	if len(m.Messages) != 4 {
		t.Fatalf("expected failed replaces not to append, got %d messages", len(m.Messages))
	}

	got1 := m.Take()
	if got1 == nil || got1.Key != "k2" || got1.State != "sending" {
		t.Fatalf("expected Take to skip superseded k1 and return k2, got %+v", got1)
	}

	if _, err := m.Add("k-sending", "x", "queue", "k2"); err == nil {
		t.Fatal("expected error when replacing sending key")
	}
	if s := mustFindMailboxLetter(t, &m, "k2"); s.State != "sending" {
		t.Fatalf("expected failed replace not to alter sending k2, got %+v", s)
	}
	if len(m.Messages) != 4 {
		t.Fatalf("expected failed replace of sending key not to append, got %d messages", len(m.Messages))
	}

	got2 := m.Take()
	if got2 == nil || got2.Key != "k4" || got2.State != "sending" {
		t.Fatalf("expected Take to skip superseded k3 and return k4, got %+v", got2)
	}
	if got3 := m.Take(); got3 != nil {
		t.Fatalf("expected nil after taking all non-superseded letters, got %+v", got3)
	}
}

func TestMailboxClear(t *testing.T) {
	var empty Mailbox
	empty.Clear()
	if got := empty.Take(); got != nil {
		t.Fatalf("expected nil from empty mailbox after Clear, got %+v", got)
	}

	var m Mailbox
	if _, err := m.Add("k1", "v1", "queue", ""); err != nil {
		t.Fatalf("add k1: %v", err)
	}
	if got := m.Take(); got == nil || got.Key != "k1" || got.State != "sending" {
		t.Fatalf("expected k1 sending, got %+v", got)
	}
	if _, err := m.Add("k2", "v2", "queue", ""); err != nil {
		t.Fatalf("add k2: %v", err)
	}
	if _, err := m.Add("k3", "v3", "steer", "k2"); err != nil {
		t.Fatalf("replace k2 with k3: %v", err)
	}
	l4, err := m.Add("k4", "v4", "auto", "")
	if err != nil {
		t.Fatalf("add k4: %v", err)
	}

	m.Clear()

	assertNoPendingLetters(t, &m)
	if got := m.Take(); got != nil {
		t.Fatalf("expected nil from Take after Clear, got %+v", got)
	}
	if s := mustFindMailboxLetter(t, &m, "k1"); s.State != "sending" {
		t.Fatalf("expected Clear not to revoke sending k1, got %+v", s)
	}
	if s := mustFindMailboxLetter(t, &m, "k2"); s.State != "superseded" {
		t.Fatalf("expected Clear not to alter superseded k2, got %+v", s)
	}
	for _, key := range []string{"k3", "k4"} {
		if l, ok := findMailboxLetter(&m, key); ok {
			if l.State == "pending" || l.State == "sending" {
				t.Fatalf("expected cleared letter %q not to be pending/sending, got %+v", key, l)
			}
		}
	}

	if _, err := m.Add("k5", "v5", "queue", "k3"); err == nil {
		t.Fatal("expected error replacing key revoked by Clear")
	}

	l6, err := m.Add("k6", "v6", "queue", "")
	if err != nil {
		t.Fatalf("add k6 after Clear: %v", err)
	}
	if l6.State != "pending" || l6.Seq <= l4.Seq {
		t.Fatalf("unexpected k6 after Clear: %+v (prior max seq=%d)", l6, l4.Seq)
	}
	got := m.Take()
	if got == nil || got.Key != "k6" || got.State != "sending" {
		t.Fatalf("expected Take to return k6 after Clear, got %+v", got)
	}
	if got := m.Take(); got != nil {
		t.Fatalf("expected nil after taking k6, got %+v", got)
	}
}

func TestMailboxJSONRestart(t *testing.T) {
	t.Run("empty_roundtrip", func(t *testing.T) {
		var m Mailbox
		restored := roundTripMailboxJSON(t, &m)
		if got := restored.Take(); got != nil {
			t.Fatalf("expected nil Take after empty restart, got %+v", got)
		}
		l1, err := restored.Add("k1", "after-empty", "queue", "")
		if err != nil {
			t.Fatalf("add after empty restart: %v", err)
		}
		got := restored.Take()
		if got == nil || got.Key != l1.Key || got.Seq != l1.Seq || got.State != "sending" {
			t.Fatalf("unexpected Take after empty restart: %+v", got)
		}
	})

	t.Run("preserves_history_dedup_replace_and_take_order", func(t *testing.T) {
		var m Mailbox
		l1, err := m.Add("k1", "v1", "queue", "")
		if err != nil {
			t.Fatalf("add k1: %v", err)
		}
		l2, err := m.Add("k2", "v2", "steer", "")
		if err != nil {
			t.Fatalf("add k2: %v", err)
		}
		l3, err := m.Add("k3", "v3", "auto", "")
		if err != nil {
			t.Fatalf("add k3: %v", err)
		}
		l4, err := m.Add("k4", "v4", "steer", "k2")
		if err != nil {
			t.Fatalf("replace k2 with k4: %v", err)
		}
		if got := m.Take(); got == nil || got.Key != l1.Key {
			t.Fatalf("expected k1 taken before restart, got %+v", got)
		}

		restored := roundTripMailboxJSON(t, &m)
		if len(restored.Messages) != len(m.Messages) {
			t.Fatalf("restored message count=%d, want %d", len(restored.Messages), len(m.Messages))
		}
		for i := range m.Messages {
			if restored.Messages[i] != m.Messages[i] {
				t.Fatalf("restored.Messages[%d] = %+v, want %+v", i, restored.Messages[i], m.Messages[i])
			}
		}

		dup3, err := restored.Add("k3", "v3", "auto", "")
		if err != nil {
			t.Fatalf("idempotent retry of k3 after restart: %v", err)
		}
		if dup3.Seq != l3.Seq || len(restored.Messages) != len(m.Messages) {
			t.Fatalf("unexpected k3 retry after restart: %+v", dup3)
		}
		if _, err := restored.Add("k3", "conflict", "auto", ""); err == nil {
			t.Fatal("expected conflict on pre-restart pending key k3")
		}
		if _, err := restored.Add("k1", "conflict", "queue", ""); err == nil {
			t.Fatal("expected conflict on pre-restart sending key k1")
		}

		l5, err := restored.Add("k5", "v5", "queue", "")
		if err != nil {
			t.Fatalf("add k5 after restart: %v", err)
		}
		if l5.Seq <= l4.Seq {
			t.Fatalf("expected post-restart seq (%d) > pre-restart max seq (%d)", l5.Seq, l4.Seq)
		}

		l6, err := restored.Add("k6", "v6", "queue", "k3")
		if err != nil {
			t.Fatalf("replace pre-restart pending k3: %v", err)
		}
		if l6.Seq <= l5.Seq || l6.Replace != "k3" || l6.State != "pending" {
			t.Fatalf("unexpected l6: %+v", l6)
		}
		if s := mustFindMailboxLetter(t, &restored, "k3"); s.State != "superseded" {
			t.Fatalf("expected k3 superseded after restart replace, got %+v", s)
		}
		if _, err := restored.Add("k-bad-sending", "x", "queue", l1.Key); err == nil {
			t.Fatal("expected error replacing pre-restart sending key k1")
		}
		if _, err := restored.Add("k-bad-superseded", "x", "queue", l2.Key); err == nil {
			t.Fatal("expected error replacing pre-restart superseded key k2")
		}

		for _, wantKey := range []string{"k4", "k5", "k6"} {
			got := restored.Take()
			if got == nil || got.Key != wantKey || got.State != "sending" {
				t.Fatalf("expected Take to return %q (sending), got %+v", wantKey, got)
			}
		}
		if got := restored.Take(); got != nil {
			t.Fatalf("expected nil after draining restored mailbox, got %+v", got)
		}
	})

	t.Run("clear_and_restart_preserves_monotonic_seq", func(t *testing.T) {
		var m Mailbox
		if _, err := m.Add("k1", "v1", "queue", ""); err != nil {
			t.Fatalf("add k1: %v", err)
		}
		if got := m.Take(); got == nil || got.Key != "k1" {
			t.Fatalf("expected k1 taken, got %+v", got)
		}
		if _, err := m.Add("k2", "v2", "queue", ""); err != nil {
			t.Fatalf("add k2: %v", err)
		}
		l3, err := m.Add("k3", "v3", "steer", "")
		if err != nil {
			t.Fatalf("add k3: %v", err)
		}
		m.Clear()

		restored := roundTripMailboxJSON(t, &m)
		assertNoPendingLetters(t, &restored)
		if got := restored.Take(); got != nil {
			t.Fatalf("expected nil Take after clear+restart, got %+v", got)
		}
		if s := mustFindMailboxLetter(t, &restored, "k1"); s.State != "sending" {
			t.Fatalf("expected k1 sending after clear+restart, got %+v", s)
		}

		l4, err := restored.Add("k4", "v4", "queue", "")
		if err != nil {
			t.Fatalf("add k4 after clear+restart: %v", err)
		}
		if l4.Seq <= l3.Seq {
			t.Fatalf("expected k4 seq (%d) > pre-clear seq (%d)", l4.Seq, l3.Seq)
		}
		got := restored.Take()
		if got == nil || got.Key != "k4" || got.State != "sending" {
			t.Fatalf("expected Take to return k4, got %+v", got)
		}
	})
}
