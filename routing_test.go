package main

import (
	"os"
	"path/filepath"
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
		{"补充回归测试", "auto", "", .9, .9, "neon-high"},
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
