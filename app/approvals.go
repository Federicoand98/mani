package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
)

// Approval is an "ask" of an unattended run, parked until someone takes a
// Decision on it or it expires.
type Approval struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
	// Manifest is the file of the agent, which tells apart two agents with
	// the same name; empty when the daemon has no file (Recover uses Agent).
	Manifest string `json:"manifest,omitempty"`
	RunID    string `json:"run_id"`
	// Acting is who wants to use the tool and Caller who delegated to it, Depth
	// levels below Agent. All are empty when it is Agent itself.
	Acting  string         `json:"acting,omitempty"`
	Caller  string         `json:"caller,omitempty"`
	Depth   int            `json:"depth,omitempty"`
	Task    scheduler.Task `json:"task"`
	Tool    string         `json:"tool"`
	Risk    string         `json:"risk"`
	Preview string         `json:"preview"`
	Expires time.Time      `json:"expires"`
}

// ErrNotPending: the request is unknown, already decided or expired.
var ErrNotPending = errors.New("approval: not pending")

// Approvals holds the parked requests of the daemons of one process. Each one
// is also a file in dir, written when parked and removed when it ends, so the
// requests a dead process left behind can be told apart at the next start.
type Approvals struct {
	dir     string
	mu      sync.Mutex
	waiting map[string]*parked
}

type parked struct {
	req Approval
	at  time.Time
	ch  chan Decision // buffered 1: whoever removes the entry from waiting sends once
}

func NewApprovals(dir string) *Approvals {
	return &Approvals{dir: dir, waiting: map[string]*parked{}}
}

func (a *Approvals) path(id string) string { return filepath.Join(a.dir, id+".json") }

// Park waits for a Decision on req, at most wait. When ctx ends first (the
// process is stopping) the file stays on disk for Recover and ctx.Err() is
// returned.
func (a *Approvals) Park(ctx context.Context, req Approval, wait time.Duration) (Decision, error) {
	p, err := a.park(req, wait)
	if err != nil {
		return DenyExpired, err
	}
	return a.await(ctx, p, wait)
}

// park writes req to disk and makes it pending. Without the file a restart
// could not report the request, so a failed write is an error.
func (a *Approvals) park(req Approval, wait time.Duration) (*parked, error) {
	req.ID = newRunID()
	req.Expires = time.Now().Add(wait)
	b, err := json.MarshalIndent(req, "", "  ")
	if err == nil {
		err = os.MkdirAll(a.dir, 0o755)
	}
	if err == nil {
		err = os.WriteFile(a.path(req.ID), b, 0o644)
	}
	if err != nil {
		return nil, fmt.Errorf("approval: park: %w", err)
	}
	p := &parked{req: req, at: time.Now(), ch: make(chan Decision, 1)}
	a.mu.Lock()
	a.waiting[req.ID] = p
	a.mu.Unlock()
	return p, nil
}

func (a *Approvals) await(ctx context.Context, p *parked, wait time.Duration) (Decision, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case d := <-p.ch:
		return d, nil
	case <-timer.C:
		if a.take(p.req.ID) != nil {
			return DenyExpired, nil
		}
		return <-p.ch, nil // decided at the same instant: the Decision wins
	case <-ctx.Done():
		a.mu.Lock()
		_, live := a.waiting[p.req.ID]
		delete(a.waiting, p.req.ID)
		a.mu.Unlock()
		if !live { // decided as ctx ended: the Decision was accepted, keep it
			return <-p.ch, nil
		}
		return DenyExpired, ctx.Err()
	}
}

// take removes a waiting request and its file; nil when it is not waiting.
func (a *Approvals) take(id string) *parked {
	a.mu.Lock()
	p := a.waiting[id]
	delete(a.waiting, id)
	a.mu.Unlock()
	if p != nil {
		_ = os.Remove(a.path(id))
	}
	return p
}

// Pending lists the waiting requests, oldest first.
func (a *Approvals) Pending() []Approval {
	a.mu.Lock()
	ps := make([]*parked, 0, len(a.waiting))
	for _, p := range a.waiting {
		ps = append(ps, p)
	}
	a.mu.Unlock()
	sort.Slice(ps, func(i, j int) bool { return ps[i].at.Before(ps[j].at) })
	out := make([]Approval, len(ps))
	for i, p := range ps {
		out[i] = p.req
	}
	return out
}

// Decide takes the Decision on a waiting request: AllowOnce or Deny, once.
func (a *Approvals) Decide(id string, d Decision) error {
	if d != AllowOnce && d != Deny {
		return fmt.Errorf("approval: decision must be allow once or deny")
	}
	p := a.take(id)
	if p == nil {
		return ErrNotPending
	}
	p.ch <- d
	return nil
}

// Withdraw drops the waiting requests of a run that is over and says how many.
func (a *Approvals) Withdraw(runID string) int {
	a.mu.Lock()
	var ids []string
	for id, p := range a.waiting {
		if p.req.RunID == runID {
			ids = append(ids, id)
		}
	}
	a.mu.Unlock()
	n := 0
	for _, id := range ids {
		if p := a.take(id); p != nil {
			p.ch <- DenyExpired
			n++
		}
	}
	return n
}

// key is the agent's manifest file, or its name when it has none.
func (r Approval) key() string {
	if r.Manifest != "" {
		return r.Manifest
	}
	return r.Agent
}

// Recover ends the requests of agent (its manifest file, or its name when it
// has none) that a previous process left in dir:
// each is an expired permission in the journal, its run (if still running)
// ends in error and its task goes to failed, never back to pending, so no tool
// already executed runs twice. Call it before q.Recover.
func (a *Approvals) Recover(agent string, j journal.Journal, q scheduler.Queue) (int, error) {
	entries, err := os.ReadDir(a.dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(a.dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var req Approval
		if json.Unmarshal(b, &req) != nil || req.key() != agent {
			continue
		}
		a.mu.Lock()
		live := a.waiting[req.ID] != nil
		a.mu.Unlock()
		if live { // still waiting in this process (a daemon being replaced)
			continue
		}
		const reason = "approval expired: mani stopped while waiting"
		if j != nil {
			appendSafe(j, journal.RunEvent{
				RunID: req.RunID, Depth: req.Depth, At: time.Now(), Kind: journal.EvPermission,
				Data: withWho(map[string]any{"tool": req.Tool, "decision": journal.DecisionExpired, "origin": journal.OriginRestart},
					req.Acting, req.Caller),
			})
			if rec, err := j.Get(req.RunID); err == nil && rec.Status == "running" {
				_ = j.Finish(req.RunID, journal.RunOutcome{Status: "error", Error: reason})
			}
		}
		if err := q.Fail(req.Task, reason); err != nil {
			slog.Warn("[approvals]: recover: fail task", "task", req.Task.ID, "err", err)
		}
		_ = os.Remove(path)
		n++
	}
	return n, nil
}
