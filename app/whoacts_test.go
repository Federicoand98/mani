package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
)

// M8.5-12: a permission request and the recorded events say which agent acts and
// who called it, and AllowAlways holds for one agent and one tool.

const (
	// What every agent of these tests may use.
	delegates = "delegate, test_net"
	// A subagent written in the manifest, with a model of its own. It follows can.
	writerEntry = "    - { name: writer, description: d, prompt: You write., model: writer, tools: [delegate, test_net] }\n"
	writerOnly  = "  subagents:\n" + writerEntry
)

// delegateGeneric calls the subagent without a name. It shares its caller's
// model, so it takes its turns from the caller's script.
func delegateGeneric() turn { return use("delegate", map[string]any{"task": "x"}) }

// whoActs is who acts and who called it.
type whoActs struct{ agent, caller string }

// whoActsCases are the ways to reach an agent. The last of chain, which has one
// whoActs for each depth above 0, uses the tool; without a chain alpha does. The
// turns of the acting agent's model that use the tool are left to the test.
var whoActsCases = []struct {
	name   string
	alpha  string
	beta   string
	host   []string
	script map[string][]turn
	model  string // of the acting agent
	chain  []whoActs
}{
	{"the agent of the run", can(delegates), "", nil, nil, "alpha", nil},
	{"a called agent", can(delegates, "beta"), can(delegates), nil,
		map[string][]turn{"alpha": {delegateTo("beta", "x")}}, "beta", []whoActs{{"beta", "alpha"}}},
	{"listed under another name", can(delegates) + "  subagents: [{ name: bravo, agent: beta.yaml }]\n", can(delegates), nil,
		map[string][]turn{"alpha": {delegateTo("bravo", "x")}}, "beta", []whoActs{{"beta", "alpha"}}},
	{"offered under another name", can(delegates), can(delegates), []string{"bravo=beta"},
		map[string][]turn{"alpha": {delegateTo("bravo", "x")}}, "beta", []whoActs{{"beta", "alpha"}}},
	{"three agents", can(delegates, "beta"), can(delegates, "gamma"), nil,
		map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}}, "gamma",
		[]whoActs{{"beta", "alpha"}, {"gamma", "beta"}}},
	{"written in the manifest", can(delegates) + writerOnly, "", nil,
		map[string][]turn{"alpha": {delegateTo("writer", "x")}}, "writer", []whoActs{{"writer", "alpha"}}},
	{"called by one written in the manifest", can(delegates, "beta") + writerEntry, can(delegates), nil,
		map[string][]turn{"alpha": {delegateTo("writer", "x")}, "writer": {delegateTo("beta", "x")}}, "beta",
		[]whoActs{{"writer", "alpha"}, {"beta", "writer"}}},
	{"written in the manifest of a called agent", can(delegates, "beta"), can(delegates) + writerOnly, nil,
		map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("writer", "x")}}, "writer",
		[]whoActs{{"beta", "alpha"}, {"writer", "beta"}}},
	{"generic", can(delegates), "", nil,
		map[string][]turn{"alpha": {delegateGeneric()}}, "alpha", []whoActs{{"", "alpha"}}},
	{"generic, called by a generic one", can(delegates), "", nil,
		map[string][]turn{"alpha": {delegateGeneric(), delegateGeneric()}}, "alpha", []whoActs{{"", "alpha"}, {"", "alpha"}}},
	{"generic, of a called agent", can(delegates, "beta"), can(delegates), nil,
		map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateGeneric()}}, "beta",
		[]whoActs{{"beta", "alpha"}, {"", "beta"}}},
	{"called by a generic one", can(delegates), can(delegates), []string{"beta"},
		map[string][]turn{"alpha": {delegateGeneric(), delegateTo("beta", "x")}}, "beta",
		[]whoActs{{"", "alpha"}, {"beta", "alpha"}}},
}

// whoActsRun prepares whoActsCases[i]: the acting agent makes calls, under blocks in
// the manifest of alpha.
func whoActsRun(t *testing.T, i int, blocks string, calls ...turn) (*delegation, []BuildOption) {
	t.Helper()
	tc := whoActsCases[i]
	script := maps.Clone(tc.script)
	if script == nil {
		script = map[string][]turn{}
	}
	script[tc.model] = slices.Concat(script[tc.model], calls)
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", tc.alpha, blocks),
		"beta.yaml":  agentFile("beta", tc.beta),
		"gamma.yaml": agentFile("gamma", can(delegates)),
	}, script)
	return d, []BuildOption{d.offering(tc.host...)}
}

func TestWhoActs_ARequestSaysWhoActsAndWhoCalledIt(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	for i, tc := range whoActsCases {
		t.Run(tc.name, func(t *testing.T) {
			d, opts := whoActsRun(t, i, toolPolicy("ask"), useNet())
			asked := d.answering(d.build("alpha.yaml", opts...), Deny)

			want := whoActs{"alpha", ""}
			if n := len(tc.chain); n > 0 {
				want = tc.chain[n-1]
			}
			if len(asked) != 1 {
				t.Fatalf("%d permission requests, want 1", len(asked))
			}
			if got := (whoActs{asked[0].Agent, asked[0].Caller}); got != want {
				t.Errorf("request of {agent caller} %q, want %q", got, want)
			}
		})
	}
}

// Every event below the agent of the run carries who acts, a key only when it
// has a value; the others carry neither.
func TestWhoActs_EveryEventOfASubagentSaysWhoActs(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	const blocks = "policy:\n" +
		"  tools: { test_net: ask }\n" +
		"  network: { deny: [blocked.example.org] }\n" +
		"  rules: [{ tool: test_net, pattern: forbidden }]\n" +
		"  redact: [{ pattern: ran, with: masked }]\n" +
		"observability:\n  journal: { enabled: true }\n"
	net := func(url string) turn { return use("test_net", map[string]any{"url": url}) }
	for i, tc := range whoActsCases {
		t.Run(tc.name, func(t *testing.T) {
			d, opts := whoActsRun(t, i, blocks, useNet(), net("https://good.example.org/forbidden"), net("https://blocked.example.org"))
			rt := d.build("alpha.yaml", opts...)
			if asked := d.answering(rt, AllowOnce); len(asked) != 1 {
				t.Fatalf("%d permission requests, want 1", len(asked))
			}

			kinds := map[string]bool{} // at the depth of the acting agent
			for _, ev := range onlyRun(t, rt.journal.(*journal.InMemory)).Events {
				if ev.Kind == journal.EvRunStart {
					continue // its "agent" is the agent of the run
				}
				want := map[string]any{}
				if ev.Depth > len(tc.chain) {
					t.Fatalf("event at depth %d: %+v", ev.Depth, ev)
				}
				if ev.Depth > 0 {
					a := tc.chain[ev.Depth-1]
					want[journal.DataCaller] = a.caller
					if a.agent != "" {
						want[journal.DataAgent] = a.agent
					}
				}
				if got := whoKeys(ev); !maps.Equal(got, want) {
					t.Errorf("%s at depth %d has %v, want %v", ev.Kind, ev.Depth, got, want)
				}
				if ev.Depth == len(tc.chain) {
					kind := string(ev.Kind)
					if ev.Kind == journal.EvGuardrail {
						kind += fmt.Sprint(" ", ev.Data["action"])
					}
					kinds[kind] = true
				}
			}
			for _, kind := range []string{"llm_call", "llm_response", "tool_call", "tool_result", "guardrail deny", "guardrail mask", "permission"} {
				if !kinds[kind] {
					t.Errorf("no %q event of the acting agent, only %v", kind, kinds)
				}
			}
		})
	}
}

// whoKeys is the part of an event's Data that says who acts.
func whoKeys(ev journal.RunEvent) map[string]any {
	out := map[string]any{}
	for _, k := range []string{journal.DataAgent, journal.DataCaller} {
		if v, ok := ev.Data[k]; ok {
			out[k] = v
		}
	}
	return out
}

// Each case runs twice. Allowed once, every call asks, and Scope tells the
// agents apart. Allowed always, only the first call of each pair asks.
func TestWhoActs_AlwaysHoldsForTheAgentAndTheTool(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	spyTool(t, "test_other", core.RiskNetwork, nil)
	other := use("test_other", nil)
	ok := say("ok")
	beta, gamma, writer := delegateTo("beta", "x"), delegateTo("gamma", "x"), delegateTo("writer", "x")
	const both = "delegate, test_net, test_other"
	ask := policy("tools: {test_net: ask, test_other: ask}")
	quiet := toolPolicy("allow")

	type call struct{ who, tool string } // who is a label of this test, one for each agent
	net := func(who string) call { return call{who, "test_net"} }
	for _, tc := range []struct {
		name   string
		alpha  string
		beta   string
		host   []string
		script map[string][]turn
		runs   int
		calls  []call // in order
	}{
		{"a later delegation, both ask", can(both, "beta") + ask, can(both) + ask, nil,
			map[string][]turn{"alpha": {beta, beta}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("beta")}},
		{"a later delegation, only the called agent asks", can(both, "beta") + quiet, can(both) + ask, nil,
			map[string][]turn{"alpha": {beta, beta}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("beta")}},
		{"a later delegation, the caller lacks the tool", can("delegate"), can(both), []string{"beta"},
			map[string][]turn{"alpha": {beta, beta}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("beta")}},
		{"a later run", can(both, "beta") + quiet, can(both) + ask, nil,
			map[string][]turn{"alpha": {beta, say("alpha done"), beta}, "beta": {useNet(), ok, useNet()}}, 2, []call{net("beta"), net("beta")}},
		{"the same file under another name", can(both, "beta") + ask, can(both), []string{"bravo=beta"},
			map[string][]turn{"alpha": {beta, delegateTo("bravo", "x")}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("beta")}},
		{"called by another agent", can(both) + ask, can(both), []string{"beta", "gamma"},
			map[string][]turn{"alpha": {beta, gamma}, "gamma": {beta}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("beta")}},
		{"another tool", can(both, "beta") + ask, can(both), nil,
			map[string][]turn{"alpha": {beta}, "beta": {useNet(), other}}, 1, []call{net("beta"), {"beta", "test_other"}}},
		{"then the caller", can(both, "beta") + ask, can(both) + ask, nil,
			map[string][]turn{"alpha": {beta, useNet()}, "beta": {useNet()}}, 1, []call{net("beta"), net("alpha")}},
		{"the caller first", can(both, "beta") + ask, can(both) + ask, nil,
			map[string][]turn{"alpha": {useNet(), beta}, "beta": {useNet()}}, 1, []call{net("alpha"), net("beta")}},
		{"another agent", can(both, "beta", "gamma") + ask, can(both), nil,
			map[string][]turn{"alpha": {beta, gamma}, "beta": {useNet()}, "gamma": {useNet()}}, 1, []call{net("beta"), net("gamma")}},
		{"another file with the same name", can(both, "beta") + "    - { name: twin, agent: other/beta.yaml }\n" + ask, can(both), nil,
			map[string][]turn{"alpha": {beta, delegateTo("twin", "x")}, "beta": {useNet(), ok, useNet()}}, 1, []call{net("beta"), net("twin")}},
		{"a generic one after its parent", can(both) + ask, "", nil,
			map[string][]turn{"alpha": {useNet(), delegateGeneric(), useNet()}}, 1, []call{net("alpha"), net("alpha")}},
		{"the parent after a generic one", can(both) + ask, "", nil,
			map[string][]turn{"alpha": {delegateGeneric(), useNet(), ok, useNet()}}, 1, []call{net("alpha"), net("alpha")}},
		{"a generic one of the called agent", can(both, "beta") + ask, can(both), nil,
			map[string][]turn{"alpha": {beta, useNet()}, "beta": {delegateGeneric(), useNet(), ok, useNet()}}, 1,
			[]call{net("beta"), net("beta"), net("alpha")}},
		{"one written in the manifest", can(both) + writerOnly + ask, "", nil,
			map[string][]turn{"alpha": {writer, writer, useNet()}, "writer": {useNet(), ok, useNet()}}, 1,
			[]call{net("writer"), net("writer"), net("alpha")}},
		{"one written in the manifest, after its agent", can(both) + writerOnly + ask, "", nil,
			map[string][]turn{"alpha": {useNet(), writer}, "writer": {useNet()}}, 1, []call{net("alpha"), net("writer")}},
		{"one written in the manifest, called by another one", can(both) + writerOnly + strings.ReplaceAll(writerEntry, "writer", "editor") + ask, "", nil,
			map[string][]turn{"alpha": {delegateTo("editor", "x"), writer}, "writer": {delegateTo("editor", "x")}, "editor": {useNet(), ok, useNet()}}, 1,
			[]call{net("editor"), net("editor")}},
		{"two manifests that write the same name", can(both, "beta") + writerEntry + ask, can(both) + writerOnly, nil,
			map[string][]turn{"alpha": {writer, beta}, "beta": {writer}, "writer": {useNet(), ok, useNet()}}, 1,
			[]call{net("writer"), net("writer of beta")}},
	} {
		for _, answer := range []struct {
			name     string
			decision Decision
		}{{"once", AllowOnce}, {"always", AllowAlways}} {
			t.Run(tc.name+"/"+answer.name, func(t *testing.T) {
				d := newDelegation(t, map[string]string{
					"alpha.yaml":      agentFile("alpha", tc.alpha),
					"beta.yaml":       agentFile("beta", tc.beta),
					"other/beta.yaml": agentFile("beta", tc.beta),
					"gamma.yaml":      agentFile("gamma", can(both)),
				}, tc.script)
				rt := d.build("alpha.yaml", d.offering(tc.host...))
				var asked []PermissionRequestPayload
				for range tc.runs {
					asked = append(asked, d.answering(rt, answer.decision)...)
				}

				want := tc.calls
				if answer.decision == AllowAlways {
					want = nil
					for _, c := range tc.calls {
						if !slices.Contains(want, c) {
							want = append(want, c)
						}
					}
				}
				if len(asked) != len(want) {
					t.Fatalf("%d permission requests, want %d: %v", len(asked), len(want), want)
				}
				for i := range want {
					if asked[i].ToolName != want[i].tool {
						t.Errorf("request %d is for %s, want %s", i, asked[i].ToolName, want[i].tool)
					}
					for j := range i {
						if same := want[i] == want[j]; (asked[i].Scope == asked[j].Scope) != same {
							t.Errorf("requests of %s and %s have Scope %q and %q, want them equal: %v",
								want[j].who, want[i].who, asked[j].Scope, asked[i].Scope, same)
						}
					}
				}
			})
		}
	}
}

// AllowAlways is for the tool the person saw: called agents are read again at each
// delegation, and an edit may put another command under the same name, or let it work elsewhere.
func TestWhoActs_AlwaysEndsWhenTheToolChanges(t *testing.T) {
	beta := func(command, prompt string) string {
		return agentFile("beta", can("{name: probe, description: d, risk: execute, schema: {type: object}, command: "+command+"}"), policy("tools: {probe: ask}")) +
			"# " + prompt + "\n"
	}
	spyTool(t, "probe_net", core.RiskNetwork, nil)
	dir := t.TempDir()
	builtin := func(workspace string) string {
		return agentFile("beta", can("probe_net")+"  workspace: '"+workspace+"'\n", policy("tools: {probe_net: ask}"))
	}
	for _, tc := range []struct {
		name, tool, before, edited string
		want                       int // requests of the second delegation
	}{
		{"another command", "probe", beta("mani-one", ""), beta("mani-two", ""), 1},
		{"another line", "probe", beta("mani-one", ""), beta("mani-one", "edited"), 0},
		{"another workspace", "probe_net", builtin(dir), builtin(t.TempDir()), 1},
		{"the same workspace", "probe_net", builtin(dir), builtin(dir) + "# edited\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, map[string]string{"alpha.yaml": agentFile("alpha", can("delegate", "beta")), "beta.yaml": tc.before},
				map[string][]turn{
					"alpha": {delegateTo("beta", "x"), say("alpha done"), delegateTo("beta", "x")},
					"beta":  {use(tc.tool, nil), say("ok"), use(tc.tool, nil)},
				})
			rt := d.build("alpha.yaml")
			if n := len(d.answering(rt, AllowAlways)); n != 1 {
				t.Fatalf("%d permission requests in the first delegation, want 1", n)
			}
			d.write("beta.yaml", tc.edited)
			if n := len(d.answering(rt, AllowAlways)); n != tc.want {
				t.Errorf("%d permission requests after the edit, want %d", n, tc.want)
			}
		})
	}
}

// A parked request keeps the agent of the daemon and says who acts below it.
func TestWhoActs_AParkedRequestSaysWhoActs(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	for i, tc := range whoActsCases {
		t.Run(tc.name, func(t *testing.T) {
			del, opts := whoActsRun(t, i, toolPolicy("ask"), useNet())
			rt := del.build("alpha.yaml", opts...)
			spec, err := manifest.Load(del.path("alpha.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			spec.Run.Scheduler.Path = filepath.Join(root, "queue")
			a := NewApprovals(filepath.Join(root, "approvals"))
			daemon, err := BuildDaemon(rt, spec, WithApprovals(a))
			if err != nil {
				t.Fatal(err)
			}
			f := &daemonFixture{d: daemon, qdir: spec.Run.Scheduler.Path}
			f.enqueue(t, "t1")
			f.start()
			defer f.shutdown(t)

			var want whoActs
			if n := len(tc.chain); n > 0 {
				want = tc.chain[n-1]
			}
			req := pendingN(t, a, 1)[0]
			if req.Agent != "alpha" || (whoActs{req.Acting, req.Caller}) != want || req.Depth != len(tc.chain) {
				t.Errorf("parked: agent %q, acting %q, caller %q, depth %d; want alpha, %q, depth %d",
					req.Agent, req.Acting, req.Caller, req.Depth, want, len(tc.chain))
			}
			if err := a.Decide(req.ID, Deny); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "task acked", func() bool { return f.count(t, "done") == 1 })
		})
	}
}

// The files are written by hand: the last is what a mani without the fields left.
func TestWhoActs_RecoverRecordsWhoWasActing(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		depth        int
		want         map[string]any
	}{
		{"a called agent", `"acting":"gamma","caller":"beta","depth":2,`, 2, map[string]any{"agent": "gamma", "caller": "beta"}},
		{"a generic subagent", `"caller":"bot","depth":1,`, 1, map[string]any{"caller": "bot"}},
		{"the agent itself, or an old file", ``, 0, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "approvals")
			body := `{"id":"r1","agent":"bot","run_id":"run-1",` + tc.fields +
				`"task":{"id":"t1"},"tool":"danger","risk":"write","preview":"","expires":"2026-01-02T03:04:05Z"}`
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "r1.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			q, err := scheduler.NewFileQueue(filepath.Join(root, "queue"), 0)
			if err != nil {
				t.Fatal(err)
			}
			claimedTask(t, q, scheduler.Task{ID: "t1"})
			j := journal.NewInMemory(10)
			if err := j.Start(journal.RunRecord{ID: "run-1", StartedAt: time.Unix(0, 0), Status: "running"}); err != nil {
				t.Fatal(err)
			}
			if n, err := NewApprovals(dir).Recover("bot", j, q); err != nil || n != 1 {
				t.Fatalf("Recover = %d, %v, want 1", n, err)
			}

			events := onlyRun(t, j).Events
			i := slices.IndexFunc(events, func(ev journal.RunEvent) bool { return ev.Kind == journal.EvPermission })
			if i < 0 {
				t.Fatalf("no permission event in %+v", events)
			}
			ev := events[i]
			if ev.Data["tool"] != "danger" || ev.Data["decision"] != journal.DecisionExpired {
				t.Errorf("event = %+v, want danger expired", ev.Data)
			}
			if got := whoKeys(ev); ev.Depth != tc.depth || !maps.Equal(got, tc.want) {
				t.Errorf("event at depth %d with %v, want depth %d with %v", ev.Depth, got, tc.depth, tc.want)
			}
		})
	}
}
