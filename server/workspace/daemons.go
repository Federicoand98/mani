package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool/mcp"
)

// daemonPoll is how often the folder is scanned for saved manifests (M6-5).
const daemonPoll = 2 * time.Second

// daemonNow is the clock of the start retries; tests replace it.
var daemonNow = time.Now

// daemonHost runs the trigger daemon of every agent of the folder with
// run.triggers, not paused, whose lock this process holds (M6-5, M6-6). A
// scan replaces a daemon when its file changes, draining the old one first.
type daemonHost struct {
	s         *Server
	approvals *app.Approvals
	ctx       context.Context // the daemons' tasks; cancelled by stop
	cancel    context.CancelFunc
	mu        sync.Mutex
	pauseMu   sync.Mutex // schedules.json: read, change, write
	m         map[string]*hosted
	wg        sync.WaitGroup               // replacements in flight
	halting   func(rel string, drain bool) // test hook: a daemon is stopping
}

type hosted struct {
	version string // of the file the daemon was built from
	gen     int    // of the saved settings it was built with
	paused  bool
	name    string                 // identity.name, "" when the manifest has none
	trigs   []manifest.TriggerSpec // as declared: listed without a daemon too
	queue   string                 // run.scheduler.path as written; "" in memory
	state   string                 // active, paused, locked, error
	err     string
	signIn  bool // err is mcp.ErrNeedsSignIn (M7-11)
	retry   bool // an error from outside the file (provider, MCP server): tried again at retryAt
	fails   int  // failed starts in a row of this version, for the backoff (M7-7)
	retryAt time.Time
	d       *app.Daemon
	halt    func(drain bool) // stops d and releases its Runtime and lock; nil without d
	busy    bool             // being replaced: scans leave it alone
}

// hostedStatus is one agent's daemon as Schedules will show it.
type hostedStatus struct {
	Agent, Name, State, Err, Queue string
	SignIn                         bool
	Triggers                       []manifest.TriggerSpec
	Daemon                         *app.Daemon
}

func newDaemonHost(s *Server) *daemonHost {
	ctx, cancel := context.WithCancel(context.Background())
	return &daemonHost{
		s:         s,
		approvals: app.NewApprovals(filepath.Join(s.opt.Dir, ".mani", "approvals")),
		ctx:       ctx, cancel: cancel,
		m: map[string]*hosted{},
	}
}

// run scans now and then every daemonPoll until stop.
func (h *daemonHost) run() {
	t := time.NewTicker(daemonPoll)
	defer t.Stop()
	for {
		h.scan()
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// scan brings every agent's daemon in line with its file.
func (h *daemonHost) scan() {
	if h.ctx.Err() != nil {
		return
	}
	h.pauseMu.Lock() // a Pause saved mid-scan must not be undone by this scan's older read
	defer h.pauseMu.Unlock()
	paused, _ := h.paused()
	gen := h.s.agents.generation()
	seen := map[string]bool{}
	_ = h.s.eachManifest(func(rel, abs string, data []byte, _ time.Time) {
		seen[rel] = true
		h.reconcile(rel, abs, data, gen, paused[rel])
	})
	h.mu.Lock()
	gone := []string{}
	for rel := range h.m {
		if !seen[rel] {
			gone = append(gone, rel)
		}
	}
	h.mu.Unlock()
	for _, rel := range gone {
		h.reconcile(rel, "", nil, gen, false)
	}
}

// reconcile replaces the daemon of rel when its content, the saved
// settings, its pause, a lock held elsewhere or a failed start ask for it.
// data nil: the file is gone.
func (h *daemonHost) reconcile(rel, abs string, data []byte, gen int, paused bool) {
	v := ""
	if data != nil {
		v = version(data) // not the mtime: two saves can share it
	}
	h.mu.Lock()
	e := h.m[rel]
	unchanged := e != nil && e.version == v && e.gen == gen && e.paused == paused
	if h.ctx.Err() != nil || e != nil && (e.busy ||
		unchanged && e.state != "locked" && (!e.retry || daemonNow().Before(e.retryAt))) {
		h.mu.Unlock()
		return
	}
	if e == nil {
		e = &hosted{}
		h.m[rel] = e
	}
	fails := 0 // a save, new settings or a pause start the backoff over
	if unchanged && e.retry {
		fails = e.fails
	}
	e.busy = true
	old := e.halt
	h.wg.Add(1)
	h.mu.Unlock()

	go func() {
		defer h.wg.Done()
		if old != nil {
			old(true)
		}
		next := h.start(rel, abs, data, v, gen, paused, fails)
		h.mu.Lock()
		defer h.mu.Unlock()
		if next == nil {
			delete(h.m, rel)
			return
		}
		h.m[rel] = next
	}()
}

// start builds the daemon of rel; nil when the agent has no triggers (or no
// file). fails counts the starts of this version that already failed.
func (h *daemonHost) start(rel, abs string, data []byte, v string, gen int, paused bool, fails int) *hosted {
	if data == nil || h.ctx.Err() != nil {
		return nil
	}
	e := &hosted{version: v, gen: gen, paused: paused}
	spec, problems := manifest.Check(data, filepath.Dir(abs))
	if len(spec.Run.Triggers) == 0 {
		return e // no state: not listed, and not checked again until saved
	}
	e.name, e.trigs, e.queue = spec.Identity.Name, spec.Run.Triggers, spec.Run.Scheduler.Path
	fail := func(state, msg string) *hosted {
		e.state, e.err = state, msg
		return e
	}
	switch {
	case len(problems) > 0:
		return fail("error", problems[0].Message)
	case paused:
		return fail("paused", "")
	}

	lp, err := scheduler.LockPath(abs)
	if err != nil {
		return fail("error", err.Error())
	}
	lock, err := scheduler.AcquireLock(lp)
	if errors.Is(err, scheduler.ErrLocked) {
		return fail("locked", err.Error())
	} else if err != nil {
		return fail("error", err.Error())
	}
	h.s.anchor(&spec)
	spec.File = rel
	// Two agents on one durable queue would take each other's tasks.
	var qlock *scheduler.Lock
	if q := spec.Run.Scheduler.Path; q != "" {
		if qlock, err = scheduler.AcquireLock(filepath.Join(q, "queue.lock")); err != nil {
			lock.Release()
			var le *scheduler.LockedError
			if errors.As(err, &le) {
				return fail("locked", fmt.Sprintf("run.scheduler.path %s is used by another agent (pid %d)", q, le.PID))
			}
			return fail("error", err.Error())
		}
	}
	unlock := func() {
		if qlock != nil {
			qlock.Release()
		}
		lock.Release()
	}
	// ponytail: acquireAgent reads the file again; a save between the two
	// reads mixes versions until the next scan, which sees the new content.
	// M7-7: a provider or MCP server that does not answer is tried again
	// with the queue's backoff: base, base*2, base*4...
	retry := func(err error) *hosted {
		e.retry, e.fails, e.signIn = true, fails+1, errors.Is(err, mcp.ErrNeedsSignIn)
		// ponytail: the wait stops doubling at base*64 (32m by default), never
		// over a day, and the start is tried forever; give up after N if asked.
		wait := min(app.QueueBackoff(spec.Run.Scheduler.Retry), 24*time.Hour) << min(fails, 6)
		e.retryAt = daemonNow().Add(min(wait, 24*time.Hour))
		slog.Warn("[web]: agent daemon did not start, retrying", "agent", rel, "at", e.retryAt, "err", err)
		return fail("error", err.Error())
	}
	rt, release, err := h.s.acquireAgent(h.ctx, rel)
	if err != nil {
		unlock()
		return retry(err)
	}
	d, err := app.BuildDaemon(rt, spec, app.WithApprovals(h.approvals))
	if err != nil {
		release()
		unlock()
		return retry(err)
	}

	ctx, cancel := context.WithCancel(h.ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); d.Run(ctx) }()
	var once sync.Once
	e.d, e.state = d, "active"
	e.halt = func(drain bool) {
		once.Do(func() {
			if h.halting != nil {
				h.halting(rel, drain)
			}
			if drain {
				d.Drain() // the task in flight finishes
			}
			cancel()
			<-ended
			if q, err := d.QueueStats(); err == nil && q.Pending > 0 && spec.Run.Scheduler.Path == "" {
				slog.Warn("[web]: daemon stopped, the tasks waiting in its in-memory queue are dropped",
					"agent", rel, "tasks", q.Pending)
			}
			release()
			unlock()
		})
	}
	var qlost <-chan struct{} // nil: never
	if qlock != nil {
		qlost = qlock.Lost()
	}
	go func() {
		select {
		case <-lock.Lost(): // another process took it: stop now, the next scan retries
		case <-qlost:
		case <-ended:
			return
		}
		slog.Error("[web]: agent lock lost to another mani process", "agent", rel)
		e.halt(false)
		h.mu.Lock() // e may not be stored yet: mark it all the same
		e.d, e.halt, e.state, e.err = nil, nil, "locked", "lock lost to another mani process"
		h.mu.Unlock()
	}()
	return e
}

// paused reads the agents paused in Schedules (M6-5); no file is no pause.
func (h *daemonHost) paused() (map[string]bool, error) {
	var f struct {
		Paused []string `json:"paused"`
	}
	b, err := os.ReadFile(filepath.Join(h.s.opt.Dir, ".mani", "schedules.json"))
	if err == nil {
		err = json.Unmarshal(b, &f)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	out := map[string]bool{}
	for _, p := range f.Paused {
		out[p] = true
	}
	return out, err
}

// setPaused saves the pause of rel in schedules.json and applies it now.
func (h *daemonHost) setPaused(rel string, paused bool) error {
	h.pauseMu.Lock()
	all, err := h.paused()
	if err != nil { // rewriting it would resume every other paused agent
		h.pauseMu.Unlock()
		return fmt.Errorf("schedules.json: %w", err)
	}
	if all[rel] == paused {
		h.pauseMu.Unlock()
		return nil
	}
	all[rel] = paused
	f := struct {
		Paused []string `json:"paused"`
	}{Paused: []string{}}
	for p, on := range all {
		if on {
			f.Paused = append(f.Paused, p)
		}
	}
	sort.Strings(f.Paused)
	b, _ := json.MarshalIndent(f, "", "  ")
	path := filepath.Join(h.s.opt.Dir, ".mani", "schedules.json")
	err = os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		if err = os.WriteFile(path+".tmp", b, 0o644); err == nil {
			err = os.Rename(path+".tmp", path)
		}
	}
	h.pauseMu.Unlock()
	if err != nil {
		return err
	}
	h.scan()
	return nil
}

// lookup is the daemon of rel as status lists it.
func (h *daemonHost) lookup(rel string) (hostedStatus, bool) {
	for _, st := range h.status() {
		if st.Agent == rel {
			return st, true
		}
	}
	return hostedStatus{}, false
}

func (h *daemonHost) status() []hostedStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]hostedStatus, 0, len(h.m))
	for rel, e := range h.m {
		if e.state == "" { // no triggers, or first start still in flight
			continue
		}
		out = append(out, hostedStatus{Agent: rel, Name: e.name, State: e.state, Err: e.err, Queue: e.queue,
			SignIn: e.signIn, Triggers: e.trigs, Daemon: e.d})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out
}

// stop ends every daemon at once (hard stop: a task in flight is requeued, an
// approval left waiting expires at the next start) and releases the locks.
func (h *daemonHost) stop() {
	h.mu.Lock() // no reconcile adds to wg after this
	h.cancel()
	h.mu.Unlock()
	h.wg.Wait()
	h.mu.Lock()
	halts := []func(bool){}
	for _, e := range h.m {
		if e.halt != nil {
			halts = append(halts, e.halt)
		}
	}
	h.mu.Unlock()
	for _, f := range halts {
		f(false)
	}
}
