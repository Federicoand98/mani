package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/internal/sharedfile"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool/notes"
)

// notesOf opens the Notes of the saved agent {agent}, or answers why it cannot.
// The store is nil when they are off. folder is relative to the working directory.
func (s *Server) notesOf(w http.ResponseWriter, r *http.Request) (store *notes.Store, folder string, ok bool) {
	rel := r.PathValue("agent")
	abs, err := s.resolve(rel, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, "", false
	}
	data, err := os.ReadFile(abs)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "no agent at "+rel)
		return nil, "", false
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return nil, "", false
	}
	spec, ps := manifest.CheckFile(data, abs)
	if len(ps) > 0 && ps[0].Path == "" && spec.Identity.Name == "" {
		writeError(w, http.StatusBadRequest, rel+" cannot be read as a manifest: "+ps[0].Message)
		return nil, "", false
	}
	if !spec.Context.Notes.Enabled {
		return nil, "", true
	}
	s.anchor(&spec)
	folder, err = s.insideNotes(spec.Context.Notes.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "mani web does not open the notes of this agent: "+err.Error())
		return nil, "", false
	}
	store, err = notes.Open(spec.Context.Notes.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, "", false
	}
	return store, folder, true
}

// insideNotes returns a folder of notes relative to the working directory, or
// why the console stays out of it.
func (s *Server) insideNotes(dir string) (string, error) {
	rel, err := filepath.Rel(s.opt.Dir, dir)
	if err != nil {
		return "", fmt.Errorf("%q is outside the working directory", dir)
	}
	rel = filepath.ToSlash(rel)
	// Of a path resolve follows the links up to its last folder, which must be this one.
	if _, err := s.resolve(path.Join(rel, notes.IndexName), false); err != nil {
		return "", fmt.Errorf("context.notes.path: %w", err)
	}
	if at, found := junction(s.opt.Dir, dir); found {
		return "", fmt.Errorf("context.notes.path: %q is a junction, or behind one", at)
	}
	return rel, nil
}

// junction finds a junction of Windows between root and dir, also behind a link.
// EvalSymlinks does not follow them, so one is refused wherever it leads.
func junction(root, dir string) (string, bool) {
	walk := func(root, dir string) (string, bool) {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return "", false
		}
		for at := filepath.ToSlash(rel); at != "." && at != ".."; at = path.Dir(at) {
			p := filepath.Join(root, filepath.FromSlash(at))
			if fi, err := os.Lstat(p); err != nil || fi.Mode()&fs.ModeIrregular == 0 {
				continue
			}
			if _, err := os.Readlink(p); err == nil {
				return at, true
			}
		}
		return "", false
	}
	if at, found := walk(root, dir); found {
		return at, true
	}
	realRoot, errRoot := filepath.EvalSymlinks(root)
	realDir, errDir := filepath.EvalSymlinks(dir)
	if errRoot != nil || errDir != nil {
		// It fails on a folder not made yet, and on one past a junction, which opens.
		_, err := os.Stat(dir)
		return filepath.ToSlash(dir), err == nil
	}
	return walk(realRoot, realDir)
}

// noteStore is notesOf for a request about one note.
func (s *Server) noteStore(w http.ResponseWriter, r *http.Request) (*notes.Store, bool) {
	store, _, ok := s.notesOf(w, r)
	if ok && store == nil {
		writeError(w, http.StatusBadRequest, "notes are off for "+r.PathValue("agent"))
		return nil, false
	}
	return store, ok
}

func (s *Server) handleListNotes(w http.ResponseWriter, r *http.Request) {
	store, folder, ok := s.notesOf(w, r)
	if !ok {
		return
	}
	out := NotesList{Files: []Note{}}
	if store == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	files, err := store.List()
	if err != nil {
		noteError(w, err)
		return
	}
	out = NotesList{
		Enabled: true, Folder: folder, Files: out.Files, MaxBytes: notes.MaxTotalBytes, MaxFiles: notes.MaxFiles,
		MaxFileBytes: notes.MaxFileBytes, MaxIndexBytes: notes.MaxIndexBytes,
	}
	for _, f := range files {
		out.Files = append(out.Files, Note{Name: f.Name, Size: f.Size})
		out.Bytes += f.Size
	}
	writeJSON(w, http.StatusOK, out)
}

func noteFile(name, text string) NoteFile {
	return NoteFile{Name: name, Text: text, Version: version([]byte(text))}
}

func (s *Server) handleGetNote(w http.ResponseWriter, r *http.Request) {
	store, ok := s.noteStore(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	text, err := store.Read(name)
	if err != nil {
		noteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, noteFile(name, text))
}

var errNoteChanged = errors.New("the note changed since it was opened")

// handlePutNote saves a note that is there. As for a manifest (M3-6), one that
// changed since the editor loaded it, here by a run, is refused with 409 and
// its current text, unless Force.
func (s *Server) handlePutNote(w http.ResponseWriter, r *http.Request) {
	store, ok := s.noteStore(w, r)
	if !ok {
		return
	}
	var in NoteWrite
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	name, current := r.PathValue("name"), ""
	err := store.Edit(name, func(old string) (string, error) {
		current = old
		if !in.Force && in.Version != version([]byte(old)) {
			return "", errNoteChanged
		}
		return in.Text, nil
	})
	if errors.Is(err, errNoteChanged) {
		writeJSON(w, http.StatusConflict, noteFile(name, current))
		return
	} else if err != nil {
		noteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, noteFile(name, in.Text))
}

func (s *Server) handleDeleteNote(w http.ResponseWriter, r *http.Request) {
	store, ok := s.noteStore(w, r)
	if !ok {
		return
	}
	if err := store.Delete(r.PathValue("name")); err != nil {
		noteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// noteError answers an error of the store: what the system refused is 500, the
// rest is a name or a limit the person can fix.
func noteError(w http.ResponseWriter, err error) {
	var onPath *fs.PathError
	var onRename *os.LinkError
	code := http.StatusBadRequest
	switch {
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "this note does not exist any more")
		return
	case errors.As(err, &onPath), errors.As(err, &onRename):
		code = http.StatusInternalServerError
	}
	writeError(w, code, strings.TrimPrefix(err.Error(), "notes: "))
}

// notesSharedWith lists, by path, the other agents of the folder with the Notes
// of spec, whose manifest is at self.
func (s *Server) notesSharedWith(spec manifest.Spec, self string) ([]AgentRef, error) {
	if !spec.Context.Notes.Enabled {
		return nil, nil
	}
	s.anchor(&spec)
	var out []AgentRef
	err := s.eachManifest(func(rel, abs string, data []byte, _ time.Time) {
		if self != "" && rel == path.Clean(self) {
			return
		}
		other, _ := manifest.CheckFile(data, abs)
		if !other.Context.Notes.Enabled {
			return
		}
		s.anchor(&other)
		if sameFolder(spec.Context.Notes.Path, other.Context.Notes.Path) {
			name := other.Identity.Name
			if name == "" {
				name = strings.TrimSuffix(path.Base(rel), path.Ext(rel))
			}
			out = append(out, AgentRef{Name: name, Path: rel})
		}
	})
	slices.SortFunc(out, func(a, b AgentRef) int { return strings.Compare(a.Path, b.Path) })
	return out, err
}

// sameFolder also holds for two paths to one folder, and for one not made yet.
func sameFolder(a, b string) bool {
	if rel, err := filepath.Rel(a, b); err == nil && rel == "." {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// trialNotes are the Notes of a trial and of the agents it calls: copies in a
// temporary folder, made at the first use and gone with the trial (M9-15).
type trialNotes struct {
	mu     sync.Mutex
	root   string // "" until the first copy
	copies []notesCopy
	users  int // replies in progress: one still writing would bring the folder back
	ended  bool
}

type notesCopy struct{ from, to string }

// use sends the Notes of an anchored spec to their copy. Two agents with the
// same folder get the same copy.
func (t *trialNotes) use(spec *manifest.Spec) error {
	from := spec.Context.Notes.Path
	if !spec.Context.Notes.Enabled || from == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.copies {
		if sameFolder(c.from, from) {
			spec.Context.Notes.Path = c.to
			return nil
		}
	}
	if t.root == "" {
		root, err := os.MkdirTemp("", "mani-trial-")
		if err != nil {
			return fmt.Errorf("notes of the trial: %w", err)
		}
		t.root = root
	}
	to := filepath.Join(t.root, strconv.Itoa(len(t.copies)))
	if err := copyNotes(from, to); err != nil {
		return fmt.Errorf("notes of the trial: %w", err)
	}
	t.copies = append(t.copies, notesCopy{from, to})
	spec.Context.Notes.Path = to
	return nil
}

// hold keeps the copies until the returned func runs.
func (t *trialNotes) hold() (release func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.users++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.users--
		t.sweep()
	}
}

// end removes the copies, once no reply uses them.
func (t *trialNotes) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
	t.sweep()
}

func (t *trialNotes) sweep() {
	if t.ended && t.users == 0 && t.root != "" {
		_ = os.RemoveAll(t.root)
	}
}

// copyNotes copies the notes as they are, over the limits too when a person
// filled the folder. A folder not made yet has none.
func copyNotes(from, to string) error {
	store, err := notes.Open(from)
	if err != nil {
		return err
	}
	files, err := store.List()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil || len(files) == 0 {
		return err
	}
	root, err := os.OpenRoot(from) // as the store: no link leads outside
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range files {
		var data []byte
		err := sharedfile.Retry(func() (err error) {
			data, err = root.ReadFile(f.Name)
			return err
		})
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted meanwhile by a run
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(to, f.Name), data, 0o600)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
