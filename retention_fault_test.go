package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRetentionShouldCollectCorruptStats(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	gcJSON := fmt.Sprintf(`{"last_gc":%q,"last_written_bytes":0,"last_bytes":0}`, now.Format(time.RFC3339))

	cases := []struct {
		name  string
		stats string
	}{
		{name: "invalid_json", stats: "{"},
		{name: "negative_written_bytes", stats: `{"written_bytes":-1}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "gc.json"), []byte(gcJSON), 0o600); err != nil {
				t.Fatalf("write gc.json: %v", err)
			}
			if err := os.WriteFile(filepath.Join(home, "stats.json"), []byte(tc.stats), 0o600); err != nil {
				t.Fatalf("write stats.json: %v", err)
			}

			for i := range 10 {
				collect, err := retentionShouldCollect(home, now, 200<<20)
				if err != nil {
					t.Fatalf("call %d: unexpected error: %v", i, err)
				}
				if collect {
					t.Fatalf("call %d: got collect=true, want false", i)
				}
			}

			collect, err := retentionShouldCollect(home, now.Add(2*time.Hour), 200<<20)
			if err != nil {
				t.Fatalf("after 2h: unexpected error: %v", err)
			}
			if !collect {
				t.Fatalf("after 2h: got collect=false, want true")
			}
		})
	}
}
