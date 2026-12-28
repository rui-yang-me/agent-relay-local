package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func validGroup(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	n := 0
	for i, r := range name {
		n++
		if n > 64 {
			return false
		}
		if i == 0 {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return false
			}
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func identifyProject(workspace, alias string) (string, error) {
	if alias != "" {
		if !validGroup(alias) {
			return "", fmt.Errorf("invalid alias: %q", alias)
		}
		return "alias:" + alias, nil
	}
	if strings.TrimSpace(workspace) == "" {
		return "", errors.New("empty workspace")
	}
	canonWS, err := canonicalPath(workspace)
	if err != nil {
		return "", err
	}
	if commonDir, ok := gitCommonDir(canonWS); ok {
		return "git:" + shortSHA256(commonDir), nil
	}
	return "dir:" + shortSHA256(canonWS), nil
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs), nil
}

func gitCommonDir(workspace string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", workspace, "rev-parse", "--path-format=absolute", "--git-common-dir")
	cmd.Env = cleanGitEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	dir := strings.TrimRight(string(out), "\r\n")
	if dir == "" {
		return "", false
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(workspace, dir)
	}
	canon, err := canonicalPath(dir)
	if err != nil {
		return "", false
	}
	return canon, true
}

func cleanGitEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func shortSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}
