package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestValidationDelivery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		h := t.TempDir()
		t.Setenv("RELAY_HOME", h)
		_, v := withValidation(context.Background())
		var jobs []Job
		for _, id := range []string{"check1", "check2"} {
			j := stTestJob(id, t.TempDir(), "input", queueStateSucceeded, "output", time.Now().UTC())
			j.Verification = "pending"
			jobs = append(jobs, j)
			v.track([]string{"a.go"}, id)
		}
		stTestNoErr(t, queueWriteJobs(h, jobs))
		check := func(id, want string, allowed bool) {
			t.Helper()
			j, e := Get(id)
			stTestNoErr(t, e)
			if delivery(j) != want || (mcpToJobResult(j).Output != "") != allowed || (cliCmdResult([]string{id}, io.Discard) == nil) != allowed || queueDepsSucceeded([]Job{j}, map[string]int{id: 0}, []string{id}) != allowed {
				t.Fatalf("id=%s got=%s want=%s", id, delivery(j), want)
			}
			if !allowed && cliCmdAccept([]string{id}, io.Discard) == nil {
				t.Fatal("accepted unchecked job")
			}
		}
		check("check2", "pending", false)
		var err error
		if fail {
			err = errors.New("test failed")
		}
		if e := v.finish(err); !errors.Is(e, err) {
			t.Fatal(e)
		}
		check("check1", "superseded", false)
		if fail {
			check("check2", "rejected", false)
		} else {
			check("check2", "verified", true)
		}
	}
}
