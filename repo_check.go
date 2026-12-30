package main

import (
	"archive/tar"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Only relay integrity-addressed content. Never expose .npmrc, registry headers or cache indices.
func repoNpm(dir, cache string) (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Integrity string
			Optional  bool
		}
	}
	if json.Unmarshal(b, &lock) != nil || len(lock.Packages) == 0 {
		return nil, errors.New("need npm lockfile v2/v3")
	}
	for name, p := range lock.Packages {
		if name == "" {
			continue
		}
		h, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Integrity, "sha512-"))
		if err != nil || len(h) != 64 || !strings.HasPrefix(p.Integrity, "sha512-") {
			return nil, errors.New("missing npm sha512 integrity")
		}
		k := hex.EncodeToString(h)
		rel := filepath.Join("_cacache/content-v2/sha512", k[:2], k[2:4], k[4:])
		path := filepath.Join(cache, rel)
		f, e := os.Open(path)
		if e != nil {
			if p.Optional && os.IsNotExist(e) {
				continue
			}
			return nil, e
		}
		dig := sha512.New()
		_, e = io.Copy(dig, io.LimitReader(f, 128<<20))
		f.Close()
		if e != nil || hex.EncodeToString(dig.Sum(nil)) != k {
			return nil, errors.New("invalid npm cache object")
		}
		m["npm/"+rel] = path
	}
	return m, nil
}
func repoCheck(ctx context.Context, image, dir string, files []string, deps map[string]string, args []string) (string, bool, error) {
	tmp, e := os.CreateTemp("", "relay-bundle-*")
	if e != nil {
		return "", false, e
	}
	defer tmp.Close()
	os.Remove(tmp.Name())
	tw := tar.NewWriter(tmp)
	var size int64
	add := func(name, path string) error {
		if !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return errors.New("unsafe bundle path")
		}
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		size += info.Size() + 1024
		if !info.Mode().IsRegular() || size > 500<<20 {
			return fmt.Errorf("invalid bundle size/type: %s", name)
		}
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		if e = tw.WriteHeader(&tar.Header{Name: name, Size: info.Size(), Mode: 0600}); e != nil {
			return e
		}
		_, e = io.Copy(tw, f)
		return e
	}
	for _, p := range files {
		if e = add("src/"+p, filepath.Join(dir, p)); e != nil {
			return "", false, e
		}
	}
	for p, f := range deps {
		if e = add(p, f); e != nil {
			return "", false, e
		}
	}
	if e = tw.Close(); e != nil {
		return "", false, e
	}
	if _, e = tmp.Seek(0, 0); e != nil {
		return "", false, e
	}
	return isoRun(ctx, image, tmp, args)
}
