package workspace

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/server/wire"
)

// agentOllama plays a model that uses tools: "read" in the message asks for
// read(notes.txt), "run" for bash(echo hi); after a tool result it answers
// "tool said: <result>". "delegate NAME: TASK" delegates TASK to NAME and
// "call TOOL JSON" calls any tool; more of them, one per line, are made one after
// the other. The last request is kept in rec.last, all of them in rec.all.
func agentOllama(t *testing.T, rec *fakeOllama) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"m"}]}`))
			return
		}
		if r.URL.Path == "/api/show" {
			_, _ = w.Write([]byte(`{"model_info":{"llama.context_length":8192}}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		rec.set(func(f *fakeOllama) { f.last, f.all = body, append(f.all, body) })
		var req chatRequest
		_ = json.Unmarshal(body, &req)
		last := req.Messages[len(req.Messages)-1]
		msg := map[string]any{"role": "assistant", "content": ""}
		call, more := req.nextCall()
		switch {
		case last.Role == "tool" && !more:
			msg["content"] = "tool said: " + strings.TrimSpace(last.Content)
		case more:
			name, args, _ := strings.Cut(call, " ")
			msg["tool_calls"] = []any{map[string]any{"function": map[string]any{"name": name, "arguments": json.RawMessage(args)}}}
		case strings.HasPrefix(last.Content, "delegate "):
			name, task, _ := strings.Cut(strings.TrimPrefix(last.Content, "delegate "), ": ")
			msg["tool_calls"] = []any{map[string]any{"function": map[string]any{"name": "delegate", "arguments": map[string]any{"agent": name, "task": task}}}}
		case strings.Contains(last.Content, "read"):
			msg["tool_calls"] = []any{map[string]any{"function": map[string]any{"name": "read", "arguments": map[string]any{"path": "notes.txt"}}}}
		case strings.Contains(last.Content, "run"):
			msg["tool_calls"] = []any{map[string]any{"function": map[string]any{"name": "bash", "arguments": map[string]any{"command": "echo hi"}}}}
		default:
			msg["content"] = "plain answer"
		}
		enc := json.NewEncoder(w)
		_ = enc.Encode(map[string]any{"message": msg, "done": false})
		_ = enc.Encode(map[string]any{"message": map[string]any{"role": "assistant", "content": ""}, "done": true, "done_reason": "stop"})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// chatRequest is what a model hears.
type chatRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name       string `json:"name"`
			Parameters struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"parameters"`
		} `json:"function"`
	} `json:"tools"`
}

// nextCall is the "call TOOL JSON" line of the user's last message still to make.
func (r chatRequest) nextCall() (string, bool) {
	done := 0
	for _, m := range slices.Backward(r.Messages) {
		switch m.Role {
		case "tool":
			done++
		case "user":
			lines := strings.Split(m.Content, "\n")
			if done >= len(lines) || !strings.HasPrefix(lines[0], "call ") {
				return "", false
			}
			return strings.CutPrefix(lines[done], "call ")
		}
	}
	return "", false
}

func (e *chatEnv) lastRequest() (req chatRequest) {
	e.t.Helper()
	e.ollama.set(func(f *fakeOllama) {
		if err := json.Unmarshal(f.last, &req); err != nil {
			e.t.Fatal(err)
		}
	})
	return req
}

// offered lists the agents delegate named in the last request, sorted; none
// when delegate has no "agent".
func (e *chatEnv) offered() []string {
	e.t.Helper()
	for _, d := range e.lastRequest().Tools {
		if d.Function.Name == "delegate" {
			names := d.Function.Parameters.Properties["agent"].Enum
			slices.Sort(names)
			return names
		}
	}
	e.t.Error("the model did not get delegate")
	return nil
}

// heard says what the model got in the last request.
func (e *chatEnv) heard() (model, system string, tools []string) {
	e.t.Helper()
	req := e.lastRequest()
	for _, m := range req.Messages {
		if m.Role == "system" {
			system += m.Content
		}
	}
	for _, d := range req.Tools {
		tools = append(tools, d.Function.Name)
	}
	slices.Sort(tools)
	return req.Model, system, tools
}

const agentYAML = `identity:
  name: helper
  provider: ollama
  model: m
  prompt: "help"
capabilities:
  tools: [read, bash]
context:
  inject: false
policy:
  tools:
    read: allow
    bash: ask
`

// newAgentEnv is a chat env whose working folder holds agent.yaml and notes.txt,
// with Ollama pointed at a model that calls tools.
func newAgentEnv(t *testing.T) *chatEnv {
	e := newChatEnv(t)
	url := agentOllama(t, e.ollama)
	if err := config.Update(func(c *config.Config) error {
		c.Providers["ollama"] = config.ProviderConfig{BaseURL: url, Model: "m", Enabled: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	write(t, e.dir, "agent.yaml", agentYAML)
	write(t, e.dir, "notes.txt", "the secret plan\n")
	return e
}

func (e *chatEnv) createWithAgent(agent string) Conversation {
	e.t.Helper()
	var c Conversation
	if code := e.api("POST", "/api/conversations", `{"agent":"`+agent+`"}`, &c); code != 201 {
		e.t.Fatalf("create with agent: %d", code)
	}
	return c
}

// createAssistant opens a conversation with the assistant on the model m.
func (e *chatEnv) createAssistant() Conversation {
	e.t.Helper()
	var c Conversation
	if code := e.api("POST", "/api/conversations", `{"agent":"assistant","provider":"ollama","model":"m"}`, &c); code != 201 || c.Agent != "assistant" {
		e.t.Fatalf("create with the assistant: %d, agent %q", code, c.Agent)
	}
	return c
}

// collect reads up to one of the given types and returns every message on the way.
func (s *socket) collect(types ...string) []wire.ServerMsg {
	s.t.Helper()
	var out []wire.ServerMsg
	for {
		m := s.next()
		out = append(out, m)
		if slices.Contains(types, m.Type) {
			return out
		}
	}
}

func payload(m wire.ServerMsg) map[string]any {
	p, _ := m.Payload.(map[string]any)
	return p
}

func TestAgentChat_UsesToolsInsideTheFolder(t *testing.T) {
	e := newAgentEnv(t)
	c := e.createWithAgent("agent.yaml")
	if c.Agent != "agent.yaml" {
		t.Fatalf("conversation agent = %q", c.Agent)
	}

	ws := e.mustDial(c.ID)
	ws.send(wire.ClientMsg{Type: "input", Input: "please read it"})
	msgs := ws.collect("done", "error")
	var sawCall, sawResult bool
	var text strings.Builder
	for _, m := range msgs {
		switch m.Type {
		case "tool_call":
			sawCall = payload(m)["name"] == "read"
		case "tool_result":
			sawResult = strings.Contains(payload(m)["result"].(string), "the secret plan")
		case "token":
			text.WriteString(payload(m)["text"].(string))
		}
	}
	if !sawCall || !sawResult || msgs[len(msgs)-1].Type != "done" || !strings.Contains(text.String(), "tool said: the secret plan") {
		t.Fatalf("messages = %+v, text = %q", msgs, text.String())
	}

	var got Conversation
	e.api("GET", "/api/conversations/"+c.ID, "", &got)
	var types []string
	for _, m := range got.Messages {
		for _, p := range m.Parts {
			types = append(types, m.Role+":"+p.Type)
		}
	}
	if strings.Join(types, ",") != "user:text,assistant:tool_call,tool:tool_result,assistant:text" {
		t.Errorf("saved parts = %v", types)
	}
}

func TestAgentChat_AskOnceForTheConversationOrDeny(t *testing.T) {
	e := newAgentEnv(t)
	c := e.createWithAgent("agent.yaml")
	ws := e.mustDial(c.ID)

	answer := func(decision string) []wire.ServerMsg {
		ws.send(wire.ClientMsg{Type: "input", Input: "run it"})
		msgs := ws.collect("permission_request", "done")
		last := msgs[len(msgs)-1]
		if last.Type != "permission_request" {
			return msgs // answered without asking
		}
		p := payload(last)
		if p["tool_name"] != "bash" || p["risk_level"] == "" {
			t.Fatalf("request = %+v", p)
		}
		ws.send(wire.ClientMsg{Type: "permission_response", RequestID: p["request_id"].(string), Decision: decision})
		return append(msgs, ws.collect("done", "error")...)
	}
	resultOf := func(msgs []wire.ServerMsg) (string, bool, bool) {
		asked := false
		for _, m := range msgs {
			if m.Type == "permission_request" {
				asked = true
			}
			if m.Type == "tool_result" {
				return payload(m)["result"].(string), payload(m)["is_error"].(bool), asked
			}
		}
		return "", false, asked
	}

	if res, isErr, asked := resultOf(answer("allow_once")); !asked || isErr || !strings.Contains(res, "hi") {
		t.Errorf("allow_once: %q error=%v asked=%v", res, isErr, asked)
	}
	if _, _, asked := resultOf(answer("allow_conversation")); !asked {
		t.Error("the second run did not ask")
	}
	if res, isErr, asked := resultOf(answer("unused")); asked || isErr || !strings.Contains(res, "hi") {
		t.Errorf("after allow_conversation: %q error=%v asked=%v", res, isErr, asked)
	}

	// Another conversation with the same agent still asks: the permission was this one's.
	other := e.createWithAgent("agent.yaml")
	ws = e.mustDial(other.ID)
	// A denied call never runs, so no tool_result: the model hears it was blocked.
	msgs := answer("deny")
	res, _, asked := resultOf(msgs)
	var text strings.Builder
	for _, m := range msgs {
		if m.Type == "token" {
			text.WriteString(payload(m)["text"].(string))
		}
	}
	if !asked || res != "" || !strings.Contains(text.String(), "blocked") {
		t.Errorf("deny in another conversation: result %q asked=%v reply %q", res, asked, text.String())
	}
	disk, _ := os.ReadFile(filepath.Join(e.dir, "agent.yaml"))
	if string(disk) != agentYAML {
		t.Error("an approval changed the manifest")
	}
}

func TestAgentChat_AReopenedTabCanAnswer(t *testing.T) {
	e := newAgentEnv(t)
	c := e.createWithAgent("agent.yaml")
	first := e.mustDial(c.ID)
	first.send(wire.ClientMsg{Type: "input", Input: "run it"})
	req := first.collect("permission_request")
	id := payload(req[len(req)-1])["request_id"].(string)

	second := e.mustDial(c.ID)
	if m := second.next(); m.Type != "busy" {
		t.Fatalf("reopened: %+v", m)
	}
	if m := second.next(); m.Type != "permission_request" || payload(m)["request_id"] != id {
		t.Fatalf("the reopened tab did not get the pending request: %+v", m)
	}
	second.send(wire.ClientMsg{Type: "permission_response", RequestID: id, Decision: "allow_once"})
	resolved := first.collect("permission_resolved")
	if p := payload(resolved[len(resolved)-1]); p["request_id"] != id || p["decision"] != "allow_once" {
		t.Errorf("the first tab was not told: %+v", p)
	}
	if msgs := second.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
		t.Errorf("after answering: %+v", msgs)
	}
}

func TestAgentChat_TheRuntimeIsSharedUntilFileOrSettingsChange(t *testing.T) {
	e := newAgentEnv(t)
	var builds atomic.Int32
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		builds.Add(1)
		if !filepath.IsAbs(spec.Capabilities.Workspace) {
			t.Errorf("workspace not anchored to the folder: %q", spec.Capabilities.Workspace)
		}
		return orig(ctx, spec, opts...)
	}

	say := func(c Conversation) {
		ws := e.mustDial(c.ID)
		ws.send(wire.ClientMsg{Type: "input", Input: "hello"})
		if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
			t.Fatalf("reply: %+v", msgs)
		}
		ws.conn.Close(websocket.StatusNormalClosure, "")
	}
	a, b := e.createWithAgent("agent.yaml"), e.createWithAgent("agent.yaml")
	say(a)
	say(b)
	say(a)
	if n := builds.Load(); n != 1 {
		t.Errorf("builds for one unchanged agent = %d, want 1", n)
	}
	var apiError APIError
	if code := e.api("PUT", "/api/settings", `{"maxOutputTokens":0}`, &apiError); code != 400 {
		t.Fatalf("invalid settings: %d", code)
	}
	if code := e.api("PUT", "/api/providers/ollama", `{"modelLimits":{"m":{"context_window":-1}}}`, &apiError); code != 400 {
		t.Fatalf("invalid model limits: %d", code)
	}
	say(a)
	if n := builds.Load(); n != 1 {
		t.Errorf("rejected settings invalidated the runtime: %d builds", n)
	}
	var settings Settings
	if code := e.api("PUT", "/api/settings", `{"maxOutputTokens":128}`, &settings); code != 200 {
		t.Fatalf("save requested output: %d", code)
	}
	say(a)
	var got Conversation
	e.api("GET", "/api/conversations/"+a.ID, "", &got)
	if builds.Load() != 2 || got.Context == nil || got.Context.OutputLimit != 128 {
		t.Fatalf("settings did not reach rebuilt runtime: builds=%d, context=%+v", builds.Load(), got.Context)
	}
	var provider Provider
	if code := e.api("PUT", "/api/providers/ollama", `{"modelLimits":{"m":{"context_window":1024}}}`, &provider); code != 200 {
		t.Fatalf("save model limits: %d", code)
	}
	say(a)
	e.api("GET", "/api/conversations/"+a.ID, "", &got)
	if builds.Load() != 3 || got.Context == nil || got.Context.InputBudget != 896 {
		t.Fatalf("model limits did not reach rebuilt runtime: builds=%d, context=%+v", builds.Load(), got.Context)
	}
	write(t, e.dir, "agent.yaml", agentYAML+"limits:\n  max_tool_calls: 5\n  max_output_tokens: 64\n")
	say(a)
	e.api("GET", "/api/conversations/"+a.ID, "", &got)
	if n := builds.Load(); n != 4 {
		t.Errorf("builds after the file changed = %d, want 4", n)
	}
	if got.Context == nil || got.Context.OutputLimit != 64 || got.Context.InputBudget != 960 {
		t.Fatalf("explicit manifest output did not override requested output: %+v", got.Context)
	}
}

func TestAgentRuntimeInvalidationKeepsActiveReferencesUntilRelease(t *testing.T) {
	e := newAgentEnv(t)
	s := New(Options{Dir: e.dir, Token: "tok"})
	t.Cleanup(s.Close)
	old, release, err := s.acquireAgent(context.Background(), "agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, releaseOther, err := s.acquireAgent(context.Background(), "agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseOther()
	entry := s.agents.m["agent.yaml"]
	s.agents.invalidate()
	if !entry.stale || entry.refs != 2 || len(s.agents.m) != 0 {
		t.Fatalf("active runtime was not safely retired: %+v", entry)
	}
	next, releaseNext, err := s.acquireAgent(context.Background(), "agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseNext()
	if old == next {
		t.Fatal("the next turn acquired the retired runtime")
	}
	release()
	release()
	if entry.refs != 1 {
		t.Fatalf("release was not idempotent: %d", entry.refs)
	}
	releaseOther()
	if entry.refs != 0 {
		t.Fatalf("active references remain: %d", entry.refs)
	}
}

// An agent with delegate has a Runtime for chats and one for its triggers: a
// change of its file retires both, whoever asks first.
func TestAgentRuntime_AChangedFileRetiresBothRuntimes(t *testing.T) {
	for _, chatFirst := range []bool{true, false} {
		for _, next := range []string{delegator("renamed"), reader("lead", ".")} { // the second loses delegate
			e := newAgentEnv(t)
			write(t, e.dir, "lead.yaml", delegator("lead"))
			acquire := func(chat bool) {
				t.Helper()
				get := e.srv.acquireAgent
				if chat {
					get = func(ctx context.Context, rel string) (*app.Runtime, func(), error) {
						return e.srv.acquireChatAgent(ctx, rel, "", "")
					}
				}
				_, release, err := get(context.Background(), "lead.yaml")
				if err != nil {
					t.Fatal(err)
				}
				release()
			}
			acquire(true)
			acquire(false)
			old := slices.Collect(maps.Values(e.srv.agents.m))
			if len(old) != 2 {
				t.Fatalf("%d Runtimes, want one for chats and one for triggers", len(old))
			}
			write(t, e.dir, "lead.yaml", next)
			acquire(chatFirst)
			if !old[0].stale || !old[1].stale || len(e.srv.agents.m) != 1 {
				t.Errorf("chat first %v: an old Runtime is still kept: %+v", chatFirst, e.srv.agents.m)
			}
		}
	}
}

func TestAgentChat_AMissingOrBrokenAgentIsExplained(t *testing.T) {
	e := newAgentEnv(t)
	c := e.createWithAgent("agent.yaml")
	ws := e.mustDial(c.ID)

	write(t, e.dir, "agent.yaml", agentYAML+"limits:\n  max_duration: soon\n")
	ws.send(wire.ClientMsg{Type: "input", Input: "hello"})
	if msgs := ws.collect("error", "done"); !strings.Contains(errText(msgs[len(msgs)-1]), "has 1 problem") {
		t.Errorf("broken agent: %+v", msgs[len(msgs)-1])
	}

	if err := os.Remove(filepath.Join(e.dir, "agent.yaml")); err != nil {
		t.Fatal(err)
	}
	ws.send(wire.ClientMsg{Type: "input", Input: "hello"})
	if msgs := ws.collect("error", "done"); !strings.Contains(errText(msgs[len(msgs)-1]), "does not exist any more") {
		t.Errorf("deleted agent: %+v", msgs[len(msgs)-1])
	}
}

func TestAgentChat_SwitchingBetweenAgentAndModel(t *testing.T) {
	e := newAgentEnv(t)
	c := e.createWithAgent("agent.yaml")

	var res APIError
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":""}`, &res); code != 400 || !strings.Contains(res.Error, "pick a model") {
		t.Errorf("remove the agent without a model: %d %q", code, res.Error)
	}
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":"assistant"}`, &res); code != 400 || !strings.Contains(res.Error, "model") {
		t.Errorf("the assistant without a model: %d %q", code, res.Error)
	}
	var got Conversation
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":"","provider":"ollama","model":"m"}`, &got); code != 200 || got.Agent != "" || got.Model != "m" {
		t.Errorf("back to the model: %d %+v", code, got)
	}
	e.mustDial(c.ID).replyTo("hello")
	if _, _, tools := e.heard(); len(tools) != 0 {
		t.Errorf("the model alone has tools: %v", tools)
	}
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":"assistant"}`, &got); code != 200 || got.Agent != "assistant" {
		t.Errorf("to the assistant: %d %+v", code, got)
	}
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":"../outside.yaml"}`, &res); code != 400 {
		t.Errorf("an agent outside the folder: %d", code)
	}
	if code := e.api("PATCH", "/api/conversations/"+c.ID, `{"agent":"agent.yaml"}`, &got); code != 200 || got.Agent != "agent.yaml" {
		t.Errorf("back to the agent: %d %+v", code, got)
	}
}

// M3-11 and M3-7: a reply lands in the agent's journal as source=web, and a
// relative journal path counts from the working folder, not from the process.
func TestAgentChat_TheJournalRecordsWebRuns(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "agent.yaml", agentYAML+"observability:\n  journal:\n    enabled: true\n    path: runs\n")
	c := e.createWithAgent("agent.yaml")
	ws := e.mustDial(c.ID)
	ws.send(wire.ClientMsg{Type: "input", Input: "hello"})
	if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
		t.Fatalf("reply: %+v", msgs)
	}

	var found bool
	_ = filepath.WalkDir(filepath.Join(e.dir, "runs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			found = found || strings.Contains(string(data), `"web"`)
		}
		return nil
	})
	if !found {
		t.Errorf("no run with source web under %s/runs", e.dir)
	}
}

// Notes count from the working folder too, written in the manifest or not.
func TestAgentChat_NotesAreKeptInTheFolder(t *testing.T) {
	for name, path := range map[string]string{"default": "", "relative": "notes/a"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // where mani web was started
			e := newAgentEnv(t)
			write(t, e.dir, "agents/a.yaml", keeper("a", path))
			ws := e.mustDial(e.createWithAgent("agents/a.yaml").ID)
			reply := ws.replyTo(`call notes_write {"name":"NOTES.md","action":"replace","content":"seen"}`)
			if got := readFile(t, e.dir, "notes/a/NOTES.md"); got != "seen" {
				t.Errorf("note = %q after %q", got, reply)
			}
		})
	}
}

// M6a: a Decision taken in the console chat is recorded with origin web, an
// expired request with origin timeout.
func TestAgentChat_TheJournalRecordsTheOriginOfADecision(t *testing.T) {
	cases := []struct{ decision, want string }{
		{"allow_once", `"decision":"allowed","origin":"web"`},
		{"deny", `"decision":"denied","origin":"web"`},
		{"", `"decision":"expired","origin":"timeout"`}, // nobody decides
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) { journalOriginCase(t, tc.decision, tc.want) })
	}
}

func journalOriginCase(t *testing.T, decision, want string) {
	if decision == "" {
		old := permissionTimeout
		permissionTimeout = 50 * time.Millisecond
		t.Cleanup(func() { permissionTimeout = old })
	}
	e := newAgentEnv(t)
	write(t, e.dir, "agent.yaml", agentYAML+"observability:\n  journal:\n    enabled: true\n    path: runs\n")
	c := e.createWithAgent("agent.yaml")
	ws := e.mustDial(c.ID)
	ws.send(wire.ClientMsg{Type: "input", Input: "run it"})
	msgs := ws.collect("permission_request", "done")
	if last := msgs[len(msgs)-1]; last.Type != "permission_request" {
		t.Fatalf("no permission request: %+v", msgs)
	}
	if decision != "" {
		ws.send(wire.ClientMsg{Type: "permission_response", RequestID: payload(msgs[len(msgs)-1])["request_id"].(string), Decision: decision})
	}
	if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
		t.Fatalf("reply: %+v", msgs)
	}

	var found bool
	_ = filepath.WalkDir(filepath.Join(e.dir, "runs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			found = found || strings.Contains(string(data), want)
		}
		return nil
	})
	if !found {
		t.Errorf("no permission event %s under %s/runs", want, e.dir)
	}
}

// caller is an agent that may delegate to the agent in the file cites.
func caller(name, cites string) string {
	return "identity: { name: " + name + ", description: d, provider: ollama, model: m }\n" +
		"capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: " + cites + "\n"
}

// delegator is an agent with delegate that lists nobody; reader reads the
// notes.txt of its workspace.
func delegator(name string) string {
	return "identity: { name: " + name + ", description: d, provider: ollama, model: m }\ncapabilities: { tools: [delegate] }\n"
}

func reader(name, workspace string) string {
	return "identity: { name: " + name + ", description: d, provider: ollama, model: m }\n" +
		"capabilities: { tools: [read], workspace: " + workspace + " }\n"
}

// replyTo sends one message and returns the text of the reply.
func (s *socket) replyTo(input string) string {
	s.t.Helper()
	s.send(wire.ClientMsg{Type: "input", Input: input})
	msgs := s.collect("done", "error")
	if last := msgs[len(msgs)-1]; last.Type != "done" {
		s.t.Fatalf("reply to %q: %+v", input, last)
	}
	var text strings.Builder
	for _, m := range msgs {
		if m.Type == "token" {
			text.WriteString(payload(m)["text"].(string))
		}
	}
	return text.String()
}

// The workspace of a called agent counts from the working folder like that of
// an agent opened in chat (M3-7), not from where mani web was started.
func TestAgentChat_ACalledAgentWorksInTheFolder(t *testing.T) {
	for _, tc := range []struct{ name, workspace, want string }{
		{"empty", "", "the secret plan"},
		{"relative", "  workspace: docs\n", "the public plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAgentEnv(t)
			write(t, e.dir, "docs/notes.txt", "the public plan\n")
			write(t, e.dir, "agents/lead.yaml", caller("lead", "helper.yaml"))
			write(t, e.dir, "agents/helper.yaml", "identity: { name: helper, description: d, provider: ollama, model: m }\n"+
				"capabilities:\n  tools: [read]\n"+tc.workspace)

			ws := e.mustDial(e.createWithAgent("agents/lead.yaml").ID)
			if got, want := ws.replyTo("delegate helper: read it"), "tool said: tool said: "; !strings.HasPrefix(got, want) || !strings.Contains(got, tc.want) {
				t.Errorf("reply = %q, want helper to read %q", got, tc.want)
			}
		})
	}
}

// M8.5-4: in chat every agent with delegate is offered the valid agents of the
// folder but itself, and agent-builder, and calls them by name. Of two with one identity.name the
// first by path keeps it, the other goes by its path.
func TestAgentChat_DelegateOffersTheAgentsOfTheFolder(t *testing.T) {
	e := newAgentEnv(t) // agent.yaml is helper
	for _, dir := range []string{"docs", "other"} {
		write(t, e.dir, dir+"/notes.txt", "the notes of "+dir+"\n")
	}
	write(t, e.dir, "agents/reader.yaml", reader("clerk", "docs"))
	write(t, e.dir, "agents/reviewer.yaml", reader("clerk", "other"))
	write(t, e.dir, "clerk.yaml", reader("clerk", ".")) // its path is taken as well
	write(t, e.dir, "lead.yaml", delegator("lead"))
	write(t, e.dir, "broken.yaml", delegator("broken")+"limits: { max_duration: soon }\n")

	conversation := func(c Conversation) string { return "/api/conversations/" + c.ID + "/ws" }
	trial := func(path string) string {
		var d Draft
		if code := e.api("POST", "/api/drafts", `{"text":`+quote(delegator("trial"))+`,"path":`+quote(path)+`}`, &d); code != 201 {
			t.Fatalf("create the trial: %d", code)
		}
		return "/api/drafts/" + d.ID + "/ws"
	}
	all := []string{"agent-builder", "agents/reviewer", "clerk", "clerk.yaml", "helper", "lead"}
	for _, tc := range []struct {
		name, socket string
		want         []string
	}{
		{"assistant", conversation(e.createAssistant()), all},
		{"agent", conversation(e.createWithAgent("lead.yaml")), all[:5]},
		{"trial", trial(""), all},
		{"trial of a saved file", trial("lead.yaml"), all[:5]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := e.dialPath(tc.socket, nil)
			if err != nil {
				t.Fatal(err)
			}
			calls := map[string]string{
				"delegate clerk: read it":           "the notes of docs",
				"delegate agents/reviewer: read it": "the notes of other",
				"delegate clerk.yaml: read it":      "the secret plan",
			}
			if slices.Contains(tc.want, "lead") { // a called agent sees them too
				calls["delegate lead: delegate clerk: read it"] = "the notes of docs"
			}
			for input, want := range calls {
				if got := ws.replyTo(input); !strings.Contains(got, want) {
					t.Errorf("%q: reply %q, want %q", input, got, want)
				}
			}
			if got := e.offered(); !slices.Equal(got, tc.want) {
				t.Errorf("offered %q, want %q", got, tc.want)
			}
		})
	}
}

// M8.5-4: a change in the folder counts from the next message of an open
// conversation; without one the Runtime stays.
func TestAgentChat_TheAgentsOfferedFollowTheFolder(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "lead.yaml", strings.Replace(delegator("lead"), "model: m", "model: m, prompt: !include about.txt", 1))
	write(t, e.dir, "about.txt", "leads")
	var builds atomic.Int32
	build := buildAgent
	t.Cleanup(func() { buildAgent = build })
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		builds.Add(1)
		return build(ctx, spec, opts...)
	}
	ws := e.mustDial(e.createWithAgent("lead.yaml").ID)
	for _, step := range []struct {
		name   string
		change func()
		want   []string
	}{
		{"start", func() {}, []string{"agent-builder", "helper"}},
		{"added", func() { write(t, e.dir, "late.yaml", reader("late", ".")) }, []string{"agent-builder", "helper", "late"}},
		{"renamed", func() { write(t, e.dir, "late.yaml", reader("later", ".")) }, []string{"agent-builder", "helper", "later"}},
		{"removed", func() {
			if err := os.Remove(filepath.Join(e.dir, "late.yaml")); err != nil {
				t.Fatal(err)
			}
		}, []string{"agent-builder", "helper"}},
		{"its own manifest no longer loads", func() { // the file is the same: the chat goes on
			if err := os.Remove(filepath.Join(e.dir, "about.txt")); err != nil {
				t.Fatal(err)
			}
		}, []string{"agent-builder", "helper"}},
	} {
		step.change()
		ws.replyTo("hello")
		if got := e.offered(); !slices.Equal(got, step.want) {
			t.Errorf("%s: offered %q, want %q", step.name, got, step.want)
		}
		before := builds.Load()
		ws.replyTo("hello")
		if n := builds.Load() - before; n != 0 {
			t.Errorf("%s: %d builds with no change in the folder", step.name, n)
		}
	}
}

// M8.5-12: "Allow for this conversation" holds for one agent and one tool, in
// one conversation, and the request says who acts and who called it.
func TestAgentChat_AllowForTheConversationHoldsForOneAgent(t *testing.T) {
	e := newAgentEnv(t)
	helper := strings.Replace(agentYAML, "name: helper\n", "name: helper\n  description: d\n", 1)
	write(t, e.dir, "agent.yaml", helper)
	write(t, e.dir, "other/agent.yaml", helper) // the same identity.name
	write(t, e.dir, "lead.yaml", "identity: { name: lead, description: d, provider: ollama, model: m }\n"+
		"capabilities:\n  tools: [delegate, bash]\n  subagents:\n    - agent: agent.yaml\n    - { name: twin, agent: other/agent.yaml }\n"+
		"policy: { tools: { bash: ask } }\n")
	for _, conversation := range []string{"first", "second"} {
		ws := e.mustDial(e.createWithAgent("lead.yaml").ID)
		for _, step := range []struct {
			input         string
			asks          bool
			agent, caller any // nil when the message must not have it
		}{
			{"delegate helper: run it", true, "helper", "lead"},
			{"delegate helper: run it", false, nil, nil},
			{"run it", true, "lead", nil},
			{"run it", false, nil, nil},
			{"delegate twin: run it", true, "helper", "lead"},
			{"delegate twin: run it", false, nil, nil},
		} {
			ws.send(wire.ClientMsg{Type: "input", Input: step.input})
			msgs := ws.collect("permission_request", "done", "error")
			last := msgs[len(msgs)-1]
			if asked := last.Type == "permission_request"; last.Type == "error" || asked != step.asks {
				t.Errorf("%s conversation, %q: got %+v, want a request: %v", conversation, step.input, last, step.asks)
			}
			if last.Type != "permission_request" {
				continue
			}
			p := payload(last)
			if step.asks && (p["agent"] != step.agent || p["caller"] != step.caller) {
				t.Errorf("%s conversation, %q: request of agent %v, caller %v; want %v, %v", conversation, step.input, p["agent"], p["caller"], step.agent, step.caller)
			}
			ws.send(wire.ClientMsg{Type: "permission_response", RequestID: p["request_id"].(string), Decision: "allow_conversation"})
			ws.collect("done", "error")
		}
	}
}

// M8.5-1: the included assistant reads and delegates freely, the rest asks.
func TestAssistant_ReadsFreelyAndAsksForTheRest(t *testing.T) {
	e := newAgentEnv(t)
	ws := e.mustDial(e.createAssistant().ID)
	var tools []string
	for _, tc := range []struct{ tool, args, want string }{ // want is in the result; "" when it must ask
		{"read", `{"path":"notes.txt"}`, "the secret plan"},
		{"glob", `{"pattern":"*.txt"}`, "notes.txt"},
		{"grep", `{"pattern":"secret"}`, "the secret plan"},
		{"delegate", `{"task":"hello"}`, "plain answer"},
		{"write", `{"path":"new.txt","content":"x"}`, ""},
		{"edit", `{"path":"notes.txt","old_content":"secret","new_content":"open"}`, ""},
		{"delete", `{"path":"notes.txt"}`, ""},
		{"bash", `{"command":"echo hi"}`, ""},
		{"fetch", `{"url":"http://127.0.0.1:1/"}`, ""},
	} {
		tools = append(tools, tc.tool)
		if tc.want != "" {
			// a request nobody answers would hang: replyTo fails on its timeout
			if got := ws.replyTo("call " + tc.tool + " " + tc.args); !strings.Contains(got, tc.want) {
				t.Errorf("%s: reply %q, want %q", tc.tool, got, tc.want)
			}
			continue
		}
		ws.send(wire.ClientMsg{Type: "input", Input: "call " + tc.tool + " " + tc.args})
		msgs := ws.collect("permission_request", "done", "error")
		last := msgs[len(msgs)-1]
		if last.Type != "permission_request" || payload(last)["tool_name"] != tc.tool {
			t.Errorf("%s did not ask: %+v", tc.tool, last)
			continue
		}
		ws.send(wire.ClientMsg{Type: "permission_response", RequestID: payload(last)["request_id"].(string), Decision: "deny"})
		ws.collect("done", "error")
	}
	slices.Sort(tools)
	if _, _, got := e.heard(); !slices.Equal(got, tools) {
		t.Errorf("tools = %v, want %v", got, tools)
	}
}

// M8.5-6: folder, agents and model are those of the moment, at every message.
func TestAssistant_ThePromptFollowsTheFolder(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "clerk.yaml", "identity:\n  name: ledger-clerk\n  description: |\n    Reads invoices\n    and files them\n  provider: ollama\n  model: m\n")
	write(t, e.dir, "broken.yaml", "identity: { name: broken-bot, description: Never works, provider: ollama, model: m }\nlimits: { max_duration: soon }\n")
	c := e.createAssistant()
	ws := e.mustDial(c.ID)

	check := func(wantModel string, late bool) {
		t.Helper()
		ws.replyTo("hello")
		model, system, _ := e.heard()
		if model != wantModel {
			t.Errorf("model = %q, want %q", model, wantModel)
		}
		for text, want := range map[string]bool{
			e.dir: true, "ledger-clerk": true, "Reads invoices and files them": true,
			"broken-bot": false, "late-bot": late, "Arrives later": late,
		} {
			if strings.Contains(system, text) != want {
				t.Errorf("%q in the prompt: %v, want %v\n%s", text, !want, want, system)
			}
		}
	}
	check("m", false)
	write(t, e.dir, "agents/late.yaml", "identity: { name: late-bot, description: Arrives later, provider: ollama, model: m }\n")
	e.api("PATCH", "/api/conversations/"+c.ID, `{"model":"m2"}`, nil)
	check("m2", true)
}

// M8.5-13: a valid agents/assistant.yaml takes the place of the included one.
func TestAssistant_AFileReplacesIt(t *testing.T) {
	const own = "identity:\n  name: butler\n  description: Serves tea\n  prompt: You are the butler.\n"
	const rest = "capabilities: { tools: [bash] }\ncontext: { inject: false }\npolicy: { tools: { bash: allow } }\n"
	e := newAgentEnv(t)
	var builds atomic.Int32
	build := buildAgent
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		builds.Add(1)
		return build(ctx, spec, opts...)
	}
	t.Cleanup(func() { buildAgent = build })
	c := e.createAssistant()
	ws := e.mustDial(c.ID)
	for _, step := range []struct {
		name, yaml, patch, model string
		included                 bool
		reused                   bool // the Runtime of the step before
	}{
		{name: "without a model", yaml: own + rest, model: "m"},
		{name: "after a change of model", yaml: own + rest, patch: `{"model":"m2"}`, model: "m2"},
		{name: "with its own model", yaml: own + "  provider: ollama\n  model: own\n" + rest, model: "own"},
		{name: "with its own model, after another change", yaml: own + "  provider: ollama\n  model: own\n" + rest, patch: `{"model":"m3"}`, model: "own", reused: true},
		{name: "with a problem", yaml: own + rest + "limits: { max_duration: soon }\n", model: "m3", included: true},
	} {
		write(t, e.dir, "agents/assistant.yaml", step.yaml)
		before := builds.Load()
		if step.patch != "" {
			e.api("PATCH", "/api/conversations/"+c.ID, step.patch, nil)
		}
		ws.send(wire.ClientMsg{Type: "input", Input: "run it"})
		msgs := ws.collect("permission_request", "done", "error")
		last := msgs[len(msgs)-1]
		if asked := last.Type == "permission_request"; last.Type == "error" || asked != step.included {
			t.Errorf("%s: got %+v, want a request: %v", step.name, last, step.included)
		}
		if last.Type == "permission_request" {
			ws.send(wire.ClientMsg{Type: "permission_response", RequestID: payload(last)["request_id"].(string), Decision: "deny"})
			ws.collect("done", "error")
		}
		if reused := builds.Load() == before; reused != step.reused {
			t.Errorf("%s: Runtime reused: %v, want %v", step.name, reused, step.reused)
		}
		model, system, _ := e.heard()
		if model != step.model {
			t.Errorf("%s: model = %q, want %q", step.name, model, step.model)
		}
		if step.included && (!strings.Contains(system, e.dir) || strings.Contains(system, "butler")) {
			t.Errorf("%s: not the included prompt: %q", step.name, system)
		} else if !step.included && system != "You are the butler." {
			t.Errorf("%s: prompt = %q", step.name, system)
		}
	}
}

// M8.5-8: a delegation is followed live and is still there in the saved conversation.
func TestAgentChat_ADelegationIsShownLiveAndSaved(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "lead.yaml", delegator("lead"))
	write(t, e.dir, "scout.yaml", reader("scout", "."))
	c := e.createWithAgent("lead.yaml")
	ws := e.mustDial(c.ID)
	for _, task := range []string{"read one", "read two"} { // the second must not replace the first
		ws.send(wire.ClientMsg{Type: "input", Input: "delegate scout: " + task})
		var last map[string]any
		for _, m := range ws.collect("done", "error") {
			if m.Type == "delegation" {
				last = payload(m)
			}
		}
		if last["agent"] != "scout" || last["task"] != task || last["status"] != "done" || !strings.Contains(last["answer"].(string), "the secret plan") {
			t.Errorf("last snapshot = %+v", last)
		}
	}

	var saved Conversation
	e.api("GET", "/api/conversations/"+c.ID, "", &saved)
	var tasks []string
	for _, m := range saved.Messages {
		for _, p := range m.Parts {
			if p.Delegation == nil {
				continue
			}
			tasks = append(tasks, p.Delegation.Task)
			want := []DelegationTool{{Name: "read", Arg: "notes.txt", Status: "done"}}
			if p.Delegation.Status != "done" || !slices.Equal(p.Delegation.Tools, want) {
				t.Errorf("saved delegation = %+v", *p.Delegation)
			}
		}
	}
	if !slices.Equal(tasks, []string{"read one", "read two"}) {
		t.Errorf("saved delegations = %q", tasks)
	}
}

// M8.5-14: @name sends one message to an agent, which sees the conversation and
// has its own permissions only.
func TestAgentChat_AMentionAnswersOneMessage(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "strict.yaml", delegator("strict")+"policy: { tools: { default: deny } }\n")
	write(t, e.dir, "agents/helper.yaml", agentYAML) // the same name as agent.yaml

	var list AgentList
	e.api("GET", "/api/agents", "", &list)
	mentions := map[string]string{}
	for _, a := range list.Agents {
		mentions[a.Path] = a.Mention
	}
	if want := map[string]string{"agent.yaml": "helper", "agents/helper.yaml": "agents/helper", "strict.yaml": "strict"}; !maps.Equal(mentions, want) {
		t.Errorf("mentions = %v, want %v", mentions, want)
	}

	c := e.createWithAgent("strict.yaml")
	ws := e.mustDial(c.ID)
	ws.replyTo("remember the umbrella")
	ws.send(wire.ClientMsg{Type: "input", Input: "@helper read it", Agent: "agent.yaml"})
	if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
		t.Fatalf("mention: %+v", msgs)
	}
	req := e.lastRequest()
	if said := req.Messages[1].Content; said != "remember the umbrella" {
		t.Errorf("the called agent does not see the conversation: %q", said)
	}
	if got := req.Messages[len(req.Messages)-1].Content; !strings.Contains(got, "the secret plan") {
		t.Errorf("strict denies everything, but it did not call helper: read gave %q", got)
	}
	ws.replyTo("thanks")
	if _, _, tools := e.heard(); !slices.Equal(tools, []string{"delegate"}) {
		t.Errorf("after the mention the tools are %v, want those of strict", tools)
	}

	var saved Conversation
	e.api("GET", "/api/conversations/"+c.ID, "", &saved)
	var by []string
	for _, m := range saved.Messages {
		by = append(by, m.Agent)
	}
	if want := []string{"", "", "helper", "helper", "helper", "helper", "", ""}; saved.Agent != "strict.yaml" || !slices.Equal(by, want) {
		t.Errorf("conversation of %s, answered by %q, want strict.yaml, %q", saved.Agent, by, want)
	}

	// The assistant of the folder names no model, and neither does this conversation.
	write(t, e.dir, assistantFile, "identity: { name: assistant, description: d, prompt: You are the butler. }\n")
	ws.send(wire.ClientMsg{Type: "input", Input: "@assistant hello", Agent: assistantFile})
	if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "done" {
		t.Errorf("@assistant from a conversation without a model: %+v", msgs[len(msgs)-1])
	}

	// A tab opened during the reply learns who is answering.
	ws.send(wire.ClientMsg{Type: "input", Input: "@helper run it", Agent: "agent.yaml"})
	ws.collect("permission_request")
	if m := e.mustDial(c.ID).next(); m.Type != "busy" || payload(m)["agent"] != "helper" {
		t.Errorf("a second tab got %+v, want busy with helper", m)
	}
	ws.send(wire.ClientMsg{Type: "cancel"})
	ws.collect("cancelled", "done", "error")

	for _, outside := range []string{"../agent.yaml", ".mani/x.yaml", "gone.yaml"} {
		ws.send(wire.ClientMsg{Type: "input", Input: "@x hi", Agent: outside})
		if msgs := ws.collect("done", "error"); msgs[len(msgs)-1].Type != "error" {
			t.Errorf("%s answered a message", outside)
		}
	}
}

// The text Customize saves is a valid manifest that takes the place of the included one.
func TestAssistant_ItsTextCanReplaceIt(t *testing.T) {
	e := newAgentEnv(t)
	var f AgentFile
	if code := e.api("GET", "/api/assistant", "", &f); code != 200 || f.Path != assistantFile {
		t.Fatalf("GET /api/assistant: %d, %+v", code, f)
	}
	if strings.Contains(f.Text, "is part of the program") || !strings.Contains(f.Text, "\nidentity:") {
		t.Errorf("text = %.300s", f.Text)
	}
	write(t, e.dir, f.Path, f.Text)
	ws := e.mustDial(e.createAssistant().ID)
	ws.replyTo("hello")
	if _, system, tools := e.heard(); !strings.Contains(system, "You are the assistant") || strings.Contains(system, "Working folder:") || len(tools) != 9 {
		t.Errorf("not the file: %d tools, prompt %q", len(tools), system)
	}
}
