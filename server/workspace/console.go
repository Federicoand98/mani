package workspace

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// folderHeader names the folder a page was loaded for. A tab left on another one
// is refused, so it cannot write or delete in the folder that is active now.
const folderHeader = "X-Mani-Folder"

// Console is mani web: one active folder at a time (M8.5-7), each with its own
// Server, behind one handler and one sign-in.
type Console struct {
	opt    Options
	shared *shared
	mux    http.Handler // the routes about folders; the active Server answers the others
	store  *folderStore

	switching sync.Mutex // one switch at a time; Close waits for it
	closed    bool
	active    atomic.Pointer[activeFolder]
	found     atomic.Pointer[FoundFolder] // the notice of M8.5-17
}

type activeFolder struct {
	srv *Server
	h   http.Handler
}

func NewConsole(opt Options) *Console {
	c := &Console{opt: opt, shared: newShared(opt), store: &folderStore{home: opt.Home}}
	c.activate(opt.Dir)
	c.found.Store(c.lookAtStart())

	mux := http.NewServeMux()
	api := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, c.shared.auth.require(c.shared.sameOrigin(h)))
	}
	api("GET /api/folders/active", c.handleActiveFolder)
	api("POST /api/folders/open", c.handleOpenFolder)
	api("POST /api/folders/dismiss", c.handleDismissFound)
	c.mux = securityHeaders(mux)
	return c
}

func (c *Console) current() *Server { return c.active.Load().srv }

func (c *Console) activate(dir string) {
	opt := c.opt
	opt.Dir = dir
	srv := newServer(opt, c.shared)
	c.active.Store(&activeFolder{srv, srv.Handler()})
}

// StartDaemons runs the trigger daemons of the active folder until it changes.
func (c *Console) StartDaemons() { c.current().StartDaemons() }

// Close stops the active folder, after a switch in progress.
func (c *Console) Close() {
	c.switching.Lock()
	defer c.switching.Unlock()
	if !c.closed {
		c.closed = true
		c.current().Close()
	}
}

func (c *Console) Handler() http.Handler { return c.shared.hostCheck(http.HandlerFunc(c.serve)) }

func (c *Console) serve(w http.ResponseWriter, r *http.Request) {
	a := c.active.Load() // once: the folder checked is the one that answers
	switch r.URL.Path {
	case "/api/health", "/api/folders/active": // how a page learns that the folder changed
	default:
		if !strings.HasPrefix(r.URL.Path, "/api/") || !c.shared.auth.valid(r) {
			break // not signed in: the route answers 401, and the folder's path is not confirmed
		}
		dir, err := url.PathUnescape(r.Header.Get(folderHeader))
		if dir == "" && err == nil {
			dir = r.URL.Query().Get("folder") // a browser WebSocket cannot set headers
		}
		// The page knows the path from JSON, where a byte that is not UTF-8 is U+FFFD.
		if err != nil || dir != "" && dir != string([]rune(a.srv.opt.Dir)) {
			writeError(w, http.StatusPreconditionFailed, "mani moved to another folder: reload the page")
			return
		}
	}
	switch r.URL.Path {
	case "/api/folders/active", "/api/folders/open", "/api/folders/dismiss":
		c.mux.ServeHTTP(w, r)
	default:
		a.h.ServeHTTP(w, r)
	}
}

func (c *Console) handleActiveFolder(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, c.describe())
}

func (c *Console) describe() ActiveFolder {
	s := c.current()
	out := ActiveFolder{Path: s.opt.Dir, Home: c.opt.Home, Recent: []string{}, Replying: s.chats.replying(), Found: c.found.Load()}
	for _, h := range s.daemons.status() {
		if h.State == "active" {
			out.Schedules++
		}
	}
	for _, p := range c.store.read().Recent {
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() || samePath(p, s.opt.Dir) || samePath(p, c.opt.Home) {
			continue
		}
		if out.Recent = append(out.Recent, p); len(out.Recent) == maxRecent {
			break
		}
	}
	return out
}

// handleOpenFolder changes the active folder. The path is any folder of this
// machine, like the one of --dir: it is the user who picks it.
func (c *Console) handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	var in OpenFolder
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	if !c.switching.TryLock() {
		writeError(w, http.StatusConflict, "mani is already changing folder")
		return
	}
	defer c.switching.Unlock()
	if c.closed {
		writeError(w, http.StatusConflict, "mani is stopping")
		return
	}
	if err := c.open(in.Path, in.Check); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c.describe())
}

// open makes dir the active folder, or leaves everything as it is; with check it
// only says whether it can. Called with c.switching held.
func (c *Console) open(dir string, check bool) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%q is not a full path", dir)
	}
	dir = filepath.Clean(dir)
	if c.opt.Home != "" && (dir == c.opt.Home || samePath(dir, c.opt.Home)) {
		dir = c.opt.Home
		if !check {
			if err := EnsureHome(dir); err != nil {
				return err
			}
		} else if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return nil // created when it opens
		}
	}
	if err := readableFolder(dir); err != nil {
		return err
	}
	if check {
		return nil
	}
	if f := c.found.Load(); f != nil && samePath(f.Path, dir) {
		c.dismissFound()
	}
	old := c.current()
	if samePath(dir, old.opt.Dir) {
		return nil
	}
	if err := c.store.update(func(f *foldersFile) { f.remember(old.opt.Dir); f.remember(dir) }); err != nil {
		slog.Warn("[web]: recent folders not saved", "err", err)
	}
	// Requests go to the new folder first, so nothing starts in the one that
	// closes. Its daemons start last: an agent in both needs its lock released.
	c.activate(dir)
	old.Close()
	c.current().StartDaemons()
	return nil
}

func readableFolder(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("cannot open the folder: %w", err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("cannot read the folder: %w", err)
	}
	return nil
}

func (c *Console) handleDismissFound(w http.ResponseWriter, _ *http.Request) {
	c.dismissFound()
	w.WriteHeader(http.StatusNoContent)
}

// dismissFound drops the notice for good: it is shown for a folder once.
func (c *Console) dismissFound() {
	f := c.found.Swap(nil)
	if f == nil {
		return
	}
	if err := c.store.update(func(ff *foldersFile) { ff.Dismissed = append(ff.Dismissed, f.Path) }); err != nil {
		slog.Warn("[web]: the notice about a folder will show again", "folder", f.Path, "err", err)
	}
}
