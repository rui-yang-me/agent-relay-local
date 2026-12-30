package main

import "testing"

func TestIsolatedMerge(t *testing.T) {
	a, b := "one two three\n", "x x\n"
	req := Request{
		Format: "edits",
		Prompt: a + b,
		Targets: map[string]span{
			"a.txt": {Start: 0, End: len(a)},
			"b.txt": {Start: len(a), End: len(a) + len(b)},
		},
	}
	both := map[string]bool{"a.txt": true, "b.txt": true}
	onlyA := map[string]bool{"a.txt": true}

	t.Run("only_modified_and_old_coords", func(t *testing.T) {
		ans := `[{"path":"a.txt","old":"two","new":"three"},{"path":"a.txt","old":"three","new":"four"},{"path":"a.txt","old":"one","new":"two"}]`
		got, err := mergeIsolated(req, ans, both)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got["a.txt"] != "two three four\n" {
			t.Fatalf("got %#v, want only modified a.txt", got)
		}
	})

	cases := []struct {
		name    string
		answer  string
		allowed map[string]bool
	}{
		{"disallowed_target", `[{"path":"a.txt","old":"one","new":"1"},{"path":"b.txt","old":"x x","new":"y"}]`, onlyA},
		{"false_allowed", `[{"path":"a.txt","old":"one","new":"1"}]`, map[string]bool{"a.txt": false}},
		{"unknown_target", `[{"path":"c.txt","old":"one","new":"1"}]`, map[string]bool{"c.txt": true}},
		{"chained_edits", `[{"path":"a.txt","old":"one","new":"mid"},{"path":"a.txt","old":"mid","new":"end"}]`, both},
		{"overlapping_edits", `[{"path":"a.txt","old":"one two","new":"A"},{"path":"a.txt","old":"two three","new":"B"}]`, both},
		{"ambiguous_old", `[{"path":"b.txt","old":"x","new":"y"}]`, both},
		{"noop_edit", `[{"path":"a.txt","old":"one","new":"one"}]`, both},
		{"missing_field", `[{"path":"a.txt","old":"one"}]`, both},
		{"empty_edits", `[]`, both},
		{"bad_json", `{`, both},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := mergeIsolated(req, tc.answer, tc.allowed); err == nil || len(got) != 0 {
				t.Fatalf("expected error and empty result, got %#v, %v", got, err)
			}
		})
	}
}
