package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoRoute(t *testing.T) {
	models := providerTestModels + "\ngemini-4-neon-medium Neon\ngemini-4-carbon-medium Carbon"
	for _, c := range []struct {
		prompt, kind, model string
		week, short         float64
		want                string
	}{
		{"整理版本差异", "", "", .9, .9, "neon-medium"},
		{"补充回归测试", "auto", "", .9, .9, "neon-medium"},
		{"跨模块方案设计", "auto", "", .9, .9, "carbon-high"},
		{"并发架构设计", "auto", "", .9, .9, "carbon-high"},
		{"concurrent system design", "auto", "", .9, .9, "carbon-high"},
		{"架构方案", "design", "", .9, .25, "carbon-medium"},
		{"摘要", "design", "", .26, .9, "carbon-high"},
		{"设计方案", "complex", "", .9, .9, "carbon-medium"},
		{"修复时序", "complex", "", .9, .10, ""},
		{"修复驱动时序竞态", "auto", "", .9, .9, "carbon-medium"},
		{"review state machine", "", "", .25, .9, "carbon-medium"},
		{"普通实现", "", "", .9, .24, "neon-medium"},
		{"整理架构", "standard", "", .25, .9, "neon-medium"},
		{"摘要", "complex", "", .9, .9, "carbon-medium"},
		{"回归测试", "auto", "gemini-4-carbon-high", .2, .9, "carbon-high"},
		{"回归测试", "auto", "gemini-4-carbon-high", .1, .9, ""},
	} {
		t.Run(c.prompt, func(t *testing.T) {
			providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: models, usageOut: providerTestUsageJSON(c.week, c.short)})
			got, err := Select(t.Context(), Request{Prompt: c.prompt, Kind: c.kind, Model: c.model})
			if got.Model != "gemini-4-"+c.want && c.want != "" || (err != nil) != (c.want == "") {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}
func TestRouteBeforeFiles(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "ref.txt"), []byte("跨模块 并发 竞态"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := cliParseRequestArgs("submit", []string{"-workspace", d, "-file", "ref.txt", "整理摘要"}, nil, true)
	if err != nil || r.Kind != "light" {
		t.Fatalf("%s %v", r.Kind, err)
	}
}

func TestHydrogenFallbackBoundaries(t *testing.T) {
	const h = "gemini-4-hydrogen-high"
	const n = "gemini-4-neon-high"
	const m = "gemini-4-neon-medium"
	const c = "gemini-4-carbon-medium"
	for _, tc := range []struct {
		kind      string
		remaining float64
		explicit  string
		available []string
		want      string
	}{
		{"standard", .8, "", []string{h}, h},
		{"light", .8, "", []string{h}, h},
		{"standard", .25, "", []string{h, n, m}, m},
		{"standard", .25, "", []string{h, n}, n},
		{"standard", .8, n, []string{h}, ""},
		{"standard", .8, h, []string{n}, ""},
		{"standard", .8, "", []string{c}, ""},
		{"design", .8, "", []string{h, n}, ""},
		{"complex", .8, "", []string{h, n, c}, c},
		{"light", .8, n, []string{h, n}, n},
	} {
		models := map[string]struct{}{}
		for _, id := range tc.available {
			models[id] = struct{}{}
		}
		got, err := providerSelectModel(models, tc.kind, tc.explicit, tc.remaining, false)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%+v: %q, %v", tc, got, err)
		}
	}
}

func TestHydrogenQuotaProtection(t *testing.T) {
	const h = "gemini-4-hydrogen-high"
	for _, q := range [][2]float64{{.1, .9}, {.8, .1}} {
		providerTestInstallAgy(t, providerTestAgyConfig{modelsOut: h, usageOut: providerTestUsageJSON(q[0], q[1])})
		for _, id := range []string{"", h} {
			if _, err := Select(t.Context(), Request{Model: id, Kind: "light", Prompt: "test"}); err == nil || diagnoseError(err) != failureCodeQuotaLow {
				t.Fatalf("%v %q: %v", q, id, err)
			}
		}
	}
}

func TestSmallChecks(t *testing.T) {
	const h = "gemini-4-hydrogen-high"
	const n = "gemini-4-neon-high"
	const m = "gemini-4-neon-medium"
	models := providerParseModels([]byte(h + "\n" + n + "\n" + m + "\ngemini-4-carbon-medium"))
	for _, tc := range []struct {
		r    Request
		rem  float64
		want string
	}{
		{Request{Prompt: "Review this function"}, .26, m},
		{Request{Prompt: "审查边界"}, .25, m},
		{Request{Prompt: "Review code", Format: "go"}, .9, m},
		{Request{Prompt: "Review code", Format: "edits"}, .9, m},
		{Request{Prompt: "Review code", Claims: []string{"main.go"}}, .9, m},
		{Request{Prompt: "Review code", Continue: "previous"}, .9, m},
		{Request{Prompt: "Review concurrency"}, .9, "gemini-4-carbon-medium"},
		{Request{Prompt: "审查代码", Model: n}, .9, n},
		{Request{Prompt: "Only return a JSON array"}, .9, m},
		{Request{Prompt: "实现一个功能"}, .9, m},
		{Request{Prompt: "只返回 JSON 数组"}, .9, m},
		{Request{Prompt: strings.Repeat("x", 1024), Format: "json"}, .9, m},
		{Request{Prompt: strings.Repeat("x", 1025), Format: "json"}, .9, m},
		{Request{Prompt: "整理摘要", Format: "json"}, .9, m},
	} {
		r := tc.r
		got, err := providerSelectModel(models, resolveKind(r.Kind, r.Prompt), r.Model, tc.rem, smallCheck(r))
		if err != nil || got != tc.want {
			t.Errorf("%+v: got %s %v", tc, got, err)
		}
	}
}

func TestDirectRoutingMatrix(t *testing.T) {
	t.Setenv("RELAY_MODEL_POLICY", "")
	t.Setenv("RELAY_SHADOW_POLICY", `{"version":1,"light":["gemini-4-neon-medium"],"standard":["gemini-4-neon-high"]}`)
	a := providerParseModels([]byte("gemini-helium-medium\ngemini-helium-high\ngemini-4-neon-medium\ngemini-4-neon-high\ngemini-4-carbon-high\ngemini-4-carbon-medium"))
	for _, tc := range []struct{ q, want string }{
		{"简单修复", "gemini-helium-medium"}, {"补充回归测试", "gemini-helium-medium"}, {"实现单模块功能", "gemini-helium-high"}, {"跨模块实现", "gemini-4-neon-high"}, {"跨文件修复竞态", "gemini-4-carbon-medium"}, {"跨模块方案设计", "gemini-4-carbon-high"}} {
		got, e := providerSelectModel(a, resolveKind("auto", tc.q), "", .8, false)
		if e != nil || got != tc.want {
			t.Fatal(tc.q, got, e)
		}
	}
	delete(a, "gemini-helium-high")
	got, e := providerSelectModel(a, "standard", "", .8, false)
	if e != nil || got != "gemini-4-neon-medium" {
		t.Fatal(got, e)
	}
}
