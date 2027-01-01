package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
)

// Policy: how the deamon should respond to permission prompts
type Policy int

const (
	PolicyDeny Policy = iota
	PolicyAllow
)

// type scheduler.Task struct {
// 	Source string // "cron" | "webhook
// 	Prompt string
// }

type cronSpec struct {
	id       string
	interval time.Duration
	prompt   string
	memory   string
}

type dailySpec struct {
	id      string
	hour    int
	minute  int
	prompt  string
	memory  string
	catchUp bool
}

type webhookSpec struct {
	id     string
	path   string
	prompt string
	memory string
	token  string
}

type Daemon struct {
	rt          *Runtime
	queue       scheduler.Queue
	crons       []cronSpec
	dailies     []dailySpec
	webhooks    []webhookSpec
	addr        string
	policy      Policy
	concurrency int
	maxAttempts int           // tentativi massimi per task
	backoff     time.Duration // backoff base (esponenziale sui tentativi)
	state       *triggerState
	// approvals, when set, parks the asks for approvalWait instead of
	// denying them as unattended.
	approvals    *Approvals
	approvalWait time.Duration

	// introspection, read by the console (Triggers, Drain)
	mu         sync.Mutex
	order      []triggerRef         // declaration order of the triggers
	next       map[string]time.Time // next scheduled start, set while running
	webhookErr string               // why the webhook server is not listening
	intake     context.Context      // set while Run is running, done once draining
	stopIntake context.CancelFunc
	drained    bool          // Drain came before Run: Run returns at once
	ended      chan struct{} // closed when Run returns
}

type triggerRef struct{ id, typ string }

// TriggerStatus is what the console shows of one trigger. Next is zero for a
// webhook and before Run; Err says why a webhook is not listening.
type TriggerStatus struct {
	ID, Type   string
	Next, Last time.Time
	Err        string
}

// ErrUnknownTrigger: RunNow got an id no trigger of this daemon has.
var ErrUnknownTrigger = errors.New("unknown trigger")

const maxWebhookBody = 64 << 10 // 64KB

func NewTrigger(rt *Runtime, q scheduler.Queue) *Daemon {
	return &Daemon{
		rt:          rt,
		queue:       q,
		policy:      PolicyDeny,
		maxAttempts: 3,
		backoff:     30 * time.Second,
		// stato in RAM: BuildDaemon lo sostituisce con quello persistente se c'e' un path.
		// Inizializzarlo qui evita il nil-panic per chi usa NewTrigger come libreria.
		state: loadTriggerState(""),
	}
}

// Every schedules a cron job that will prompt the agent at the specified interval
func (d *Daemon) Every(id string, interval time.Duration, prompt, memory string) *Daemon {
	d.crons = append(d.crons, cronSpec{id: id, interval: interval, prompt: prompt, memory: memory})
	d.order = append(d.order, triggerRef{id, "every"})
	return d
}

// Daily schedules a daily job that will prompt the agent at the specified time
func (d *Daemon) Daily(id, clock, prompt, memory string, catchUp bool) *Daemon {
	h, m, err := manifest.ParseClock(clock)
	if err != nil {
		slog.Error("[daemon]: daily trigger disabled, invalid time", "trigger", id, "at", clock, "err", err)
		return d
	}

	d.dailies = append(d.dailies, dailySpec{
		id: id, hour: h, minute: m, prompt: prompt, memory: memory, catchUp: catchUp,
	})
	d.order = append(d.order, triggerRef{id, "daily"})
	return d
}

func (d *Daemon) Webhook(addr string, w webhookSpec) *Daemon {
	if addr != "" {
		d.addr = addr
	}
	// il default vive qui perche' e' l'imbuto: http.ServeMux va in panic su un
	// pattern vuoto, e un manifest pre-0.1.4 non dichiara nessun path.
	if w.path == "" {
		w.path = manifest.DefaultHookPath
	}
	d.webhooks = append(d.webhooks, w)
	d.order = append(d.order, triggerRef{w.id, "webhook"})
	return d
}

func (d *Daemon) AllowAll() *Daemon {
	d.policy = PolicyAllow
	return d
}

// Run blocks until ctx is cancelled (hard stop: the task in flight is
// interrupted and requeued) or Drain is called (the task in flight finishes).
func (d *Daemon) Run(ctx context.Context) {
	// intake drives the triggers and the claims; ctx the tasks themselves.
	intake, stopIntake := context.WithCancel(ctx)
	defer stopIntake()
	d.mu.Lock()
	if d.drained {
		d.mu.Unlock()
		return
	}
	d.intake, d.stopIntake, d.ended = intake, stopIntake, make(chan struct{})
	ended := d.ended
	d.mu.Unlock()
	defer close(ended)
	defer func() { // a stopped daemon has no next start
		d.mu.Lock()
		d.next = nil
		d.mu.Unlock()
	}()

	// Run returns only when the triggers and the webhook port are released,
	// so a replacement daemon can bind the same addr.
	var triggers sync.WaitGroup
	defer triggers.Wait()
	spawn := func(f func()) {
		triggers.Add(1)
		go func() { defer triggers.Done(); f() }()
	}

	// before the queue: a task whose ask was left waiting goes to failed,
	// it must not be put back in pending and run its tools again.
	if d.approvals != nil {
		if n, err := d.approvals.Recover(Approval{Agent: d.rt.agentInfo.Name, Manifest: d.rt.agentInfo.Manifest}.key(), d.rt.journal, d.queue); err != nil {
			slog.Warn("[daemon]: approvals recover failed", "err", err)
		} else if n > 0 {
			slog.Info("[daemon]: approvals left by a previous run expired", "n", n)
		}
	}
	if n, err := d.queue.Recover(); err != nil {
		slog.Warn("[daemon]: queue recover failed", "n", n, "err", err)
	} else if n > 0 {
		slog.Info("[daemon]: queue recovered", "n", n)
	}

	d.catchUp(intake)

	for _, c := range d.crons {
		spawn(func() { d.runCron(intake, c) })
	}

	for _, dl := range d.dailies {
		spawn(func() { d.runDaily(intake, dl) })
	}

	if d.addr != "" {
		spawn(func() { d.runWebhook(intake) })
	}

	n := d.concurrency
	if n < 1 {
		n = 1
	}

	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			d.worker(ctx, intake, worker)
		}(i)
	}
	wg.Wait()
	stopIntake() // a hard stop ends the workers first: release the triggers too
}

// Drain stops taking tasks and firing triggers, then waits for the tasks in
// flight to finish and Run to return. A task waiting for an approval keeps
// waiting, up to run.approval_timeout. Without a running Run it returns at once.
func (d *Daemon) Drain() {
	d.mu.Lock()
	d.drained = true
	stop, ended := d.stopIntake, d.ended
	d.mu.Unlock()
	if stop == nil {
		return
	}
	stop()
	<-ended
}

// Triggers reports every trigger in declaration order.
func (d *Daemon) Triggers() []TriggerStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]TriggerStatus, 0, len(d.order))
	for _, r := range d.order {
		s := TriggerStatus{ID: r.id, Type: r.typ, Next: d.next[r.id]}
		s.Last, _ = d.state.lastRun(r.id)
		if r.typ == "webhook" {
			s.Err = d.webhookErr
		}
		out = append(out, s)
	}
	return out
}

// QueueStats reports the counts of the daemon's queue.
func (d *Daemon) QueueStats() (scheduler.QueueStats, error) { return d.queue.Stats() }

// RunNow enqueues a task for the trigger now, with source "manual". It does
// not move the trigger's last start, which drives the catch-up.
func (d *Daemon) RunNow(trigger string) error {
	t := scheduler.Task{Source: "manual", Trigger: trigger}
	switch i := d.findTrigger(trigger); {
	case i.cron != nil:
		t.Prompt, t.Memory = i.cron.prompt, i.cron.memory
	case i.daily != nil:
		t.Prompt, t.Memory = i.daily.prompt, i.daily.memory
	case i.hook != nil:
		t.Prompt, t.Memory = renderWebhookPrompt(i.hook.prompt, ""), i.hook.memory
		if t.Prompt == "" {
			return fmt.Errorf("trigger %q: webhook without a prompt needs a body", trigger)
		}
	default:
		return fmt.Errorf("%w: %q", ErrUnknownTrigger, trigger)
	}
	t.ID = newRunID()
	return d.queue.Enqueue(t)
}

type foundTrigger struct {
	cron  *cronSpec
	daily *dailySpec
	hook  *webhookSpec
}

func (d *Daemon) findTrigger(id string) foundTrigger {
	for i := range d.crons {
		if d.crons[i].id == id {
			return foundTrigger{cron: &d.crons[i]}
		}
	}
	for i := range d.dailies {
		if d.dailies[i].id == id {
			return foundTrigger{daily: &d.dailies[i]}
		}
	}
	for i := range d.webhooks {
		if d.webhooks[i].id == id {
			return foundTrigger{hook: &d.webhooks[i]}
		}
	}
	return foundTrigger{}
}

func (d *Daemon) setNext(id string, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.next == nil {
		d.next = map[string]time.Time{}
	}
	d.next[id] = at
}

func (d *Daemon) worker(ctx, intake context.Context, id int) {
	for {
		t, err := d.queue.Claim(intake)
		if err != nil {
			return
		}
		d.execute(ctx, t, id)
	}
}

func (d *Daemon) execute(ctx context.Context, t scheduler.Task, worker int) {
	slog.Info("[daemon]: task start", "id", t.ID, "trigger", t.Trigger, "attempt", t.Attempt, "worker", worker)

	sess := session.New(d.rt.ModelName())
	if t.Memory == "persistent" {
		sess = d.rt.CurrentSession()
	}

	ch, cancel := d.rt.ExecuteIn(WithSource(ctx, t.Source), sess, t.Prompt)
	defer cancel()

	var runErr error
	var cancelled bool
	var parks sync.WaitGroup
	var parkStopped atomic.Bool // the daemon stopped while an ask was waiting
	runIDs := map[string]bool{}
	for ev := range ch {
		switch ev.Type {
		case EventPermissionRequest:
			p := ev.Payload.(PermissionRequestPayload)
			switch {
			case d.policy == PolicyAllow:
				p.Respond <- AllowOnce
			case d.approvals != nil:
				acting := p.Agent
				if p.depth == 0 {
					acting = "" // Agent says it
				}
				// parked here, not in the goroutine, so Withdraw below sees it
				pk, err := d.approvals.park(Approval{
					Agent: d.rt.agentInfo.Name, Manifest: d.rt.agentInfo.Manifest, RunID: p.RunID, Task: t,
					Acting: acting, Caller: p.Caller, Depth: p.depth,
					Tool: p.ToolName, Risk: p.RiskLevel, Preview: p.Preview,
				}, d.approvalWait)
				if err != nil {
					slog.Warn("[daemon]: approval not parked, denied", "trigger", t.Trigger, "err", err)
					p.Respond <- DenyExpired
					break
				}
				runIDs[p.RunID] = true
				parks.Add(1)
				go func() {
					defer parks.Done()
					dec, err := d.approvals.await(ctx, pk, d.approvalWait)
					if err != nil {
						parkStopped.Store(true)
					}
					origin := journal.OriginWeb // Decide is how mani web decides
					switch {
					case err != nil: // stopping: Recover reports it on the next start
						origin = journal.OriginRestart
					case dec == DenyExpired:
						origin = journal.OriginTimeout
					}
					p.Decide(dec, origin)
				}()
			default:
				p.Respond <- DenyUnattended
			}
		case EventCancelled:
			cancelled = true
		case EventError:
			if p, ok := ev.Payload.(ErrorPayload); ok {
				runErr = p.Err
			}
		}
	}

	// A run over on its own (max_duration) leaves no ask waiting. Not when the
	// daemon is stopping: those asks stay on disk for the next Recover.
	withdrawn := 0
	if ctx.Err() == nil {
		for id := range runIDs {
			withdrawn += d.approvals.Withdraw(id)
		}
	}
	parks.Wait()

	// Stopped, or over, while an ask was waiting: its tools may have run
	// already, so the task fails instead of running again. After a stop,
	// Recover reports the ask at the next start.
	if parkStopped.Load() || withdrawn > 0 {
		_ = d.queue.Fail(t, "run ended while waiting for approval")
		slog.Info("[daemon]: task stopped while waiting for approval, failed", "id", t.ID, "trigger", t.Trigger)
		return
	}

	// Uno shutdown NON e' un fallimento del task e nemmeno un successo: il task
	// torna in coda senza consumare un tentativo, e riparte al prossimo avvio.
	if cancelled {
		_ = d.queue.Retry(t, time.Now())
		slog.Info("[daemon]: task interrupted, requeued", "id", t.ID, "trigger", t.Trigger)
		return
	}

	if runErr == nil {
		_ = d.queue.Ack(t)
		slog.Info("[daemon]: task done", "id", t.ID, "trigger", t.Trigger, "attempt", t.Attempt, "worker", worker)
		return
	}

	t.Attempt++
	if t.Attempt >= d.maxAttempts {
		_ = d.queue.Fail(t, runErr.Error())
		slog.Error("[daemon]: task failed", "id", t.ID, "trigger", t.Trigger, "attempt", t.Attempt, "worker", worker, "err", runErr)
		return
	}

	// backoff esponenziale: base, base*2, base*4…
	backoff := d.backoff * time.Duration(1<<(t.Attempt-1))

	_ = d.queue.Retry(t, time.Now().Add(backoff))
	slog.Warn("[daemon] task retry scheduled", "id", t.ID, "attempt", t.Attempt, "in", backoff, "err", runErr)
}

func (d *Daemon) runCron(ctx context.Context, c cronSpec) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	d.setNext(c.id, time.Now().Add(c.interval))
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil { // the tick raced the stop
				return
			}
			d.setNext(c.id, time.Now().Add(c.interval))
			d.enqueue(scheduler.Task{Source: "cron", Trigger: c.id, Prompt: c.prompt, Memory: c.memory})
			d.state.mark(c.id, time.Now())
		}
	}
}

func (d *Daemon) runDaily(ctx context.Context, dl dailySpec) {
	for {
		next := nextOccurrence(time.Now(), dl.hour, dl.minute)
		d.setNext(dl.id, next)
		wait := time.Until(next)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			d.enqueue(scheduler.Task{Source: "daily", Trigger: dl.id, Prompt: dl.prompt, Memory: dl.memory})
			d.state.mark(dl.id, time.Now())
		}
	}
}

func (d *Daemon) runWebhook(ctx context.Context) {
	if host, _, err := net.SplitHostPort(d.addr); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		slog.Warn("[daemon]: webhook listening on all interfaces", "addr", d.addr, "hint", "use 127.0.0.1:PORT to restrict access to localhost")
	}

	ln, err := net.Listen("tcp", d.addr)
	d.mu.Lock()
	d.webhookErr = ""
	if err != nil {
		d.webhookErr = err.Error() // e.g. the port is taken: shown in Schedules
	}
	d.mu.Unlock()
	if err != nil {
		slog.Error("[daemon]: webhook server", "err", err)
		return
	}

	srv := &http.Server{Handler: d.webhookHandler()}
	served := make(chan struct{})
	go func() {
		defer close(served)
		slog.Info("[daemon]: webhook listening", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("[daemon]: webhook server", "err", err)
		}
	}()

	<-ctx.Done()
	// let the requests in flight finish their enqueue, then free the port
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(sctx) != nil {
		_ = srv.Close()
	}
	<-served
}

func (d *Daemon) webhookHandler() http.Handler {
	mux := http.NewServeMux()

	// auth per path: ogni rotta ha il suo token, quindi revocarne uno non tocca le altre
	for _, w := range d.webhooks {
		mux.Handle(w.path, BearerAuth(w.token, d.hookHandler(w)))
	}

	return mux
}

func (d *Daemon) hookHandler(w webhookSpec) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(rw, "method not allowed (POST only)", http.StatusMethodNotAllowed)
			return
		}

		r.Body = http.MaxBytesReader(rw, r.Body, maxWebhookBody)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(rw, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}

		prompt := renderWebhookPrompt(w.prompt, strings.TrimSpace(string(body)))
		if prompt == "" {
			http.Error(rw, "empty prompt", http.StatusBadRequest)
			return
		}

		if d.enqueue(scheduler.Task{Source: "webhook", Trigger: w.id, Prompt: prompt, Memory: w.memory}) {
			rw.WriteHeader(http.StatusAccepted)
			_, _ = rw.Write([]byte("accepted\n"))
		} else {
			http.Error(rw, "queue full, try again later", http.StatusServiceUnavailable)
		}
	})
}

func (d *Daemon) enqueue(t scheduler.Task) bool {
	if t.ID == "" {
		t.ID = newRunID()
	}

	if err := d.queue.Enqueue(t); err != nil {
		slog.Warn("[daemon] enqueue failed", "trigger", t.Trigger, "err", err)
		return false
	}

	return true
}

func (d *Daemon) catchUp(ctx context.Context) {
	for _, dl := range d.dailies {
		if !dl.catchUp {
			continue
		}
		// the last occurrence expected BEFORE now
		prev := previousOccurrence(time.Now(), dl.hour, dl.minute)
		last, ok := d.state.lastRun(dl.id)
		if ok && !last.Before(prev) {
			continue // already run after the last expected occurrence
		}
		slog.Info("[daemon]: catch-up, missed trigger enqueued", "trigger", dl.id, "expected", prev)
		d.enqueue(scheduler.Task{Source: "daily", Trigger: dl.id, Prompt: dl.prompt, Memory: dl.memory})
		d.state.mark(dl.id, time.Now())
	}
}

// occurrenceOn returns hour:minute on the day of t shifted by dayOffset days,
// in t's location.
//
// The day is moved here, inside time.Date, instead of by adding 24 hours to the
// result: across a daylight-saving boundary a day lasts 23 or 25 hours, so
// adding a fixed 24 would drift the trigger by an hour for the rest of the year.
// time.Date also normalises the month and year rollover for free.
func occurrenceOn(t time.Time, dayOffset, hour, minute int) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day()+dayOffset, hour, minute, 0, 0, t.Location())
}

// nextOccurrence returns the first hour:minute strictly after now.
func nextOccurrence(now time.Time, hour, minute int) time.Time {
	next := occurrenceOn(now, 0, hour, minute)
	if !next.After(now) {
		next = occurrenceOn(now, 1, hour, minute)
	}
	return next
}

// previousOccurrence returns the most recent hour:minute at or before now.
func previousOccurrence(now time.Time, hour, minute int) time.Time {
	prev := occurrenceOn(now, 0, hour, minute)
	if prev.After(now) {
		prev = occurrenceOn(now, -1, hour, minute)
	}
	return prev
}

func renderWebhookPrompt(template, body string) string {
	if template == "" {
		return body
	}
	if strings.Contains(template, "{{body}}") {
		return strings.ReplaceAll(template, "{{body}}", body)
	}
	if body == "" {
		return template
	}
	return template + "\n\n" + body
}

// TriggerID is the id a trigger of the manifest gets in its Daemon: its name,
// else a hash of what it does.
func TriggerID(spec manifest.TriggerSpec) string {
	if spec.Name != "" {
		return spec.Name
	}
	h := sha256.Sum256([]byte(spec.Type + "|" + spec.Every + "|" + spec.At + "|" + spec.Prompt))
	return hex.EncodeToString(h[:6])
}

type triggerState struct {
	path string
	mu   sync.Mutex
	Last map[string]time.Time
}

func loadTriggerState(path string) *triggerState {
	ts := &triggerState{path: path, Last: map[string]time.Time{}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &ts.Last)
	}
	return ts
}

func (s *triggerState) mark(id string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Last[id] = at

	// path vuoto = stato solo in RAM (queue.path assente): niente persistenza,
	// altrimenti scriveremmo un ".tmp" spurio nella working dir a ogni trigger.
	if s.path == "" {
		return
	}

	if b, err := json.MarshalIndent(s.Last, "", "  "); err == nil {
		tmp := s.path + ".tmp"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, s.path)
		}
	}
}

func (s *triggerState) lastRun(id string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.Last[id]
	return t, ok
}
