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
	if err := validateDelivery("json", text); err != nil {
		return err
	}
	bad := errors.New("invalid edits: expected unique non-overlapping replacements in attached files")
	var edits []map[string]*string
	if json.Unmarshal([]byte(text), &edits) != nil || len(edits) == 0 || len(edits) > 64 {
		return bad
	}
	type change struct {
		start, end  int
		replacement string
	}
	files := map[string][]change{}
	for _, e := range edits {
		if len(e) != 3 || e["path"] == nil || e["old"] == nil || e["new"] == nil {
			return bad
		}
		name, old, newText := *e["path"], *e["old"], *e["new"]
		target, ok := r.Targets[name]
		if !ok || target.Start < 0 || target.Start > target.End || target.End > len(r.Prompt) || old == "" || old == newText || strings.ContainsRune(newText, 0) {
			return bad
		}
		src := r.Prompt[target.Start:target.End]
		i := strings.Index(src, old)
		if i < 0 || strings.LastIndex(src, old) != i {
			return bad
		}
		files[name] = append(files[name], change{i, i + len(old), newText})
	}
	for name, changes := range files {
		bounds := r.Targets[name]
		src := r.Prompt[bounds.Start:bounds.End]
		sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
		var out strings.Builder
		pos := 0
		for _, c := range changes {
			if c.start < pos {
				return bad
			}
			out.WriteString(src[pos:c.start])
			out.WriteString(c.replacement)
			pos = c.end
		}
		out.WriteString(src[pos:])
		if out.String() == src {
			return bad
		}
		if strings.HasSuffix(name, ".go") {
			if err := validateDelivery("go", out.String()); err != nil {
				return err
			}
		}
	}
	return nil
}
