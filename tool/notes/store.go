// Package notes keeps the Notes of an agent: a folder of Markdown files that
// outlives the run, and the two tools that read and change it.
package notes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/Federicoand98/mani/internal/sharedfile"
)

// IndexName is the file the model sees at every call; it opens the others itself.
const IndexName = "NOTES.md"

// Fixed limits. A write over one of them fails: nothing is ever deleted to make room.
const (
	MaxIndexBytes = 8 << 10
	MaxFileBytes  = 32 << 10
	MaxFiles      = 100
	MaxTotalBytes = 1 << 20
)

// Store is a folder of notes. Every access goes through os.Root, so no name
// and no link leads outside the folder.
type Store struct {
	dir string
}

type File struct {
	Name string
	Size int64
}

// Open names the folder without touching the disk: the first write creates it.
func Open(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("notes: no folder")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("notes: %w", err)
	}
	return &Store{dir: abs}, nil
}

// Dir is the absolute path of the folder.
func (s *Store) Dir() string { return s.dir }

// locks has one mutex per folder: every Store of the process on that folder
// shares it, whichever path leads there (a link, another letter case). Between
// processes the last write wins.
var (
	locksMu sync.Mutex
	locks   []*folderLock
)

type folderLock struct {
	sync.Mutex
	dir os.FileInfo
}

func lockOf(root *os.Root) (*folderLock, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dir, err := f.Stat()
	if err != nil {
		return nil, err
	}
	locksMu.Lock()
	defer locksMu.Unlock()
	for _, l := range locks {
		if os.SameFile(l.dir, dir) {
			return l, nil
		}
	}
	l := &folderLock{dir: dir}
	locks = append(locks, l)
	return l, nil
}

// within runs fn on the folder, under its lock. Without create a missing folder
// is fs.ErrNotExist.
func (s *Store) within(create bool, fn func(folder) error) error {
	if create {
		if err := os.MkdirAll(s.dir, 0o755); err != nil {
			return fmt.Errorf("notes: %w", err)
		}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	defer root.Close()
	lock, err := lockOf(root)
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	lock.Lock()
	defer lock.Unlock()
	files, err := list(root)
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	return fn(folder{root, files})
}

// List returns the notes sorted by name. A folder that does not exist yet has none.
func (s *Store) List() ([]File, error) {
	var out []File
	err := s.within(false, func(f folder) error {
		out = f.files
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return out, err
}

// Read returns a whole note. One that is not there is fs.ErrNotExist.
func (s *Store) Read(name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	var text string
	err := s.within(false, func(f folder) (err error) {
		text, err = f.readAll(f.resolve(name))
		return err
	})
	return text, err
}

// Index returns the index and its size on disk. Of one larger than MaxTotalBytes,
// which only a person can write, it returns the start. "" when there is none.
func (s *Store) Index() (text string, size int64, err error) {
	err = s.within(false, func(f folder) (err error) {
		text, size, err = f.read(f.resolve(IndexName))
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, nil
	}
	return text, size, err
}

// Replace writes the whole note, creating it when it is not there.
func (s *Store) Replace(name, text string) error {
	if err := checkName(name); err != nil {
		return err
	}
	return s.within(true, func(f folder) error { return f.write(f.resolve(name), text) })
}

// Append adds text at the end of a note, on a line of its own.
func (s *Store) Append(name, text string) error {
	return s.update(name, func(old string) string { return joined(old, text) })
}

func joined(old, text string) string {
	if old != "" && !strings.HasSuffix(old, "\n") {
		old += "\n"
	}
	return old + text
}

// update rewrites a note from its text, "" when it is not there, under one lock.
func (s *Store) update(name string, change func(old string) string) error {
	if err := checkName(name); err != nil {
		return err
	}
	return s.within(true, func(f folder) error {
		name := f.resolve(name)
		old, err := f.readAll(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return f.write(name, change(old))
	})
}

// Edit rewrites a note that is there from its text, under one lock. When change
// fails nothing is written, and its error comes back as it is. One that is not
// there is fs.ErrNotExist.
func (s *Store) Edit(name string, change func(old string) (string, error)) error {
	if err := checkName(name); err != nil {
		return err
	}
	return s.within(false, func(f folder) error {
		name := f.resolve(name)
		old, err := f.readAll(name)
		if err != nil {
			return err
		}
		text, err := change(old)
		if err != nil {
			return err
		}
		return f.write(name, text)
	})
}

// Delete removes a note. One that is not there is fs.ErrNotExist.
func (s *Store) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	return s.within(false, func(f folder) error {
		name := f.resolve(name)
		if err := f.regular(name); err != nil {
			return err
		}
		if err := sharedfile.Retry(func() error { return f.root.Remove(name) }); err != nil {
			return fmt.Errorf("notes: %w", err)
		}
		return nil
	})
}

// CutIndex returns what of the index fits in front of the model, as valid UTF-8,
// and whether something was left out: only an index written by hand can be too large.
func CutIndex(text string) (string, bool) {
	text = strings.ToValidUTF8(text, "?")
	if len(text) <= MaxIndexBytes {
		return text, false
	}
	end := MaxIndexBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}

// folder is an open folder of notes, under its lock.
type folder struct {
	root  *os.Root
	files []File
}

func list(root *os.Root) ([]File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var out []File
	for _, e := range entries {
		if !e.Type().IsRegular() || checkName(e.Name()) != nil {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted meanwhile, by hand or by another process
		}
		if err != nil {
			return nil, err
		}
		out = append(out, File{e.Name(), info.Size()})
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// resolve gives a name one spelling on every system: that of the file already
// there, and IndexName for the index.
func (f folder) resolve(name string) string {
	if f.has(name) {
		return name
	}
	for _, file := range f.files {
		if strings.EqualFold(file.Name, name) {
			return file.Name
		}
	}
	if strings.EqualFold(name, IndexName) {
		return IndexName
	}
	return name
}

func (f folder) has(name string) bool {
	return slices.ContainsFunc(f.files, func(file File) bool { return file.Name == name })
}

// regular refuses links, folders and anything else that is not a plain file.
func (f folder) regular(name string) error {
	info, err := f.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("notes: there is no note %q: %w", name, fs.ErrNotExist)
	}
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("notes: %q is a link or a folder, not a note", name)
	}
	return nil
}

// readAll refuses a file too large to be a note, which read cuts.
func (f folder) readAll(name string) (string, error) {
	text, size, err := f.read(name)
	if err == nil && size > MaxTotalBytes {
		return "", fmt.Errorf("notes: %q is %d bytes, too large to read: replace or delete it", name, size)
	}
	return text, err
}

func (f folder) read(name string) (text string, size int64, err error) {
	if err := f.regular(name); err != nil {
		return "", 0, err
	}
	var data []byte
	err = sharedfile.Retry(func() error {
		file, err := f.root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		size = info.Size()
		data, err = io.ReadAll(io.LimitReader(file, MaxTotalBytes))
		return err
	})
	if err != nil {
		return "", 0, fmt.Errorf("notes: %w", err)
	}
	return string(data), size, nil
}

func (f folder) write(name, text string) error {
	if err := f.regular(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := f.fits(name, int64(len(text))); err != nil {
		return err
	}

	var b [8]byte
	_, _ = rand.Read(b[:])
	tmp := "." + hex.EncodeToString(b[:]) + ".tmp" // the leading dot keeps it out of the list
	file, err := f.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	_, err = file.WriteString(text)
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = sharedfile.Retry(func() error { return f.root.Rename(tmp, name) })
	}
	if err != nil {
		_ = f.root.Remove(tmp)
		return fmt.Errorf("notes: %w", err)
	}
	return nil
}

// fits checks the limits for a note that becomes size bytes. In a folder over
// the total, filled by hand, a write that does not grow it is still allowed.
func (f folder) fits(name string, size int64) error {
	var total, old int64
	for _, file := range f.files {
		total += file.Size
		if file.Name == name {
			old = file.Size
		}
	}
	limit := int64(MaxFileBytes)
	if strings.EqualFold(name, IndexName) {
		limit = MaxIndexBytes
	}
	var over string
	switch {
	case size > limit:
		over = fmt.Sprintf("%s would be %d bytes, its limit is %d", name, size, limit)
	case !f.has(name) && len(f.files) >= MaxFiles:
		over = fmt.Sprintf("%s would be one file too many", name)
	case size > old && total-old+size > MaxTotalBytes:
		over = fmt.Sprintf("the folder would hold %d bytes", total-old+size)
	default:
		return nil
	}
	return fmt.Errorf("notes: nothing was written: %s. Shorten the text, or shorten or delete notes you no longer need. Space used: %s", over, usage(f.files))
}

func usage(files []File) string {
	var total int64
	for _, file := range files {
		total += file.Size
	}
	return fmt.Sprintf("%d of %d bytes, %d of %d files", total, MaxTotalBytes, len(files), MaxFiles)
}

// checkName accepts the plain name of a Markdown file. The characters Windows
// refuses are refused everywhere: a folder of notes can move.
func checkName(name string) error {
	bad := !strings.HasSuffix(name, ".md") || strings.HasPrefix(name, ".") || len(name) > 128 ||
		!utf8.ValidString(name) || strings.ContainsAny(name, `/\<>:"|?*`) ||
		strings.ContainsFunc(name, unicode.IsControl) || !filepath.IsLocal(name)
	if bad {
		return fmt.Errorf("notes: %q is not a valid name: use a plain file name ending in .md, without folders, like %q", name, "alerts.md")
	}
	return nil
}
