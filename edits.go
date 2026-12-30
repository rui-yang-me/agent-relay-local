package main

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// Byte ranges into the exact submitted prompt. Never interpret model output as a filesystem path.
type span struct{ Start, End int }

func validRequestFormat(r Request) bool {
	return validFormat(r.Format) || r.Format == "edits" && len(r.Targets) > 0
}

func checkDelivery(r Request, text string) error {
	if r.Format != "edits" {
		return validateDelivery(r.Format, text)
	}
	_, err := mergeEdits(r, text)
	return err
}

func mergeIsolated(r Request, answer string, allowed map[string]bool) (map[string]string, error) {
	if r.Format != "edits" {
		return nil, errors.New("merge requires edits format")
	}
	merged, err := mergeEdits(r, answer)
	if err != nil {
		return nil, err
	}
	for name, text := range merged {
		clean, _, e := cliValidateRelPath(name)
		if e != nil || name != clean || !allowed[name] || len(text) > cliMaxFilesBytes || cliContainsSecret(text) {
			return nil, errors.New("unsafe isolated edit")
		}
	}
	return merged, nil
}

func mergeEdits(r Request, text string) (map[string]string, error) {
	if err := validateDelivery("json", text); err != nil {
		return nil, err
	}
	bad := errors.New("invalid edits: expected unique non-overlapping replacements in attached files")
	var edits []map[string]*string
	if json.Unmarshal([]byte(text), &edits) != nil || len(edits) == 0 || len(edits) > 64 {
		return nil, bad
	}
	type change struct {
		start, end  int
		replacement string
	}
	files := map[string][]change{}
	for _, e := range edits {
		if len(e) != 3 || e["path"] == nil || e["old"] == nil || e["new"] == nil {
			return nil, bad
		}
		name, old, newText := *e["path"], *e["old"], *e["new"]
		target, ok := r.Targets[name]
		if !ok || target.Start < 0 || target.Start > target.End || target.End > len(r.Prompt) || old == "" || old == newText || strings.ContainsRune(newText, 0) {
			return nil, bad
		}
		src := r.Prompt[target.Start:target.End]
		i := strings.Index(src, old)
		if i < 0 || strings.LastIndex(src, old) != i {
			return nil, bad
		}
		files[name] = append(files[name], change{i, i + len(old), newText})
	}
	merged := map[string]string{}
	for name, changes := range files {
		bounds := r.Targets[name]
		src := r.Prompt[bounds.Start:bounds.End]
		sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
		var out strings.Builder
		pos := 0
		for _, c := range changes {
			if c.start < pos {
				return nil, bad
			}
			out.WriteString(src[pos:c.start])
			out.WriteString(c.replacement)
			pos = c.end
		}
		out.WriteString(src[pos:])
		if out.String() == src {
			return nil, bad
		}
		merged[name] = out.String()
		if strings.HasSuffix(name, ".go") {
			if err := validateDelivery("go", out.String()); err != nil {
				return nil, err
			}
		}
	}
	return merged, nil
}
