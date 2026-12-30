package main

import "strings"

const conserveAt = 0.25

func validKind(k string) bool {
	switch k {
	case "auto", "light", "standard", "multi", "design", "complex":
		return true
	}
	return false
}

// Resolve before attaching files so a keyword in sample code cannot select a model.
func resolveKind(kind, prompt string) string {
	if kind != "" && kind != "auto" {
		return kind
	}
	prompt = strings.ToLower(prompt)
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(prompt, word) {
				return true
			}
		}
		return false
	}
	switch {
	case has("架构设计", "架构方案", "方案设计", "设计方案", "系统设计", "architecture design", "system design", "design the architecture"):
		return "design"
	case has("并发", "竞态", "死锁", "时序", "状态机", "根因", "故障恢复", "复杂实现", "race condition", "deadlock", "concurrency", "concurrent", "state machine", "root cause"):
		return "complex"
	case has("跨模块设计", "跨模块拆分", "架构", "方案取舍", "设计一个", "architecture", "trade-off", "tradeoff"):
		return "design"
	case has("跨文件", "跨模块", "跨页面", "cross-module", "cross-file", "multi-module"):
		return "multi"
	case has("简单修复", "小修复", "补充测试", "补充回归", "补测试", "补表单测试", "补充用例", "枚举字段", "simple fix", "add tests", "add regression tests"):
		return "light"
	case has("系统方案"):
		return "design"
	case has("修复", "实现", "回归", "编写测试", "审查", "review", "implement", "regression", "bugfix"):
		return "standard"
	case has("整理", "摘要", "总结", "归纳", "文档核对", "核对文档", "检索", "summarize", "summarise", "summarization", "proofread"):
		return "light"
	}
	return "standard"
}

// Both short benchmark prompts fit in 1 KiB. Don't extrapolate to code delivery.
func smallCheck(r Request) bool {
	if len(r.Prompt) > 1024 || len(r.Targets) != 0 || len(r.Claims) != 0 || r.Continue != "" {
		return false
	}
	switch r.Format {
	case "json":
		return true
	case "", "text":
		q := strings.ToLower(strings.TrimSpace(r.Prompt))
		return strings.HasPrefix(q, "review ") || strings.HasPrefix(q, "审查") || strings.HasPrefix(q, "only return a json ") || strings.HasPrefix(q, "只返回json") || strings.HasPrefix(q, "只返回 json")
	}
	return false
}
