package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
)

func (e *chatEnv) schedules() map[string]Schedule {
	e.t.Helper()
	var l ScheduleList
	if code := e.api("GET", "/api/schedules", "", &l); code != 200 {
		e.t.Fatalf("GET /api/schedules: %d", code)
	}
	out := map[string]Schedule{}
	for _, s := range l.Schedules {
		out[s.Path] = s
	}
	return out
}

func TestSchedules_AnActiveAgentWithItsTriggersAndQueue(t *testing.T) {
	e := newAgentEnv(t) // agent.yaml has no triggers
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))

	all := e.schedules()
	if _, ok := all["agent.yaml"]; ok {
		t.Error("an agent without triggers is listed")
	}
	a, ok := all["a.yaml"]
	if !ok {
		t.Fatalf("a.yaml not listed: %+v", all)
	}
	if a.Agent != "a" || a.State != "active" || a.Error != "" {
		t.Errorf("agent = %q, state = %q, error = %q", a.Agent, a.State, a.Error)
	}
	if len(a.Triggers) != 1 || a.Triggers[0].Type != "every" || a.Triggers[0].ID == "" || a.Triggers[0].Next == "" {
		t.Errorf("triggers = %+v", a.Triggers)
	}
	if a.Queue.Durable || a.Queue.Path != "" || a.Queue.Stats == nil {
		t.Errorf("queue = %+v, want in memory with counts", a.Queue)
	}
	if a.LastRun != nil {
		t.Errorf("last run = %+v, want none", a.LastRun)
	}
}

func TestSchedules_APausedAgentListsTheTriggersOfItsManifest(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"    - { type: daily, at: \"09:00\", prompt: \"morning\", name: morning }\n")
	write(t, e.dir, ".mani/schedules.json", `{"paused":["a.yaml"]}`)
	e.srv.daemons.scan()
	eventually(t, "a paused", func() bool { st, ok := hostState(e, "a.yaml"); return ok && st.State == "paused" })

	a := e.schedules()["a.yaml"]
	if a.State != "paused" || len(a.Triggers) != 2 {
		t.Fatalf("state = %q, triggers = %+v", a.State, a.Triggers)
	}
	if tr := a.Triggers[1]; tr.ID != "morning" || tr.Type != "daily" || tr.Next != "" {
		t.Errorf("second trigger = %+v", tr)
	}
	if a.Triggers[0].ID == "" {
		t.Error("a trigger without a name has no id")
	}
	if a.Queue.Stats != nil {
		t.Errorf("a paused agent has queue counts: %+v", a.Queue.Stats)
	}
}

func TestSchedules_ADurableQueueGivesItsPath(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"  scheduler:\n    path: state/a\n")
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	q := e.schedules()["a.yaml"].Queue
	if !q.Durable || q.Path != "state/a" || q.Stats == nil {
		t.Errorf("queue = %+v", q)
	}
}

func TestSchedules_LockedAndErrorCarryTheReason(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "held.yaml", triggered("held", "1h"))
	lp, _ := scheduler.LockPath(filepath.Join(e.dir, "held.yaml"))
	other, err := scheduler.AcquireLock(lp)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	write(t, e.dir, "bad.yaml", triggered("bad", "nope"))
	e.srv.daemons.scan()
	eventually(t, "bad error", func() bool { st, ok := hostState(e, "bad.yaml"); return ok && st.State == "error" })
	eventually(t, "held locked", func() bool { st, ok := hostState(e, "held.yaml"); return ok && st.State == "locked" })
	all := e.schedules()
	if b := all["bad.yaml"]; b.State != "error" || b.Error == "" {
		t.Errorf("bad = %+v", b)
	}
	if h := all["held.yaml"]; h.State != "locked" || !strings.Contains(h.Error, "another mani process") {
		t.Errorf("held = %+v", h)
	}
}

func TestSchedules_TheLastOutcomeIsTheNewestTriggerRunOfTheAgent(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+jsonlAt("runs/a"))
	j, err := journal.NewJSONL(filepath.Join(e.dir, "runs/a"))
	if err != nil {
		t.Fatal(err)
	}
	record(t, j,
		fakeRun{id: "r1", agent: "a", source: "cron", status: "ok", at: 1 * time.Minute},
		fakeRun{id: "r2", agent: "a", source: "manual", status: "error", at: 2 * time.Minute},
		fakeRun{id: "r3", agent: "a", source: "web", status: "ok", at: 3 * time.Minute},  // a chat, not a trigger
		fakeRun{id: "r4", agent: "b", source: "cron", status: "ok", at: 4 * time.Minute}, // another agent
	)
	_ = j.Close()
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))

	a := e.schedules()["a.yaml"]
	if a.LastRun == nil || a.LastRun.ID != "r2" || a.LastRun.Status != "error" || a.LastRun.AgentPath != "a.yaml" {
		t.Errorf("last run = %+v, want r2 (error)", a.LastRun)
	}
}

func TestSchedules_AnAgentWithoutANameFindsItsLastRun(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "anon.yaml", strings.Replace(triggered("x", "1h"), "  name: x\n", "", 1)+jsonlAt("runs/anon"))
	j, err := journal.NewJSONL(filepath.Join(e.dir, "runs/anon"))
	if err != nil {
		t.Fatal(err)
	}
	record(t, j, fakeRun{id: "n1", agent: "", source: "daily", status: "ok", at: time.Minute})
	_ = j.Close()
	e.srv.daemons.scan()
	eventually(t, "anon active", activeWithNext(e, "anon.yaml"))

	a := e.schedules()["anon.yaml"]
	if a.Agent != "anon" || a.LastRun == nil || a.LastRun.ID != "n1" {
		t.Errorf("agent = %q, last run = %+v, want anon with n1", a.Agent, a.LastRun)
	}
}

func TestSchedules_PauseAndResumeAreSavedAndApplied(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "sub/a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "sub/a.yaml"))

	if code := e.api("POST", "/api/schedules/sub%2Fa.yaml/pause", "", nil); code != 204 {
		t.Fatalf("pause: %d", code)
	}
	if got, _ := e.srv.daemons.paused(); !got["sub/a.yaml"] {
		t.Errorf("schedules.json = %v, want sub/a.yaml paused", got)
	}
	eventually(t, "a paused", func() bool {
		st, ok := hostState(e, "sub/a.yaml")
		return ok && st.State == "paused" && st.Daemon == nil
	})
	if code := e.api("POST", "/api/schedules/sub%2Fa.yaml/pause", "", nil); code != 204 {
		t.Errorf("pause twice: %d", code)
	}

	if code := e.api("POST", "/api/schedules/sub%2Fa.yaml/resume", "", nil); code != 204 {
		t.Fatalf("resume: %d", code)
	}
	if got, _ := e.srv.daemons.paused(); got["sub/a.yaml"] {
		t.Errorf("schedules.json = %v, want nothing paused", got)
	}
	eventually(t, "a active again", activeWithNext(e, "sub/a.yaml"))
}

func TestSchedules_PauseRejectsUnknownAgentsAndPathsOutside(t *testing.T) {
	e := newAgentEnv(t) // agent.yaml has no triggers
	for path, want := range map[string]int{
		"/api/schedules/agent.yaml/pause":    404,
		"/api/schedules/missing.yaml/resume": 404,
		"/api/schedules/..%2Fout.yaml/pause": 400,
		"/api/schedules/notes.txt/pause":     400,
		"/api/schedules/agent.yaml/x/run":    404,
		"/api/schedules/..%2Fout.yaml/x/run": 400,
	} {
		if code := e.api("POST", path, "", nil); code != want {
			t.Errorf("POST %s: %d, want %d", path, code, want)
		}
	}
}

func TestSchedules_RunNowQueuesATaskOfTheTrigger(t *testing.T) {
	e := newAgentEnv(t)
	started, release := slowOllama(t)
	defer close(release)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"    - { type: daily, at: \"09:00\", prompt: \"morning\", name: morning }\n")
	e.srv.daemons.scan()
	eventually(t, "a active", func() bool { st, ok := hostState(e, "a.yaml"); return ok && st.State == "active" })

	if code := e.api("POST", "/api/schedules/a.yaml/nope/run", "", nil); code != 404 {
		t.Errorf("unknown trigger: %d, want 404", code)
	}
	if code := e.api("POST", "/api/schedules/a.yaml/morning/run", "", nil); code != 202 {
		t.Fatalf("run now: %d", code)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("run now started no run")
	}
}

func TestSchedules_RunNowNeedsARunningDaemon(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h")+"    - { type: daily, at: \"09:00\", prompt: \"morning\", name: morning }\n")
	write(t, e.dir, ".mani/schedules.json", `{"paused":["a.yaml"]}`)
	e.srv.daemons.scan()
	eventually(t, "a paused", func() bool { st, ok := hostState(e, "a.yaml"); return ok && st.State == "paused" })
	if code := e.api("POST", "/api/schedules/a.yaml/morning/run", "", nil); code != 409 {
		t.Errorf("run now on a paused agent: %d, want 409", code)
	}
}

func TestSchedules_RunNowOnALockedAgentIsAConflict(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "held.yaml", triggered("held", "1h"))
	lp, _ := scheduler.LockPath(filepath.Join(e.dir, "held.yaml"))
	other, err := scheduler.AcquireLock(lp)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	e.srv.daemons.scan()
	eventually(t, "held locked", func() bool { st, ok := hostState(e, "held.yaml"); return ok && st.State == "locked" })
	id := e.schedules()["held.yaml"].Triggers[0].ID
	if code := e.api("POST", "/api/schedules/held.yaml/"+id+"/run", "", nil); code != 409 {
		t.Errorf("run now on a locked agent: %d, want 409", code)
	}
}

func TestSchedules_PauseKeepsAnUnreadableFile(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a listed", func() bool { _, ok := hostState(e, "a.yaml"); return ok })
	write(t, e.dir, ".mani/schedules.json", `{"paused":["b.yaml"`)
	if code := e.api("POST", "/api/schedules/a.yaml/pause", "", nil); code != 500 {
		t.Errorf("pause with a broken schedules.json: %d, want 500", code)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, ".mani/schedules.json")); string(b) != `{"paused":["b.yaml"` {
		t.Errorf("schedules.json rewritten: %s", b)
	}
}

func TestSchedules_APauseSurvivesARestart(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "1h"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	if code := e.api("POST", "/api/schedules/a.yaml/pause", "", nil); code != 204 {
		t.Fatalf("pause: %d", code)
	}
	e.srv.Close()

	next := New(Options{Dir: e.dir, Version: "test", Assets: assets, Token: "tok"})
	t.Cleanup(next.Close)
	next.daemons.scan()
	eventually(t, "a paused after restart", func() bool {
		for _, st := range next.daemons.status() {
			if st.Agent == "a.yaml" {
				return st.State == "paused" && st.Daemon == nil
			}
		}
		return false
	})
}

func TestSchedules_TriggersCarryWhenAndTaskFromTheManifest(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "a.yaml", triggered("a", "30m"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	if tr := e.schedules()["a.yaml"].Triggers[0]; tr.Every != "30m" || tr.Prompt != "tick" || tr.At != "" {
		t.Errorf("active trigger = %+v, want every 30m with prompt tick", tr)
	}

	write(t, e.dir, "p.yaml", triggered("p", "1h")+
		"    - { type: daily, at: \"07:00\", prompt: \"morning\", name: morning }\n"+
		"    - { type: webhook, addr: \"127.0.0.1:0\", token: \"s3cr3t-tok\", prompt: \"hook\", name: hook }\n")
	write(t, e.dir, ".mani/schedules.json", `{"paused":["p.yaml"]}`)
	e.srv.daemons.scan()
	eventually(t, "p paused", func() bool { st, ok := hostState(e, "p.yaml"); return ok && st.State == "paused" })

	p := e.schedules()["p.yaml"]
	if len(p.Triggers) != 3 {
		t.Fatalf("triggers = %+v", p.Triggers)
	}
	if tr := p.Triggers[0]; tr.Every != "1h" || tr.Prompt != "tick" {
		t.Errorf("paused every = %+v", tr)
	}
	if tr := p.Triggers[1]; tr.ID != "morning" || tr.At != "07:00" || tr.Prompt != "morning" || tr.Every != "" {
		t.Errorf("paused daily = %+v", tr)
	}
	if tr := p.Triggers[2]; tr.ID != "hook" || tr.Addr != "127.0.0.1:0" || tr.Path != "/hook" || tr.Prompt != "hook" {
		t.Errorf("paused webhook = %+v, want addr, default path /hook and prompt", tr)
	}

	var raw json.RawMessage
	if code := e.api("GET", "/api/schedules", "", &raw); code != 200 {
		t.Fatalf("GET /api/schedules: %d", code)
	}
	if strings.Contains(string(raw), "s3cr3t-tok") {
		t.Errorf("the webhook token leaks into GET /api/schedules: %s", raw)
	}
}
