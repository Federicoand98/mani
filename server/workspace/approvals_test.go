package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/journal"
)

// park parks an ask as a daemon of the folder would, and returns where its
// Decision arrives.
func park(e *chatEnv, req app.Approval, wait time.Duration) <-chan app.Decision {
	e.t.Helper()
	out := make(chan app.Decision, 1)
	before := len(e.srv.daemons.approvals.Pending())
	go func() {
		d, _ := e.srv.daemons.approvals.Park(context.Background(), req, wait)
		out <- d
	}()
	eventually(e.t, "parked", func() bool { return len(e.srv.daemons.approvals.Pending()) > before })
	return out
}

func (e *chatEnv) approvals() []Approval {
	e.t.Helper()
	var l ApprovalList
	if code := e.api("GET", "/api/approvals", "", &l); code != 200 {
		e.t.Fatalf("GET /api/approvals: %d", code)
	}
	return l.Approvals
}

func TestApprovals_ListsTheWaitingRequestsOldestFirst(t *testing.T) {
	e := newChatEnv(t)
	if l := e.approvals(); l == nil || len(l) != 0 {
		t.Fatalf("empty list = %#v, want []", l)
	}
	park(e, app.Approval{Agent: "a", Manifest: filepath.Join(e.dir, "sub", "a.yaml"), RunID: "r1",
		Acting: "helper", Caller: "a", Tool: "bash", Risk: "high", Preview: "rm -rf build"}, time.Hour)
	park(e, app.Approval{Agent: "", Manifest: filepath.Join(e.dir, "b.yaml"), RunID: "r2",
		Tool: "write_file", Risk: "medium"}, time.Hour)

	l := e.approvals()
	if len(l) != 2 {
		t.Fatalf("approvals = %+v", l)
	}
	a := l[0]
	if a.ID == "" || a.Agent != "a" || a.Path != "sub/a.yaml" || a.RunID != "r1" ||
		a.Acting != "helper" || a.Caller != "a" || a.Tool != "bash" || a.Risk != "high" || a.Preview != "rm -rf build" {
		t.Errorf("first = %+v", a)
	}
	if _, err := time.Parse(time.RFC3339, a.Expires); err != nil {
		t.Errorf("expires = %q: %v", a.Expires, err)
	}
	if b := l[1]; b.Agent != "b" || b.Path != "b.yaml" {
		t.Errorf("an agent without a name = %+v, want the file name", b)
	}
}

func TestApprovals_AllowAndDenyReachTheRun(t *testing.T) {
	for _, c := range []struct {
		body string
		want app.Decision
	}{{`{"decision":"allow"}`, app.AllowOnce}, {`{"decision":"deny"}`, app.Deny}} {
		e := newChatEnv(t)
		got := park(e, app.Approval{Agent: "a", RunID: "r", Tool: "bash"}, time.Hour)
		id := e.approvals()[0].ID
		if code := e.api("POST", "/api/approvals/"+id, c.body, nil); code != 204 {
			t.Fatalf("%s: %d, want 204", c.body, code)
		}
		if d := <-got; d != c.want {
			t.Errorf("%s: decision = %v, want %v", c.body, d, c.want)
		}
		if l := e.approvals(); len(l) != 0 {
			t.Errorf("%s: still listed: %+v", c.body, l)
		}
		// Taken already: the second one is refused.
		if code := e.api("POST", "/api/approvals/"+id, c.body, nil); code != 409 {
			t.Errorf("%s twice: %d, want 409", c.body, code)
		}
	}
}

func TestApprovals_AnExpiredOrUnknownRequestIsAConflict(t *testing.T) {
	e := newChatEnv(t)
	got := park(e, app.Approval{Agent: "a", RunID: "r", Tool: "bash"}, time.Hour)
	id := e.approvals()[0].ID
	// Expire it the way a run that ends while waiting does.
	e.srv.daemons.approvals.Withdraw("r")
	if d := <-got; d != app.DenyExpired {
		t.Fatalf("decision = %v, want expired", d)
	}
	if code := e.api("POST", "/api/approvals/"+id, `{"decision":"allow"}`, nil); code != 409 {
		t.Errorf("expired: %d, want 409", code)
	}
	// Expired by approval_timeout.
	got = park(e, app.Approval{Agent: "a", RunID: "r2", Tool: "bash"}, 500*time.Millisecond)
	id = e.approvals()[0].ID
	if d := <-got; d != app.DenyExpired {
		t.Fatalf("decision = %v, want expired", d)
	}
	if l := e.approvals(); len(l) != 0 {
		t.Fatalf("an expired request is listed: %+v", l)
	}
	if code := e.api("POST", "/api/approvals/"+id, `{"decision":"allow"}`, nil); code != 409 {
		t.Errorf("timed out: %d, want 409", code)
	}
	if code := e.api("POST", "/api/approvals/nope", `{"decision":"allow"}`, nil); code != 409 {
		t.Errorf("unknown: %d, want 409", code)
	}
}

func TestApprovals_OnlyAllowOrDeny(t *testing.T) {
	e := newChatEnv(t)
	park(e, app.Approval{Agent: "a", RunID: "r", Tool: "bash"}, time.Hour)
	id := e.approvals()[0].ID
	for _, body := range []string{`{"decision":"always"}`, `{}`, `nope`} {
		if code := e.api("POST", "/api/approvals/"+id, body, nil); code != 400 {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
	if len(e.approvals()) != 1 {
		t.Error("a bad request took the decision")
	}
}

// asking is an agent whose trigger makes the model call bash, which asks.
func asking(name string) string {
	return strings.Replace(triggered(name, "1h"), `prompt: "tick"`, `prompt: "run it"`, 1) +
		"capabilities:\n  tools: [bash]\npolicy:\n  tools:\n    bash: ask\n" + jsonlAt("runs/"+name)
}

func runOf(t *testing.T, dir, id string) journal.RunRecord {
	t.Helper()
	j, err := journal.NewJSONL(filepath.Join(dir, "runs/a"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	rec, err := j.Get(id)
	if err != nil {
		t.Fatalf("run %s: %v", id, err)
	}
	return rec
}

func TestApprovals_AnAskOfAHostedDaemonIsListedAndDecided(t *testing.T) {
	for _, c := range []struct{ decision, want string }{
		{"allow", journal.DecisionAllowed}, {"deny", journal.DecisionDenied}} {
		e := newAgentEnv(t)
		write(t, e.dir, "sub/a.yaml", asking("a"))
		e.srv.daemons.scan()
		eventually(t, "a active", activeWithNext(e, "sub/a.yaml"))
		trig := e.schedules()["sub/a.yaml"].Triggers[0].ID
		if code := e.api("POST", "/api/schedules/sub%2Fa.yaml/"+trig+"/run", "", nil); code != 202 {
			t.Fatalf("run now: %d", code)
		}
		eventually(t, "ask parked", func() bool { return len(e.approvals()) == 1 })
		a := e.approvals()[0]
		if a.Agent != "a" || a.Path != "sub/a.yaml" || a.Tool != "bash" || a.RunID == "" {
			t.Errorf("%s: approval = %+v", c.decision, a)
		}
		if code := e.api("POST", "/api/approvals/"+a.ID, `{"decision":"`+c.decision+`"}`, nil); code != 204 {
			t.Fatalf("%s: %d", c.decision, code)
		}
		eventually(t, "run finished", func() bool {
			j, err := journal.NewJSONL(filepath.Join(e.dir, "runs/a"))
			if err != nil {
				return false
			}
			defer j.Close()
			rec, err := j.Get(a.RunID)
			return err == nil && rec.Status != "running"
		})
		rec := runOf(t, e.dir, a.RunID)
		if rec.Status != "ok" {
			t.Errorf("%s: run status = %q, want ok", c.decision, rec.Status)
		}
		var got, origin any
		for _, ev := range rec.Events {
			if ev.Kind == journal.EvPermission {
				got, origin = ev.Data["decision"], ev.Data["origin"]
			}
		}
		if got != c.want || origin != journal.OriginWeb {
			t.Errorf("%s: journal decision = %v from %v, want %s from web", c.decision, got, origin, c.want)
		}
	}
}

func TestApprovals_ARequestLeftByAPreviousProcessExpiresAtStart(t *testing.T) {
	e := newAgentEnv(t)
	j, err := journal.NewJSONL(filepath.Join(e.dir, "runs/a"))
	if err != nil {
		t.Fatal(err)
	}
	record(t, j, fakeRun{id: "old", agent: "a", source: "cron", status: "running"})
	_ = j.Close()
	left := `{"id":"x1","agent":"a","manifest":"a.yaml","run_id":"old","tool":"bash","risk":"high",
"task":{"id":"t1"},"expires":"2099-01-01T00:00:00Z"}`
	write(t, e.dir, ".mani/approvals/x1.json", left)

	write(t, e.dir, "a.yaml", asking("a"))
	e.srv.daemons.scan()
	eventually(t, "a active", activeWithNext(e, "a.yaml"))
	eventually(t, "left request recovered", func() bool {
		_, err := os.Stat(filepath.Join(e.dir, ".mani", "approvals", "x1.json"))
		return errors.Is(err, os.ErrNotExist)
	})
	if l := e.approvals(); len(l) != 0 {
		t.Errorf("a request of a dead process is listed: %+v", l)
	}
	if rec := runOf(t, e.dir, "old"); rec.Status != "error" {
		t.Errorf("run of the left request = %q, want error", rec.Status)
	}
	if code := e.api("POST", "/api/approvals/x1", `{"decision":"allow"}`, nil); code != 409 {
		t.Errorf("deciding a left request: %d, want 409", code)
	}
}
