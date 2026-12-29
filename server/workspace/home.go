package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Federicoand98/mani/internal/sharedfile"
)

const maxRecent = 8

// EnsureHome creates the Home folder with its agents/ (M8.5-5). What is already
// there stays as it is.
func EnsureHome(home string) error {
	if err := os.MkdirAll(filepath.Join(home, "agents"), 0o755); err != nil {
		return fmt.Errorf("cannot create the Home folder %s: %w", home, err)
	}
	return nil
}

// foldersFile is <home>/.mani/folders.json (M8.5-16).
type foldersFile struct {
	Recent    []string `json:"recent"`    // newest first
	Dismissed []string `json:"dismissed"` // folders whose notice was closed (M8.5-17)
}

func (f *foldersFile) remember(dir string) {
	f.Recent = slices.DeleteFunc(f.Recent, func(p string) bool { return p == dir || samePath(p, dir) })
	f.Recent = slices.Insert(f.Recent, 0, dir)
	// Two more than shown: the list leaves out Home and the active folder.
	f.Recent = f.Recent[:min(len(f.Recent), maxRecent+2)]
}

// folderStore reads and writes foldersFile; without a Home nothing is kept.
type folderStore struct {
	home string
	mu   sync.Mutex
}

func (s *folderStore) path() string { return filepath.Join(s.home, ".mani", "folders.json") }

// read gives an empty file for one that cannot be read, which update leaves alone.
func (s *folderStore) read() foldersFile {
	f, err := s.load()
	if err != nil {
		slog.Warn("[web]: recent folders not read", "err", err)
	}
	return f
}

func (s *folderStore) load() (foldersFile, error) {
	var f foldersFile
	if s.home == "" {
		return f, nil
	}
	b, err := sharedfile.Read(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		return foldersFile{}, fmt.Errorf("%s: %w", s.path(), err)
	}
	return f, nil
}

func (s *folderStore) update(change func(*foldersFile)) error {
	if s.home == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil { // rewriting it would lose the notices already closed
		return err
	}
	change(&f)
	b, _ := json.MarshalIndent(f, "", "  ")
	if err := os.MkdirAll(filepath.Dir(s.path()), 0o755); err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return sharedfile.Replace(tmp, s.path())
}

// lookAtStart finds what the folder mani was started from already holds, for a
// notice (M8.5-17). It looks only where agents and conversations usually are:
// that folder is often the user's home directory, too large to walk.
func (c *Console) lookAtStart() *FoundFolder {
	dir := c.opt.StartedIn
	if dir == "" || samePath(dir, c.opt.Dir) || isInside(dir, c.opt.Home) ||
		slices.ContainsFunc(c.store.read().Dismissed, func(p string) bool { return samePath(p, dir) }) {
		return nil
	}
	f := &FoundFolder{Path: dir}
	for _, sub := range []string{".", "agents"} {
		entries, _ := os.ReadDir(filepath.Join(dir, sub))
		for _, e := range entries {
			if ext := filepath.Ext(e.Name()); e.IsDir() || ext != ".yaml" && ext != ".yml" {
				continue
			}
			p := filepath.Join(dir, sub, e.Name())
			if fi, err := os.Stat(p); err != nil || fi.Size() > maxManifestBytes {
				continue
			}
			if data, err := os.ReadFile(p); err == nil && isAgent(data) {
				f.Agents++
			}
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ".mani", "sessions"))
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			f.Conversations++
		}
	}
	if f.Agents+f.Conversations == 0 {
		return nil
	}
	return f
}

// samePath reports whether two paths name one folder, whatever their case or links.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

func isInside(dir, root string) bool {
	if root == "" {
		return false
	}
	if p, err := filepath.EvalSymlinks(dir); err == nil {
		dir = p
	}
	if p, err := filepath.EvalSymlinks(root); err == nil {
		root = p
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
