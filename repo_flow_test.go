package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepoRound(t *testing.T) {
	jobs := []repoJob{{Name: "a", Targets: []string{"a.go", "s.go"}}, {Name: "b", Targets: []string{"b.go", "s.go"}}}
	var n int32
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := repoRound(ctx, jobs, []int{0, 1}, func(c context.Context, i int) (map[string]string, error) {
		atomic.AddInt32(&n, 1)
		for atomic.LoadInt32(&n) < 2 && c.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		return map[string]string{jobs[i].Targets[0]: jobs[i].Name}, c.Err()
	})
	if err != nil || len(got) != 2 || got["a.go"] != "a" || got["b.go"] != "b" {
		t.Fatalf("got=%v err=%v", got, err)
	}
	bad := func(idx []int, fn func(context.Context, int) (map[string]string, error)) {
		if m, err := repoRound(ctx, jobs, idx, fn); err == nil || m != nil {
			t.Fatalf("want err for %v, got=%v err=%v", idx, m, err)
		}
	}
	bad([]int{-1, 5}, func(context.Context, int) (map[string]string, error) { return map[string]string{"a.go": "1"}, nil })
	bad([]int{0}, func(context.Context, int) (map[string]string, error) { return nil, nil })
	bad([]int{0}, func(context.Context, int) (map[string]string, error) { return map[string]string{"x.go": "1"}, nil })
	bad([]int{0, 1}, func(context.Context, int) (map[string]string, error) { return map[string]string{"s.go": "1"}, nil })
	bad([]int{0, 1}, func(c context.Context, i int) (map[string]string, error) {
		if i == 1 {
			return nil, errors.New("boom")
		}
		<-c.Done()
		return nil, c.Err()
	})
}
