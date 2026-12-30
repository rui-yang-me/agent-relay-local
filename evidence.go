package main

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

type repoEvidence struct {
	Round      int
	Owners     []int
	Stage      string
	Outcome    string
	Reason     string
	DurationMS int64
}

var (
	evidenceStages = map[string]bool{
		"baseline": true,
		"generate": true,
		"apply":    true,
		"check":    true,
		"accept":   true,
	}
	evidenceOutcomes = map[string]bool{
		"pass":    true,
		"fail":    true,
		"pending": true,
	}
	evidenceReasons = map[string]bool{
		"":        true,
		"compile": true,
		"test":    true,
		"scope":   true,
		"invalid": true,
		"infra":   true,
		"review":  true,
		"empty":   true,
	}
	goCompileColRe  = regexp.MustCompile(`^((?:[A-Za-z]:)?[^\s:]+\.go):\d+:\d+:\s`)
	goCompileLineRe = regexp.MustCompile(`^((?:[A-Za-z]:)?[^\s:]+\.go):\d+:\s`)
	goTestFailRe    = regexp.MustCompile(`^\s*---\s+FAIL:\s+\S+`)
	noRepairEnRe    = regexp.MustCompile(`(?i)(?:` + strings.Join([]string{
		`\b(?:sign|signing|codesign|code[- ]sign|cosign|sigstore|notariz\w*|gpg|pgp|kms|hsm|pkcs\d*|x\.?509)\b`,
		`\b(?:digital|cryptographic)\s+signature\b`,
		`\b(?:credential|credentials|secret|secrets|password|passwd|passphrase|keychain|keystore|certificate|certificates|oauth|jwt|bearer|token|tokens)\b`,
		`\b(?:private|secret|signing|api|access|ssh|master|root)[- _]?keys?\b`,
		`\b(?:permission|permissions|privilege|privileges|privileged|rbac|acl|iam|sudo|sudoers|chmod|chown|setuid|auth|authn|authz|authorize|authorization|entitlement|entitlements)\b`,
		`\b(?:access[- ]control|root[- ]access|admin[- ]access|grant[- ]access|revoke[- ]access|privilege[- ]escalation|role[- ]?binding|clusterrole)\b`,
		`\b(?:deploy|deploying|deployed|deployment|deployments|redeploy|undeploy|release|publish|publishing|rollout|rollback|canary|blue[- ]green|cutover|go[- ]?live)\b`,
		`\b(?:kubectl|helm|terraform|ansible|pulumi|k8s|kubernetes|ci/cd)\b`,
		`\b(?:docker|git)\s+push\b`,
		`\b(?:hardware|firmware|bootloader|bios|uefi|bmc|ipmi|jtag|uart|gpio|i2c|spi|usb|pcie|fpga|mcu|microcontroller|arduino|raspberry\s*pi|oscilloscope|multimeter|solder\w*|actuator|motor|robot|drone|datacenter|data\s+center|hands[- ]on|on[- ]?site)\b`,
		`\b(?:bare[- ]?metal|physical\s+(?:device|machine|host|server|access|hardware|port|cable)|serial\s+(?:port|console|cable|device)|power[- ]?cycle|plug[- ]in|unplug|wiring|dev\s+board|embedded\s+board|device\s+driver|kernel\s+module|modprobe|insmod|fdisk|mkfs|umount)\b`,
		`\bflash(?:ing)?\s+(?:firmware|rom|chip|board|device|bios|bootloader|nand|nor|mcu)\b`,
		`\b(?:prod|production|failover|devops|gitops|secops|sre|on[- ]?call|pagerduty|runbook)\b`,
		`\blive\s+(?:env|environment|cluster|db|database|server|traffic|site|system|service|data|deployment)\b`,
		`\b(?:restart|reboot|shutdown|drain)\s+(?:service|server|host|machine|cluster|node|db|database|prod|production)\b`,
		`\b(?:drop\s+(?:table|database)|truncate\s+table)\b`,
	}, "|") + `)`)
	noRepairZh = []string{
		"签名", "凭据", "凭证", "密钥", "秘钥", "私钥", "证书", "口令", "密码", "令牌", "密钥库",
		"权限", "授权", "鉴权", "提权", "越权", "访问控制", "管理员", "超级用户", "防火墙",
		"部署", "发布", "上线", "回滚", "灰度", "金丝雀", "蓝绿", "推包", "推送镜像", "集群", "扩缩容", "切流",
		"硬件", "实操", "物理机", "宿主机", "裸金属", "外设", "烧录", "刷机", "固件", "串口", "接线", "插拔", "拔插", "上电", "断电", "焊接", "示波器", "万用表", "传感器", "单片机", "开发板", "树莓派", "机房", "机柜", "硬件设备", "物理设备", "实机", "上板", "刷机", "操作设备", "设备操作",
		"生产", "线上", "现网", "正式环境", "运维", "割接", "停服", "重启服务", "重启机器", "删库", "清库",
	}
)

func (e repoEvidence) emit(w io.Writer) {
	if w == nil || e.Round < 0 || e.DurationMS < 0 {
		return
	}
	if !evidenceStages[e.Stage] || !evidenceOutcomes[e.Outcome] || !evidenceReasons[e.Reason] {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "evidence %s\n", b)
}

func repoFailClass(log string) string {
	var compile, goLineErr, testFail, sawRun bool
	for _, raw := range strings.Split(log, "\n") {
		line := strings.TrimRight(raw, "\r")
		switch {
		case (strings.HasPrefix(line, "FAIL\t") || strings.HasPrefix(line, "FAIL ")) && strings.HasSuffix(line, "[build failed]"):
			compile = true
		case strings.Contains(line, "import cycle not allowed") || goCompileColRe.MatchString(line):
			compile = true
		case goTestFailRe.MatchString(line):
			testFail = true
		case strings.HasPrefix(line, "=== RUN"):
			sawRun = true
		case sawRun && strings.HasPrefix(line, "panic:"):
			testFail = true
		case line == "FAIL":
			testFail = true
		case (strings.HasPrefix(line, "FAIL\t") || strings.HasPrefix(line, "FAIL ")) && !strings.HasSuffix(line, "[setup failed]"):
			testFail = true
		case goCompileLineRe.MatchString(line):
			goLineErr = true
		}
	}
	if compile {
		return "compile"
	}
	if testFail {
		return "test"
	}
	if goLineErr {
		return "compile"
	}
	return "infra"
}

func canRepairRepo(task string) bool {
	if strings.TrimSpace(task) == "" {
		return false
	}
	if noRepairEnRe.MatchString(task) {
		return false
	}
	zh := strings.NewReplacer("函数签名", "", "方法签名", "", "类型签名", "").Replace(task)
	for _, kw := range noRepairZh {
		if strings.Contains(zh, kw) {
			return false
		}
	}
	return true
}
