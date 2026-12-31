package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type limits struct {
	Mode   string `json:"mode,omitempty"`
	Max    int    `json:"max,omitempty"`
	Carbon int    `json:"carbon_max,omitempty"`
	Weight int    `json:"weight,omitempty"`
	Paused bool   `json:"paused,omitempty"`
}
type policyEntry struct {
	Base       limits    `json:"base"`
	Temporary  limits    `json:"temporary"`
	PauseUntil time.Time `json:"pause_until,omitzero"`
	Until      time.Time `json:"until,omitzero"`
}
type policyBook map[string]policyEntry

const globalScope = "global"

func validMode(m string) bool {
	switch m {
	case "", "auto", "performance", "economy", "background":
		return true
	}
	return false
}
func (l limits) valid() bool {
	return validMode(l.Mode) && l.Max >= 0 && l.Max <= 8 && l.Carbon >= 0 && l.Carbon <= 8 && l.Weight >= 0 && l.Weight <= 8
}
func (l limits) overlay(v limits) limits {
	if v.Mode != "" {
		l.Mode = v.Mode
	}
	if v.Max != 0 {
		l.Max = v.Max
	}
	if v.Carbon != 0 {
		l.Carbon = v.Carbon
	}
	if v.Weight != 0 {
		l.Weight = v.Weight
	}
	l.Paused = l.Paused || v.Paused
	return l
}
func (b policyBook) get(key string, now time.Time) limits {
	e := b[key]
	v := e.Base
	if now.Before(e.Until) {
		v = v.overlay(e.Temporary)
	}
	v.Paused = v.Paused || now.Before(e.PauseUntil)
	return v
}
func policyPath(home string) string { return filepath.Join(home, "policy.json") }
func loadPolicies(home string) (policyBook, error) {
	b := policyBook{}
	raw, e := storeQueueReadFileNoSymlink(policyPath(home))
	if errors.Is(e, os.ErrNotExist) {
		return b, nil
	}
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(raw, &b) != nil || b == nil {
		return nil, errors.New("invalid scheduling policy")
	}
	for _, v := range b {
		if !v.Base.valid() || !v.Temporary.valid() {
			return nil, errors.New("invalid scheduling limits")
		}
	}
	return b, nil
}

type policyInput struct {
	Action  string `json:"action"`
	Intent  string `json:"intent"`
	Project string `json:"project"`
	Global  bool   `json:"global"`
	Persist bool   `json:"persist"`
	TTL     string `json:"ttl"`
	limits
}

func (p *policyInput) normalize() (time.Duration, error) {
	bad := errors.New("invalid policy: use set, pause, resume, reset, status or an explicit intent; limits must be 1..8")
	if p.Intent != "" {
		if p.Action != "" || p.limits != (limits{}) {
			return 0, bad
		}
		a, m, n, c, e := parsePolicyIntent(p.Intent)
		if e != nil {
			return 0, e
		}
		p.Action, p.Mode, p.Max, p.Carbon = a, m, n, c
	}
	if !p.valid() || p.Paused || p.Global && p.Project != "" || p.Global && p.Weight != 0 {
		return 0, bad
	}
	if p.Action != "set" && p.limits != (limits{}) {
		return 0, bad
	}
	switch p.Action {
	case "status", "resume", "reset":
		if p.TTL != "" || p.Persist {
			return 0, bad
		}
		return 0, nil
	case "pause":
		p.Paused = true
	case "set":
		if p.limits == (limits{}) {
			return 0, bad
		}
	default:
		return 0, bad
	}
	if p.Persist {
		if p.TTL != "" {
			return 0, bad
		}
		return 0, nil
	}
	if p.TTL == "" {
		p.TTL = "2h"
	}
	d, e := time.ParseDuration(p.TTL)
	if e != nil || d <= 0 {
		return 0, bad
	}
	return d, nil
}
func policyCommand(p policyInput, ws string) (any, error) {
	d, err := p.normalize()
	if err != nil {
		return nil, err
	}
	key := globalScope
	if !p.Global {
		if parent := os.Getenv("RELAY_PROJECT_ROOT"); parent != "" {
			ws = parent
		}
		key, err = identifyProject(ws, p.Project)
		if err != nil {
			return nil, err
		}
	}
	var result any
	err = queueWithState(true, false, nil, func(home string, jobs *[]Job, now time.Time) (bool, error) {
		b, e := loadPolicies(home)
		if e != nil {
			return false, e
		}
		for k, v := range b {
			if !now.Before(v.PauseUntil) {
				v.PauseUntil = time.Time{}
				b[k] = v
			}
			if !now.Before(v.Until) {
				v.Temporary = limits{}
				v.Until = time.Time{}
				b[k] = v
				if v.Base == (limits{}) && v.PauseUntil.IsZero() {
					delete(b, k)
				}
			}
		}
		entry := b[key]
		switch p.Action {
		case "reset":
			delete(b, key)
		case "resume":
			entry.Base.Paused = false
			entry.PauseUntil = time.Time{}
			b[key] = entry
		case "pause":
			if d == 0 {
				entry.Base.Paused = true
			} else {
				entry.PauseUntil = now.Add(d)
			}
			b[key] = entry
		case "set":
			if d == 0 {
				entry.Base = entry.Base.overlay(p.limits)
			} else {
				entry.Temporary = entry.Temporary.overlay(p.limits)
				entry.Until = now.Add(d)
			}
			b[key] = entry
		}
		if b[key] == (policyEntry{}) {
			delete(b, key)
		}
		if p.Action != "status" {
			if e = storeAtomic(policyPath(home), b); e != nil {
				return false, e
			}
		}
		running, queued := 0, 0
		for _, j := range *jobs {
			if key == globalScope || projectOf(j.Request) == key {
				switch j.State {
				case queueStateRunning:
					running++
				case queueStateQueued:
					queued++
				}
			}
		}
		result = map[string]any{"scope": key, "global": b.get(globalScope, now), "scope_policy": b.get(key, now), "settings": b[key], "running": running, "queued": queued, "default_mode": "auto", "initial": 4, "ceiling": 8, "default_carbon_max": 2, "quality_mode": qualityMode()}
		return false, nil
	})
	return result, err
}
func cliPolicy(args []string, w io.Writer) error {
	if len(args) < 1 {
		return errors.New("usage: relay policy status|set|pause|resume|reset|intent [options]")
	}
	p := policyInput{Action: args[0]}
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&p.Global, "global", false, "all projects")
	fs.BoolVar(&p.Persist, "persist", false, "persistent settings")
	fs.StringVar(&p.Project, "project", "", "project alias")
	fs.StringVar(&p.TTL, "ttl", "", "temporary duration")
	fs.StringVar(&p.Mode, "mode", "", "auto, performance, economy, background")
	fs.IntVar(&p.Max, "max-concurrency", 0, "limit")
	fs.IntVar(&p.Carbon, "carbon-max", 0, "limit")
	fs.IntVar(&p.Weight, "weight", 0, "project weight")
	if e := fs.Parse(args[1:]); e != nil {
		return e
	}
	var invalid bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "max-concurrency", "carbon-max", "weight":
			if f.Value.String() == "0" {
				invalid = true
			}
		}
	})
	if invalid {
		return errors.New("explicit limits must be 1..8")
	}
	if p.Action == "intent" && fs.NArg() == 1 {
		p.Action = ""
		p.Intent = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return errors.New("unexpected policy arguments")
	}
	ws, e := os.Getwd()
	if e != nil {
		return e
	}
	if !p.Global && p.Project == "" {
		p.Project = os.Getenv("RELAY_PROJECT")
	}
	out, e := policyCommand(p, ws)
	if e != nil {
		return e
	}
	return cliWriteJSON(w, out)
}

func projectOf(r Request) string {
	if r.Project != "" {
		return r.Project
	}
	return "legacy:" + r.Workspace
}
func sameProject(a, b Request) bool {
	if a.Project == "" || b.Project == "" {
		return a.Workspace == b.Workspace && a.Alias == "" && b.Alias == ""
	}
	return a.Project == b.Project
}
func prepareProject(r *Request) error {
	if r.Batch != "" && !validGroup(r.Batch) || !validMode(r.Mode) || r.Weight < 0 || r.Weight > 8 || r.BatchMax < 0 || r.BatchMax > 8 || r.BatchMax != 0 && r.Batch == "" {
		return errors.New("invalid batch, mode, weight or batch cap")
	}
	var e error
	r.Workspace, e = queueNormalizeWorkspace(r.Workspace)
	if e != nil {
		return e
	}
	root := r.Workspace
	if r.ProjectRoot != "" {
		root, e = queueNormalizeWorkspace(r.ProjectRoot)
		if e != nil {
			return e
		}
		r.ProjectRoot = root
	}
	r.Project, e = identifyProject(root, r.Alias)
	if e != nil {
		return e
	}
	if len(r.Claims) > 128 {
		return errors.New("too many file claims")
	}
	claims := make([]string, 0, len(r.Claims)+len(r.Targets))
	for path := range r.Targets {
		claims = append(claims, path)
	}
	claims = append(claims, r.Claims...)
	r.Claims = nil
	for _, path := range claims {
		if !filepath.IsLocal(path) || strings.ContainsRune(path, 0) {
			return fmt.Errorf("invalid relative target")
		}
		abs := filepath.Join(root, path)
		real, e := filepath.EvalSymlinks(abs)
		if os.IsNotExist(e) {
			parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
			if err != nil {
				return err
			}
			real = filepath.Join(parent, filepath.Base(abs))
		} else if e != nil {
			return e
		}
		rel, err := filepath.Rel(root, real)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return errors.New("target outside workspace")
		}
		r.Claims = append(r.Claims, real)
	}
	return nil
}

func (b policyBook) hasExpiry(now time.Time) bool {
	for _, p := range b {
		if now.Before(p.PauseUntil) {
			return true
		}
	}
	return false
}
