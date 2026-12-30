package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const providerTestModels = "gemini-4-neon-high    Gemini 4 Neon (High)\ngemini-4-carbon-high  Gemini 4 Carbon (High)\nclaude-sonnet-4-6     Claude Sonnet 4.6"

type providerTestAgyConfig struct {
	modelsOut  string
	modelsExit int
	usageOut   string
	usageExit  int
	execOut    string
	execExit   int
	alwaysFail bool
}

func providerTestUsageJSON(weekly, fiveH float64) string {
	return fmt.Sprintf(
		`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":%g,"reset_time":"2030-11-23T20:00:00Z"},{"window":"5h","remaining_fraction":%g,"reset_time":"2030-11-23T21:00:00Z"}]}]}}}`,
		weekly,
		fiveH,
	)
}

func providerTestShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func providerTestInstallAgy(t *testing.T, cfg providerTestAgyConfig) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "calls.log")
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "printf '%%s\\n' \"$*\" >> %s\n", providerTestShellQuote(logPath))
	if cfg.alwaysFail {
		b.WriteString("printf '%s\\n' 'unexpected agy call' >&2\n")
		b.WriteString("exit 99\n")
	} else {
		b.WriteString("case \"$1\" in\n")
		b.WriteString("models)\n")
		fmt.Fprintf(&b, "\tprintf '%%s\\n' %s\n", providerTestShellQuote(cfg.modelsOut))
		fmt.Fprintf(&b, "\texit %d\n", cfg.modelsExit)
		b.WriteString("\t;;\n")
		b.WriteString("usage)\n")
		b.WriteString("\tshift\n")
		b.WriteString("\thas_json=0\n")
		b.WriteString("\twhile [ $# -gt 0 ]; do\n")
		b.WriteString("\t\tif [ \"$1\" = \"--json\" ]; then\n")
		b.WriteString("\t\t\thas_json=1\n")
		b.WriteString("\t\tfi\n")
		b.WriteString("\t\tshift\n")
		b.WriteString("\tdone\n")
		b.WriteString("\tif [ \"$has_json\" -ne 1 ]; then\n")
		b.WriteString("\t\tprintf '%s\\n' 'usage requires --json' >&2\n")
		b.WriteString("\t\texit 2\n")
		b.WriteString("\tfi\n")
		fmt.Fprintf(&b, "\tprintf '%%s\\n' %s\n", providerTestShellQuote(cfg.usageOut))
		fmt.Fprintf(&b, "\texit %d\n", cfg.usageExit)
		b.WriteString("\t;;\n")
		b.WriteString("esac\n")
		b.WriteString("saw_timeout=0\n")
		b.WriteString("saw_sandbox=0\n")
		b.WriteString("while [ $# -gt 0 ]; do\n")
		b.WriteString("\tcase \"$1\" in\n")
		b.WriteString("\t--print-timeout)\n")
		b.WriteString("\t\tif [ $# -ge 2 ] && [ \"$2\" = \"0\" ]; then\n")
		b.WriteString("\t\t\tsaw_timeout=1\n")
		b.WriteString("\t\t\tshift\n")
		b.WriteString("\t\telse\n")
		b.WriteString("\t\t\tsaw_timeout=0\n")
		b.WriteString("\t\tfi\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\t--print-timeout=0)\n")
		b.WriteString("\t\tsaw_timeout=1\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\t--print-timeout=*)\n")
		b.WriteString("\t\tsaw_timeout=0\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\t--sandbox)\n")
		b.WriteString("\t\tsaw_sandbox=1\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\t--sandbox=false|--sandbox=0|--sandbox=off)\n")
		b.WriteString("\t\tsaw_sandbox=0\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\t--sandbox=*)\n")
		b.WriteString("\t\tsaw_sandbox=1\n")
		b.WriteString("\t\t;;\n")
		b.WriteString("\tesac\n")
		b.WriteString("\tshift\n")
		b.WriteString("done\n")
		b.WriteString("if [ \"$saw_timeout\" -ne 1 ] || [ \"$saw_sandbox\" -ne 1 ]; then\n")
		b.WriteString("\tprintf '%s\\n' 'missing --print-timeout 0 or --sandbox' >&2\n")
		b.WriteString("\texit 2\n")
		b.WriteString("fi\n")
		fmt.Fprintf(&b, "printf '%%s\\n' %s\n", providerTestShellQuote(cfg.execOut))
		fmt.Fprintf(&b, "exit %d\n", cfg.execExit)
	}
	scriptPath := filepath.Join(dir, "agy")
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	t.Setenv("PATH", dir)
	return logPath
}

func providerTestReadLog(t *testing.T, logPath string) string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read agy call log: %v", err)
	}
	return string(data)
}

func TestProviderSelect(t *testing.T) {
	cases := []struct {
		name      string
		req       Request
		usage     string
		wantModel string
		wantRem   float64
	}{
		{
			name:      "standard_prefers_neon_and_min_5h",
			req:       Request{Prompt: "hello", Kind: "standard"},
			usage:     providerTestUsageJSON(0.95, 0.71),
			wantModel: "gemini-4-neon-high",
			wantRem:   0.71,
		},
		{
			name:      "complex_prefers_carbon_and_min_weekly",
			req:       Request{Prompt: "deep analysis", Kind: "complex"},
			usage:     providerTestUsageJSON(0.42, 0.88),
			wantModel: "gemini-4-carbon-high",
			wantRem:   0.42,
		},
		{
			name:      "explicit_gemini_model",
			req:       Request{Prompt: "hello", Kind: "standard", Model: "gemini-4-carbon-high"},
			usage:     providerTestUsageJSON(0.95, 0.71),
			wantModel: "gemini-4-carbon-high",
			wantRem:   0.71,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logPath := providerTestInstallAgy(t, providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  tc.usage,
			})
			got, err := Select(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("Select returned error: %v", err)
			}
			if got.Model != tc.wantModel {
				t.Fatalf("Model = %q, want %q", got.Model, tc.wantModel)
			}
			if math.Abs(got.Remaining-tc.wantRem) > 1e-9 {
				t.Fatalf("Remaining = %v, want %v", got.Remaining, tc.wantRem)
			}
			if strings.TrimSpace(got.Reset) == "" {
				t.Fatalf("Reset is empty")
			}
			logText := providerTestReadLog(t, logPath)
			if !strings.Contains(logText, "models") || !strings.Contains(logText, "usage") {
				t.Fatalf("expected models and usage calls, got %q", logText)
			}
		})
	}
}

func TestProviderSelectErrors(t *testing.T) {
	claudeUsage := `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.95,"reset_time":"2030-11-23T20:00:00Z"},{"window":"5h","remaining_fraction":0.71,"reset_time":"2030-11-23T21:00:00Z"}]},{"name":"Claude Models","buckets":[{"window":"weekly","remaining_fraction":0.99,"reset_time":"2030-11-23T20:00:00Z"},{"window":"5h","remaining_fraction":0.99,"reset_time":"2030-11-23T21:00:00Z"}]}]}}}`

	cases := []struct {
		name string
		req  Request
		cfg  providerTestAgyConfig
	}{
		{
			name: "reject_undiscovered_claude",
			req:  Request{Prompt: "hello", Kind: "standard", Model: "claude-not-listed"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  claudeUsage,
			},
		},
		{
			name: "missing_5h_bucket",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.95,"reset_time":"2030-11-23T20:00:00Z"}]}]}}}`,
			},
		},
		{
			name: "missing_weekly_bucket",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.71,"reset_time":"2030-11-23T21:00:00Z"}]}]}}}`,
			},
		},
		{
			name: "low_5h_at_10_percent",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(0.95, 0.10),
			},
		},
		{
			name: "low_weekly_below_10_percent",
			req:  Request{Prompt: "hello", Kind: "complex"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(0.05, 0.80),
			},
		},
		{
			name: "invalid_usage_json",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  `{not-json`,
			},
		},
		{
			name: "invalid_usage_status",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  `{"status":"ERROR","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.95,"reset_time":"2030-11-23T20:00:00Z"},{"window":"5h","remaining_fraction":0.71,"reset_time":"2030-11-23T21:00:00Z"}]}]}}}`,
			},
		},
		{
			name: "invalid_fraction_above_one",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(1.2, 0.71),
			},
		},
		{
			name: "invalid_fraction_negative",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(0.95, -0.1),
			},
		},
		{
			name: "unknown_group",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Unknown Models","buckets":[{"window":"weekly","remaining_fraction":0.95,"reset_time":"2030-11-23T20:00:00Z"},{"window":"5h","remaining_fraction":0.71,"reset_time":"2030-11-23T21:00:00Z"}]}]}}}`,
			},
		},
		{
			name: "unknown_explicit_model",
			req:  Request{Prompt: "hello", Kind: "standard", Model: "unknown-model-99"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(0.95, 0.71),
			},
		},
		{
			name: "unknown_models_list",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: "mystery-model  Mystery Model",
				usageOut:  providerTestUsageJSON(0.95, 0.71),
			},
		},
		{
			name: "models_exit_nonzero",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut:  providerTestModels,
				modelsExit: 1,
				usageOut:   providerTestUsageJSON(0.95, 0.71),
			},
		},
		{
			name: "usage_exit_nonzero",
			req:  Request{Prompt: "hello", Kind: "standard"},
			cfg: providerTestAgyConfig{
				modelsOut: providerTestModels,
				usageOut:  providerTestUsageJSON(0.95, 0.71),
				usageExit: 1,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providerTestInstallAgy(t, tc.cfg)
			if got, err := Select(context.Background(), tc.req); err == nil {
				t.Fatalf("expected error, got choice %+v", got)
			}
		})
	}
}

func TestProviderExecute(t *testing.T) {
	req := Request{Prompt: "summarize status", Kind: "standard"}
	choice := Choice{
		Model:     "gemini-4-neon-high",
		Remaining: 0.71,
		Reset:     "2030-11-23T21:00:00Z",
	}

	t.Run("success_with_required_flags", func(t *testing.T) {
		logPath := providerTestInstallAgy(t, providerTestAgyConfig{
			execOut: `{"status":"SUCCESS","response":"relay ok","denied_actions":[]}`,
		})
		out, err := Execute(context.Background(), req, choice)
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		if strings.TrimSpace(out) != "relay ok" {
			t.Fatalf("output = %q, want %q", out, "relay ok")
		}
		logText := providerTestReadLog(t, logPath)
		if !strings.Contains(logText, "--print-timeout") || !strings.Contains(logText, "--sandbox") {
			t.Fatalf("expected --print-timeout and --sandbox in agy args, got %q", logText)
		}
	})

	failCases := []struct {
		name string
		cfg  providerTestAgyConfig
	}{
		{
			name: "empty_response",
			cfg: providerTestAgyConfig{
				execOut: `{"status":"SUCCESS","response":"","denied_actions":[]}`,
			},
		},
		{
			name: "denied_actions",
			cfg: providerTestAgyConfig{
				execOut: `{"status":"SUCCESS","response":"partial","denied_actions":["run_command"]}`,
			},
		},
		{
			name: "nonzero_exit",
			cfg: providerTestAgyConfig{
				execOut:  `{"status":"SUCCESS","response":"relay ok","denied_actions":[]}`,
				execExit: 1,
			},
		},
		{
			name: "non_success_status",
			cfg: providerTestAgyConfig{
				execOut: `{"status":"ERROR","response":"failed","denied_actions":[]}`,
			},
		},
		{
			name: "invalid_json",
			cfg: providerTestAgyConfig{
				execOut: `not-json`,
			},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			providerTestInstallAgy(t, tc.cfg)
			if out, err := Execute(context.Background(), req, choice); err == nil {
				t.Fatalf("expected error, got output %q", out)
			}
		})
	}
}

func TestProviderDemo(t *testing.T) {
	logPath := providerTestInstallAgy(t, providerTestAgyConfig{alwaysFail: true})
	req := Request{Prompt: "demo check", Kind: "standard", Demo: true}
	choice, err := Select(context.Background(), req)
	if err != nil {
		t.Fatalf("Select demo returned error: %v", err)
	}
	if strings.TrimSpace(choice.Model) == "" {
		t.Fatalf("demo choice Model is empty")
	}
	if choice.Remaining < 0 || choice.Remaining > 1 {
		t.Fatalf("demo choice Remaining = %v, want 0..1", choice.Remaining)
	}
	out, err := Execute(context.Background(), req, choice)
	if err != nil {
		t.Fatalf("Execute demo returned error: %v", err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatalf("demo Execute returned empty output")
	}
	if _, err := os.Stat(logPath); err == nil {
		t.Fatalf("demo mode should not invoke agy")
	}
}

func TestProviderExecuteRelativeRelayHome(t *testing.T) {
	t.Chdir(t.TempDir())
	relHome := "relay-home"
	if err := os.Mkdir(relHome, 0o700); err != nil {
		t.Fatalf("mkdir relay home: %v", err)
	}
	t.Setenv("RELAY_HOME", relHome)

	logPath := providerTestInstallAgy(t, providerTestAgyConfig{
		execOut: `{"status":"SUCCESS","response":"relay ok","denied_actions":[],"usage":{"input_tokens":7,"output_tokens":4,"total_tokens":11}}`,
	})
	var usage *RelayUsage
	ctx := withRelayUsage(context.Background(), &usage)
	out, err := Execute(ctx, Request{Prompt: "summarize status", Kind: "standard"}, Choice{
		Model:     "gemini-4-neon-high",
		Remaining: 0.71,
		Reset:     "2030-11-23T21:00:00Z",
	})
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if strings.TrimSpace(out) != "relay ok" {
		t.Fatalf("output = %q, want %q", out, "relay ok")
	}
	if got := os.Getenv("RELAY_HOME"); got != relHome {
		t.Fatalf("RELAY_HOME = %q, want %q", got, relHome)
	}
	if usage == nil || usage.Input != 7 || usage.Output != 4 || usage.Total != 11 {
		t.Fatalf("usage = %+v, want input=7 output=4 total=11", usage)
	}
	logText := providerTestReadLog(t, logPath)
	if !strings.Contains(logText, "--print-timeout") || !strings.Contains(logText, "--sandbox") {
		t.Fatalf("expected --print-timeout and --sandbox in agy args, got %q", logText)
	}
	entries, err := os.ReadDir(filepath.Join(relHome, "tmp"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read tmp dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no leftover tmp entries, got %d", len(entries))
	}
}

func TestHydrogenSelection(t *testing.T) {
	for _, level := range []string{"low", "medium", "high", "xhigh"} {
		id := "gemini-4-hydrogen-" + level
		providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: providerTestModels + "\n" + id + "  Gemini Hydrogen", usageOut: providerTestUsageJSON(.61, .8)})
		got, err := Select(context.Background(), Request{Kind: "standard", Model: id, Prompt: "test"})
		if err != nil || got.Model != id {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
	for _, bad := range []string{"other-hydrogen-high", "gemini-4-hydrogenous-high", "gemini-4-hydrogen-high --unsafe"} {
		if _, err := providerSelectModel(providerParseModels([]byte(providerTestModels)), "standard", bad, 1, false); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestDiscoveredExplicitModels(t *testing.T) {
	for _, id := range []string{"gemini-helium-high", "claude-sonnet-5-5-medium", "gpt-5"} {
		u := providerTestUsageJSON(.61, .8)
		if id[0] != 'g' || strings.HasPrefix(id, "gpt-") {
			u = strings.ReplaceAll(u, "Gemini Models", "Claude and GPT models")
		}
		providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: id + "  Model", usageOut: u})
		got, err := Select(context.Background(), Request{Kind: "standard", Model: id, Prompt: "test"})
		if err != nil || got.Model != id || got.Remaining != .61 {
			t.Fatalf("%s %+v %v", id, got, err)
		}
	}
}
