package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	sysctlPath    = "/usr/sbin/sysctl"
	sysctlKey     = "kern.memorystatus_vm_pressure_level"
	sysctlTimeout = 500 * time.Millisecond
)

func memoryPressure() bool {
	return checkMemoryPressure(runtime.GOOS, readProcMeminfo, readDarwinPressure)
}

func checkMemoryPressure(goos string, linuxReader, darwinReader func() (string, error)) bool {
	switch goos {
	case "linux":
		data, err := linuxReader()
		if err != nil {
			return false
		}
		return parseMeminfo(data)
	case "darwin":
		out, err := darwinReader()
		if err != nil {
			return false
		}
		return parseDarwinPressureLevel(out)
	default:
		return false
	}
}

func readProcMeminfo() (string, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf [4096]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	return string(buf[:n]), nil
}

func readDarwinPressure() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sysctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sysctlPath, "-n", sysctlKey)
	cmd.WaitDelay = 50 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func parseMeminfo(data string) bool {
	var total, avail uint64
	var hasTotal, hasAvail bool
	for len(data) > 0 {
		line, rest, _ := strings.Cut(data, "\n")
		data = rest
		if !hasTotal && strings.HasPrefix(line, "MemTotal:") {
			if v, ok := parseMeminfoValue(line[len("MemTotal:"):]); ok {
				total, hasTotal = v, true
			}
		} else if !hasAvail && strings.HasPrefix(line, "MemAvailable:") {
			if v, ok := parseMeminfoValue(line[len("MemAvailable:"):]); ok {
				avail, hasAvail = v, true
			}
		}
		if hasTotal && hasAvail {
			break
		}
	}
	if !hasTotal || !hasAvail || total == 0 {
		return false
	}
	q := total / 10
	if avail != q {
		return avail < q
	}
	return total%10 != 0
}

func parseMeminfoValue(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	num := s
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		num = s[:i]
		unit := strings.TrimSpace(s[i+1:])
		if unit != "" && unit != "kB" {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(num, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseDarwinPressureLevel(out string) bool {
	v, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return false
	}
	return v == 2 || v == 4
}
