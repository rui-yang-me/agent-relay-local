package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestRouteTransport(t *testing.T) {
	errBoom := errors.New("boom")
	wrappedUnavail := fmt.Errorf("dial: %w", errACPUnavailable)

	tests := []struct {
		name, transport          string
		acpText, cliText         string
		acpErr, cliErr           error
		wantText, wantUsed       string
		wantFallback, wantAnyErr bool
		wantErr                  error
		wantACP, wantCLI         int
	}{
		{name: "empty defaults to cli", transport: "", cliText: "ok-cli", wantText: "ok-cli", wantUsed: "cli", wantCLI: 1},
		{name: "explicit cli", transport: "cli", cliText: "ok-cli", wantText: "ok-cli", wantUsed: "cli", wantCLI: 1},
		{name: "cli error drops partial text", transport: "cli", cliText: "partial", cliErr: errBoom, wantUsed: "cli", wantErr: errBoom, wantCLI: 1},
		{name: "explicit acp success", transport: "acp", acpText: "ok-acp", wantText: "ok-acp", wantUsed: "acp", wantACP: 1},
		{name: "explicit acp never falls back", transport: "acp", acpText: "partial", acpErr: errACPUnavailable, cliText: "ok-cli", wantUsed: "acp", wantErr: errACPUnavailable, wantACP: 1},
		{name: "auto uses acp", transport: "auto", acpText: "ok-acp", cliText: "ok-cli", wantText: "ok-acp", wantUsed: "acp", wantACP: 1},
		{name: "auto falls back on wrapped unavailable", transport: "auto", acpText: "partial", acpErr: wrappedUnavail, cliText: "ok-cli", wantText: "ok-cli", wantUsed: "cli", wantFallback: true, wantACP: 1, wantCLI: 1},
		{name: "auto fallback cli failure no replay", transport: "auto", acpText: "p1", acpErr: errACPUnavailable, cliText: "p2", cliErr: errBoom, wantUsed: "cli", wantFallback: true, wantErr: errBoom, wantACP: 1, wantCLI: 1},
		{name: "auto non-fallback error no replay", transport: "auto", acpText: "partial", acpErr: errBoom, cliText: "ok-cli", wantUsed: "acp", wantErr: errBoom, wantACP: 1},
		{name: "unknown transport", transport: "grpc", acpText: "ok", cliText: "ok", wantAnyErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var acpCalls, cliCalls int
			acp := func(context.Context) (string, error) { acpCalls++; return tc.acpText, tc.acpErr }
			cli := func(context.Context) (string, error) { cliCalls++; return tc.cliText, tc.cliErr }
			text, used, fallback, err := routeTransport(context.Background(), tc.transport, acp, cli)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err=%v, want %v", err, tc.wantErr)
				}
			} else if tc.wantAnyErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
			} else if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if text != tc.wantText || used != tc.wantUsed || fallback != tc.wantFallback || acpCalls != tc.wantACP || cliCalls != tc.wantCLI {
				t.Fatalf("got (%q,%q,%v) calls=(%d,%d), want (%q,%q,%v) calls=(%d,%d)",
					text, used, fallback, acpCalls, cliCalls,
					tc.wantText, tc.wantUsed, tc.wantFallback, tc.wantACP, tc.wantCLI)
			}
		})
	}
}

func TestRouteTransportCancel(t *testing.T) {
	t.Run("precanceled skips handlers", func(t *testing.T) {
		for _, tr := range []string{"", "cli", "acp", "auto"} {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var acpCalls, cliCalls int
			acp := func(context.Context) (string, error) { acpCalls++; return "partial", nil }
			cli := func(context.Context) (string, error) { cliCalls++; return "partial", nil }
			text, used, fb, err := routeTransport(ctx, tr, acp, cli)
			if !errors.Is(err, context.Canceled) || text != "" || used != "" || fb || acpCalls != 0 || cliCalls != 0 {
				t.Fatalf("transport=%q got (%q,%q,%v,%v) calls=(%d,%d)", tr, text, used, fb, err, acpCalls, cliCalls)
			}
		}
	})

	t.Run("auto cancel during acp blocks fallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var acpCalls, cliCalls int
		acp := func(context.Context) (string, error) { acpCalls++; cancel(); return "partial", errACPUnavailable }
		cli := func(context.Context) (string, error) { cliCalls++; return "cli", nil }
		text, used, fb, err := routeTransport(ctx, "auto", acp, cli)
		if !errors.Is(err, context.Canceled) || text != "" || used != "acp" || fb || acpCalls != 1 || cliCalls != 0 {
			t.Fatalf("got (%q,%q,%v,%v) calls=(%d,%d)", text, used, fb, err, acpCalls, cliCalls)
		}
	})

	t.Run("cancel with nil err drops partial text", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var cliCalls int
		cli := func(context.Context) (string, error) { cliCalls++; cancel(); return "partial", nil }
		text, used, fb, err := routeTransport(ctx, "cli", nil, cli)
		if !errors.Is(err, context.Canceled) || text != "" || used != "cli" || fb || cliCalls != 1 {
			t.Fatalf("got (%q,%q,%v,%v) calls=%d", text, used, fb, err, cliCalls)
		}
	})
}
