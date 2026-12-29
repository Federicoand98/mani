package app

import "testing"

func TestRenderPreview_ShowsWhatTheToolActsOn(t *testing.T) {
	cases := []struct {
		tool  string
		input map[string]any
		want  string
	}{
		{"", map[string]any{"content": "hi"}, "+ hi\n"},
		{"", map[string]any{"command": "echo hi"}, "echo hi"},
		{"", map[string]any{"path": "notes.txt"}, "notes.txt"},
		{"", map[string]any{"url": "https://example.com", "method": "GET"}, "https://example.com"},
		{"", map[string]any{"other": 1}, ""},
		{"notes_write", map[string]any{"name": "a.md", "action": "append", "content": "hi"}, "append a.md\n+ hi\n"},
		{"notes_write", map[string]any{"name": "a.md", "action": "delete"}, "delete a.md\n"},
		{"notes_write", map[string]any{"path": "mine.txt"}, "mine.txt"}, // a script with that name
	}
	for _, c := range cases {
		if got := renderPreview(c.tool, c.input); got != c.want {
			t.Errorf("renderPreview(%q, %v) = %q, want %q", c.tool, c.input, got, c.want)
		}
	}
}
