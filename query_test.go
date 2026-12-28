package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type retryQueryStubNetErr struct {
	msg       string
	timeout   bool
	temporary bool
}

func (e retryQueryStubNetErr) Error() string   { return e.msg }
func (e retryQueryStubNetErr) Timeout() bool   { return e.timeout }
func (e retryQueryStubNetErr) Temporary() bool { return e.temporary }

func TestRetryQueryModelsUsage(t *testing.T) {
	errPermanent := errors.New("inference or permanent status error")
	errPermNet := retryQueryStubNetErr{msg: "permanent dns", timeout: false, temporary: false}
	errTempNet := retryQueryStubNetErr{msg: "temporary net", timeout: false, temporary: true}
	errTimeoutNet := retryQueryStubNetErr{msg: "timeout net", timeout: true, temporary: false}

	tests := []struct {
		name      string
		timeout   time.Duration
		delay     time.Duration
		preCancel bool
		makeRun   func(t *testing.T, cancelParent context.CancelFunc) func(context.Context) ([]byte, error)
		wantData  []byte
		wantErr   error
		wantCalls int
	}{
		{
			name:    "first_attempt_ok",
			timeout: 10 * time.Millisecond,
			delay:   2 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					return []byte(`{"models":["m1"]}`), nil
				}
			},
			wantData:  []byte(`{"models":["m1"]}`),
			wantCalls: 1,
		},
		{
			name:    "double_timeout_and_retryable_errors_until_third_ok",
			timeout: 10 * time.Millisecond,
			delay:   2 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				var deadlines []time.Time
				return func(rctx context.Context) ([]byte, error) {
					dl, ok := rctx.Deadline()
					if !ok {
						t.Errorf("missing per-attempt deadline")
					}
					deadlines = append(deadlines, dl)
					switch len(deadlines) {
					case 1:
						return nil, context.DeadlineExceeded
					case 2:
						if got := deadlines[1].Sub(deadlines[0]); got < 10*time.Millisecond {
							t.Errorf("retry 1 deadline delta = %v, want >= 10ms", got)
						}
						return nil, errTempNet
					default:
						if got := deadlines[2].Sub(deadlines[1]); got < 20*time.Millisecond {
							t.Errorf("retry 2 deadline delta = %v, want >= 20ms", got)
						}
						return []byte(`{"usage":42}`), nil
					}
				}
			},
			wantData:  []byte(`{"usage":42}`),
			wantCalls: 3,
		},
		{
			name:    "attempt_context_expires_independently",
			timeout: 3 * time.Millisecond,
			delay:   1 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				attempt := 0
				return func(rctx context.Context) ([]byte, error) {
					attempt++
					if attempt == 1 {
						<-rctx.Done()
						return nil, rctx.Err()
					}
					return []byte("ok"), nil
				}
			},
			wantData:  []byte("ok"),
			wantCalls: 2,
		},
		{
			name:    "max_three_attempts_exhausted",
			timeout: 5 * time.Millisecond,
			delay:   1 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					return nil, errTimeoutNet
				}
			},
			wantErr:   errTimeoutNet,
			wantCalls: 3,
		},
		{
			name:    "non_retryable_error_no_retry",
			timeout: 10 * time.Millisecond,
			delay:   2 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					return nil, errPermanent
				}
			},
			wantErr:   errPermanent,
			wantCalls: 1,
		},
		{
			name:    "permanent_net_error_no_retry",
			timeout: 10 * time.Millisecond,
			delay:   2 * time.Millisecond,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					return nil, errPermNet
				}
			},
			wantErr:   errPermNet,
			wantCalls: 1,
		},
		{
			name:    "parent_cancel_during_backoff_stops_immediately",
			timeout: 10 * time.Millisecond,
			delay:   80 * time.Millisecond,
			makeRun: func(t *testing.T, cancelParent context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					time.AfterFunc(2*time.Millisecond, cancelParent)
					return nil, errTempNet
				}
			},
			wantErr:   context.Canceled,
			wantCalls: 1,
		},
		{
			name:    "success_invalid_when_parent_canceled",
			timeout: 10 * time.Millisecond,
			delay:   2 * time.Millisecond,
			makeRun: func(t *testing.T, cancelParent context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					cancelParent()
					return []byte(`{"usage":99}`), nil
				}
			},
			wantErr:   context.Canceled,
			wantCalls: 1,
		},
		{
			name:      "pre_canceled_parent_does_not_run",
			timeout:   10 * time.Millisecond,
			delay:     2 * time.Millisecond,
			preCancel: true,
			makeRun: func(t *testing.T, _ context.CancelFunc) func(context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					return []byte("unexpected"), nil
				}
			},
			wantErr:   context.Canceled,
			wantCalls: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.preCancel {
				cancel()
			}

			calls := 0
			inner := tc.makeRun(t, cancel)
			got, err := retryQuery(ctx, tc.timeout, tc.delay, func(rctx context.Context) ([]byte, error) {
				calls++
				return inner(rctx)
			})

			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d (err=%v)", calls, tc.wantCalls, err)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("got data %q on error, want nil", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !bytes.Equal(got, tc.wantData) {
				t.Fatalf("got = %q, want %q", got, tc.wantData)
			}
		})
	}
}
