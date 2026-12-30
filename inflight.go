package main

import (
	"context"
	"errors"
	"os"
	"sync"
)

type flightKey struct {
	identity string
	key      string
}

type queryCall struct {
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	waiters   int
	finished  bool
	abandoned bool
	val       []byte
	err       error
}

type queryGroup struct {
	mu    sync.Mutex
	calls map[flightKey]*queryCall
}

var defaultQueryGroup queryGroup

func shareQuery(ctx context.Context, key string, run func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("shareQuery: nil context")
	}
	if run == nil {
		return nil, errors.New("shareQuery: nil run function")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return defaultQueryGroup.do(ctx, key, run)
}

func (g *queryGroup) do(ctx context.Context, key string, run func(context.Context) ([]byte, error)) ([]byte, error) {
	fk := flightKey{
		identity: os.Getenv("HOME") + "\x00" + os.Getenv("AGY_HOME") + "\x00" + os.Getenv("RELAY_HOME"),
		key:      key,
	}

	g.mu.Lock()
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return nil, err
	}
	if g.calls == nil {
		g.calls = make(map[flightKey]*queryCall)
	}
	c, exists := g.calls[fk]
	if !exists {
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		c = &queryCall{
			ctx:     runCtx,
			cancel:  cancel,
			done:    make(chan struct{}),
			waiters: 1,
		}
		g.calls[fk] = c
		g.mu.Unlock()
		go g.execute(fk, c, run)
	} else {
		c.waiters++
		g.mu.Unlock()
	}

	select {
	case <-c.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return cloneBytes(c.val), c.err
	case <-ctx.Done():
		var cancelRun context.CancelFunc
		g.mu.Lock()
		c.waiters--
		if !c.finished && c.waiters == 0 {
			c.abandoned = true
			if g.calls[fk] == c {
				delete(g.calls, fk)
			}
			cancelRun = c.cancel
		}
		g.mu.Unlock()
		if cancelRun != nil {
			cancelRun()
		}
		return nil, ctx.Err()
	}
}

func (g *queryGroup) execute(fk flightKey, c *queryCall, run func(context.Context) ([]byte, error)) {
	var (
		res      []byte
		err      error
		panicked = true
	)
	defer func() {
		if panicked {
			_ = recover()
			err = errors.New("preflight failed")
			res = nil
		}

		copied := cloneBytes(res)

		g.mu.Lock()
		if !c.abandoned {
			c.val = copied
			c.err = err
		}
		c.finished = true
		if g.calls[fk] == c {
			delete(g.calls, fk)
		}
		close(c.done)
		g.mu.Unlock()

		c.cancel()
	}()

	res, err = run(c.ctx)
	panicked = false
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
