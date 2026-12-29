package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/server/wire"
)

func TestTemplates_Listed(t *testing.T) {
	f := newFixture(t)
	var list TemplateList
	f.do("GET", "/api/templates", "", &list)
	var names []string
	for _, tp := range list.Templates {
		names = append(names, tp.Name)
		if tp.Title == "" || !strings.Contains(tp.Text, "identity:") {
			t.Errorf("template %s = %+v", tp.Name, tp)
		}
	}
	if strings.Join(names, ",") != "agent,docs,monitor,classifier,blank" {
		t.Errorf("templates = %v", names)
	}
}

// M4-4: a trial talks like a saved agent, tools and approvals included, and
// leaves nothing on disk: no conversation file, no journal.
func TestDraft_ATrialLeavesNothingBehind(t *testing.T) {
	e := newAgentEnv(t)
	text := agentYAML + "observability:\n  journal:\n    enabled: true\n    path: runs\n"

	var d Draft
	if code := e.api("POST", "/api/drafts", `{"text":`+quote(text)+`}`, &d); code != 201 || d.ID == "" {
		t.Fatalf("create: %d %+v", code, d)
	}
	ws, err := e.dialPath("/api/drafts/"+d.ID+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.send(wire.ClientMsg{Type: "input", Input: "run it"})
	msgs := ws.collect("permission_request")
	ws.send(wire.ClientMsg{Type: "permission_response", RequestID: payload(msgs[len(msgs)-1])["request_id"].(string), Decision: "allow_once"})
	msgs = ws.collect("done", "error")
	var ran bool
	for _, m := range msgs {
		ran = ran || (m.Type == "tool_result" && strings.Contains(payload(m)["result"].(string), "hi"))
	}
	if !ran || msgs[len(msgs)-1].Type != "done" {
		t.Fatalf("trial: %+v", msgs)
	}

	var list ConversationList
	e.api("GET", "/api/conversations", "", &list)
	if len(list.Conversations) != 0 {
		t.Errorf("a trial is listed among conversations: %+v", list.Conversations)
	}
	for _, p := range []string{".mani/sessions", "runs"} {
		if entries, _ := os.ReadDir(filepath.Join(e.dir, p)); len(entries) > 0 {
			t.Errorf("a trial left files in %s: %v", p, entries)
		}
	}

	if code := e.api("DELETE", "/api/drafts/"+d.ID, "", nil); code != 204 {
		t.Errorf("end the trial: %d", code)
	}
	if _, err := e.dialPath("/api/drafts/"+d.ID+"/ws", nil); err == nil {
		t.Error("an ended trial still opens")
	}
}

func TestDraft_AnInvalidTextIsRefusedWithItsProblems(t *testing.T) {
	e := newAgentEnv(t)
	var res CheckResult
	text := "identity:\n  name: x\nlimits:\n  max_duration: soon\n"
	if code := e.api("POST", "/api/drafts", `{"text":`+quote(text)+`}`, &res); code != 400 || len(res.Problems) != 1 || res.Problems[0].Line != 4 {
		t.Errorf("invalid draft: %d %+v", code, res)
	}
	var apiErr APIError
	if code := e.api("POST", "/api/drafts", `{"text":"identity:\n  name: x\n","folder":"../out"}`, &apiErr); code != 400 {
		t.Errorf("a folder outside the working directory: %d", code)
	}
}

// A draft is an edit of its saved file: an agent that calls that file back is
// calling the draft, which is already in the chain (M8.5-10).
func TestDraft_ACycleThroughItsSavedFileIsRefused(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "agents/a.yaml", caller("a", "b.yaml"))
	write(t, e.dir, "agents/b.yaml", caller("b", "a.yaml"))

	var d Draft
	text := caller("a", "b.yaml") + "limits: { max_iterations: 7 }\n"
	if code := e.api("POST", "/api/drafts", `{"text":`+quote(text)+`,"path":"agents/a.yaml"}`, &d); code != 201 {
		t.Fatalf("create: %d", code)
	}
	ws, err := e.dialPath("/api/drafts/"+d.ID+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	// b answers with the refusal, and a with what b answered. An a that ran would say "plain answer".
	got := ws.replyTo("delegate b: delegate a: hello")
	if !strings.HasPrefix(got, "tool said: tool said: [ERROR]") || strings.Contains(got, "plain answer") {
		t.Errorf("reply = %q, want b to be refused calling a", got)
	}
}

func TestDraft_APathOutsideTheFolderIsRefused(t *testing.T) {
	e := newAgentEnv(t)
	for _, path := range []string{"../a.yaml", "/a.yaml", "agents/../../a.yaml"} {
		var apiErr APIError
		code := e.api("POST", "/api/drafts", `{"text":`+quote(agentYAML)+`,"path":`+quote(path)+`}`, &apiErr)
		if code != 400 || !strings.Contains(apiErr.Error, "working directory") {
			t.Errorf("%s: %d %q, want 400 about the working directory", path, code, apiErr.Error)
		}
	}
}

// M9-15: a trial finds the notes there are and works on a copy of them, which
// goes away with it. An agent it calls does the same.
func TestDraft_NotesWorkOnACopy(t *testing.T) {
	const (
		readIndex = `call notes_read {"name":"NOTES.md"}`
		newIndex  = `call notes_write {"name":"NOTES.md","action":"replace","content":"new"}`
	)
	start := func(t *testing.T) (e *chatEnv, temp string) {
		t.Chdir(t.TempDir())
		e = newAgentEnv(t)
		write(t, e.dir, "agents/a.yaml", keeper("a", "notes/a"))
		write(t, e.dir, "notes/a/NOTES.md", "old")
		temp = t.TempDir()
		for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(k, temp)
		}
		return e, temp
	}
	nothingLeft := func(t *testing.T, e *chatEnv, temp string) {
		t.Helper()
		if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
			t.Errorf("left in the temporary folder: %v, %v", entries, err)
		}
		if got := readFile(t, e.dir, "notes/a/NOTES.md"); got != "old" {
			t.Errorf("the note of the folder = %q, want it untouched", got)
		}
	}
	endTrial := func(e *chatEnv, d Draft) {
		if code := e.api("DELETE", "/api/drafts/"+d.ID, "", nil); code != 204 {
			e.t.Errorf("end the trial: %d", code)
		}
	}

	for _, tc := range []struct {
		name, text, path string
		writer, reader   string // who writes, then who reads it back
		end              func(e *chatEnv, d Draft)
	}{
		{"its own", keeper("a", "notes/a"), "agents/a.yaml", "", "", endTrial},
		{"until the folder closes", keeper("a", "notes/a"), "agents/a.yaml", "", "", func(e *chatEnv, _ Draft) { e.srv.Close() }},
		{"of an agent it calls", caller("lead", "a.yaml"), "agents/lead.yaml", "delegate a: ", "delegate a: ", endTrial},
		{"shared with an agent it calls", caller("lead", "a.yaml") + notesOn("./notes/a"), "agents/lead.yaml", "delegate a: ", "", endTrial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, temp := start(t)
			var d Draft
			if code := e.api("POST", "/api/drafts", `{"text":`+quote(tc.text)+`,"path":`+quote(tc.path)+`}`, &d); code != 201 {
				t.Fatalf("create: %d", code)
			}
			ws, err := e.dialPath("/api/drafts/"+d.ID+"/ws", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := ws.replyTo(tc.reader + readIndex); !strings.HasSuffix(got, ": old") {
				t.Errorf("before: %q, want the note of the folder", got)
			}
			wrote := ws.replyTo(tc.writer + newIndex)
			if got := ws.replyTo(tc.reader + readIndex); !strings.HasSuffix(got, ": new") {
				t.Errorf("after %q: %q, want what the trial wrote", wrote, got)
			}
			ws.conn.CloseNow()
			tc.end(e, d)
			nothingLeft(t, e, temp)
		})
	}

	t.Run("ended while it replies", func(t *testing.T) {
		e, temp := start(t)
		var d Draft
		text := keeper("a", "notes/a") + "policy: { tools: { notes_write: ask } }\n"
		if code := e.api("POST", "/api/drafts", `{"text":`+quote(text)+`,"path":"agents/a.yaml"}`, &d); code != 201 {
			t.Fatalf("create: %d", code)
		}
		ws, err := e.dialPath("/api/drafts/"+d.ID+"/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		ws.send(wire.ClientMsg{Type: "input", Input: newIndex})
		ws.collect("permission_request")
		c := e.srv.chats
		c.mu.Lock()
		trial := c.drafts[d.ID].notes
		c.mu.Unlock()
		other := trial.hold() // as a reply slow to stop
		endTrial(e, d)
		c.wg.Wait()
		if entries, _ := os.ReadDir(temp); len(entries) != 1 {
			t.Errorf("the copy went away under a reply: %v", entries)
		}
		other()
		nothingLeft(t, e, temp)
	})

	t.Run("of an agent that cannot start", func(t *testing.T) {
		e, temp := start(t)
		orig := buildAgent
		t.Cleanup(func() { buildAgent = orig })
		buildAgent = func(context.Context, manifest.Spec, ...app.BuildOption) (*app.Runtime, error) {
			return nil, errors.New("no MCP server")
		}
		var apiErr APIError
		if code := e.api("POST", "/api/drafts", `{"text":`+quote(keeper("a", "notes/a"))+`,"path":"agents/a.yaml"}`, &apiErr); code != 400 {
			t.Errorf("create: %d %q", code, apiErr.Error)
		}
		nothingLeft(t, e, temp)
	})
}
