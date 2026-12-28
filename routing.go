package main

import "strings"

const conserveAt = 0.25

func validKind(k string) bool {
	switch k {
	case "auto", "light", "standard", "design", "complex":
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
	case has("并发", "竞态", "死锁", "时序", "状态机", "跨文件", "跨模块实现", "根因", "故障恢复", "复杂实现", "race condition", "deadlock", "concurrency", "concurrent", "state machine", "cross-file", "root cause"):
		return "complex"
	case has("架构", "方案取舍", "跨模块", "设计一个", "architecture", "trade-off", "tradeoff", "cross-module"):
		return "design"
	case has("修复", "实现", "回归", "编写测试", "审查", "review", "implement", "regression", "bugfix"):
		return "standard"
	case has("整理", "摘要", "总结", "归纳", "文档核对", "核对文档", "检索", "summarize", "summarise", "summarization", "proofread"):
		return "light"
	}
	return "standard"
}
