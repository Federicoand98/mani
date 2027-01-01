package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/manifest"
)

func triggered(name, every string) string {
	return `identity:
  name: ` + name + `
  provider: ollama
  model: m
  prompt: "help"
run:
  triggers:
    - { type: every, every: "` + every + `", prompt: "tick" }
`
}

// eventually polls cond until it holds; the daemons start in goroutines.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func hostState(e *chatEnv, rel string) (hostedStatus, bool) {
	for _, st := range e.srv.daemons.status() {
		if st.Agent == rel {
			return st, true
		}
	}
	return hostedStatus{}, false
}

func activeWithNext(e *chatEnv, rel string) func() bool {
	return func() bool {
		st, ok := hostState(e, rel)
		return ok && st.State == "active" && st.Daemon != nil &&
			len(st.Daemon.Triggers()) == 1 && !st.Daemon.Triggers()[0].Next.IsZero()
	}
}

func TestDaemons_OnePerAgentWithTriggers(t *testing.T) {
	e := newAgentEnv(t) // agent.yaml has no triggers
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	write(t, e.dir, "sub/b.yaml", triggered("b", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	eventually(t, "b active", activeWithNext(e, "sub/b.yaml"))
	if _, ok := hostState(e, "agent.yaml"); ok {
		t.Error("an agent without triggers got a daemon")
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".mani", "locks", "a.yaml.lock")); err != nil {
		t.Errorf("the daemon does not hold the agent lock: %v", err)
	}
}

func TestDaemons_ASavedFileDrainsAndReplacesTheDaemon(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	old, _ := hostState(e, "a.yaml")

	write(t, e.dir, "a.yaml", triggered("a", "2h"))
	e.srv.daemons.scan()
	eventually(t, "a replaced", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.Daemon != nil && st.Daemon != old.Daemon && activeWithNext(e, "a.yaml")()
	})
	if !old.Daemon.Triggers()[0].Next.IsZero() {
		t.Error("the old daemon is still running after the replacement")
	}

	// unchanged file: a scan keeps the same daemon
	cur, _ := hostState(e, "a.yaml")
	e.srv.daemons.scan()
	if st, _ := hostState(e, "a.yaml"); st.Daemon != cur.Daemon {
		t.Error("a scan of an unchanged file replaced the daemon")
	}
}

func TestDaemons_RemovedAgentOrTriggersStopTheDaemon(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	write(t, e.dir, "b.yaml", triggered("b", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	eventually(t, "b active", activeWithNext(e, "b.yaml"))
	a, _ := hostState(e, "a.yaml")

	os.Remove(filepath.Join(e.dir, "a.yaml"))
	write(t, e.dir, "b.yaml", agentYAML)
	e.srv.daemons.scan()
	eventually(t, "both gone", func() bool {
		_, okA := hostState(e, "a.yaml")
		_, okB := hostState(e, "b.yaml")
		return !okA && !okB
	})
	if !a.Daemon.Triggers()[0].Next.IsZero() {
		t.Error("the daemon of a removed agent is still running")
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".mani", "locks", "a.yaml.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lock of a removed agent was not released: %v", err)
	}
}

func TestDaemons_APausedAgentHasNoDaemon(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	write(t, e.dir, ".mani/schedules.json", `{"paused":["a.yaml"]}`)
	e.srv.daemons.scan()
	eventually(t, "a paused", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.State == "paused" && st.Daemon == nil
	})
}

func TestDaemons_ALockHeldElsewhereIsRetried(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	lp, _ := scheduler.LockPath(filepath.Join(e.dir, "a.yaml"))
	other, err := scheduler.AcquireLock(lp)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.daemons.scan()
	eventually(t, "a locked", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.State == "locked" && st.Daemon == nil
	})
	if st, _ := hostState(e, "a.yaml"); !strings.Contains(st.Err, "another mani process") {
		t.Errorf("locked reason = %q", st.Err)
	}
	other.Release()
	e.srv.daemons.scan()
	eventually(t, "a active after release", activeWithNext(e, "a.yaml"))
}

func TestDaemons_AnAgentWithProblemsIsInError(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "nope"))
	e.srv.daemons.scan()
	eventually(t, "a error", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.State == "error" && st.Err != "" && st.Daemon == nil
	})
}

func TestDaemons_TheDurableQueueCountsFromTheFolder(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"  scheduler:\n    path: state/a\n")
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	if _, err := os.Stat(filepath.Join(e.dir, "state", "a", "pending")); err != nil {
		t.Errorf("run.scheduler.path not anchored to the folder: %v", err)
	}
}

// slowOllama answers each chat only once release is closed; started gets one
// value per chat request.
func slowOllama(t *testing.T) (started chan struct{}, release chan struct{}) {
	started, release = make(chan struct{}, 8), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			_, _ = w.Write([]byte(`{"models":[{"name":"m"}],"model_info":{"llama.context_length":8192}}`))
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		enc := json.NewEncoder(w)
		_ = enc.Encode(map[string]any{"message": map[string]any{"role": "assistant", "content": "done"}, "done": true, "done_reason": "stop"})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	if err := config.Update(func(c *config.Config) error {
		c.Providers["ollama"] = config.ProviderConfig{BaseURL: srv.URL, Model: "m", Enabled: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return started, release
}

func TestDaemons_AReplacementLetsTheTaskInFlightFinish(t *testing.T) {
	e := newAgentEnv(t)
	started, release := slowOllama(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	old, _ := hostState(e, "a.yaml")
	if err := old.Daemon.RunNow(old.Daemon.Triggers()[0].ID); err != nil {
		t.Fatal(err)
	}
	<-started

	halts := make(chan bool, 1)
	e.srv.daemons.halting = func(_ string, drain bool) { halts <- drain }
	write(t, e.dir, "a.yaml", triggered("a", "2h"))
	e.srv.daemons.scan()
	if drain := <-halts; !drain {
		t.Error("a saved file stopped the daemon without draining it")
	}
	close(release)
	eventually(t, "a replaced", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.Daemon != old.Daemon && activeWithNext(e, "a.yaml")()
	})
	q, err := old.Daemon.QueueStats()
	if err != nil || q.Pending+q.Running+q.Failed != 0 {
		t.Errorf("the task in flight did not finish before the replacement: %+v, %v", q, err)
	}
}

func TestDaemons_SavedSettingsReplaceTheDaemon(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	old, _ := hostState(e, "a.yaml")
	var settings Settings
	if code := e.api("PUT", "/api/settings", `{"maxOutputTokens":128}`, &settings); code != 200 {
		t.Fatalf("save settings: %d", code)
	}
	e.srv.daemons.scan()
	eventually(t, "a rebuilt", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.Daemon != old.Daemon && activeWithNext(e, "a.yaml")()
	})
}

func TestDaemons_AFailedStartIsRetriedWithoutASave(t *testing.T) {
	e := newAgentEnv(t)
	clock := useFakeClock(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	var fail atomic.Bool
	fail.Store(true)
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		if fail.Load() {
			return nil, errors.New("provider down")
		}
		return orig(ctx, spec, opts...)
	}
	e.srv.daemons.scan()
	eventually(t, "a error", func() bool {
		st, ok := hostState(e, "a.yaml")
		return ok && st.State == "error" && strings.Contains(st.Err, "provider down")
	})
	fail.Store(false)
	clock.Add(30 * time.Second) // the default run.scheduler.retry.backoff
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
}

// fakeClock replaces daemonNow for one test; Add moves it forward.
type fakeClock struct{ ns atomic.Int64 }

func (c *fakeClock) Add(d time.Duration) { c.ns.Add(int64(d)) }

func useFakeClock(t *testing.T) *fakeClock {
	c := &fakeClock{}
	c.ns.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	orig := daemonNow
	daemonNow = func() time.Time { return time.Unix(0, c.ns.Load()) }
	t.Cleanup(func() { daemonNow = orig })
	return c
}

// M7-7: a Runtime that does not build (an MCP server down) is tried again
// with the queue's backoff, doubling each time, and the error stays listed.
func TestDaemons_AFailedStartWaitsForTheQueueBackoff(t *testing.T) {
	e := newAgentEnv(t)
	clock := useFakeClock(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"  scheduler:\n    retry: { backoff: 1m }\n")
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	var builds atomic.Int32
	buildAgent = func(context.Context, manifest.Spec, ...app.BuildOption) (*app.Runtime, error) {
		builds.Add(1)
		return nil, errors.New(`mcp server "docs": connection refused`)
	}
	scanSettled := func(want int32) {
		t.Helper()
		e.srv.daemons.scan()
		e.srv.daemons.wg.Wait()
		if got := builds.Load(); got != want {
			t.Fatalf("builds = %d, want %d", got, want)
		}
	}
	scanSettled(1)
	scanSettled(1) // not due yet
	clock.Add(59 * time.Second)
	scanSettled(1)
	clock.Add(time.Second) // 1m
	scanSettled(2)
	clock.Add(time.Minute) // the second wait is 2m
	scanSettled(2)
	clock.Add(time.Minute)
	scanSettled(3)
	// a save starts over: built at once, then the first wait again
	write(t, e.dir, "a.yaml", triggered("a", "2h")+"  scheduler:\n    retry: { backoff: 1m }\n")
	scanSettled(4)
	clock.Add(time.Minute)
	scanSettled(5)
	st, ok := hostState(e, "a.yaml")
	if !ok || st.State != "error" || !strings.Contains(st.Err, `mcp server "docs"`) {
		t.Fatalf("status = %+v", st)
	}
}

func TestDaemons_TriggerRunsAreNotConversations(t *testing.T) {
	e := newAgentEnv(t)
	started, release := slowOllama(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	st, _ := hostState(e, "a.yaml")
	if err := st.Daemon.RunNow(st.Daemon.Triggers()[0].ID); err != nil {
		t.Fatal(err)
	}
	<-started
	close(release)
	eventually(t, "task done", func() bool {
		q, err := st.Daemon.QueueStats()
		return err == nil && q.Pending+q.Running == 0
	})
	var list ConversationList
	if code := e.api("GET", "/api/conversations", "", &list); code != 200 || len(list.Conversations) != 0 {
		t.Errorf("a trigger run became a conversation: %d, %+v", code, list.Conversations)
	}
}

// M8.5-4: with nobody watching, an agent is offered only those its manifest
// lists, whether its chat or its daemon came first; in chat it sees them all.
func TestDaemons_ATriggerRunIsOfferedOnlyTheListedAgents(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
		chatFirst      bool
		want           []string // by the trigger
	}{
		{"none listed, chat first", delegator("a"), true, nil},
		{"one listed, daemon first", caller("a", "clerk.yaml"), false, []string{"clerk"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAgentEnv(t) // agent.yaml is helper
			write(t, e.dir, "clerk.yaml", reader("clerk", "."))
			write(t, e.dir, "a.yaml", tc.manifest+"run: { triggers: [{ type: every, every: 1h, prompt: tick }] }\n")
			ws := e.mustDial(e.createWithAgent("a.yaml").ID)
			chat := func() {
				t.Helper()
				ws.replyTo("hello")
				if got, want := e.offered(), []string{"agent-builder", "clerk", "helper"}; !slices.Equal(got, want) {
					t.Errorf("in chat: offered %q, want %q", got, want)
				}
			}
			trigger := func() {
				t.Helper()
				e.ollama.set(func(f *fakeOllama) { f.last = nil })
				st, _ := hostState(e, "a.yaml")
				if err := st.Daemon.RunNow(st.Daemon.Triggers()[0].ID); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the run", func() bool {
					q, err := st.Daemon.QueueStats()
					var ran bool
					e.ollama.set(func(f *fakeOllama) { ran = f.last != nil })
					return err == nil && ran && q.Pending+q.Running == 0
				})
				if got := e.offered(); !slices.Equal(got, tc.want) {
					t.Errorf("by its trigger: offered %q, want %q", got, tc.want)
				}
			}
			if tc.chatFirst {
				chat()
			}
			e.srv.daemons.scan()
			eventually(t, "a active", activeWithNext(e, "a.yaml"))
			trigger()
			chat()
			trigger()
			// a cited agent that breaks stops only its own delegation: the chat
			// goes on, and not on the Runtime of the daemon
			write(t, e.dir, "clerk.yaml", reader("clerk", ".")+"limits: { max_duration: soon }\n")
			if tc.want != nil {
				chat()
			}
		})
	}
}

func TestDaemons_TwoAgentsCannotShareADurableQueue(t *testing.T) {
	e := newAgentEnv(t)
	queue := "  scheduler:\n    path: state/shared\n"
	write(t, e.dir, "a.yaml", triggered("a", "1h")+queue)
	write(t, e.dir, "b.yaml", triggered("b", "1h")+queue)
	e.srv.daemons.scan()
	eventually(t, "one active, one locked", func() bool {
		a, okA := hostState(e, "a.yaml")
		b, okB := hostState(e, "b.yaml")
		if !okA || !okB {
			return false
		}
		locked := a
		if a.State == "active" {
			locked = b
		}
		return (a.State == "active") != (b.State == "active") && locked.State == "locked" &&
			strings.Contains(locked.Err, "run.scheduler.path")
	})
}
