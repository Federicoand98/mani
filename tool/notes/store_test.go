package notes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

// put writes a file by hand, as a person would, without the Store.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// onDisk returns the entries of dir, subfolders included, with the text of the files.
func onDisk(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		text, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = string(text)
	}
	return out
}

func names(t *testing.T, s *Store) []string {
	t.Helper()
	files, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var out []string
	for _, f := range files {
		out = append(out, f.Name)
	}
	return out
}

func TestStore_WritesAndReads(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "notes", "alpha")
	s := open(t, dir)
	if got := names(t, s); len(got) != 0 {
		t.Errorf("a missing folder lists %q", got)
	}
	if text, err := s.Read(IndexName); text != "" || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("index without a folder = %q, %v", text, err)
	}
	if _, err := s.Read("log.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read of a missing file = %v, want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reading made the folder: %v", err)
	}

	for _, step := range []struct {
		do   func(name, text string) error
		text string
		want string
	}{
		{s.Append, "one", "one"},
		{s.Append, "two\n", "one\ntwo\n"},
		{s.Append, "three", "one\ntwo\nthree"},
		{s.Replace, "short", "short"},
	} {
		if err := step.do("log.md", step.text); err != nil {
			t.Fatalf("writing %q: %v", step.text, err)
		}
		if got, err := s.Read("log.md"); got != step.want || err != nil {
			t.Errorf("after %q: %q, %v, want %q", step.text, got, err, step.want)
		}
	}
	if err := s.Replace(IndexName, "the index"); err != nil {
		t.Fatal(err)
	}
	if text, err := s.Read(IndexName); text != "the index" || err != nil {
		t.Errorf("index = %q, %v", text, err)
	}
	if files, err := s.List(); err != nil || !slices.Equal(files, []File{{IndexName, 9}, {"log.md", 5}}) {
		t.Errorf("List = %+v, %v", files, err)
	}
	if err := s.Delete("log.md"); err != nil {
		t.Fatal(err)
	}
	if got := onDisk(t, dir); len(got) != 1 || got[IndexName] != "the index" { // no temporary files either
		t.Errorf("on disk = %q, want the index alone", got)
	}
}

func TestStore_IndexTooLargeToRead(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, IndexName), strings.Repeat("x", MaxTotalBytes+1))
	s := open(t, dir)
	if text, size, err := s.Index(); len(text) != MaxTotalBytes || size != MaxTotalBytes+1 || err != nil {
		t.Errorf("Index = %d bytes of %d, %v, want its start", len(text), size, err)
	}
	if _, err := s.Read(IndexName); err == nil {
		t.Error("Read returned part of a file as if it were whole")
	}
}

func TestCutIndex(t *testing.T) {
	for name, text := range map[string]string{
		"through a character": "x" + strings.Repeat("\u00e9", MaxIndexBytes),
		"not UTF-8":           "good \xff\xfe text",
	} {
		t.Run(name, func(t *testing.T) {
			got, cut := CutIndex(text)
			if cut != (len(text) > MaxIndexBytes) {
				t.Errorf("cut = %v for %d bytes", cut, len(text))
			}
			if !utf8.ValidString(got) || len(got) > MaxIndexBytes {
				t.Errorf("%d bytes, valid %v, want at most %d of UTF-8", len(got), utf8.ValidString(got), MaxIndexBytes)
			}
			if len(text) > MaxIndexBytes && (len(got) < MaxIndexBytes-utf8.UTFMax || !strings.HasPrefix(text, got)) {
				t.Errorf("%d bytes, want the first %d of the file", len(got), MaxIndexBytes)
			}
		})
	}
}

// to is a change for Edit that ignores the text there.
func to(text string) func(string) (string, error) {
	return func(string) (string, error) { return text, nil }
}

func TestStore_EditChangesOnlyANoteThatIsThere(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "alpha")
	s := open(t, dir)
	if err := s.Edit("log.md", to("new")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Edit without a folder = %v, want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Edit made the folder: %v", err)
	}
	put(t, filepath.Join(dir, "log.md"), "")
	if err := s.Edit("other.md", to("new")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Edit of a missing note = %v, want fs.ErrNotExist", err)
	}

	const edits = 20 // in parallel: each one reads what the others wrote
	var wg sync.WaitGroup
	for range edits {
		wg.Go(func() {
			if err := s.Edit("log.md", func(old string) (string, error) { return old + "x", nil }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	stop := errors.New("stop")
	if err := s.Edit("log.md", func(string) (string, error) { return "lost", stop }); !errors.Is(err, stop) {
		t.Errorf("Edit = %v, want the error of the change", err)
	}
	if got := onDisk(t, dir); len(got) != 1 || got["log.md"] != strings.Repeat("x", edits) {
		t.Errorf("on disk = %q, want log.md alone with the %d edits", got, edits)
	}
}

// refused fails unless every operation on name is an error.
func refused(t *testing.T, s *Store, name string) {
	t.Helper()
	if text, err := s.Read(name); err == nil {
		t.Errorf("Read(%q) = %q, want an error", name, text)
	}
	for op, err := range map[string]error{
		"Replace": s.Replace(name, "changed"), "Append": s.Append(name, "changed"), "Delete": s.Delete(name),
		"Edit": s.Edit(name, to("changed")),
	} {
		if err == nil {
			t.Errorf("%s(%q) was accepted", op, name)
		}
	}
}

// The files these names lead to exist, so that only the name refuses them.
func TestStore_RefusesNames(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "notes")
	put(t, filepath.Join(root, "outside.md"), "secret")
	put(t, filepath.Join(dir, "sub", "inner.md"), "secret")
	put(t, filepath.Join(dir, "plain.txt"), "secret")
	put(t, filepath.Join(dir, ".hidden.md"), "secret")
	s := open(t, dir)
	for _, name := range []string{
		"", ".", "..", ".md", "md", "plain.txt", "plain", ".hidden.md", "../outside.md", `..\outside.md`,
		"sub/inner.md", `sub\inner.md`, "sub/../new.md", "./new.md", "/new.md", "plain.txt:b.md", filepath.Join(root, "outside.md"),
	} {
		refused(t, s, name)
	}
	if got := names(t, s); len(got) != 0 {
		t.Errorf("List = %q, want none of these", got)
	}
	if got := onDisk(t, root); len(got) != 2 || got["outside.md"] != "secret" {
		t.Errorf("next to the folder = %q", got)
	}
	if got := onDisk(t, dir); len(got) != 3 || got["plain.txt"] != "secret" || got[".hidden.md"] != "secret" {
		t.Errorf("in the folder = %q", got)
	}
	if got := onDisk(t, filepath.Join(dir, "sub")); len(got) != 1 || got["inner.md"] != "secret" {
		t.Errorf("in the subfolder = %q", got)
	}
}

func TestStore_CaseDoesNotMakeAnotherFile(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	if err := errors.Join(s.Replace("notes.md", "index"), s.Replace("Disk.md", "one"), s.Append("disk.md", "two")); err != nil {
		t.Fatal(err)
	}
	if text, err := s.Read(IndexName); text != "index" || err != nil {
		t.Errorf("Index = %q, %v, want what notes.md was given", text, err)
	}
	if got, err := s.Read("DISK.md"); got != "one\ntwo" || err != nil {
		t.Errorf("Read = %q, %v, want both writes", got, err)
	}
	if got := names(t, s); !slices.Equal(got, []string{"Disk.md", IndexName}) {
		t.Errorf("List = %q", got)
	}
}

// link makes at a link to target or, on Windows without the privilege for that, a
// junction, which leads to a folder only: dir.
func link(t *testing.T, target, dir, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, dir).CombinedOutput(); err != nil {
			t.Skipf("no links here: %v %s", err, out)
		}
	}
}

func TestStore_RefusesLinks(t *testing.T) {
	for _, name := range []string{"link.md", IndexName} {
		t.Run(name, func(t *testing.T) {
			outside, dir := t.TempDir(), t.TempDir()
			secret, at := filepath.Join(outside, "secret.md"), filepath.Join(dir, name)
			put(t, secret, "secret")
			link(t, secret, outside, at)
			s := open(t, dir)
			refused(t, s, name)
			if text, _ := s.Read(IndexName); text != "" {
				t.Errorf("Index = %q", text)
			}
			if got := names(t, s); len(got) != 0 {
				t.Errorf("List = %q, want no links", got)
			}
			if got := onDisk(t, outside); len(got) != 1 || got["secret.md"] != "secret" {
				t.Errorf("outside the folder = %q, want it untouched", got)
			}
		})
	}
}

func TestStore_Limits(t *testing.T) {
	full := strings.Repeat("x", MaxFileBytes)
	const filled = MaxTotalBytes / MaxFileBytes // files of the largest size
	for _, tc := range []struct {
		name    string
		n, size int // files already there: 000.md, 001.md, ...
		do      func(s *Store) error
		ok      bool
	}{
		{"a file at its limit", 0, 0, func(s *Store) error { return s.Replace("a.md", full) }, true},
		{"a file over it", 0, 0, func(s *Store) error { return s.Replace("a.md", full+"x") }, false},
		{"an edit over it", 1, 1, func(s *Store) error { return s.Edit("000.md", to(full+"x")) }, false},
		{"append up to the file limit", 1, MaxFileBytes - 2, func(s *Store) error { return s.Append("000.md", "y") }, true},
		{"append over it, with the new line", 1, MaxFileBytes - 2, func(s *Store) error { return s.Append("000.md", "yy") }, false},
		{"the index at its limit", 0, 0, func(s *Store) error { return s.Replace(IndexName, full[:MaxIndexBytes]) }, true},
		{"the index over it", 0, 0, func(s *Store) error { return s.Replace(IndexName, full[:MaxIndexBytes+1]) }, false},
		{"the index over it, by another case", 0, 0, func(s *Store) error { return s.Append("notes.md", full[:MaxIndexBytes+1]) }, false},
		{"the last file", MaxFiles - 1, 1, func(s *Store) error { return s.Replace("a.md", "x") }, true},
		{"one file too many", MaxFiles, 1, func(s *Store) error { return s.Append("a.md", "x") }, false},
		{"a file of a full folder", MaxFiles, 1, func(s *Store) error { return s.Replace("000.md", "longer") }, true},
		{"up to the total", filled - 1, MaxFileBytes, func(s *Store) error { return s.Replace("a.md", full) }, true},
		{"over the total", filled, MaxFileBytes, func(s *Store) error { return s.Replace("a.md", "x") }, false},

		// More than the limits, because of files added by hand.
		{"growing over the total", filled + 1, MaxFileBytes - 8, func(s *Store) error { return s.Append("000.md", "x") }, false},
		{"shrinking over the total", filled + 1, MaxFileBytes, func(s *Store) error { return s.Replace("000.md", full[1:]) }, true},
		{"deleting over the total", filled + 1, MaxFileBytes, func(s *Store) error { return s.Delete("000.md") }, true},
		{"shrinking with too many files", MaxFiles + 1, 2, func(s *Store) error { return s.Replace("000.md", "x") }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for i := range tc.n {
				put(t, filepath.Join(dir, fmt.Sprintf("%03d.md", i)), full[:tc.size])
			}
			before := onDisk(t, dir)
			if err := tc.do(open(t, dir)); (err == nil) != tc.ok {
				t.Fatalf("error = %v, want success: %v", err, tc.ok)
			}
			after := onDisk(t, dir)
			same := len(before) == len(after)
			for name, text := range before {
				same = same && after[name] == text
			}
			if same == tc.ok {
				t.Errorf("the folder changed: %v, want %v", !same, tc.ok)
			}
		})
	}
}

func TestStore_ParallelAppendsLoseNothing(t *testing.T) {
	// The first write makes the folder, which has two paths: one goes through a link.
	real, linked := t.TempDir(), filepath.Join(t.TempDir(), "linked")
	link(t, real, real, linked)
	stores := []*Store{open(t, filepath.Join(real, "notes")), open(t, filepath.Join(linked, "notes"))}
	const each = 25
	var want []string
	var wg sync.WaitGroup
	for i, s := range stores {
		for j := range each {
			line := fmt.Sprintf("store %d line %02d", i, j)
			want = append(want, line)
			wg.Go(func() {
				if err := s.Append("log.md", line); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	text, err := stores[0].Read("log.md")
	got := strings.Split(text, "\n")
	slices.Sort(got)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%d lines, %v, want the %d appended:\n%s", len(got), err, len(want), text)
	}
}
