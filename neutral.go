package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const neutralMaxBytes = 1800

var (
	ansiRE  = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	zeroRE  = regexp.MustCompile(`(?i)\b(?:0|no)\s+(?:errors?|failures?|failed|exceptions?)\b|\b(?:errors?|failures?|failed)\s*[:=]\s*0\b`)
	errRE   = regexp.MustCompile(`(?i:\b(?:traceback|caused by|fatal|panic|segfault|segmentation fault|sigsegv|sigabrt|sigbus|sigfpe|core dumped|sanitizer|undefined reference|multiple definition|cannot find -l|stack overflow|out of memory|oom|aborted|unhandled\w*|assertion\b.*\bfailed|failed\s+assertion|enoent|eacces|eaddrinuse|econnrefused|etimedout|err_[a-z0-9_]+|elifecycle|exit\s+(?:code|status)\s+[1-9]\d*|non-zero|nil pointer)\b|collect2:|error\[E\d+\]|\berr!|\bgoroutine\s+\d+\s+\[running\]|\b[1-9]\d*\s+(?:errors?|failures?|failed)\b|\b(?:error|errors|fail|failed|failure|failures)\b(?:\s*[:\[!]|$)|:\d+(?::\d+)?:\s*(?:fatal\s+)?error\b)|\b[\w.$]*(?:Error|Exception)\b|^---\s*FAIL\b|^FAIL(?:ED)?\b|^E\s{2,}\S`)
	stackRE = regexp.MustCompile(`^File ".+", line \d+|^at\s+[\w.$<>:/\\-]+\([^)]*\)|^at\s+[^\s]+:\d+:\d+|^\.\.\.\s*\d+\s+more$|^#\d+\s+0x[0-9a-fA-F]+|^-->\s+[^:]+:\d+:\d+|^\d+\s*\||^[\^~]+$|^[^\s:]*[A-Za-z_/.\\-][^\s:]*:\d+(?::\d+)?:|\.(?:go|py|js|ts|java|c|cc|cpp|h|rs):\d+`)
	locRE   = regexp.MustCompile(`^File ".+", line \d+|^-->\s+[^:]+:\d+:\d+`)
	noiseRE = regexp.MustCompile(`(?i)^(?:ok|pass|passed|passing|done|complete|completed|finished|success|successful|built|compiled|downloading|downloaded|uploading|uploaded|installing|installed|fetching|resolving|unpacking|extracting|preparing|building|compiling|linking|waiting|retrying)\b|^---\s*PASS\b|^\[(?:ok|pass)\]|^[✔✓✅]|^\[[=>\s-]{3,}\]|^\d{1,3}%(?:\s|$)|^\d+/\d+$|^[\s.\-=*#_]+$`)
)

func cleanLogLine(raw string) string {
	if strings.ContainsRune(raw, '\r') {
		parts, last := strings.Split(raw, "\r"), ""
		for i := len(parts) - 1; i >= 0; i-- {
			if s := strings.TrimSpace(parts[i]); s != "" {
				last = s
				break
			}
		}
		raw = last
	}
	s := ansiRE.ReplaceAllString(raw, "")
	var b strings.Builder
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		if (r == utf8.RuneError && w == 1) || (r < 0x20 && r != '\t') || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func trimUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func packNeutral(lines []string) string {
	if j := strings.Join(lines, "\n"); len(j) <= neutralMaxBytes {
		return j
	}
	if len(lines) == 1 {
		return trimUTF8(lines[0], neutralMaxBytes)
	}
	const sep = "\n...\n"
	budget, hl, tl, hi, ti := neutralMaxBytes-len(sep), 0, 0, 0, len(lines)-1
	var head, tail []string
	for hi <= ti {
		n := len(lines[hi])
		if len(head) > 0 {
			n++
		}
		if hl+n > budget/3 {
			break
		}
		head, hl, hi = append(head, lines[hi]), hl+n, hi+1
	}
	tailMax := budget - hl
	if hl == 0 {
		tailMax = neutralMaxBytes
	}
	for ti >= hi {
		n := len(lines[ti])
		if len(tail) > 0 {
			n++
		}
		if tl+n > tailMax {
			break
		}
		tail, tl, ti = append(tail, lines[ti]), tl+n, ti-1
	}
	if len(head) == 0 && len(tail) == 0 {
		return trimUTF8(lines[len(lines)-1], neutralMaxBytes)
	}
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}
	if len(head) == 0 {
		return strings.Join(tail, "\n")
	}
	if len(tail) == 0 {
		return strings.Join(head, "\n")
	}
	return strings.Join(head, "\n") + sep + strings.Join(tail, "\n")
}

func neutralFeedback(log string) string {
	var kept []string
	var flags []uint8
	for _, raw := range strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n") {
		if cliContainsSecret(raw) {
			continue
		}
		line := cleanLogLine(raw)
		if line == "" || cliContainsSecret(line) {
			continue
		}
		var f uint8
		if errRE.MatchString(zeroRE.ReplaceAllString(line, "")) {
			f |= 1
		}
		if stackRE.MatchString(line) {
			f |= 2
		}
		if locRE.MatchString(line) {
			f |= 4
		}
		if f == 0 && noiseRE.MatchString(line) {
			continue
		}
		kept, flags = append(kept, line), append(flags, f)
	}
	mark, found := make([]bool, len(kept)), false
	for i, f := range flags {
		if f&1 != 0 {
			found, mark[i] = true, true
			if i > 0 {
				mark[i-1] = true
			}
			if i+1 < len(kept) {
				mark[i+1] = true
			}
		} else if f&2 != 0 {
			found, mark[i] = true, true
			if f&4 != 0 && i+1 < len(kept) {
				mark[i+1] = true
			}
		}
	}
	seen, out := make(map[string]bool), []string(nil)
	if found {
		for i, l := range kept {
			if mark[i] && !seen[l] {
				seen[l], out = true, append(out, l)
			}
		}
		return packNeutral(out)
	}
	for i, used := len(kept)-1, 0; i >= 0; i-- {
		l := kept[i]
		if seen[l] {
			continue
		}
		n := len(l)
		if used > 0 {
			n++
		}
		if used+n > neutralMaxBytes {
			if used == 0 {
				out = append(out, trimUTF8(l, neutralMaxBytes))
			}
			break
		}
		seen[l], out, used = true, append(out, l), used+n
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return strings.Join(out, "\n")
}
