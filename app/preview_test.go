package app

import "testing"

func TestRenderPreview_ShowsWhatTheToolActsOn(t *testing.T) {
	cases := []struct {
		input map[string]any
		want  string
	}{
		{map[string]any{"content": "hi"}, "+ hi\n"},
		{map[string]any{"command": "echo hi"}, "echo hi"},
		{map[string]any{"path": "notes.txt"}, "notes.txt"},
		{map[string]any{"url": "https://example.com", "method": "GET"}, "https://example.com"},
		{map[string]any{"other": 1}, ""},
	}
	for _, c := range cases {
		if got := renderPreview(c.input); got != c.want {
			t.Errorf("renderPreview(%v) = %q, want %q", c.input, got, c.want)
		}
	}
}
