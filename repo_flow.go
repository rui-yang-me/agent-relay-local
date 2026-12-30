package main

import (
	"context"
	"errors"
	"slices"
	"sync"
)

func repoRound(ctx context.Context, jobs []repoJob, indices []int, ask func(context.Context, int) (map[string]string, error)) (map[string]string, error) {
	if ctx == nil || ask == nil || len(indices) == 0 {
		return nil, errors.New("invalid arguments")
	}
	seen := map[int]bool{}
	for _, i := range indices {
		if seen[i] {
			return nil, errors.New("duplicate worker index")
		}
		seen[i] = true
		if i < 0 || i >= len(jobs) {
			return nil, errors.New("index out of range")
		}
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	res, errs := make([]map[string]string, len(indices)), make([]error, len(indices))
	var wg sync.WaitGroup
	for p, i := range indices {
		wg.Add(1)
		go func(p, i int) {
			defer wg.Done()
			if res[p], errs[p] = ask(rctx, i); errs[p] != nil {
				cancel()
			}
		}(p, i)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	merged := make(map[string]string)
	for p, i := range indices {
		if errs[p] != nil {
			return nil, errs[p]
		}
		if len(res[p]) == 0 {
			return nil, errors.New("empty patch")
		}
		for f, v := range res[p] {
			if f == "" || !slices.Contains(jobs[i].Targets, f) {
				return nil, errors.New("target out of bounds")
			}
			if _, dup := merged[f]; dup {
				return nil, errors.New("patch conflict")
			}
			merged[f] = v
		}
	}
	return merged, nil
}
