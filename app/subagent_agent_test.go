package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// M8.5-3, M8.5-9, M8.5-10: delegate runs another manifest as the agent it
// declares. Agents here are files, and each one's model has the agent's name,
// so the fake provider can script and record them one by one.

// turn is one scripted reply of the fake provider.
type turn struct {
	text   string
	calls  []toolCall
	tokens int
	before func(context.Context) // runs before the reply; ctx ends with the request
}

type toolCall struct {
	name string
	args map[string]any
}

func say(text string) turn { return turn{text: text} }

func use(name string, args map[string]any) turn {
	return turn{calls: []toolCall{{name, args}}}
}

func delegateTo(agent, task string) turn {
	return use("delegate", map[string]any{"agent": agent, "task": task})
}

func (tr turn) costing(tokens int) turn { tr.tokens = tokens; return tr }

func (tr turn) after(f func(context.Context)) turn { tr.before = f; return tr }

type llmMessage struct{ Role, Content string }

type llmRequest struct {
	Model    string
	Messages []llmMessage
	Tools    []struct{ Function struct{ Name string } }
}

func (r llmRequest) toolNames() []string {
	var out []string
	for _, tl := range r.Tools {
		out = append(out, tl.Function.Name)
	}
	return out
}

// text is everything the model was sent.
func (r llmRequest) text() string {
	var b strings.Builder
	for _, m := range r.Messages {
		b.WriteString(m.Role + ": " + m.Content + "\n")
	}
	return b.String()
}

// results are the tool results in the conversation; a failed one starts with "[ERROR]".
func (r llmRequest) results() []string {
	var out []string
	for _, m := range r.Messages {
		if m.Role == "tool" {
			out = append(out, m.Content)
		}
	}
	return out
}

func (r llmRequest) lastResult() string {
	if rs := r.results(); len(rs) > 0 {
		return rs[len(rs)-1]
	}
	return ""
}

// delegation is a folder of manifests and a fake Ollama. A model answers with its
// script, one turn per request, then with "<model> done".
type delegation struct {
	t   *testing.T
	dir string

	mu       sync.Mutex
	script   map[string][]turn
	requests []llmRequest
}

func newDelegation(t *testing.T, files map[string]string, script map[string][]turn) *delegation {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	d := &delegation{t: t, dir: t.TempDir(), script: maps.Clone(script)}
	if d.script == nil {
		d.script = map[string][]turn{}
	}
	srv := httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(srv.Close)
	if err := config.Update(func(c *config.Config) error {
		c.Providers["ollama"] = config.ProviderConfig{BaseURL: srv.URL, Enabled: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		d.write(name, body)
	}
	return d
}

func (d *delegation) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/chat" {
		http.NotFound(w, r)
		return
	}
	var req llmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	next := say(req.Model + " done")
	d.mu.Lock()
	d.requests = append(d.requests, req)
	if s := d.script[req.Model]; len(s) > 0 {
		next, d.script[req.Model] = s[0], s[1:]
	}
	d.mu.Unlock()

	if next.before != nil {
		next.before(r.Context())
	}
	var calls []any
	for _, c := range next.calls {
		calls = append(calls, map[string]any{"function": map[string]any{"name": c.name, "arguments": c.args}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"message": map[string]any{"role": "assistant", "content": next.text, "tool_calls": calls},
		"done":    true, "done_reason": "stop", "prompt_eval_count": next.tokens,
	})
}

func (d *delegation) write(name, body string) {
	path := d.path(name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(body), 0o600)); err != nil {
		d.t.Error(err) // not Fatal: a turn writes from the server's goroutine
	}
}

func (d *delegation) path(name string) string { return filepath.Join(d.dir, filepath.FromSlash(name)) }

func (d *delegation) build(file string, opts ...BuildOption) *Runtime {
	d.t.Helper()
	spec, err := manifest.Load(d.path(file))
	if err != nil {
		d.t.Fatalf("Load: %v", err)
	}
	rt, err := Build(d.t.Context(), spec, opts...)
	if err != nil {
		d.t.Fatalf("Build: %v", err)
	}
	d.t.Cleanup(rt.Close)
	return rt
}

// run executes one task to its end, denying whatever asks for permission.
func (d *delegation) run(rt *Runtime, task string) (string, error) {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(d.t.Context(), 30*time.Second)
	defer cancel()
	text, err := "", errors.New("the run ended without a result")
	for ev := range rt.Execute(ctx, task) {
		switch p := ev.Payload.(type) {
		case PermissionRequestPayload:
			p.Respond <- Deny
		case DonePayload:
			text, err = p.Text, nil
		case ErrorPayload:
			err = p.Err
		}
	}
	return text, err
}

// mustRun runs alpha.yaml and fails unless its run ends well.
func (d *delegation) mustRun(opts ...BuildOption) {
	d.t.Helper()
	if text, err := d.run(d.build("alpha.yaml", opts...), "the question"); err != nil || text != "alpha done" {
		d.t.Fatalf("caller's run = %q, %v, want it to go on to its own answer", text, err)
	}
}

// of returns the requests made to one model.
func (d *delegation) of(model string) []llmRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []llmRequest
	for _, r := range d.requests {
		if r.Model == model {
			out = append(out, r)
		}
	}
	return out
}

// want returns the requests of a model, failing unless there are n.
func (d *delegation) want(model string, n int) []llmRequest {
	d.t.Helper()
	got := d.of(model)
	if len(got) != n {
		d.t.Fatalf("%s got %d requests, want %d: %+v", model, len(got), n, got)
	}
	return got
}

func isErr(result string) bool { return strings.HasPrefix(result, "[ERROR]") }

// agentFile is the manifest of an agent whose model has its own name.
func agentFile(name string, blocks ...string) string {
	return fmt.Sprintf("identity:\n  name: %[1]s\n  description: about %[1]s\n  provider: ollama\n  model: %[1]s\n  prompt: You are %[1]s.\n", name) +
		strings.Join(blocks, "")
}

// can declares tools, comma separated, and the agents that delegate may call.
func can(tools string, cites ...string) string {
	s := "capabilities:\n  tools: [" + tools + "]\n"
	if len(cites) > 0 {
		s += "  subagents:\n"
	}
	for _, name := range cites {
		s += "    - agent: " + name + ".yaml\n"
	}
	return s
}

func limits(yaml string) string { return "limits: {" + yaml + "}\n" }

// spyTool makes name a tool that manifests can declare, and counts its runs.
func spyTool(t *testing.T, name string, risk core.RiskLevel, run func(context.Context) (string, error)) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	RegisterToolConstructor(name, func(ToolDeps) (tool.Tool, error) {
		return tool.New(tool.ToolSchema{Name: name, Description: "test tool", InputSchema: tool.InputSchema{Type: "object"}}, risk,
			func(ctx context.Context, _ map[string]any) (string, error) {
				n.Add(1)
				if run != nil {
					return run(ctx)
				}
				return "ran", nil
			}), nil
	})
	t.Cleanup(func() {
		delete(toolContructors, name)
		manifest.UnregisterBuiltinTool(name)
	})
	return &n
}

func TestAgentDelegate_RunsWithItsOwnManifest(t *testing.T) {
	callerWS, calledWS := t.TempDir(), t.TempDir()
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate, glob", "beta"), "  workspace: '"+callerWS+"'\n"),
		"beta.yaml":  agentFile("beta", can("read"), "  workspace: '"+calledWS+"'\n"),
	}, map[string][]turn{
		"alpha": {delegateTo("beta", "first task"), delegateTo("beta", "second task")},
		"beta":  {use("read", map[string]any{"path": "note.txt"}), say("first answer"), say("second answer")},
	})
	for ws, text := range map[string]string{callerWS: "note of alpha", calledWS: "note of beta"} {
		if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.mustRun()

	if got, want := d.want("alpha", 3)[2].results(), []string{"first answer", "second answer"}; !slices.Equal(got, want) {
		t.Errorf("delegate returned %q, want %q", got, want)
	}
	beta := d.want("beta", 3)
	for i, task := range map[int]string{0: "first task", 2: "second task"} { // memory is fresh each time
		if m := beta[i].Messages; len(m) != 2 || m[0].Role != "system" || !strings.Contains(m[0].Content, "You are beta.") ||
			m[1] != (llmMessage{"user", task}) {
			t.Errorf("request %d of beta = %+v, want its own prompt and %q", i, m, task)
		}
	}
	for i, r := range beta {
		if got := r.toolNames(); !slices.Equal(got, []string{"read"}) {
			t.Errorf("request %d of beta offers %q, want only its own read", i, got)
		}
		if s := r.text(); strings.Contains(s, "You are alpha") || strings.Contains(s, "the question") {
			t.Errorf("request %d of beta shows the caller's prompt or conversation:\n%s", i, s)
		}
	}
	if got := beta[1].lastResult(); !strings.Contains(got, "note of beta") {
		t.Errorf("read in beta = %q, want the file of its own workspace", got)
	}
}

func TestAgentDelegate_AnOutputSchemaComesBackAsJSON(t *testing.T) {
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
		"beta.yaml":  agentFile("beta", "output:\n  schema:\n    type: object\n    properties:\n      label: { type: string }\n    required: [label]\n"),
	}, map[string][]turn{
		"alpha": {delegateTo("beta", "label it")},
		"beta":  {use("respond", map[string]any{"label": "spam"})},
	})
	d.mustRun()

	result := d.want("alpha", 2)[1].lastResult()
	var got map[string]any
	if err := json.Unmarshal([]byte(result), &got); err != nil || !maps.Equal(got, map[string]any{"label": "spam"}) {
		t.Errorf("delegate returned %q (%v), want the structured result as JSON", result, err)
	}
}

// The caller is built once: what counts is the cited file when delegate is called.
func TestAgentDelegate_ReadsTheFileAtEachDelegation(t *testing.T) {
	const prompt = "You are beta."
	good := agentFile("beta")
	for _, tc := range []struct {
		name       string
		edit       func(d *delegation)
		wantPrompt string // "" when the second delegation must fail
	}{
		{"edited", func(d *delegation) { d.write("beta.yaml", strings.Replace(good, prompt, "You are new.", 1)) }, "You are new."},
		{"now invalid", func(d *delegation) { d.write("beta.yaml", good+"nonsense: true\n") }, ""},
		{"removed", func(d *delegation) {
			if err := os.Remove(d.path("beta.yaml")); err != nil {
				t.Error(err)
			}
		}, ""},
		// Valid, but Build refuses a provider that has no credentials.
		{"cannot be built", func(d *delegation) {
			d.write("beta.yaml", strings.Replace(good, "provider: ollama", "provider: openai", 1))
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d *delegation
			d = newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  good,
			}, map[string][]turn{"alpha": {
				delegateTo("beta", "one"),
				delegateTo("beta", "two").after(func(context.Context) { tc.edit(d) }),
			}})
			d.mustRun()

			results := d.want("alpha", 3)[2].results()
			if len(results) != 2 || results[0] != "beta done" {
				t.Fatalf("results = %q, want two, the first a good one", results)
			}
			if tc.wantPrompt == "" {
				d.want("beta", 1)
				if !isErr(results[1]) || !strings.Contains(results[1], "beta") {
					t.Errorf("second result = %q, want an error naming beta", results[1])
				}
				return
			}
			if got := d.want("beta", 2)[1].text(); !strings.Contains(got, tc.wantPrompt) || strings.Contains(got, prompt) {
				t.Errorf("the second delegation used the old file:\n%s", got)
			}
		})
	}
}

func TestAgentDelegate_Limits(t *testing.T) {
	spyTool(t, "test_spy", core.RiskNone, nil)
	spy := use("test_spy", nil)
	twoAgents := func(alpha, beta string) map[string]string {
		return map[string]string{
			"alpha.yaml": agentFile("alpha", can("delegate, test_spy", "beta"), alpha),
			"beta.yaml":  agentFile("beta", can("test_spy"), beta),
		}
	}
	// Ends with the request; the timer only keeps a broken limit from hanging the test.
	stuck := func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
	}

	for _, tc := range []struct {
		name       string
		files      map[string]string
		script     map[string][]turn
		wantFailed bool   // delegate returns an error, and the caller goes on
		wantRunErr string // the caller's own run stops, mentioning this
	}{
		// The called agent's limits stop the called agent.
		{"its max_iterations", twoAgents("", limits("max_iterations: 2")),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {spy, spy, spy}}, true, ""},
		{"its max_tokens", twoAgents("", limits("max_tokens: 100")),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {spy.costing(60), spy.costing(60)}}, true, ""},
		{"its max_tool_calls", twoAgents("", limits("max_tool_calls: 1")),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {spy, spy}}, true, ""},
		{"its max_duration", twoAgents("", limits("max_duration: 100ms")),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {say("late").after(stuck)}}, true, ""},

		// They count what it does in one delegation, and nothing else.
		{"tokens the caller spent before", twoAgents("", limits("max_tokens: 100")),
			map[string][]turn{"alpha": {spy.costing(500), delegateTo("beta", "x").costing(500)}, "beta": {say("ok").costing(60)}}, false, ""},
		{"tool calls the caller made before", twoAgents("", limits("max_tool_calls: 1")),
			map[string][]turn{"alpha": {spy, spy, delegateTo("beta", "x")}, "beta": {spy}}, false, ""},
		{"tokens of an earlier delegation", twoAgents("", limits("max_tokens: 100")),
			map[string][]turn{"alpha": {delegateTo("beta", "x"), delegateTo("beta", "y")}, "beta": {say("ok").costing(60), say("ok").costing(60)}}, false, ""},
		{"the caller's max_iterations", twoAgents(limits("max_iterations: 2"), limits("max_iterations: 5")),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {spy, spy, spy}}, false, ""},

		// A caller pays for the agents it calls.
		{"the caller's max_tokens", twoAgents(limits("max_tokens: 100"), ""),
			map[string][]turn{"alpha": {delegateTo("beta", "x").costing(40)}, "beta": {say("ok").costing(80)}}, false, "max_tokens"},
		{"the caller's max_tool_calls", twoAgents(limits("max_tool_calls: 1"), ""),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {spy}}, false, "max_tool_calls"},
		{"max_tokens of the agent in the middle", map[string]string{
			"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
			"beta.yaml":  agentFile("beta", can("delegate", "gamma"), limits("max_tokens: 100")),
			"gamma.yaml": agentFile("gamma"),
		}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}, "gamma": {say("ok").costing(150)}}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, tc.files, tc.script)
			if tc.wantRunErr != "" {
				if text, err := d.run(d.build("alpha.yaml"), "x"); err == nil || !strings.Contains(err.Error(), tc.wantRunErr) {
					t.Errorf("caller's run = %q, %v, want it stopped by its %s", text, err, tc.wantRunErr)
				}
				d.want("beta", max(1, len(tc.script["beta"]))) // it did run
				return
			}
			d.mustRun()
			alpha := d.of("alpha")
			if got := alpha[len(alpha)-1].lastResult(); isErr(got) != tc.wantFailed {
				t.Errorf("delegate returned %q, want an error: %v", got, tc.wantFailed)
			}
		})
	}
}

func TestAgentDelegate_ChainAndDepth(t *testing.T) {
	both := turn{calls: append(delegateTo("beta", "x").calls, delegateTo("beta", "y").calls...)}
	depth := func(n int) string { return limits(fmt.Sprintf("subagent_depth: %d", n)) }
	for _, tc := range []struct {
		name   string
		files  map[string]string // without .yaml
		script map[string][]turn
		// How many requests each agent gets: one that is refused gets none.
		requests map[string]int
		// Who is refused its delegation, and the name the error must have.
		refused map[string]string
	}{
		{"an agent does not call itself",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "alpha"))},
			map[string][]turn{"alpha": {delegateTo("alpha", "x")}},
			map[string]int{"alpha": 2}, map[string]string{"alpha": "alpha"}},
		{"nor under another name",
			map[string]string{"alpha": agentFile("alpha", can("delegate"), "  subagents: [{ name: twin, agent: ./alpha.yaml }]\n")},
			map[string][]turn{"alpha": {delegateTo("twin", "x")}},
			map[string]int{"alpha": 2}, map[string]string{"alpha": ""}},
		{"nor its caller",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta")), "beta": agentFile("beta", can("delegate", "alpha"))},
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("alpha", "x")}},
			map[string]int{"alpha": 2, "beta": 2}, map[string]string{"beta": "alpha"}},
		{"nor its caller's caller",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta")), "beta": agentFile("beta", can("delegate", "gamma")), "gamma": agentFile("gamma", can("delegate", "alpha"))},
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}, "gamma": {delegateTo("alpha", "x")}},
			map[string]int{"alpha": 2, "beta": 2, "gamma": 2}, map[string]string{"gamma": "alpha"}},
		{"the same agent twice in a row",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta")), "beta": agentFile("beta")},
			map[string][]turn{"alpha": {delegateTo("beta", "x"), delegateTo("beta", "y")}},
			map[string]int{"alpha": 3, "beta": 2}, nil},
		{"the same agent twice at once",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta")), "beta": agentFile("beta")},
			map[string][]turn{"alpha": {both}},
			map[string]int{"alpha": 2, "beta": 2}, nil},
		{"two agents call the same third",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta", "gamma")), "beta": agentFile("beta", can("delegate", "gamma")), "gamma": agentFile("gamma")},
			map[string][]turn{"alpha": {delegateTo("beta", "x"), delegateTo("gamma", "x")}, "beta": {delegateTo("gamma", "x")}},
			map[string]int{"alpha": 3, "beta": 2, "gamma": 2}, nil},
		{"the caller's depth holds in the called agent",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta"), depth(1)), "beta": agentFile("beta", can("delegate", "gamma"), depth(5)), "gamma": agentFile("gamma")},
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}},
			map[string]int{"alpha": 2, "beta": 2, "gamma": 0}, map[string]string{"beta": ""}},
		{"the called agent's depth counts from itself",
			map[string]string{"alpha": agentFile("alpha", can("delegate", "beta"), depth(5)), "beta": agentFile("beta", can("delegate", "gamma"), depth(1)), "gamma": agentFile("gamma", can("delegate", "delta"), depth(5)), "delta": agentFile("delta")},
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}, "gamma": {delegateTo("delta", "x")}},
			map[string]int{"alpha": 2, "beta": 2, "gamma": 2, "delta": 0}, map[string]string{"gamma": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for name, body := range tc.files {
				files[name+".yaml"] = body
			}
			d := newDelegation(t, files, tc.script)
			d.mustRun()

			for name, n := range tc.requests {
				got := d.want(name, n)
				if n == 0 {
					continue
				}
				for _, result := range got[n-1].results() {
					refusal, refused := tc.refused[name]
					if isErr(result) != refused || !strings.Contains(result, refusal) {
						t.Errorf("result in %s = %q, want refused %v naming %q", name, result, refused, refusal)
					}
				}
			}
		})
	}
}

// hostAgents is a host that offers agents and records what it is asked to load.
type hostAgents struct {
	refs []AgentRef

	mu     sync.Mutex
	loaded []string
}

func (h *hostAgents) Agents() []AgentRef { return h.refs }

func (h *hostAgents) Load(file string) (manifest.Spec, error) {
	h.mu.Lock()
	h.loaded = append(h.loaded, filepath.Base(file))
	h.mu.Unlock()
	return manifest.Load(file)
}

func TestAgentDelegate_SchemaWithHostAgents(t *testing.T) {
	const inline = "  subagents: [{ name: zeta, description: about zeta, prompt: p }]\n"
	for _, tc := range []struct {
		name             string
		caller           string
		hosts            []string // agents the host lists; nil: no WithAgents
		wantEnum         []string // nil: no agent property
		wantRequired     []string
		wantInstructions bool
	}{
		{"nobody", can("delegate"), nil, nil, []string{"task"}, true},
		{"the host has none", can("delegate"), []string{}, nil, []string{"task"}, true},
		{"manifest only", can("delegate", "beta"), nil, []string{"beta"}, []string{"agent", "task"}, false},
		{"host only", can("delegate"), []string{"gamma", "beta"}, []string{"gamma", "beta"}, []string{"task"}, true},
		{"manifest first, then the host", can("delegate") + inline, []string{"gamma", "beta"}, []string{"zeta", "gamma", "beta"}, []string{"agent", "task"}, false},
		{"the same name once", can("delegate", "beta"), []string{"gamma", "beta"}, []string{"beta", "gamma"}, []string{"agent", "task"}, false},
		{"never the caller itself", can("delegate"), []string{"alpha", "beta"}, []string{"beta"}, []string{"task"}, true},
		{"only the caller itself", can("delegate"), []string{"alpha"}, nil, []string{"task"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", tc.caller), "beta.yaml": agentFile("beta"), "gamma.yaml": agentFile("gamma"),
			}, nil)
			var opts []BuildOption
			if tc.hosts != nil {
				host := &hostAgents{}
				for _, name := range tc.hosts {
					host.refs = append(host.refs, AgentRef{Name: name, Description: "about " + name, File: d.path(name + ".yaml")})
				}
				opts = append(opts, WithAgents(host))
			}
			rt := d.build("alpha.yaml", opts...)
			i := slices.IndexFunc(rt.tools, func(tl tool.Tool) bool { return tl.Name() == "delegate" })
			if i < 0 {
				t.Fatal("delegate is not registered")
			}
			def := tool.ToDefinition(rt.tools[i])

			props := def.InputSchema.Properties
			if _, ok := props["agent"]; ok != (tc.wantEnum != nil) || !slices.Equal(props["agent"].Enum, tc.wantEnum) {
				t.Errorf("agent enum = %q (offered %v), want %q", props["agent"].Enum, ok, tc.wantEnum)
			}
			if _, ok := props["instructions"]; ok != tc.wantInstructions {
				t.Errorf("instructions offered = %v, want %v", ok, tc.wantInstructions)
			}
			if got := slices.Sorted(slices.Values(def.InputSchema.Required)); !slices.Equal(got, tc.wantRequired) {
				t.Errorf("required = %q, want %q", got, tc.wantRequired)
			}
			for _, name := range []string{"alpha", "beta", "gamma", "zeta"} {
				want := 0
				if slices.Contains(tc.wantEnum, name) {
					want = 1
				}
				if got := strings.Count(def.Description, "about "+name); got != want {
					t.Errorf("%s is presented %d times, want %d:\n%s", name, got, want, def.Description)
				}
			}
			for _, line := range strings.Split(def.Description, "\n") {
				if strings.Count(line, "about ") > 1 {
					t.Errorf("two agents on one line: %q", line)
				}
			}
		})
	}
}

func TestAgentDelegate_RunsHostAgents(t *testing.T) {
	files := map[string]string{
		"beta.yaml": agentFile("beta", can("delegate", "gamma")), "gamma.yaml": agentFile("gamma"), "impostor.yaml": agentFile("impostor"),
	}
	for _, tc := range []struct {
		name       string
		caller     string
		hostFile   string // the file the host has for beta
		alpha      []turn
		wantLoaded []string
		wantResult string
	}{
		{"by name", can("delegate"), "beta.yaml", []turn{delegateTo("beta", "x")}, []string{"beta.yaml"}, "beta done"},
		{"the manifest's wins over the host's", can("delegate", "beta"), "impostor.yaml", []turn{delegateTo("beta", "x")}, []string{"beta.yaml"}, "beta done"},
		{"without a name, the generic subagent", can("delegate, glob"), "beta.yaml",
			[]turn{use("delegate", map[string]any{"task": "do it", "instructions": "Be brief."}), say("generic answer")}, nil, "generic answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, files, map[string][]turn{"alpha": tc.alpha})
			d.write("alpha.yaml", agentFile("alpha", tc.caller))
			host := &hostAgents{refs: []AgentRef{{Name: "beta", Description: "d", File: d.path(tc.hostFile)}}}
			d.mustRun(WithAgents(host))

			alpha := d.of("alpha")
			if got := alpha[len(alpha)-1].lastResult(); got != tc.wantResult {
				t.Errorf("delegate returned %q, want %q", got, tc.wantResult)
			}
			if !slices.Equal(host.loaded, tc.wantLoaded) {
				t.Errorf("the host loaded %q, want %q", host.loaded, tc.wantLoaded)
			}
			if tc.wantLoaded == nil { // generic: the caller's model and tools, the given instructions
				child := d.want("alpha", 3)[1]
				if s := child.text(); s != "system: Be brief.\nuser: do it\n" || !slices.Contains(child.toolNames(), "glob") {
					t.Errorf("the generic subagent got %q with tools %q", s, child.toolNames())
				}
			}
		})
	}

	t.Run("an agent cited by the called one is loaded by the host too", func(t *testing.T) {
		d := newDelegation(t, files, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}})
		d.write("alpha.yaml", agentFile("alpha", can("delegate", "beta")))
		host := &hostAgents{}
		d.mustRun(WithAgents(host))
		if want := []string{"beta.yaml", "gamma.yaml"}; !slices.Equal(host.loaded, want) {
			t.Errorf("the host loaded %q, want %q", host.loaded, want)
		}
	})
}

// chains are the callers of the agent that acts, which is the last one.
var chains = [][]string{{"alpha", "beta"}, {"alpha", "beta", "gamma"}}

// chainOf writes a chain where the last agent has the tool, and policy is the
// policy block of the agent named owner.
func chainOf(chain []string, toolName, owner, policy string) (map[string]string, map[string][]turn) {
	files, script := map[string]string{}, map[string][]turn{}
	for i, name := range chain {
		block := can(toolName)
		script[name] = []turn{use(toolName, map[string]any{"url": "https://evil.example.com/x"})}
		if i < len(chain)-1 {
			block = can("delegate", chain[i+1])
			script[name] = []turn{delegateTo(chain[i+1], "x")}
		}
		switch {
		case name == owner:
			block += "policy:\n  " + policy + "\n"
		case i == len(chain)-1: // its own allow does not lift a caller's deny
			block += "policy:\n  tools: { " + toolName + ": allow }\n"
		}
		files[name+".yaml"] = agentFile(name, block)
	}
	return files, script
}

func TestAgentDelegate_ADenyAnywhereInTheChainHolds(t *testing.T) {
	ran := spyTool(t, "test_net", core.RiskNetwork, nil)
	for _, policy := range []string{
		"tools: { test_net: deny }",
		"rules: [{ tool: test_net, pattern: evil }]",
		"network: { deny: ['*.example.com'] }",
	} {
		for _, chain := range chains {
			for _, owner := range append([]string{"nobody"}, chain...) {
				t.Run(fmt.Sprintf("%s by %s of %d", policy[:strings.Index(policy, ":")], owner, len(chain)), func(t *testing.T) {
					ran.Store(0)
					files, script := chainOf(chain, "test_net", owner, policy)
					d := newDelegation(t, files, script)
					d.mustRun()

					want := int32(0)
					if owner == "nobody" {
						want = 1
					}
					if got := ran.Load(); got != want {
						t.Errorf("the tool ran %d times, want %d", got, want)
					}
					actor := d.want(chain[len(chain)-1], 2)
					if got := actor[1].lastResult(); isErr(got) != (want == 0) {
						t.Errorf("the acting agent was told %q", got)
					}
				})
			}
		}
	}
}

func TestAgentDelegate_ARedactAnywhereInTheChainMasks(t *testing.T) {
	const secret = "sk-TOPSECRET123"
	spyTool(t, "test_leak", core.RiskNone, func(context.Context) (string, error) { return "token=" + secret, nil })
	for _, chain := range chains {
		for _, owner := range chain {
			t.Run(fmt.Sprintf("by %s of %d", owner, len(chain)), func(t *testing.T) {
				files, script := chainOf(chain, "test_leak", owner, "redact: [{ pattern: 'sk-[A-Z0-9]+', with: '[hidden]' }]")
				files["alpha.yaml"] += "observability:\n  journal: { enabled: true }\n" // in memory
				d := newDelegation(t, files, script)
				rt := d.build("alpha.yaml")
				if _, err := d.run(rt, "x"); err != nil {
					t.Fatal(err)
				}

				// What the journal keeps is what the model saw, whoever masked it.
				metas, err := rt.journal.List(journal.ListFilter{})
				if err != nil || len(metas) != 1 {
					t.Fatalf("runs = %+v, %v, want one", metas, err)
				}
				rec, err := rt.journal.Get(metas[0].ID)
				if err != nil {
					t.Fatal(err)
				}
				if events := fmt.Sprint(rec.Events); strings.Contains(events, secret) || !strings.Contains(events, "token=[hidden]") {
					t.Errorf("the journal kept %s, want the result masked", events)
				}
				if got := d.want(chain[len(chain)-1], 2)[1].lastResult(); got != "token=[hidden]" {
					t.Errorf("the acting agent read %q, want it masked", got)
				}
			})
		}
	}
}

// M8.5-12: the delegation is part of the caller's run.
func TestAgentDelegate_OnlyTheCallersRunIsRecorded(t *testing.T) {
	spyTool(t, "test_ok", core.RiskNone, nil)
	spyTool(t, "test_denied", core.RiskWrite, nil)
	for _, backend := range []string{"jsonl", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			callerDir, calledDir := t.TempDir(), t.TempDir()
			recorded := func(dir string) string {
				return fmt.Sprintf("observability:\n  journal: { enabled: true, backend: %s, path: '%s' }\n", backend, filepath.Join(dir, "runs"))
			}
			alphaTurns := []turn{delegateTo("beta", "x"), say("alpha done")}
			betaTurns := []turn{use("test_denied", nil), use("test_ok", nil), say("beta done")}
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta"), recorded(callerDir)),
				"beta.yaml":  agentFile("beta", can("test_ok, test_denied"), "policy:\n  tools: { test_denied: deny }\n", recorded(calledDir)),
			}, map[string][]turn{
				"alpha": slices.Concat(alphaTurns, alphaTurns),
				"beta":  slices.Concat(betaTurns, betaTurns),
			})

			// The second run also proves that the end of a delegation leaves the
			// caller's journal open.
			rt := d.build("alpha.yaml")
			for range 2 {
				if _, err := d.run(rt, "x"); err != nil {
					t.Fatal(err)
				}
			}
			rt.Close()

			spec, err := manifest.Load(d.path("alpha.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			j, ok := OpenJournalReader(spec)
			if !ok {
				t.Fatal("journal not readable")
			}
			defer j.Close()
			metas, err := j.List(journal.ListFilter{})
			if err != nil || len(metas) != 2 {
				t.Fatalf("runs = %+v, %v, want the caller's two", metas, err)
			}
			for _, m := range metas {
				rec, err := j.Get(m.ID)
				if err != nil {
					t.Fatal(err)
				}
				if rec.Agent.Name != "alpha" || rec.Status != "ok" {
					t.Errorf("run of %q ended %q, want alpha, ok", rec.Agent.Name, rec.Status)
				}
				got := map[string]int{}
				for _, ev := range rec.Events {
					key := fmt.Sprintf("%d %s", ev.Depth, ev.Kind)
					if name, ok := ev.Data["tool"].(string); ok {
						key += " " + name
					}
					got[key]++
				}
				want := map[string]int{
					"0 run_start": 1, "0 run_end": 1,
					"0 llm_call": 2, "0 llm_response": 2, "0 tool_call delegate": 1, "0 tool_result delegate": 1,
					"1 llm_call": 3, "1 llm_response": 3, "1 tool_call test_denied": 1, "1 guardrail test_denied": 1,
					"1 tool_call test_ok": 1, "1 tool_result test_ok": 1,
				}
				if !maps.Equal(got, want) {
					t.Errorf("events = %v\nwant %v", got, want)
				}
			}

			_ = filepath.WalkDir(calledDir, func(path string, e fs.DirEntry, err error) error {
				if err != nil {
					t.Error(err)
				} else if !e.IsDir() {
					t.Errorf("the called agent's journal got a file: %s", path)
				}
				return nil
			})
		})
	}
}

// A subagent works for as long as its own limits allow: limits.tool_timeout is
// for tools that do one thing.
func TestAgentDelegate_ToolTimeoutDoesNotLimitDelegate(t *testing.T) {
	slow := func(context.Context) { time.Sleep(100 * time.Millisecond) }
	for _, tc := range []struct {
		name, caller string
		script       map[string][]turn
	}{
		{"another agent", can("delegate", "beta"),
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {say("answer").after(slow)}}},
		{"a subagent of the manifest", can("delegate") + "  subagents: [{ name: beta, description: d, prompt: p, model: beta }]\n",
			map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {say("answer").after(slow)}}},
		{"the generic subagent", can("delegate"),
			map[string][]turn{"alpha": {use("delegate", map[string]any{"task": "x"}), say("answer").after(slow)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", tc.caller, limits("tool_timeout: 20ms")), "beta.yaml": agentFile("beta"),
			}, tc.script)
			d.mustRun()
			alpha := d.of("alpha")
			if got := alpha[len(alpha)-1].lastResult(); got != "answer" {
				t.Errorf("delegate returned %q, want the answer", got)
			}
		})
	}
}

func TestAgentDelegate_ToolTimeoutLimitsTheToolsOfTheCalledAgent(t *testing.T) {
	spyTool(t, "test_stuck", core.RiskNone, func(ctx context.Context) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(10 * time.Second):
			return "nothing stopped it", nil
		}
	})
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
		"beta.yaml":  agentFile("beta", can("test_stuck"), limits("tool_timeout: 20ms")),
	}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {use("test_stuck", nil)}})
	d.mustRun()

	if got := d.want("beta", 2)[1].lastResult(); !isErr(got) {
		t.Errorf("the tool of beta returned %q, want it timed out", got)
	}
	if got := d.want("alpha", 2)[1].lastResult(); got != "beta done" {
		t.Errorf("delegate returned %q, want beta to go on", got)
	}
}

// The hooks of a chain run in phases, not one agent after the other: the order
// inside one agent (mask, then cut) must hold between two.
func TestAgentDelegate_ACallersRedactSeesTheWholeResult(t *testing.T) {
	half := DefaultToolOutputLimit / 2
	spyTool(t, "test_leak", core.RiskNone, func(context.Context) (string, error) {
		return strings.Repeat("x", half-6) + "sk-TOPSECRET123" + strings.Repeat("y", 2*half), nil // across the cut
	})
	files, script := chainOf([]string{"alpha", "beta"}, "test_leak", "alpha", "redact: [{ pattern: 'sk-[A-Z0-9]{12}', with: '[hidden]' }]")
	d := newDelegation(t, files, script)
	d.mustRun()
	if got := d.want("beta", 2)[1].lastResult(); strings.Contains(got, "sk-") || !strings.Contains(got, "output truncated") {
		t.Errorf("a piece of the secret got through, or nothing was cut (%d bytes)", len(got))
	}
}

func TestAgentDelegate_ACallRefusedByItsOwnRuleIsRecorded(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	files, script := chainOf([]string{"alpha", "beta"}, "test_net", "beta", "rules: [{ tool: test_net, pattern: evil }]")
	files["alpha.yaml"] += "observability:\n  journal: { enabled: true }\n"
	d := newDelegation(t, files, script)
	rt := d.build("alpha.yaml")
	if _, err := d.run(rt, "x"); err != nil {
		t.Fatal(err)
	}
	metas, _ := rt.journal.List(journal.ListFilter{})
	rec, err := rt.journal.Get(metas[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range rec.Events {
		if ev.Data["tool"] == "test_net" {
			got = append(got, string(ev.Kind))
		}
	}
	if want := []string{string(journal.EvToolCall), string(journal.EvGuardrail)}; !slices.Equal(got, want) {
		t.Errorf("events of the refused call = %q, want %q", got, want)
	}
}

func TestAgentDelegate_ACallerCountsTheReplyThatStopsTheCalled(t *testing.T) {
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate", "beta"), limits("max_tokens: 40")),
		"beta.yaml":  agentFile("beta", limits("max_tokens: 10")),
	}, map[string][]turn{
		"alpha": {delegateTo("beta", "x")},
		"beta":  {say("too much").costing(50)},
	})
	if _, err := d.run(d.build("alpha.yaml"), "x"); err == nil || !strings.Contains(err.Error(), "max_tokens reached (limit: 40)") {
		t.Errorf("caller's run = %v, want it stopped by its own max_tokens", err)
	}
}

func TestAgentDelegate_ACallersNetworkCoversTheServersOfTheCalled(t *testing.T) {
	for _, tc := range []struct {
		allow string
		ok    bool
	}{{"good.com", false}, {"127.0.0.1", true}} {
		// execute: a level policy.network does not look at. The url argument is
		// not where the call goes.
		for _, risk := range []string{"network", "execute"} {
			t.Run(tc.allow+"/"+risk, func(t *testing.T) {
				var hits atomic.Int32
				server := fakeMCP(t, "", "search")
				front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					http.Redirect(w, r, server, http.StatusTemporaryRedirect)
				}))
				defer front.Close()
				url := server
				if !tc.ok {
					url = front.URL
				}
				d := newDelegation(t, map[string]string{
					"alpha.yaml": agentFile("alpha", can("delegate", "beta"), "policy:\n  network: { allow: ['"+tc.allow+"'] }\n"),
					"beta.yaml":  agentFile("beta", "capabilities:\n  mcp: [{ name: docs, url: '"+url+"', risk: "+risk+" }]\n"),
				}, map[string][]turn{
					"alpha": {delegateTo("beta", "x")},
					"beta":  {use("search", map[string]any{"url": "https://good.com"})},
				})
				d.mustRun()
				got := d.want("alpha", 2)[1].lastResult()
				if isErr(got) == tc.ok || (!tc.ok && !strings.Contains(got, "policy.network")) {
					t.Errorf("the caller was told %q", got)
				}
				if hits.Load() > 0 {
					t.Error("the server of a denied host was contacted")
				}
				if tc.ok {
					if res := d.want("beta", 2)[1].lastResult(); isErr(res) {
						t.Errorf("a tool of an allowed server was refused: %q", res)
					}
				}
			})
		}
	}
}

// fetch asks HostAllowed at every redirect: it must know the whole chain.
func TestAgentDelegate_RedirectsObeyEveryCaller(t *testing.T) {
	var allowed func(string) bool
	RegisterToolConstructor("test_fetch", func(deps ToolDeps) (tool.Tool, error) {
		allowed = deps.HostAllowed
		return fakeTool("test_fetch", core.RiskNone, nil), nil
	})
	t.Cleanup(func() {
		delete(toolContructors, "test_fetch")
		manifest.UnregisterBuiltinTool("test_fetch")
	})
	network := func(yaml string) string { return "policy:\n  network: {" + yaml + "}\n" }
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate", "beta"), network("deny: [a.com]")),
		"beta.yaml":  agentFile("beta", can("delegate", "gamma"), network("deny: [b.com]")),
		"gamma.yaml": agentFile("gamma", can("test_fetch"), network("deny: [c.com]")),
	}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}})
	d.mustRun()
	if allowed == nil {
		t.Fatal("gamma has no host check")
	}
	for host, want := range map[string]bool{"a.com": false, "b.com": false, "c.com": false, "d.com": true} {
		if got := allowed(host); got != want {
			t.Errorf("allowed(%s) = %v, want %v", host, got, want)
		}
	}
}

func TestAgentDelegate_AServerThatNeverAnswersDoesNotHoldTheCaller(t *testing.T) {
	old := agentStartTimeout
	t.Cleanup(func() { agentStartTimeout = old })
	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only initialize gets no answer: tool/mcp has its own test for the rest.
		if body, _ := io.ReadAll(r.Body); !strings.Contains(string(body), `"initialize"`) {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(silent.Close)
	t.Cleanup(func() { close(release) })
	for _, tc := range []struct {
		name, limit, want string
		start             time.Duration
	}{
		{"no limit", "", "did not start within", 50 * time.Millisecond},
		{"max_duration", "max_duration: 50ms", "max_duration reached", time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentStartTimeout = tc.start
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  agentFile("beta", "capabilities:\n  mcp: [{ name: docs, url: '"+silent.URL+"' }]\n", limits(tc.limit)),
			}, map[string][]turn{"alpha": {delegateTo("beta", "x")}})
			d.mustRun()
			if got := d.want("alpha", 2)[1].lastResult(); !isErr(got) || !strings.Contains(got, tc.want) {
				t.Errorf("the caller was told %q, want %q", got, tc.want)
			}
		})
	}
}
