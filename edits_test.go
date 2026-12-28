package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEditChecks(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "a.go")
	src := "package a\nvar x = 1\nvar y = 1\n"
	queueTestNoErr(t, os.WriteFile(path, []byte(src), 0600))
	r, err := cliParseRequestArgs("submit", []string{"-format", "edits", "-workspace", d, "-file", "a.go", "改一下\n"}, nil, true)
	queueTestNoErr(t, err)
	ok := `[{"path":"a.go","old":"x = 1","new":"x = 2"}]`
	queueTestNoErr(t, checkDelivery(r, ok))
	for _, bad := range []string{
		`[]`, `[{"path":"../a.go","old":"x = 1","new":"x = 2"}]`,
		`[{"path":"a.go","old":"x = 1","new":"x ="}]`,
		`[{"path":"a.go","old":"1","new":"2"}]`,
		`[{"path":"a.go","old":"x = 1","new":"x = 2"},{"path":"a.go","old":"var x","new":"var z"}]`,
		`[{"path":"a.go","old":"x = 1","new":null}]`,
		`[{"path":"a.go","old":"改一下","new":"x = 2"}]`,
	} {
		if checkDelivery(r, bad) == nil {
			t.Fatal(bad)
		}
	}
	home := lockedTestHome(t)
	now := time.Now().UTC()
	queueTestNoErr(t, queueWriteJobs(home, []Job{{ID: "edit1", Request: r, State: "failed", Created: now, Updated: now}}))
	j, err := Retry("edit1")
	queueTestNoErr(t, err)
	queueTestNoErr(t, checkDelivery(j.Request, ok))
	got, err := os.ReadFile(path)
	if err != nil || string(got) != src {
		t.Fatal("snapshot modified")
	}
}
