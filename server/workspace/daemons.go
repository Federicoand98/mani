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
)

// daemonPoll is how often the folder is scanned for saved manifests (M6-5).
const daemonPoll = 2 * time.Second

// daemonHost runs the trigger daemon of every agent of the folder with
// run.triggers, not paused, whose lock this process holds (M6-5, M6-6). A
// scan replaces a daemon when its file changes, draining the old one first.
type daemonHost struct {
	s         *Server
	approvals *app.Approvals
	ctx       context.Context // the daemons' tasks; cancelled by stop
	cancel    context.CancelFunc
	mu        sync.Mutex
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
	retry   bool // an error from outside the file (provider, MCP server): the next scan tries again
	d       *app.Daemon
	halt    func(drain bool) // stops d and releases its Runtime and lock; nil without d
	busy    bool             // being replaced: scans leave it alone
}

// hostedStatus is one agent's daemon as Schedules will show it.
type hostedStatus struct {
	Agent, Name, State, Err, Queue string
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
	paused := h.paused()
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
	if h.ctx.Err() != nil || e != nil && (e.busy ||
		e.version == v && e.gen == gen && e.paused == paused && e.state != "locked" && !e.retry) {
		h.mu.Unlock()
		return
	}
	if e == nil {
		e = &hosted{}
		h.m[rel] = e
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
		next := h.start(rel, abs, data, v, gen, paused)
		h.mu.Lock()
		defer h.mu.Unlock()
		if next == nil {
			delete(h.m, rel)
			return
		}
		h.m[rel] = next
	}()
}

// start builds the daemon of rel; nil when the agent has no triggers (or no file).
func (h *daemonHost) start(rel, abs string, data []byte, v string, gen int, paused bool) *hosted {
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
	rt, release, err := h.s.acquireAgent(h.ctx, rel)
	if err != nil {
		unlock()
		// ponytail: retried every scan, no backoff; add one if a down
		// provider or MCP server makes the 2 s rebuilds costly.
		e.retry = true
		return fail("error", err.Error())
	}
	d, err := app.BuildDaemon(rt, spec, app.WithApprovals(h.approvals))
	if err != nil {
		release()
		unlock()
		e.retry = true
		return fail("error", err.Error())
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

// paused reads the agents paused in Schedules (M6-5).
func (h *daemonHost) paused() map[string]bool {
	var f struct {
		Paused []string `json:"paused"`
	}
	b, err := os.ReadFile(filepath.Join(h.s.opt.Dir, ".mani", "schedules.json"))
	if err == nil {
		_ = json.Unmarshal(b, &f)
	}
	out := map[string]bool{}
	for _, p := range f.Paused {
		out[p] = true
	}
	return out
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
			Triggers: e.trigs, Daemon: e.d})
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
