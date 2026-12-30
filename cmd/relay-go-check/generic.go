package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Keep test evidence separate from build output. Only explicit stage exit
// codes are eligible for repair. Never interpret workflow text as shell.
func generic(raw string) error {
	var steps [][]string
	if json.Unmarshal([]byte(raw), &steps) != nil || len(steps) != 2 {
		return fmt.Errorf("invalid stages")
	}
	if err := os.Chdir("/work/src/src"); err != nil {
		return err
	}
	for i, args := range steps {
		if len(args) == 0 {
			return fmt.Errorf("missing stage")
		}
		bin := args[0]
		if !strings.Contains(bin, "/") {
			bin = ""
			for _, dir := range []string{"/go/bin/", "/usr/local/bin/", "/usr/bin/", "/bin/"} {
				if fi, e := os.Stat(dir + args[0]); e == nil && fi.Mode().IsRegular() {
					bin = dir + args[0]
					break
				}
			}
		}
		if bin == "" {
			return fmt.Errorf("tool unavailable")
		}
		cmd := exec.Command(bin, args[1:]...)
		cmd.Env = []string{"PATH=/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/work", "TMPDIR=/tmp", "GOCACHE=/work/cache", "GOPATH=/work/gopath", "GOTOOLCHAIN=local", "GOENV=off", "GOPROXY=off", "GOSUMDB=off", "GOMAXPROCS=2", "CGO_ENABLED=0", "npm_config_offline=true", "PIP_NO_INDEX=1", "CARGO_NET_OFFLINE=true", "CI=true"}
		var log boundedLog
		cmd.Stdout = &log
		cmd.Stderr = &log
		err := cmd.Run()
		if log.excess {
			return fmt.Errorf("stage output exceeded limit")
		}
		out := log.buf.Bytes()
		if err != nil {
			if x, ok := err.(*exec.ExitError); !ok || x.ExitCode() < 1 || x.ExitCode() >= 125 {
				return fmt.Errorf("stage unavailable or interrupted")
			}
			os.Stdout.Write(out)
			os.Exit(42 + i)
		}
		if i == 1 {
			os.Stdout.Write(out)
		}
	}
	return nil
}

type boundedLog struct {
	buf    bytes.Buffer
	excess bool
}

func (b *boundedLog) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 32768 {
		b.excess = true
		return len(p), nil
	}
	return b.buf.Write(p)
}
