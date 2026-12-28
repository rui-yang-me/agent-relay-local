package main

import (
	"context"
	"errors"
	"net"
	"time"
)

const (
	retryQueryMaxAttempts = 3
	retryQueryMaxDuration = time.Duration(1<<63 - 1)
)

// retryQuery executes a read-only models/usage query with per-attempt independent
// timeouts, 2x retry timeout scaling, and cancellable backoff for up to 3 attempts.
// It must never be used to retry non-idempotent inference requests.
func retryQuery(ctx context.Context, timeout, delay time.Duration, run func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("retryQuery: nil context")
	}
	if run == nil {
		return nil, errors.New("retryQuery: nil run function")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	curTimeout := timeout
	for attempt := 0; attempt < retryQueryMaxAttempts; attempt++ {
		if attempt > 0 {
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			} else if err := ctx.Err(); err != nil {
				return nil, err
			}

			if curTimeout > 0 {
				if curTimeout > retryQueryMaxDuration/2 {
					curTimeout = retryQueryMaxDuration
				} else {
					curTimeout *= 2
				}
			}
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, curTimeout)
		res, err := run(attemptCtx)
		if err == nil {
			err = attemptCtx.Err()
		}
		cancel()

		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		if err == nil {
			return res, nil
		}
		if !isRetryableModelsUsageErr(err) || attempt == retryQueryMaxAttempts-1 {
			return nil, err
		}
	}

	return nil, ctx.Err()
}

func isRetryableModelsUsageErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var timeoutErr interface {
		error
		Timeout() bool
	}
	if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
		return true
	}
	var tempErr interface {
		error
		Temporary() bool
	}
	if errors.As(err, &tempErr) && tempErr.Temporary() {
		return true
	}
	return false
}
