package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// M6-2: an "ask" in an unattended run is parked in app.Approvals until someone decides, the
// request expires, or the run is over. Each waiting request is a file in .mani/approvals/; a
// request left there by a process that stopped is expired on the next start and its task goes
// to failed/, never back to pending/.

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// pendingOne waits until exactly n requests are waiting and returns them.
func pendingN(t *testing.T, a *Approvals, n int) []Approval {
	t.Helper()
	var got []Approval
	waitFor(t, "pending approvals", func() bool {
		got = a.Pending()
		return len(got) == n
	})
	return got
}

// jsonFiles lists the *.json names in dir (missing dir = none).
func jsonFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	return out
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

type parkResult struct {
	d   Decision
	err error
}

// parkAsync parks req in the background; the result arrives on the returned channel.
func parkAsync(ctx context.Context, a *Approvals, req Approval, wait time.Duration) <-chan parkResult {
	ch := make(chan parkResult, 1)
	go func() {
		d, err := a.Park(ctx, req, wait)
		ch <- parkResult{d, err}
	}()
	return ch
}

func recv(t *testing.T, ch <-chan parkResult) parkResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("Park did not return")
		return parkResult{}
	}
}

func sampleApproval(agent, runID string) Approval {
	return Approval{
		Agent:   agent,
		RunID:   runID,
		Task:    scheduler.Task{ID: "task-" + runID, Source: "cron", Trigger: "tick", Prompt: "go"},
		Tool:    "danger",
		Risk:    core.RiskWrite.String(),
		Preview: "+ hello\n",
	}
}

// countingTool is a risky tool that counts its executions (race-safe).
func countingTool(name string, risk core.RiskLevel, n *atomic.Int32) tool.Tool {
	return tool.New(
		tool.ToolSchema{Name: name, InputSchema: tool.InputSchema{Type: "object"}},
		risk,
		func(context.Context, map[string]any) (string, error) {
			n.Add(1)
			return "ok", nil
		},
	)
}

// claimedTask puts a task in running/ of q, as a worker that claimed it would.
func claimedTask(t *testing.T, q *scheduler.FileQueue, task scheduler.Task) scheduler.Task {
	t.Helper()
	if err := q.Enqueue(task); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := q.Claim(ctx)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	return got
}

// leaveRequest parks req and stops the "process" while it waits: the file stays on disk.
func leaveRequest(t *testing.T, dir string, req Approval) {
	t.Helper()
	a := NewApprovals(dir)
	ctx, cancel := context.WithCancel(context.Background())
	ch := parkAsync(ctx, a, req, time.Hour)
	pendingN(t, a, 1)
	cancel()
	if r := recv(t, ch); r.err == nil {
		t.Fatal("Park with a cancelled ctx must return the ctx error")
	}
}

// ---------------------------------------------------------------------------
// Approvals
// ---------------------------------------------------------------------------

func TestApprovals_ParkWritesFileAndPending(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".mani", "approvals")
	a := NewApprovals(dir)
	req := sampleApproval("bot", "run-1")

	before := time.Now()
	ch := parkAsync(context.Background(), a, req, time.Minute)
	got := pendingN(t, a, 1)[0]

	if got.ID == "" {
		t.Fatal("Park must set the ID")
	}
	if got.Agent != "bot" || got.RunID != "run-1" || got.Tool != "danger" ||
		got.Risk != req.Risk || got.Preview != req.Preview || got.Task.ID != req.Task.ID {
		t.Errorf("pending request = %+v, want the parked fields of %+v", got, req)
	}
	if got.Expires.Before(before.Add(time.Minute)) || got.Expires.After(time.Now().Add(time.Minute)) {
		t.Errorf("Expires = %s, want now+1m", got.Expires)
	}
	if !fileExists(filepath.Join(dir, got.ID+".json")) {
		t.Errorf("request file %s.json not written in %s (found %v)", got.ID, dir, jsonFiles(t, dir))
	}

	if err := a.Decide(got.ID, Deny); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	recv(t, ch)
}

func TestApprovals_Decide(t *testing.T) {
	cases := []struct {
		name string
		d    Decision
	}{
		{"allow once", AllowOnce},
		{"deny", Deny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			a := NewApprovals(dir)
			ch := parkAsync(context.Background(), a, sampleApproval("bot", "run-1"), time.Minute)
			id := pendingN(t, a, 1)[0].ID

			if err := a.Decide(id, tc.d); err != nil {
				t.Fatalf("Decide(%v) = %v, want nil", tc.d, err)
			}
			r := recv(t, ch)
			if r.err != nil || r.d != tc.d {
				t.Errorf("Park = (%v, %v), want (%v, nil)", r.d, r.err, tc.d)
			}
			if fileExists(filepath.Join(dir, id+".json")) {
				t.Error("request file must be removed once decided")
			}
			if n := len(a.Pending()); n != 0 {
				t.Errorf("Pending() has %d requests after Decide, want 0", n)
			}

			// accepted once
			if err := a.Decide(id, AllowOnce); !errors.Is(err, ErrNotPending) {
				t.Errorf("second Decide = %v, want ErrNotPending", err)
			}
		})
	}
}

func TestApprovals_DecideRejects(t *testing.T) {
	a := NewApprovals(t.TempDir())
	if err := a.Decide("nope", AllowOnce); !errors.Is(err, ErrNotPending) {
		t.Errorf("Decide(unknown id) = %v, want ErrNotPending", err)
	}

	ch := parkAsync(context.Background(), a, sampleApproval("bot", "run-1"), time.Minute)
	id := pendingN(t, a, 1)[0].ID

	// Only AllowOnce and Deny are decisions a person can give here.
	for _, d := range []Decision{AllowAlways, AllowRemembered, DenyExpired, DenyUnattended} {
		if err := a.Decide(id, d); err == nil {
			t.Errorf("Decide(id, %v) = nil, want an error", d)
		}
	}
	if n := len(a.Pending()); n != 1 {
		t.Fatalf("a rejected decision must leave the request waiting, Pending() = %d", n)
	}

	if err := a.Decide(id, Deny); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	recv(t, ch)
}

func TestApprovals_PendingOldestFirst(t *testing.T) {
	a := NewApprovals(t.TempDir())
	ch1 := parkAsync(context.Background(), a, sampleApproval("bot", "run-1"), time.Minute)
	pendingN(t, a, 1)
	time.Sleep(2 * time.Millisecond) // distinct park times
	ch2 := parkAsync(context.Background(), a, sampleApproval("bot", "run-2"), time.Minute)
	got := pendingN(t, a, 2)

	if got[0].RunID != "run-1" || got[1].RunID != "run-2" {
		t.Errorf("Pending() order = [%s %s], want [run-1 run-2]", got[0].RunID, got[1].RunID)
	}
	for _, p := range got {
		_ = a.Decide(p.ID, Deny)
	}
	recv(t, ch1)
	recv(t, ch2)
}

func TestApprovals_Expiry(t *testing.T) {
	dir := t.TempDir()
	a := NewApprovals(dir)
	ch := parkAsync(context.Background(), a, sampleApproval("bot", "run-1"), 150*time.Millisecond)
	id := pendingN(t, a, 1)[0].ID

	r := recv(t, ch)
	if r.err != nil || r.d != DenyExpired {
		t.Errorf("Park = (%v, %v), want (DenyExpired, nil)", r.d, r.err)
	}
	if fileExists(filepath.Join(dir, id+".json")) {
		t.Error("request file must be removed when it expires")
	}
	if n := len(a.Pending()); n != 0 {
		t.Errorf("Pending() = %d after expiry, want 0", n)
	}
	if err := a.Decide(id, AllowOnce); !errors.Is(err, ErrNotPending) {
		t.Errorf("Decide(expired id) = %v, want ErrNotPending", err)
	}
}

func TestApprovals_Withdraw(t *testing.T) {
	dir := t.TempDir()
	a := NewApprovals(dir)
	chA1 := parkAsync(context.Background(), a, sampleApproval("bot", "run-A"), time.Minute)
	chA2 := parkAsync(context.Background(), a, sampleApproval("bot", "run-A"), time.Minute)
	chB := parkAsync(context.Background(), a, sampleApproval("bot", "run-B"), time.Minute)
	pendingN(t, a, 3)

	a.Withdraw("run-A")

	for i, ch := range []<-chan parkResult{chA1, chA2} {
		r := recv(t, ch)
		if r.err != nil || r.d != DenyExpired {
			t.Errorf("withdrawn Park %d = (%v, %v), want (DenyExpired, nil)", i, r.d, r.err)
		}
	}
	left := a.Pending()
	if len(left) != 1 || left[0].RunID != "run-B" {
		t.Fatalf("Pending() after Withdraw(run-A) = %+v, want only run-B", left)
	}
	if files := jsonFiles(t, dir); len(files) != 1 || files[0] != left[0].ID+".json" {
		t.Errorf("files after Withdraw = %v, want only %s.json", files, left[0].ID)
	}

	_ = a.Decide(left[0].ID, Deny)
	recv(t, chB)
}

func TestApprovals_CtxCancelKeepsFile(t *testing.T) {
	dir := t.TempDir()
	a := NewApprovals(dir)
	ctx, cancel := context.WithCancel(context.Background())
	ch := parkAsync(ctx, a, sampleApproval("bot", "run-1"), time.Minute)
	id := pendingN(t, a, 1)[0].ID

	cancel()
	r := recv(t, ch)
	if r.d != DenyExpired || !errors.Is(r.err, context.Canceled) {
		t.Errorf("Park = (%v, %v), want (DenyExpired, context.Canceled)", r.d, r.err)
	}
	if !fileExists(filepath.Join(dir, id+".json")) {
		t.Error("a process stopping must keep the request file for the next Recover")
	}
}

func TestApprovals_Recover(t *testing.T) {
	for _, withJournal := range []bool{true, false} {
		name := "nil journal"
		if withJournal {
			name = "journal"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, ".mani", "approvals")
			qdir := filepath.Join(root, "queue")
			q, err := scheduler.NewFileQueue(qdir, 0)
			if err != nil {
				t.Fatal(err)
			}

			task := claimedTask(t, q, scheduler.Task{ID: "t1", Source: "cron", Trigger: "tick", Prompt: "go"})
			mine := sampleApproval("bot", "run-1")
			mine.Task = task
			leaveRequest(t, dir, mine)
			other := sampleApproval("other", "run-9")
			leaveRequest(t, dir, other)
			otherFiles := len(jsonFiles(t, dir)) - 1

			var j journal.Journal
			mem := journal.NewInMemory(100)
			if withJournal {
				j = mem
				if err := mem.Start(journal.RunRecord{ID: "run-1", Source: "cron", StartedAt: time.Now(), Status: "running"}); err != nil {
					t.Fatal(err)
				}
			}

			a := NewApprovals(dir)
			n, err := a.Recover("bot", j, q)
			if err != nil || n != 1 {
				t.Fatalf("Recover = (%d, %v), want (1, nil)", n, err)
			}

			files := jsonFiles(t, dir)
			if len(files) != otherFiles || otherFiles != 1 {
				t.Errorf("files after Recover = %v, want only the other agent's request", files)
			}
			if got := jsonFiles(t, filepath.Join(qdir, "failed")); len(got) != 1 {
				t.Errorf("failed/ = %v, want the task of the leftover request", got)
			}
			for _, s := range []string{"pending", "running", "done"} {
				if got := jsonFiles(t, filepath.Join(qdir, s)); len(got) != 0 {
					t.Errorf("%s/ = %v, want empty", s, got)
				}
			}
			if len(a.Pending()) != 0 {
				t.Error("a recovered request is not waiting anymore")
			}

			if !withJournal {
				return
			}
			rec, err := mem.Get("run-1")
			if err != nil {
				t.Fatal(err)
			}
			if rec.Status != "error" {
				t.Errorf("run status = %q, want error", rec.Status)
			}
			found := false
			for _, ev := range rec.Events {
				if ev.Kind == journal.EvPermission && ev.RunID == "run-1" &&
					ev.Data["tool"] == "danger" && ev.Data["decision"] == journal.DecisionExpired &&
					ev.Data["origin"] == journal.OriginRestart {
					found = true
				}
			}
			if !found {
				t.Errorf("journal events = %+v, want a permission event tool=danger decision=expired origin=restart", rec.Events)
			}
		})
	}
}

func TestApprovals_RecoverLeavesFinishedRunAlone(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "approvals")
	q, err := scheduler.NewFileQueue(filepath.Join(root, "queue"), 0)
	if err != nil {
		t.Fatal(err)
	}
	req := sampleApproval("bot", "run-1")
	req.Task = claimedTask(t, q, scheduler.Task{ID: "t1", Prompt: "go"})
	leaveRequest(t, dir, req)

	mem := journal.NewInMemory(100)
	_ = mem.Start(journal.RunRecord{ID: "run-1", StartedAt: time.Now(), Status: "running"})
	_ = mem.Finish("run-1", journal.RunOutcome{Status: "cancelled"})

	if _, err := NewApprovals(dir).Recover("bot", mem, q); err != nil {
		t.Fatal(err)
	}
	rec, _ := mem.Get("run-1")
	if rec.Status != "cancelled" {
		t.Errorf("status = %q, want cancelled: only a run still running is finished as error", rec.Status)
	}
}

// ---------------------------------------------------------------------------
// PermissionRequestPayload.RunID
// ---------------------------------------------------------------------------

func TestPermissionRequest_CarriesRunID(t *testing.T) {
	var ran atomic.Int32
	rt := testRuntime(t, core.NewMock(
		core.RespToolCall("1", "danger", map[string]any{"content": "hello"}),
		core.RespText("done"),
	))
	rt.WithTool(countingTool("danger", core.RiskWrite, &ran))
	registerToolsPolicy(rt, map[string]manifest.RiskPolicy{"danger": manifest.RiskPolicyAsk})

	var asked, done string
	for ev := range rt.Execute(context.Background(), "go") {
		switch p := ev.Payload.(type) {
		case PermissionRequestPayload:
			asked = p.RunID
			p.Respond <- Deny
		case DonePayload:
			done = p.RunID
		}
	}
	if asked == "" || asked != done {
		t.Errorf("PermissionRequestPayload.RunID = %q, want the run's ID %q", asked, done)
	}
}

// ---------------------------------------------------------------------------
// Daemon
// ---------------------------------------------------------------------------

type daemonFixture struct {
	rt    *Runtime
	d     *Daemon
	qdir  string
	ran   *atomic.Int32
	mem   *journal.InMemory
	mock  *core.MockClient
	stop  context.CancelFunc
	ended chan struct{}
}

// newApprovalDaemon builds a daemon (FileQueue in a temp dir, no triggers) whose model calls
// the risky tool "danger" under policy ask, then answers. approvalTimeout "" = default.
func newApprovalDaemon(t *testing.T, root, approvalTimeout string, opts ...DaemonOption) *daemonFixture {
	t.Helper()
	var ran atomic.Int32
	mock := core.NewMock(
		core.RespToolCall("1", "danger", map[string]any{"content": "hello"}),
		core.RespText("done"),
	)
	rt := testRuntime(t, mock)
	rt.WithTool(countingTool("danger", core.RiskWrite, &ran))
	registerToolsPolicy(rt, map[string]manifest.RiskPolicy{"danger": manifest.RiskPolicyAsk})
	mem := journal.NewInMemory(100)
	rt.journal = mem
	rt.agentInfo = journal.Agent{Name: "bot"}

	qdir := filepath.Join(root, "queue")
	spec := manifest.Spec{}
	spec.Identity.Name = "bot"
	spec.Run.Scheduler.Path = qdir
	spec.Run.ApprovalTimeout = approvalTimeout
	d, err := BuildDaemon(rt, spec, opts...)
	if err != nil {
		t.Fatalf("BuildDaemon: %v", err)
	}
	return &daemonFixture{rt: rt, d: d, qdir: qdir, ran: &ran, mem: mem, mock: mock}
}

func (f *daemonFixture) enqueue(t *testing.T, id string) {
	t.Helper()
	if err := f.d.queue.Enqueue(scheduler.Task{ID: id, Source: "cron", Trigger: "tick", Prompt: "go"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
}

func (f *daemonFixture) start() {
	ctx, cancel := context.WithCancel(context.Background())
	f.stop = cancel
	f.ended = make(chan struct{})
	go func() {
		defer close(f.ended)
		f.d.Run(ctx)
	}()
}

func (f *daemonFixture) shutdown(t *testing.T) {
	t.Helper()
	f.stop()
	select {
	case <-f.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop")
	}
}

func (f *daemonFixture) count(t *testing.T, state string) int {
	return len(jsonFiles(t, filepath.Join(f.qdir, state)))
}

// permissionDecisions returns every decision the journal recorded for "danger".
func (f *daemonFixture) permissionDecisions(t *testing.T) []any {
	t.Helper()
	metas, err := f.mem.List(journal.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	for _, m := range metas {
		rec, err := f.mem.Get(m.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range rec.Events {
			if ev.Kind == journal.EvPermission && ev.Data["tool"] == "danger" {
				out = append(out, ev.Data["decision"])
			}
		}
	}
	return out
}

// permissionOrigins returns the origin of every decision the journal recorded for "danger".
func (f *daemonFixture) permissionOrigins(t *testing.T) []any {
	t.Helper()
	metas, err := f.mem.List(journal.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	for _, m := range metas {
		rec, err := f.mem.Get(m.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range rec.Events {
			if ev.Kind == journal.EvPermission && ev.Data["tool"] == "danger" {
				out = append(out, ev.Data["origin"])
			}
		}
	}
	return out
}

func TestDaemon_WithoutApprovalsDeniesUnattended(t *testing.T) {
	f := newApprovalDaemon(t, t.TempDir(), "")
	f.enqueue(t, "t1")
	f.start()
	waitFor(t, "task acked", func() bool { return f.count(t, "done") == 1 })
	f.shutdown(t)

	if f.ran.Load() != 0 {
		t.Error("without WithApprovals an ask must be denied, but the tool ran")
	}
	if got := f.permissionDecisions(t); len(got) != 1 || got[0] != journal.DecisionUnattended {
		t.Errorf("journal decisions = %v, want [unattended]", got)
	}
	if got := f.permissionOrigins(t); len(got) != 1 || got[0] != journal.OriginUnattended {
		t.Errorf("journal origins = %v, want [unattended]", got)
	}
}

func TestDaemon_WithApprovals(t *testing.T) {
	cases := []struct {
		name     string
		d        Decision
		wantRuns int32
		wantJ    string
	}{
		{"allow once runs the tool", AllowOnce, 1, journal.DecisionAllowed},
		{"deny blocks the tool", Deny, 0, journal.DecisionDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			adir := filepath.Join(root, ".mani", "approvals")
			a := NewApprovals(adir)
			f := newApprovalDaemon(t, root, "1m", WithApprovals(a))
			f.enqueue(t, "t1")
			before := time.Now()
			f.start()
			defer f.shutdown(t)

			req := pendingN(t, a, 1)[0]
			if req.Agent != "bot" || req.RunID == "" || req.Task.ID != "t1" ||
				req.Tool != "danger" || req.Risk != core.RiskWrite.String() || req.Preview != "+ hello\n" {
				t.Errorf("parked request = %+v, want agent bot, a run id, task t1, tool danger, risk write, the preview", req)
			}
			if d := req.Expires.Sub(before); d < time.Minute || d > time.Minute+10*time.Second {
				t.Errorf("Expires in %s, want run.approval_timeout (1m)", d)
			}
			if !fileExists(filepath.Join(adir, req.ID+".json")) {
				t.Errorf("request file missing in %s", adir)
			}

			if err := a.Decide(req.ID, tc.d); err != nil {
				t.Fatalf("Decide: %v", err)
			}
			waitFor(t, "task acked", func() bool { return f.count(t, "done") == 1 })

			if got := f.ran.Load(); got != tc.wantRuns {
				t.Errorf("tool ran %d times, want %d", got, tc.wantRuns)
			}
			if got := f.permissionDecisions(t); len(got) != 1 || got[0] != tc.wantJ {
				t.Errorf("journal decisions = %v, want [%s]", got, tc.wantJ)
			}
			if got := f.permissionOrigins(t); len(got) != 1 || got[0] != journal.OriginWeb {
				t.Errorf("journal origins = %v, want [web]", got)
			}
			if files := jsonFiles(t, adir); len(files) != 0 {
				t.Errorf("approval files left = %v, want none", files)
			}
		})
	}
}

func TestDaemon_ApprovalTimeoutExpires(t *testing.T) {
	root := t.TempDir()
	adir := filepath.Join(root, "approvals")
	a := NewApprovals(adir)
	f := newApprovalDaemon(t, root, "100ms", WithApprovals(a))
	f.enqueue(t, "t1")
	f.start()
	waitFor(t, "task acked", func() bool { return f.count(t, "done") == 1 })
	f.shutdown(t)

	if f.ran.Load() != 0 {
		t.Error("an expired request must deny the tool")
	}
	if got := f.permissionDecisions(t); len(got) != 1 || got[0] != journal.DecisionExpired {
		t.Errorf("journal decisions = %v, want [expired]", got)
	}
	if got := f.permissionOrigins(t); len(got) != 1 || got[0] != journal.OriginTimeout {
		t.Errorf("journal origins = %v, want [timeout]", got)
	}
	if files := jsonFiles(t, adir); len(files) != 0 {
		t.Errorf("approval files left = %v, want none", files)
	}
}

func TestDaemon_ShutdownWhileWaitingFailsTask(t *testing.T) {
	root := t.TempDir()
	adir := filepath.Join(root, "approvals")
	a := NewApprovals(adir)
	f := newApprovalDaemon(t, root, "1m", WithApprovals(a))
	f.enqueue(t, "t1")
	f.start()
	req := pendingN(t, a, 1)[0]

	f.shutdown(t)

	if got := f.count(t, "failed"); got != 1 {
		t.Errorf("failed/ has %d tasks, want 1: a run cancelled while waiting goes to Fail", got)
	}
	if got := f.count(t, "pending"); got != 0 {
		t.Errorf("pending/ has %d tasks, want 0: it must not be retried", got)
	}
	if f.ran.Load() != 0 {
		t.Error("the tool ran without a decision")
	}
	if !fileExists(filepath.Join(adir, req.ID+".json")) {
		t.Error("the request file must stay for the next Recover")
	}
}

func TestDaemon_RunOverWhileWaitingFailsTask(t *testing.T) {
	root := t.TempDir()
	adir := filepath.Join(root, "approvals")
	a := NewApprovals(adir)
	f := newApprovalDaemon(t, root, "1m", WithApprovals(a))
	f.rt.maxDuration = 150 * time.Millisecond // shorter than approval_timeout
	f.enqueue(t, "t1")
	f.start()
	defer f.shutdown(t)

	// the worker must not wait for approval_timeout once the run is over
	waitFor(t, "task failed", func() bool { return f.count(t, "failed") == 1 })
	if got := f.count(t, "pending"); got != 0 {
		t.Errorf("pending/ has %d tasks, want 0: a run over while waiting is not retried", got)
	}
	if f.ran.Load() != 0 {
		t.Error("the tool ran without a decision")
	}
	if got := a.Pending(); len(got) != 0 {
		t.Errorf("pending requests = %v, want none once the run is over", got)
	}
	if files := jsonFiles(t, adir); len(files) != 0 {
		t.Errorf("approval files left = %v, want none", files)
	}
}

func TestApprovals_RecoverSkipsLiveRequests(t *testing.T) {
	dir := t.TempDir()
	a := NewApprovals(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := parkAsync(ctx, a, sampleApproval("bot", "run-1"), time.Minute)
	req := pendingN(t, a, 1)[0]

	q, err := scheduler.NewFileQueue(filepath.Join(t.TempDir(), "q"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.Recover("bot", nil, q); err != nil || n != 0 {
		t.Fatalf("Recover = %d, %v; want 0, nil: a request waiting in this process is live", n, err)
	}
	if !fileExists(filepath.Join(dir, req.ID+".json")) {
		t.Error("Recover removed the file of a live request")
	}
	if err := a.Decide(req.ID, AllowOnce); err != nil {
		t.Fatalf("Decide after Recover: %v", err)
	}
	if r := recv(t, res); r.d != AllowOnce {
		t.Errorf("Park = %v, want AllowOnce", r.d)
	}
}

func TestDaemon_RecoversApprovalsBeforeQueue(t *testing.T) {
	root := t.TempDir()
	adir := filepath.Join(root, "approvals")

	// The previous process: claimed t1, parked an ask, then died.
	q, err := scheduler.NewFileQueue(filepath.Join(root, "queue"), 0)
	if err != nil {
		t.Fatal(err)
	}
	task := claimedTask(t, q, scheduler.Task{ID: "t1", Source: "cron", Trigger: "tick", Prompt: "go"})
	req := sampleApproval("bot", "run-old")
	req.Task = task
	leaveRequest(t, adir, req)

	a := NewApprovals(adir)
	f := newApprovalDaemon(t, root, "1m", WithApprovals(a))
	_ = f.mem.Start(journal.RunRecord{ID: "run-old", Source: "cron", StartedAt: time.Now(), Status: "running"})
	f.start()
	waitFor(t, "leftover task failed", func() bool { return f.count(t, "failed") == 1 })
	f.shutdown(t)

	for _, s := range []string{"pending", "running", "done"} {
		if got := f.count(t, s); got != 0 {
			t.Errorf("%s/ has %d tasks, want 0: the leftover task must not be requeued", s, got)
		}
	}
	if n := len(f.mock.Sent); n != 0 {
		t.Errorf("the model was called %d times: the leftover task ran again", n)
	}
	if files := jsonFiles(t, adir); len(files) != 0 {
		t.Errorf("approval files left = %v, want none", files)
	}
	if rec, err := f.mem.Get("run-old"); err != nil || rec.Status != "error" {
		t.Errorf("old run = (%q, %v), want status error", rec.Status, err)
	}
}

// Two manifests with the same identity.name: each daemon recovers only the
// requests of its own file, or the other agent's task would run again.
func TestApprovals_RecoverTellsSameNamedAgentsApartByManifest(t *testing.T) {
	dir := t.TempDir()
	prev := NewApprovals(dir)
	for _, m := range []string{"a.yaml", "copy/a.yaml"} {
		r := sampleApproval("bot", "run-"+m)
		r.Manifest = m
		if _, err := prev.park(r, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	q, err := scheduler.NewFileQueue(filepath.Join(t.TempDir(), "q"), 0)
	if err != nil {
		t.Fatal(err)
	}
	next := NewApprovals(dir) // a new process: nothing live
	if n, err := next.Recover("bot", nil, q); err != nil || n != 0 {
		t.Fatalf("Recover(bot) = %d, %v; want 0: requests with a file match by file", n, err)
	}
	if n, err := next.Recover("a.yaml", nil, q); err != nil || n != 1 {
		t.Fatalf("Recover(a.yaml) = %d, %v; want 1", n, err)
	}
	if n, err := next.Recover("copy/a.yaml", nil, q); err != nil || n != 1 {
		t.Fatalf("Recover(copy/a.yaml) = %d, %v; want 1: the other file's request was taken", n, err)
	}
}

// A parked request names its agent and manifest even when the journal is off:
// the console shows them, and Recover keys on them.
func TestBuild_AgentInfoWithoutJournal(t *testing.T) {
	s := manifest.Default()
	s.Identity.Provider = "ollama"
	s.Identity.Name = "asker"
	s.File = "agents/asker.yaml"
	s.Observability.Journal.Enabled = false

	rt, err := Build(t.Context(), s)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer rt.Close()
	if rt.agentInfo.Name != "asker" || rt.agentInfo.Manifest != "agents/asker.yaml" {
		t.Errorf("agentInfo = %+v, want name asker and manifest agents/asker.yaml", rt.agentInfo)
	}
}
