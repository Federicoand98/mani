package workspace

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/tool/notes"
)

// notesOn turns on the Notes of a manifest without a context; path "" leaves the default folder.
func notesOn(path string) string {
	if path != "" {
		path = ", path: " + quote(path)
	}
	return "context: { inject: false, notes: { enabled: true" + path + " } }\n"
}

func keeper(name, path string) string { return reader(name, ".") + notesOn(path) }

// notesURL is the address of a note, or of the list when name is "".
func notesURL(agent, name string) string {
	u := "/api/notes/" + url.PathEscape(agent)
	if name != "" {
		u += "/" + url.PathEscape(name)
	}
	return u
}

func readFile(t *testing.T, elem ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Error(err)
	}
	return string(data)
}

func TestNotes_ListOpenSaveAndDelete(t *testing.T) {
	f := newFixture(t)
	const agent = "agents/a.yaml"
	write(t, f.dir, agent, keeper("a", ""))
	index := notesURL(agent, "NOTES.md")

	var none NotesList
	if code := f.do("GET", notesURL(agent, ""), "", &none); code != 200 || !none.Enabled || none.Folder != "notes/a" || none.Files == nil || len(none.Files) != 0 {
		t.Errorf("before the first note: %d %+v, want enabled, notes/a and []", code, none)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "notes")); !os.IsNotExist(err) {
		t.Errorf("listing made the folder: %v", err)
	}

	write(t, f.dir, "notes/a/NOTES.md", "one")
	write(t, f.dir, "notes/a/disk.md", "is full")
	var list NotesList
	f.do("GET", notesURL(agent, ""), "", &list)
	if !slices.Equal(list.Files, []Note{{Name: "NOTES.md", Size: 3}, {Name: "disk.md", Size: 7}}) || list.Bytes != 10 {
		t.Errorf("list = %+v", list)
	}
	if list.MaxBytes != notes.MaxTotalBytes || list.MaxFiles != notes.MaxFiles || list.MaxFileBytes != notes.MaxFileBytes || list.MaxIndexBytes != notes.MaxIndexBytes {
		t.Errorf("limits = %+v", list)
	}

	var opened, saved, conflict, forced NoteFile
	if code := f.do("GET", index, "", &opened); code != 200 || opened.Name != "NOTES.md" || opened.Text != "one" || opened.Version == "" {
		t.Fatalf("open: %d %+v", code, opened)
	}
	body := `{"text":"two","version":"` + opened.Version + `"}`
	if code := f.do("PUT", index, body, &saved); code != 200 || saved.Text != "two" || saved.Version == opened.Version || readFile(t, f.dir, "notes/a/NOTES.md") != "two" {
		t.Fatalf("save: %d %+v", code, saved)
	}

	write(t, f.dir, "notes/a/NOTES.md", "the agent wrote") // meanwhile
	stale := strings.Replace(body, opened.Version, saved.Version, 1)
	if code := f.do("PUT", index, stale, &conflict); code != 409 || conflict.Text != "the agent wrote" || readFile(t, f.dir, "notes/a/NOTES.md") != "the agent wrote" {
		t.Fatalf("stale save: %d %+v", code, conflict)
	}
	if code := f.do("PUT", index, strings.Replace(stale, saved.Version, conflict.Version, 1), &saved); code != 200 {
		t.Errorf("save with the version of the conflict: %d", code)
	}
	if code := f.do("PUT", index, `{"text":"mine","force":true}`, &forced); code != 200 || readFile(t, f.dir, "notes/a/NOTES.md") != "mine" {
		t.Errorf("forced save: %d %+v", code, forced)
	}

	if code := f.do("DELETE", index, "", nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	for _, r := range [][2]string{{"GET", ""}, {"DELETE", ""}, {"PUT", body}, {"PUT", `{"text":"back","force":true}`}} {
		var e APIError
		if code := f.do(r[0], index, r[1], &e); code != 404 || e.Error == "" {
			t.Errorf("%s %s after the delete: %d %q, want 404", r[0], r[1], code, e.Error)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "notes", "a", "NOTES.md")); !os.IsNotExist(err) {
		t.Errorf("the console brought a deleted note back: %v", err)
	}
}

func TestNotes_Refused(t *testing.T) {
	f := newFixture(t)
	write(t, f.dir, "on.yaml", keeper("on", "kept"))
	write(t, f.dir, "off.yaml", reader("off", "."))
	write(t, f.dir, "kept/NOTES.md", "kept")
	write(t, f.dir, "kept/plain.txt", "kept")
	var off NotesList
	if code := f.do("GET", notesURL("off.yaml", ""), "", &off); code != 200 || off.Enabled || len(off.Files) != 0 {
		t.Errorf("notes off: %d %+v, want 200 and not enabled", code, off)
	}

	put := func(size int) string { return `{"text":"` + strings.Repeat("x", size) + `","force":true}` }
	for _, tc := range []struct {
		method, agent, name, body string
		want                      int
	}{
		{"GET", "off.yaml", "NOTES.md", "", 400},
		{"PUT", "off.yaml", "NOTES.md", put(1), 400},
		{"DELETE", "off.yaml", "NOTES.md", "", 400},
		{"GET", "../on.yaml", "", "", 400},
		{"GET", "../on.yaml", "NOTES.md", "", 400},
		{"PUT", "../on.yaml", "NOTES.md", put(1), 400},
		{"DELETE", "../on.yaml", "NOTES.md", "", 400},
		{"GET", "kept/plain.txt", "", "", 400},
		{"GET", "missing.yaml", "", "", 404},
		{"DELETE", "missing.yaml", "NOTES.md", "", 404},
		{"PUT", "on.yaml", "plain.txt", put(1), 400},
		{"PUT", "on.yaml", "../on.md", put(1), 400},
		{"PUT", "on.yaml", "NOTES.md", put(notes.MaxIndexBytes + 1), 400},
	} {
		var e APIError
		if code := f.do(tc.method, notesURL(tc.agent, tc.name), tc.body, &e); code != tc.want || e.Error == "" {
			t.Errorf("%s %s %q: %d %q, want %d with a reason", tc.method, tc.agent, tc.name, code, e.Error, tc.want)
		}
	}
	if index, plain := readFile(t, f.dir, "kept/NOTES.md"), readFile(t, f.dir, "kept/plain.txt"); index != "kept" || plain != "kept" {
		t.Errorf("on disk: NOTES.md %d bytes, plain.txt %q, want both untouched", len(index), plain)
	}
}

// linkDir makes at a link to a folder: on Windows without the privilege for that, a junction.
func linkDir(t *testing.T, dir, at string) {
	t.Helper()
	if err := os.Symlink(dir, at); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, dir).CombinedOutput(); err != nil {
			t.Skipf("no links here: %v %s", err, out)
		}
	}
}

func TestNotes_AFolderOutsideIsRefused(t *testing.T) {
	f := newFixture(t)
	outside := t.TempDir()
	linked := filepath.Join(f.dir, "linked")
	linkDir(t, outside, linked)
	// Links to that one: on Windows, with the privilege, symlinks to a junction.
	if runtime.GOOS == "windows" {
		if err := os.Remove(linked); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linked, outside).CombinedOutput(); err != nil {
			t.Skipf("no junctions here: %v %s", err, out)
		}
	}
	// Windows makes a link to a folder only if the folder is there already.
	if err := os.MkdirAll(filepath.Join(outside, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	chained := os.Symlink(linked, filepath.Join(f.dir, "chain")) == nil &&
		os.Symlink(filepath.Join(linked, "deep"), filepath.Join(f.dir, "chaindeep")) == nil
	up, err := filepath.Rel(f.dir, outside)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ path, at string }{
		"parent":             {filepath.ToSlash(up), outside},
		"absolute":           {outside, outside},
		"a link":             {"linked", outside},
		"under a link":       {"linked/sub", filepath.Join(outside, "sub")},
		"a link to it":       {"chain", outside},
		"under a link to it": {"chain/sub2", filepath.Join(outside, "sub2")},
		"a link past it":     {"chaindeep", filepath.Join(outside, "deep")},
		"in .mani":           {".mani/notes", filepath.Join(f.dir, ".mani", "notes")},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.HasPrefix(tc.path, "chain") && !chained {
				t.Skip("no symlinks here")
			}
			write(t, tc.at, "NOTES.md", "secret")
			write(t, f.dir, "a.yaml", keeper("a", tc.path))
			for _, r := range [][3]string{{"GET", ""}, {"GET", "NOTES.md"}, {"PUT", "NOTES.md", `{"text":"x","force":true}`}, {"DELETE", "NOTES.md"}} {
				var e APIError
				if code := f.do(r[0], notesURL("a.yaml", r[1]), r[2], &e); code != 400 || e.Error == "" || strings.Contains(e.Error, "secret") {
					t.Errorf("%s %q: %d %q, want 400 with the reason", r[0], r[1], code, e.Error)
				}
			}
			if got := readFile(t, tc.at, "NOTES.md"); got != "secret" {
				t.Errorf("the note outside = %q", got)
			}
		})
	}
}
