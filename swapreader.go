package main

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

var pageHeader = regexp.MustCompile("(?m)^Mach Virtual Memory Statistics: +[(]page size of ([0-9]+) bytes[)]$")
var swapLine = regexp.MustCompile("(?m)^Swapouts:[ \t]+([0-9]+)[.]?$")

func parseSwapOut(s string) (uint64, bool) {
	p, o := pageHeader.FindAllStringSubmatch(s, 2), swapLine.FindAllStringSubmatch(s, 2)
	if len(p) != 1 || len(o) != 1 {
		return 0, false
	}
	size, e := strconv.ParseUint(p[0][1], 10, 64)
	n, err := strconv.ParseUint(o[0][1], 10, 64)
	if e != nil || err != nil || size < 4096 || size > 65536 || size&(size-1) != 0 || n > ^uint64(0)/size {
		return 0, false
	}
	return n * size, true
}
func readSwapOut() (uint64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), sysctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/vm_stat")
	cmd.WaitDelay = 50 * time.Millisecond
	raw, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	return parseSwapOut(string(raw))
}
