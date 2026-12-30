package main

import (
	"encoding/json"
	"path"
	"sort"
	"strings"
)

var safeTargets = map[string]bool{"test": true, "tests": true, "check": true, "build": true, "lint": true, "vet": true, "fmt": true, "format": true, "verify": true, "typecheck": true, "compile": true, "all": true, "test:unit": true, "test:integration": true}

func discoverChecks(files map[string]string) []string {
	norm := make(map[string]string, len(files))
	for p, body := range files {
		if c := path.Clean(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")); c != "" && c != "." && c != ".." && !strings.HasPrefix(c, "/") && !strings.HasPrefix(c, "../") {
			norm[c] = body
		}
	}
	seen, out := map[string]bool{}, []string{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s], out = true, append(out, s)
		}
	}
	wrap := func(dir, name string) string {
		if dir != "." {
			if _, ok := norm[path.Join(dir, name)]; ok {
				return "./" + path.Join(dir, name)
			}
		}
		if _, ok := norm[name]; ok {
			return "./" + name
		}
		return name
	}
	for p, body := range norm {
		dir, base, lower := path.Dir(p), path.Base(p), strings.ToLower(body)
		if (strings.HasPrefix(p, ".github/workflows/") && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml"))) || p == ".gitlab-ci.yml" || p == ".gitlab-ci.yaml" {
			parseCI(body, strings.HasPrefix(p, ".github/workflows/"), add)
			continue
		}
		if dir != "." && !isSafeDir(dir) {
			continue
		}
		switch base {
		case "package.json":
			var pkg struct {
				Manager string            `json:"packageManager"`
				Scripts map[string]string `json:"scripts"`
			}
			if json.Unmarshal([]byte(body), &pkg) == nil {
				manager, _, _ := strings.Cut(pkg.Manager, "@")
				if manager == "" {
					manager = "npm"
				}
				if !inSet(manager, "npm", "yarn", "pnpm", "bun") {
					continue
				}
				prefix := manager + " "
				if dir != "." {
					if manager == "npm" {
						prefix += "--prefix " + dir + " "
					} else {
						prefix += "--cwd " + dir + " "
					}
				}
				for k, v := range pkg.Scripts {
					if safeTargets[k] && !strings.Contains(v, "no test specified") {
						add(prefix + pick(k == "test", "test", "run "+k))
					}
				}
			}
		case "Makefile", "makefile", "GNUmakefile":
			for _, ln := range strings.Split(body, "\n") {
				if ln == "" || ln[0] == ' ' || ln[0] == '\t' || ln[0] == '#' || ln[0] == '.' {
					continue
				}
				if i := strings.IndexByte(ln, ':'); i > 0 && (i+1 >= len(ln) || ln[i+1] != '=') && !strings.Contains(ln[:i], "=") {
					for _, t := range strings.Fields(ln[:i]) {
						if safeTargets[t] {
							add(pick(dir == ".", "make "+t, "make -C "+dir+" "+t))
						}
					}
				}
			}
		case "go.mod":
			pre := pick(dir == ".", "go ", "go -C "+dir+" ")
			add(pre + "test ./...")
			add(pre + "vet ./...")
			add(pre + "build ./...")
		case "pytest.ini", "conftest.py":
			add("pytest")
		case "pyproject.toml", "setup.cfg", "tox.ini":
			if strings.Contains(lower, "pytest") {
				add("pytest")
			}
		case "pom.xml":
			m := wrap(dir, "mvnw")
			if m == "mvnw" {
				m = "mvn"
			}
			add(pick(dir == ".", m+" test", m+" -f "+p+" test"))
		case "build.gradle", "build.gradle.kts":
			g := wrap(dir, "gradlew")
			if g == "gradlew" {
				g = "gradle"
			}
			add(pick(dir == ".", g+" test", g+" -p "+dir+" test"))
		case "Cargo.toml":
			add(pick(dir == ".", "cargo test", "cargo test --manifest-path "+p))
			add(pick(dir == ".", "cargo build", "cargo build --manifest-path "+p))
		case "CMakeLists.txt":
			b := pick(dir == ".", "build", dir+"/build")
			add("cmake -S " + dir + " -B " + b)
			add("cmake --build " + b)
			if strings.Contains(lower, "enable_testing") || strings.Contains(lower, "add_test") {
				add("ctest --test-dir " + b + " --output-on-failure")
			}
		default:
			if strings.HasSuffix(base, ".py") && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")) {
				if strings.Contains(body, "import unittest") {
					add("python3 -m unittest discover")
				} else {
					add("pytest")
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func parseCI(body string, gha bool, add func(string)) {
	inBlk, skip, bInd := false, false, 0
	for _, raw := range strings.Split(body, "\n") {
		raw = strings.TrimRight(raw, "\r")
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		ind := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if inBlk {
			if ind < bInd || (ind == bInd && (gha || !strings.HasPrefix(trim, "- "))) {
				inBlk = false
			} else {
				item := trim
				if !gha {
					if !strings.HasPrefix(trim, "- ") {
						continue
					}
					item = strings.TrimSpace(strings.TrimPrefix(trim, "- "))
				}
				if !skip {
					if cmd, ok := allowCI(item); ok {
						add(cmd)
					}
				}
				continue
			}
		}
		if gha {
			if t := strings.TrimSpace(strings.TrimPrefix(trim, "- ")); strings.HasPrefix(t, "run:") {
				v := strings.TrimSpace(strings.TrimPrefix(t, "run:"))
				if inSet(v, "|", "|-", "|+", ">", ">-", ">+") {
					inBlk, bInd = true, ind
				} else if cmd, ok := allowCI(v); ok {
					add(cmd)
				}
			}
			continue
		}
		if ind == 0 && !strings.HasPrefix(trim, "- ") {
			if i := strings.IndexByte(trim, ':'); i > 0 {
				k := strings.ToLower(strings.TrimSpace(trim[:i]))
				skip = strings.Contains(k, "deploy") || strings.Contains(k, "upload") || strings.Contains(k, "publish") || strings.Contains(k, "release")
			}
		}
		if strings.HasPrefix(trim, "script:") {
			if v := strings.TrimSpace(strings.TrimPrefix(trim, "script:")); v == "" {
				inBlk, bInd = true, ind
			} else if !skip {
				if cmd, ok := allowCI(v); ok {
					add(cmd)
				}
			}
		}
	}
}

func allowCI(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = s[1 : len(s)-1]
	}
	if s == "" || len(s) > 120 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == ' ' || c == '.' || c == '/' || c == '-' || c == '_' || c == ':' || c == '=') {
			return "", false
		}
	}
	toks, ok := strings.Fields(s), false
	if len(toks) == 0 {
		return "", false
	}
	switch toks[0] {
	case "go":
		ok = len(toks) >= 2 && inSet(toks[1], "test", "vet", "build") && allIn(toks[2:], "-v", "-race", "-short", "-cover", "-mod=readonly", "./...")
	case "npm", "pnpm", "yarn", "bun":
		ok = (len(toks) == 2 && toks[1] == "test") || (len(toks) == 3 && toks[1] == "run" && safeTargets[toks[2]])
	case "make":
		ok = len(toks) == 2 && safeTargets[toks[1]]
	case "pytest":
		ok = allIn(toks[1:], "-q", "-v", "-x")
	case "python", "python3":
		ok = len(toks) >= 3 && toks[1] == "-m" && toks[2] == "pytest" && allIn(toks[3:], "-q", "-v", "-x")
	case "mvn", "./mvnw":
		ok = goalOK(toks[1:], []string{"test", "verify", "compile", "check", "package"}, []string{"-B", "--batch-mode", "-q", "-ntp", "--no-transfer-progress"})
	case "gradle", "./gradlew":
		ok = goalOK(toks[1:], []string{"test", "check", "build", "compileJava", "compileTestJava", "assemble"}, []string{"--no-daemon", "--info", "--stacktrace", "-q", "--quiet"})
	case "cargo":
		ok = (len(toks) >= 2 && inSet(toks[1], "test", "build", "check", "clippy") && allIn(toks[2:], "--locked", "--release", "--workspace", "--all-targets", "--no-fail-fast")) || (len(toks) == 3 && toks[1] == "fmt" && toks[2] == "--check")
	case "cmake":
		ok = (len(toks) == 5 && toks[1] == "-S" && toks[2] == "." && toks[3] == "-B" && toks[4] == "build") || (len(toks) == 3 && toks[1] == "--build" && toks[2] == "build")
	case "ctest":
		ok = (len(toks) == 3 || (len(toks) == 4 && toks[3] == "--output-on-failure")) && toks[1] == "--test-dir" && toks[2] == "build"
	}
	if !ok {
		return "", false
	}
	return strings.Join(toks, " "), true
}

func goalOK(toks, goals, flags []string) bool {
	n := 0
	for _, t := range toks {
		if inSet(t, goals...) {
			n++
		} else if !inSet(t, flags...) {
			return false
		}
	}
	return n > 0
}
func isSafeDir(d string) bool {
	if d == "" || d == "." || d[0] == '-' || d[0] == '/' || strings.Contains(d, "..") {
		return false
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '/') {
			return false
		}
	}
	return true
}
func pick(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}
func inSet(v string, xs ...string) bool {
	for _, x := range xs {
		if v == x {
			return true
		}
	}
	return false
}
func allIn(vs []string, xs ...string) bool {
	for _, v := range vs {
		if !inSet(v, xs...) {
			return false
		}
	}
	return true
}
