// relay-go-check runs only in the disposable offline Linux container.
package main

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func main() {
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func check() error {
	if err := os.Mkdir("/work/src", 0700); err != nil {
		return err
	}
	if err := os.Chdir("/work/src"); err != nil {
		return err
	}
	repo := len(os.Args) > 1
	limit := int64(2 << 20)
	if repo {
		limit = 512 << 20
	}
	tr := tar.NewReader(io.LimitReader(os.Stdin, limit))
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if h.Typeflag != tar.TypeReg || !filepath.IsLocal(h.Name) || filepath.Clean(h.Name) != h.Name || (repo && !(strings.HasPrefix(h.Name, "src/") || strings.HasPrefix(h.Name, "proxy/") || strings.HasPrefix(h.Name, "npm/"))) || !repo && !(h.Name == "go.mod" || strings.HasSuffix(h.Name, ".go")) {
			return fmt.Errorf("invalid source")
		}
		if err := os.MkdirAll(filepath.Dir(h.Name), 0700); err != nil {
			return err
		}
		f, e := os.OpenFile(h.Name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = io.Copy(f, tr)
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	if repo {
		if len(os.Args) == 3 && os.Args[1] == "verify" {
			return generic(os.Args[2])
		}
		return runRepo(os.Args[1:])
	}
	c := exec.Command("/go/bin/go", "test", "-mod=readonly", "-count=1", "-timeout=25s", "-v", "./...")
	c.Env = []string{"HOME=/work", "GOCACHE=/work/cache", "GOPATH=/work/gopath", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOENV=off", "CGO_ENABLED=0", "GOMAXPROCS=2", "TMPDIR=/work", "PATH=/go/bin"}
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func runRepo(a []string) error {
	if len(a) < 2 {
		return fmt.Errorf("missing check")
	}
	if err := os.Chdir("/work/src/src"); err != nil {
		return err
	}
	env := []string{"HOME=/work", "GOCACHE=/work/cache", "GOPATH=/work/gopath", "GOPROXY=file:///work/src/proxy", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOENV=off", "CGO_ENABLED=0", "GOMAXPROCS=3", "TMPDIR=/work", "PATH=/go/bin:/usr/local/bin:/usr/bin:/bin", "npm_config_cache=/work/src/npm", "npm_config_offline=true", "npm_config_ignore_scripts=true", "npm_config_userconfig=/dev/null"}
	run := func(bin string, args ...string) error {
		c := exec.Command(bin, args...)
		c.Env = env
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		return c.Run()
	}
	switch a[0] {
	case "go":
		if len(a) != 3 || !strings.HasPrefix(a[1], "./") || !filepath.IsLocal(a[1]) || !regexp.MustCompile(`^Test[[:alnum:]_]+(\|Test[[:alnum:]_]+)*$`).MatchString(a[2]) {
			return fmt.Errorf("invalid go args")
		}
		return run("/go/bin/go", "test", "-mod=readonly", "-count=1", "-v", "-timeout=6m", "-run", "^("+a[2]+")$", a[1])
	case "node":
		if _, e := os.Stat("package-lock.json"); e == nil {
			if err := run("/usr/local/bin/npm", "ci", "--offline", "--ignore-scripts", "--no-fund", "--no-audit"); err != nil {
				return err
			}
		} else if _, e = os.Stat("package.json"); e == nil {
			return fmt.Errorf("package-lock.json required")
		}
		for _, p := range a[1:] {
			if !filepath.IsLocal(p) || !strings.HasSuffix(p, ".js") {
				return fmt.Errorf("bad js file")
			}
			if err := run("/usr/local/bin/node", "--check", "./"+p); err != nil {
				return err
			}
			if strings.HasSuffix(p, ".test.js") {
				if err := run("/usr/local/bin/node", "--test", "./"+p); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return fmt.Errorf("unknown check")
}
