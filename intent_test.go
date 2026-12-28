package main

import "testing"

func TestParsePolicyIntentValid(t *testing.T) {
	cases := []struct {
		in      string
		action  string
		mode    string
		maximum int
		carbon  int
	}{
		{"尽可能并行开发", "set", "performance", 0, 0},
		{"今天赶时间，速度优先", "set", "performance", 0, 0},
		{"  今天赶时间 ， 速度优先 ！ ", "set", "performance", 0, 0},
		{"省着点额度", "set", "economy", 0, 0},
		{"我准备休息了，后台慢慢跑", "set", "background", 0, 0},
		{"自动模式", "set", "auto", 0, 0},
		{"最多同时跑6个", "set", "", 6, 0},
		{"最多同时跑八个任务", "set", "", 8, 0},
		{"Carbon最多同时跑两个", "set", "", 0, 2},
		{"  CARBON 最多同时跑 １ 个。", "set", "", 0, 1},
		{"暂停新任务，正在运行的继续", "pause", "", 0, 0},
		{"恢复自动调度", "reset", "", 0, 0},
		{"恢复派发", "resume", "", 0, 0},
		{"查看策略.", "status", "", 0, 0},
	}
	for _, tc := range cases {
		act, mode, maxN, carb, err := parsePolicyIntent(tc.in)
		if err != nil {
			t.Fatalf("parsePolicyIntent(%q) unexpected err: %v", tc.in, err)
		}
		if act != tc.action || mode != tc.mode || maxN != tc.maximum || carb != tc.carbon {
			t.Fatalf("parsePolicyIntent(%q) = (%q,%q,%d,%d), want (%q,%q,%d,%d)",
				tc.in, act, mode, maxN, carb, tc.action, tc.mode, tc.maximum, tc.carbon)
		}
	}
}

func TestParsePolicyIntentDigits(t *testing.T) {
	tokens := []struct {
		s string
		n int
	}{
		{"1", 1}, {"一", 1}, {"2", 2}, {"二", 2}, {"两", 2},
		{"3", 3}, {"三", 3}, {"4", 4}, {"四", 4}, {"5", 5},
		{"五", 5}, {"6", 6}, {"六", 6}, {"7", 7}, {"七", 7},
		{"8", 8}, {"八", 8},
	}
	for _, tk := range tokens {
		act, mode, maxN, carb, err := parsePolicyIntent("最多同时跑" + tk.s + "个")
		if err != nil || act != "set" || mode != "" || maxN != tk.n || carb != 0 {
			t.Fatalf("max token %q => (%q,%q,%d,%d,%v)", tk.s, act, mode, maxN, carb, err)
		}
		act, mode, maxN, carb, err = parsePolicyIntent("Carbon最多同时跑" + tk.s + "个")
		if err != nil || act != "set" || mode != "" || maxN != 0 || carb != tk.n {
			t.Fatalf("carbon token %q => (%q,%q,%d,%d,%v)", tk.s, act, mode, maxN, carb, err)
		}
	}
}

func TestParsePolicyIntentReject(t *testing.T) {
	bad := []string{
		"", "   ", "，。！？",
		"不要省着点额度", "别暂停新任务", "不是速度优先", "不要恢复派发",
		"帮我尽可能并行开发吧", "今天赶时间，速度优先，谢谢", "查看策略一下",
		"全局暂停派发", "所有项目尽可能并行开发", "全部恢复派发", "全局最多同时跑6个",
		"速度优先，最多同时跑6个", "最多同时跑6个，Carbon最多同时跑两个", "恢复派发并查看策略",
		"最多同时跑0个", "最多同时跑9个", "最多同时跑10个", "最多同时跑-2个",
		"最多同时跑1.5个", "最多同时跑.5个", "Carbon最多同时跑零个", "Carbon最多同时跑九个",
		"跑快点", "停一下", "继续", "看看",
	}
	for _, in := range bad {
		act, mode, maxN, carb, err := parsePolicyIntent(in)
		if err == nil || act != "" || mode != "" || maxN != 0 || carb != 0 {
			t.Fatalf("parsePolicyIntent(%q) = (%q,%q,%d,%d,%v), want error",
				in, act, mode, maxN, carb, err)
		}
	}
}
