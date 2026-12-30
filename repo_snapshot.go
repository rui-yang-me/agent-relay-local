package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func repoSnapshot(ctx context.Context, root, dest string) (paths []string, digest string, err error) {
	sub, e := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--show-prefix").Output()
	if e != nil || strings.TrimSpace(string(sub)) != "" {
		return nil, "", fmt.Errorf("run at Git repository root")
	}
	if root == "" {
		return nil, "", fmt.Errorf("empty root")
	}
	out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-s", "-z").Output()
	if err != nil {
		return nil, "", fmt.Errorf("git ls-files: %w", err)
	}
	modePerm := map[string]os.FileMode{"100644": 0o600, "100755": 0o700}
	perms, rels, sum, total := map[string]os.FileMode{}, []string{}, sha256.New(), int64(0)
	for _, rec := range strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }) {
		meta, rel, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) < 3 || f[2] != "0" || (f[0] != "100644" && f[0] != "100755" && f[0] != "120000") {
			return nil, "", fmt.Errorf("rejected entry: %q", rec)
		}
		parts, bad := strings.Split(rel, "/"), perms[rel] != 0 || !filepath.IsLocal(filepath.FromSlash(rel)) || strings.Contains(rel, "\\")
		for _, p := range parts {
			bad = bad || p == "" || p == "." || p == ".." || strings.EqualFold(p, ".git")
		}
		if bad {
			return nil, "", fmt.Errorf("invalid or duplicate path: %s", rel)
		}
		sensitive := false
		for _, part := range parts {
			if cliIsSensitivePath([]string{part}) || part == ".ssh" || part == ".aws" || part == ".npmrc" || part == ".netrc" {
				sensitive = true
			}
		}
		if f[0] == "120000" || sensitive {
			perms[rel] = 1
			if dest != "" {
				fmt.Fprintf(os.Stderr, "skip symlink/sensitive (%s): %q\n", f[0], rel)
			}
			continue
		}
		perms[rel], rels = modePerm[f[0]], append(rels, rel)
	}
	sort.Strings(rels)
	if dest != "" {
		dest = filepath.Clean(dest)
		if err = os.MkdirAll(filepath.Dir(dest), 0o700); err == nil {
			err = os.Mkdir(dest, 0o700)
		}
		if err != nil {
			return nil, "", err
		}
		defer func() {
			if err != nil {
				_ = os.RemoveAll(dest)
			}
		}()
	}
	for _, rel := range rels {
		if err = func() (e error) {
			parts, cur, lfi := strings.Split(rel, "/"), root, os.FileInfo(nil)
			for i, p := range parts {
				cur = filepath.Join(cur, p)
				if lfi, e = os.Lstat(cur); e != nil || ctx.Err() != nil || (i < len(parts)-1 && (lfi.Mode()&os.ModeSymlink != 0 || !lfi.IsDir())) {
					return fmt.Errorf("invalid path %s: %v %v", rel, e, ctx.Err())
				}
			}
			if lfi.Mode()&os.ModeSymlink != 0 {
				fmt.Fprintf(os.Stderr, "skip symlink: %s\n", rel)
				return nil
			}
			lim := min(int64(32<<20), int64(180<<20)-total)
			if !lfi.Mode().IsRegular() || lfi.Size() < 0 || lfi.Size() > lim {
				return fmt.Errorf("invalid or oversized file: %s", rel)
			}
			f, e := os.Open(cur)
			if e != nil {
				return e
			}
			defer f.Close()
			if ffi, e := f.Stat(); e != nil || !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
				return fmt.Errorf("changed or non-regular file: %s", rel)
			}
			fh := sha256.New()
			w, dst := io.Writer(fh), (*os.File)(nil)
			if dest != "" {
				dp := filepath.Join(dest, filepath.FromSlash(rel))
				if e = os.MkdirAll(filepath.Dir(dp), 0o700); e == nil {
					dst, e = os.OpenFile(dp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perms[rel])
				}
				if e != nil {
					return e
				}
				w = io.MultiWriter(dst, fh)
			}
			n, e := io.Copy(w, io.LimitReader(f, lim+1))
			if (dst != nil && dst.Close() != nil) || e != nil || n > lim {
				return fmt.Errorf("copy %s (n=%d, lim=%d): %v", rel, n, lim, e)
			}
			total, paths = total+n, append(paths, rel)
			_, e = fmt.Fprintf(sum, "%s\x00%d\x00%x\n", rel, n, fh.Sum(nil))
			return e
		}(); err != nil {
			return nil, "", err
		}
	}
	return paths, fmt.Sprintf("%x", sum.Sum(nil)), nil
}
