package main

import (
	"errors"
	"strings"
	"unicode"
)

var errInvalidPolicyIntent = errors.New("invalid policy intent")

type policyIntent struct {
	action string
	mode   string
}

var exactPolicyIntents = map[string]policyIntent{
	"尽可能并行开发":      {"set", "performance"},
	"今天赶时间速度优先":    {"set", "performance"},
	"速度优先":         {"set", "performance"},
	"性能优先":         {"set", "performance"},
	"性能模式":         {"set", "performance"},
	"省着点额度":        {"set", "economy"},
	"节省额度":         {"set", "economy"},
	"经济模式":         {"set", "economy"},
	"我准备休息了后台慢慢跑":  {"set", "background"},
	"后台慢慢跑":        {"set", "background"},
	"后台模式":         {"set", "background"},
	"自动模式":         {"set", "auto"},
	"切换自动模式":       {"set", "auto"},
	"切回自动模式":       {"set", "auto"},
	"暂停新任务正在运行的继续": {"pause", ""},
	"暂停新任务":        {"pause", ""},
	"暂停派发":         {"pause", ""},
	"恢复派发":         {"resume", ""},
	"恢复新任务":        {"resume", ""},
	"继续派发":         {"resume", ""},
	"恢复自动调度":       {"reset", ""},
	"恢复默认策略":       {"reset", ""},
	"重置策略":         {"reset", ""},
	"查看策略":         {"status", ""},
	"查看当前策略":       {"status", ""},
	"当前策略":         {"status", ""},
	"策略状态":         {"status", ""},
}

type capPattern struct {
	prefix   string
	suffix   string
	isCarbon bool
}

var capPatterns = []capPattern{
	{"最多同时跑", "个", false},
	{"最多同时跑", "个任务", false},
	{"同时最多跑", "个", false},
	{"最多并行", "个", false},
	{"最大并发", "", false},
	{"最大并发", "个", false},
	{"carbon最多同时跑", "个", true},
	{"carbon最多同时跑", "个任务", true},
	{"carbon同时最多跑", "个", true},
	{"carbon最多并行", "个", true},
	{"carbon最大并发", "", true},
	{"carbon最大并发", "个", true},
}

var intentDigits = map[string]int{
	"1": 1, "一": 1, "１": 1,
	"2": 2, "二": 2, "两": 2, "兩": 2, "２": 2,
	"3": 3, "三": 3, "３": 3,
	"4": 4, "四": 4, "４": 4,
	"5": 5, "五": 5, "５": 5,
	"6": 6, "六": 6, "６": 6,
	"7": 7, "七": 7, "７": 7,
	"8": 8, "八": 8, "８": 8,
}

func normalizePolicyText(text string) string {
	rs := []rune(text)
	var b strings.Builder
	b.Grow(len(text))
	for i, r := range rs {
		if unicode.IsSpace(r) || strings.ContainsRune("，。、；：！？“”‘’（）()【】《》,!?;:'\"…", r) {
			continue
		}
		if r == '.' && (i+1 >= len(rs) || !unicode.IsDigit(rs[i+1])) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func parsePolicyIntent(text string) (action, mode string, maximum, carbon int, err error) {
	norm := normalizePolicyText(text)
	if norm == "" {
		return "", "", 0, 0, errInvalidPolicyIntent
	}
	if intent, ok := exactPolicyIntents[norm]; ok {
		return intent.action, intent.mode, 0, 0, nil
	}
	for _, p := range capPatterns {
		if len(norm) <= len(p.prefix)+len(p.suffix) || !strings.HasPrefix(norm, p.prefix) || !strings.HasSuffix(norm, p.suffix) {
			continue
		}
		n, ok := intentDigits[norm[len(p.prefix):len(norm)-len(p.suffix)]]
		if !ok {
			continue
		}
		if p.isCarbon {
			return "set", "", 0, n, nil
		}
		return "set", "", n, 0, nil
	}
	return "", "", 0, 0, errInvalidPolicyIntent
}
