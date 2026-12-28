package main

import (
	"context"
	"errors"
	"fmt"
)

// Set at the CLI and MCP request boundary. Persisted legacy requests with
// an absent transport must retain their original CLI behavior.
const defaultTransport = "auto"

var errACPUnavailable = errors.New("acp unavailable")

func routeTransport(ctx context.Context, transport string, acp, cli func(context.Context) (string, error)) (text, used string, fallback bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch transport {
	case "", "cli":
		if err = ctx.Err(); err != nil {
			return "", "", false, err
		}
		text, err = invokeTransport(ctx, "cli", cli)
		if err != nil {
			return "", "cli", false, err
		}
		return text, "cli", false, nil
	case "acp":
		if err = ctx.Err(); err != nil {
			return "", "", false, err
		}
		text, err = invokeTransport(ctx, "acp", acp)
		if err != nil {
			return "", "acp", false, err
		}
		return text, "acp", false, nil
	case "auto":
		if err = ctx.Err(); err != nil {
			return "", "", false, err
		}
		text, err = invokeTransport(ctx, "acp", acp)
		if err == nil {
			return text, "acp", false, nil
		}
		if !errors.Is(err, errACPUnavailable) || ctx.Err() != nil {
			return "", "acp", false, err
		}
		text, err = invokeTransport(ctx, "cli", cli)
		if err != nil {
			return "", "cli", true, err
		}
		return text, "cli", true, nil
	default:
		return "", "", false, fmt.Errorf("unknown transport %q", transport)
	}
}

func invokeTransport(ctx context.Context, name string, fn func(context.Context) (string, error)) (string, error) {
	if fn == nil {
		return "", fmt.Errorf("%s transport is nil", name)
	}
	out, err := fn(ctx)
	if cerr := ctx.Err(); cerr != nil {
		if err == nil {
			return "", cerr
		}
		if errors.Is(err, cerr) {
			return "", err
		}
		return "", errors.Join(err, cerr)
	}
	if err != nil {
		return "", err
	}
	return out, nil
}
