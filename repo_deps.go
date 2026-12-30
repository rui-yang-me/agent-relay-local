package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func repoGoProxy(dir, cache string) (map[string]string, error) {
	sumPath := filepath.Join(dir, "go.sum")
	if fi, err := os.Lstat(sumPath); os.IsNotExist(err) {
		return map[string]string{}, nil
	} else if err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid go.sum: %s", sumPath)
	}
	data, err := os.ReadFile(sumPath)
	if err != nil {
		return nil, err
	}
	seen := map[[2]string]uint8{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		} else if len(f) != 3 {
			return nil, fmt.Errorf("invalid go.sum line: %q", line)
		}
		ver, bit := f[1], uint8(2)
		if v, ok := strings.CutSuffix(ver, "/go.mod"); ok {
			ver, bit = v, 1
		}
		em, ok1 := escapePart(f[0], true)
		ev, ok2 := escapePart(ver, false)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("invalid module or version: %s %s", f[0], ver)
		}
		seen[[2]string{em, ev}] |= bit
	}
	out, base, baseReal := map[string]string{}, filepath.Join(cache, "cache", "download"), ""
	for d, mask := range seen {
		if mask != 3 {
			continue
		}
		if baseReal == "" {
			if baseReal, err = filepath.EvalSymlinks(base); err != nil {
				return nil, err
			}
		}
		for _, ext := range []string{".info", ".mod", ".zip"} {
			rel := path.Join(d[0], "@v", d[1]+ext)
			src := filepath.Join(base, filepath.FromSlash(rel))
			if fi, err := os.Lstat(src); err != nil {
				return nil, err
			} else if !fi.Mode().IsRegular() {
				return nil, fmt.Errorf("non-regular file: %s", src)
			}
			if realSrc, err := filepath.EvalSymlinks(src); err != nil || realSrc != filepath.Join(baseReal, filepath.FromSlash(rel)) {
				return nil, fmt.Errorf("invalid path: %s", src)
			}
			out[path.Join("proxy", rel)] = src
		}
	}
	return out, nil
}

func escapePart(s string, allowSlash bool) (string, bool) {
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	var b strings.Builder
	for _, c := range []byte(s) {
		if c <= 0x20 || c >= 0x7f || c == '\\' || c == ':' || c == '!' || c == '@' || (!allowSlash && c == '/') {
			return "", false
		}
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String(), true
}
