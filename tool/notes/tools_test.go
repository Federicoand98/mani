package notes

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/tool"
)

// toolsOn returns notes_read and notes_write over dir.
func toolsOn(t *testing.T, dir string, o Options) (read, write tool.Tool) {
	t.Helper()
	for _, tl := range Tools(open(t, dir), o) {
		switch tl.Name() {
		case "notes_read":
			read = tl
		case "notes_write":
			write = tl
		default:
			t.Errorf("unexpected tool %q", tl.Name())
		}
	}
	if read == nil || write == nil {
		t.Fatal("want notes_read and notes_write")
	}
	return read, write
}

func input(name, action, content string) map[string]any {
	return map[string]any{"name": name, "action": action, "content": content}
}

func TestTools_WriteThenRead(t *testing.T) {
	read, write := toolsOn(t, filepath.Join(t.TempDir(), "notes"), Options{})
	if read.RiskLevel() != core.RiskNone || write.RiskLevel() != core.RiskWrite {
		t.Errorf("risks = %v, %v, want none and write", read.RiskLevel(), write.RiskLevel())
	}
	if _, err := read.Execute(t.Context(), nil); err != nil {
		t.Errorf("listing no notes: %v", err)
	}
	for _, in := range []map[string]any{
		input("disk.md", "replace", strings.Repeat("d", 200)),
		input("disk.md", "append", strings.Repeat("e", 110)), // 311 bytes with the new line
		input(IndexName, "replace", strings.Repeat("i", 222)),
		input("old.md", "replace", "x"),
		{"name": "old.md", "action": "delete"},
	} {
		if _, err := write.Execute(t.Context(), in); err != nil {
			t.Fatalf("%v: %v", in, err)
		}
	}
	list, err := read.Execute(t.Context(), map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"disk.md", "311", IndexName, "222", "533"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list lacks %q (names, sizes and space used):\n%s", want, list)
		}
	}
	if strings.Contains(list, "old.md") {
		t.Errorf("the list has a deleted file:\n%s", list)
	}
	want := strings.Repeat("d", 200) + "\n" + strings.Repeat("e", 110)
	if got, err := read.Execute(t.Context(), map[string]any{"name": "disk.md"}); got != want || err != nil {
		t.Errorf("notes_read = %q, %v, want the text exactly", got, err)
	}
}

func TestTools_Errors(t *testing.T) {
	remedy := []string{"shorten", "delete"}
	for _, tc := range []struct {
		name  string
		files int // of 3 bytes each
		in    map[string]any
		want  []string // in the message, in any case
	}{
		{"no name", 1, map[string]any{"action": "replace", "content": "x"}, []string{"name"}},
		{"no content", 1, map[string]any{"name": "000.md", "action": "replace"}, []string{"content"}},
		{"unknown action", 1, input("000.md", "rename", "x"), []string{"replace", "append", "delete"}},
		{"a name outside", 1, input("../a.md", "replace", "x"), []string{".md"}},
		{"a file too big", 41, input("000.md", "replace", strings.Repeat("x", MaxFileBytes+1)), append(remedy, "123")},
		{"an index too big", 41, input(IndexName, "replace", strings.Repeat("x", MaxIndexBytes+1)), append(remedy, "123")},
		{"too many files", MaxFiles, input("a.md", "append", "x"), append(remedy, "300")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for i := range tc.files {
				put(t, filepath.Join(dir, fmt.Sprintf("%03d.md", i)), "old")
			}
			_, write := toolsOn(t, dir, Options{})
			_, err := write.Execute(t.Context(), tc.in)
			if err == nil {
				t.Fatal("accepted")
			}
			for _, want := range tc.want {
				if !strings.Contains(strings.ToLower(err.Error()), want) {
					t.Errorf("error %q does not say %q", err, want)
				}
			}
			if got := onDisk(t, dir); len(got) != tc.files || got["000.md"] != "old" {
				t.Errorf("the folder changed: %d files, 000.md = %q", len(got), got["000.md"])
			}
		})
	}
}

func TestTools_Redact(t *testing.T) {
	dir := t.TempDir()
	_, write := toolsOn(t, dir, Options{Redact: func(_ context.Context, s string) string {
		return strings.NewReplacer("sk-123", "[hidden]", "BEGIN\nEND", "[key]").Replace(s)
	}})
	for _, action := range []string{"replace", "append"} {
		if _, err := write.Execute(t.Context(), input("a.md", action, "key sk-123")); err != nil {
			t.Fatal(err)
		}
		if _, err := write.Execute(t.Context(), input("sk-123.md", action, "x")); err == nil || strings.Contains(err.Error(), "sk-123") {
			t.Errorf("%s of a name with a secret: %v, want an error without the secret", action, err)
		}
	}
	if got := onDisk(t, dir); len(got) != 1 || got["a.md"] != "key [hidden]\nkey [hidden]" {
		t.Errorf("on disk = %q, want a.md alone, masked", got)
	}
	for _, half := range []string{"BEGIN", "END"} {
		if _, err := write.Execute(t.Context(), input("b.md", "append", half)); err != nil {
			t.Fatal(err)
		}
	}
	if got := onDisk(t, dir)["b.md"]; got != "[key]" {
		t.Errorf("a secret written in two pieces = %q, want it masked", got)
	}
}

func TestTools_ReadOnly(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "a.md"), "old")
	read, write := toolsOn(t, dir, Options{ReadOnly: true})
	for _, action := range []string{"replace", "append", "delete"} {
		_, err := write.Execute(t.Context(), input("a.md", action, "new"))
		if err == nil {
			t.Fatalf("%s was accepted", action)
		}
		for _, want := range []string{"read-only", "batch", "flow"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not say %q", action, err, want)
			}
		}
	}
	if got, err := read.Execute(t.Context(), map[string]any{"name": "a.md"}); got != "old" || err != nil {
		t.Errorf("notes_read = %q, %v, want the old text", got, err)
	}
}
