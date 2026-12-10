package app

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
)

// M6a, daemon introspection: what the console reads from a running Daemon (each trigger with
// its next and last start and the webhook error, the queue counts), RunNow with
// source=manual (M6-8) and Drain, the graceful stop that lets the task in flight finish.

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// runDaemon starts d.Run in the background; the returned channel closes when Run returns.
// The test cleanup cancels ctx and waits for it.
func runDaemon(t *testing.T, d *Daemon) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		d.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	return ended
}

func triggerByID(t *testing.T, d *Daemon, id string) TriggerStatus {
	t.Helper()
	for _, s := range d.Triggers() {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("trigger %q not in Triggers() = %+v", id, d.Triggers())
	return TriggerStatus{}
}

func claimTask(t *testing.T, q scheduler.Queue) scheduler.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	task, err := q.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	return task
}

func mustStats(t *testing.T, d *Daemon) scheduler.QueueStats {
	t.Helper()
	s, err := d.QueueStats()
	if err != nil {
		t.Fatalf("QueueStats: %v", err)
	}
	return s
}

// ---------------------------------------------------------------------------
// Triggers
// ---------------------------------------------------------------------------

func TestDaemon_TriggersBeforeRun(t *testing.T) {
	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Every("tick", time.Hour, "go", "")
	d.Daily("night", "03:00", "report", "", false)
	d.Webhook("127.0.0.1:0", webhookSpec{id: "hook", prompt: "p"})
	last := time.Date(2026, 6, 10, 8, 0, 0, 0, time.UTC)
	d.state.mark("tick", last)

	got := d.Triggers()
	want := []struct{ id, typ string }{{"tick", "every"}, {"night", "daily"}, {"hook", "webhook"}}
	if len(got) != len(want) {
		t.Fatalf("Triggers() = %+v, want %d triggers", got, len(want))
	}
	for i, w := range want {
		if got[i].ID != w.id || got[i].Type != w.typ {
			t.Errorf("Triggers()[%d] = %s/%s, want %s/%s (order of declaration)", i, got[i].ID, got[i].Type, w.id, w.typ)
		}
		if !got[i].Next.IsZero() {
			t.Errorf("trigger %s: Next = %s before Run, want zero", w.id, got[i].Next)
		}
		if got[i].Err != "" {
			t.Errorf("trigger %s: Err = %q before Run, want empty", w.id, got[i].Err)
		}
	}
	if !got[0].Last.Equal(last) {
		t.Errorf("tick Last = %s, want %s from the trigger state", got[0].Last, last)
	}
	if !got[1].Last.IsZero() {
		t.Errorf("night Last = %s, want zero (never started)", got[1].Last)
	}
}

func TestDaemon_TriggersNextAfterRun(t *testing.T) {
	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Every("tick", time.Hour, "go", "")
	d.Daily("night", "03:00", "report", "", false)
	d.Webhook("127.0.0.1:0", webhookSpec{id: "hook", prompt: "p"})

	before := time.Now()
	runDaemon(t, d)
	waitFor(t, "Next of the every and daily triggers", func() bool {
		return !triggerByID(t, d, "tick").Next.IsZero() && !triggerByID(t, d, "night").Next.IsZero()
	})
	after := time.Now()

	if next := triggerByID(t, d, "tick").Next; next.Before(before.Add(time.Hour)) || next.After(after.Add(time.Hour)) {
		t.Errorf("tick Next = %s, want start of Run + 1h (in [%s, %s])", next, before.Add(time.Hour), after.Add(time.Hour))
	}
	next := triggerByID(t, d, "night").Next
	if !next.Equal(nextOccurrence(before, 3, 0)) && !next.Equal(nextOccurrence(after, 3, 0)) {
		t.Errorf("night Next = %s, want the next 03:00 (%s)", next, nextOccurrence(after, 3, 0))
	}
	if hook := triggerByID(t, d, "hook"); !hook.Next.IsZero() {
		t.Errorf("webhook Next = %s, want zero (it has no schedule)", hook.Next)
	}
}

func TestDaemon_TriggersLastAfterFire(t *testing.T) {
	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Every("tick", 20*time.Millisecond, "go", "")

	before := time.Now()
	runDaemon(t, d)
	waitFor(t, "Last of the every trigger", func() bool { return !triggerByID(t, d, "tick").Last.IsZero() })
	if last := triggerByID(t, d, "tick").Last; last.Before(before) {
		t.Errorf("tick Last = %s, want a start after Run began (%s)", last, before)
	}
}

func TestDaemon_TriggersWebhookPortTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Webhook(ln.Addr().String(), webhookSpec{id: "hook", prompt: "p"})

	runDaemon(t, d)
	waitFor(t, "the webhook error", func() bool { return triggerByID(t, d, "hook").Err != "" })
}

// ---------------------------------------------------------------------------
// RunNow
// ---------------------------------------------------------------------------

func TestDaemon_RunNow(t *testing.T) {
	cases := []struct {
		name       string
		trigger    string
		wantPrompt string
		wantMemory string
	}{
		{"every", "tick", "go", "persistent"},
		{"daily", "night", "report", ""},
		{"webhook renders an empty body", "hook", renderWebhookPrompt("summarize: {{body}}", ""), "fresh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := scheduler.NewInMemoryQueue(10)
			d := NewTrigger(testRuntime(t, core.NewMock()), q)
			d.Every("tick", time.Hour, "go", "persistent")
			d.Daily("night", "03:00", "report", "", false)
			d.Webhook("127.0.0.1:0", webhookSpec{id: "hook", prompt: "summarize: {{body}}", memory: "fresh"})

			if err := d.RunNow(tc.trigger); err != nil {
				t.Fatalf("RunNow(%q): %v", tc.trigger, err)
			}
			task := claimTask(t, q)
			if task.Source != "manual" || task.Trigger != tc.trigger ||
				task.Prompt != tc.wantPrompt || task.Memory != tc.wantMemory {
				t.Errorf("task = %+v, want source=manual trigger=%s prompt=%q memory=%q",
					task, tc.trigger, tc.wantPrompt, tc.wantMemory)
			}
			if task.ID == "" {
				t.Error("task ID is empty")
			}
		})
	}
}

func TestDaemon_RunNowErrors(t *testing.T) {
	q := scheduler.NewInMemoryQueue(10)
	d := NewTrigger(testRuntime(t, core.NewMock()), q)
	d.Webhook("127.0.0.1:0", webhookSpec{id: "bare"}) // no prompt: with no body it renders empty

	if err := d.RunNow("nope"); !errors.Is(err, ErrUnknownTrigger) {
		t.Errorf("RunNow(unknown) = %v, want ErrUnknownTrigger", err)
	}
	if err := d.RunNow("bare"); err == nil {
		t.Error("RunNow on a webhook whose prompt renders empty must fail")
	}
	if s := mustStats(t, d); s.Pending != 0 {
		t.Errorf("pending = %d after failed RunNow, want 0", s.Pending)
	}
}

func TestDaemon_RunNowJournalsManualSource(t *testing.T) {
	rt := testRuntime(t, core.NewMock(core.RespText("done")))
	mem := journal.NewInMemory(100)
	rt.journal = mem
	d := NewTrigger(rt, scheduler.NewInMemoryQueue(10))
	d.Every("tick", time.Hour, "go", "")

	runDaemon(t, d)
	if err := d.RunNow("tick"); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	var runs []journal.RunMeta
	waitFor(t, "the manual run in the journal", func() bool {
		runs, _ = mem.List(journal.ListFilter{})
		return len(runs) == 1 && runs[0].Status != "running"
	})
	if runs[0].Source != "manual" {
		t.Errorf("run source = %q, want manual", runs[0].Source)
	}
}

// ---------------------------------------------------------------------------
// QueueStats
// ---------------------------------------------------------------------------

func TestDaemon_QueueStatsMirrorsQueue(t *testing.T) {
	q, err := scheduler.NewFileQueue(t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	d := NewTrigger(testRuntime(t, core.NewMock()), q)

	for _, id := range []string{"a", "b", "c"} {
		if err := q.Enqueue(scheduler.Task{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Fail(claimTask(t, q), "boom"); err != nil {
		t.Fatal(err)
	}
	claimTask(t, q) // left running

	want := scheduler.QueueStats{Pending: 1, Running: 1, Failed: 1}
	if got := mustStats(t, d); got != want {
		t.Errorf("Daemon.QueueStats = %+v, want %+v", got, want)
	}
}

// ---------------------------------------------------------------------------
// Drain
// ---------------------------------------------------------------------------

func TestDaemon_DrainLetsTaskInFlightFinish(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	mock := core.NewMockFunc(func([]core.Message, []core.ToolDefinition) core.LLMResponse {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return core.RespText("done")
	})
	rt := testRuntime(t, mock)
	mem := journal.NewInMemory(100)
	rt.journal = mem

	qdir := t.TempDir()
	q, err := scheduler.NewFileQueue(qdir, 10)
	if err != nil {
		t.Fatal(err)
	}
	d := NewTrigger(rt, q)

	if err := q.Enqueue(scheduler.Task{ID: "inflight", Source: "cron", Trigger: "tick", Prompt: "go"}); err != nil {
		t.Fatal(err)
	}
	ended := runDaemon(t, d)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the task never reached the model")
	}

	drained := make(chan struct{})
	go func() {
		d.Drain()
		close(drained)
	}()
	// Drain stops the intake before the worker is free to Claim again.
	waitFor(t, "intake stopped", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.intake.Err() != nil
	})
	if err := q.Enqueue(scheduler.Task{ID: "late", Source: "cron", Trigger: "tick", Prompt: "go"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-drained:
		t.Fatal("Drain returned while the task was still running")
	default:
	}
	close(release)

	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("Drain did not return after the task in flight ended")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after Drain")
	}

	if got := jsonFiles(t, filepath.Join(qdir, "done")); len(got) != 1 {
		t.Errorf("done/ = %v, want the task in flight Ack'd", got)
	}
	want := scheduler.QueueStats{Pending: 1} // only "late": the drained task was not retried
	if got := mustStats(t, d); got != want {
		t.Errorf("Stats after Drain = %+v, want %+v", got, want)
	}
	runs, _ := mem.List(journal.ListFilter{})
	if len(runs) != 1 || runs[0].Status != "ok" {
		t.Errorf("journal runs = %+v, want one run ended ok (not cancelled)", runs)
	}
}

func TestDaemon_DrainBeforeRunReturns(t *testing.T) {
	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	done := make(chan struct{})
	go func() {
		d.Drain()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Drain before Run must return immediately")
	}
}

// A replacement daemon must be able to bind the same webhook addr as soon as
// Drain returns (M6-5 swaps the daemon after a save).
func TestDaemon_DrainReleasesWebhookPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Webhook(addr, webhookSpec{id: "hook", prompt: "p"})
	runDaemon(t, d)
	waitFor(t, "webhook listening", func() bool {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})

	d.Drain()
	again, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("addr still bound after Drain: %v", err)
	}
	_ = again.Close()
}

// A Drain that lands before Run has started must still stop it: Run returns at once.
func TestDaemon_DrainBeforeRunStopsRun(t *testing.T) {
	d := NewTrigger(testRuntime(t, core.NewMock()), scheduler.NewInMemoryQueue(10))
	d.Every("tick", time.Hour, "go", "")
	d.Drain()
	ended := runDaemon(t, d)
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept going after an earlier Drain")
	}
}
