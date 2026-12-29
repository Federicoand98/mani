package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
)

// M8.5-3, M8.5-11: a tool call obeys the strictest permission of the chain that
// led to it. A deny of anyone refuses it without a request, any number of asks
// make one request, and a tool the caller lacks asks unless the caller listed
// the agent that uses it.

// answering executes one task to its end, answering every permission request with
// answer, and returns the requests. It fails unless the caller ends well.
func (d *delegation) answering(rt *Runtime, answer Decision) []PermissionRequestPayload {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(d.t.Context(), 30*time.Second)
	defer cancel()
	var asked []PermissionRequestPayload
	text, err := "", errors.New("the run ended without a result")
	for ev := range rt.Execute(ctx, "the question") {
		switch p := ev.Payload.(type) {
		case PermissionRequestPayload:
			asked = append(asked, p)
			p.Respond <- answer
		case DonePayload:
			text, err = p.Text, nil
		case ErrorPayload:
			err = p.Err
		}
	}
	if err != nil || text != "alpha done" {
		d.t.Fatalf("caller's run = %q, %v, want it to go on to its own answer", text, err)
	}
	return asked
}

// answers are who may be asked: somebody who approves, somebody who refuses, nobody.
var answers = []struct {
	name     string
	decision Decision
	recorded string
}{
	{"approved", AllowOnce, journal.DecisionAllowed},
	{"refused", Deny, journal.DecisionDenied},
	{"nobody", DenyUnattended, journal.DecisionUnattended},
}

const evilURL = "https://evil.example.com/x"

func useNet() turn { return use("test_net", map[string]any{"url": evilURL}) }

func policy(yaml string) string { return "policy: {" + yaml + "}\n" }

func toolPolicy(p string) string { return policy("tools: {test_net: " + p + "}") }

// linked is a chain with one agent for each block. All have test_net, each lists
// the next one, and the last uses the tool.
func linked(blocks ...string) (names []string, files map[string]string, script map[string][]turn) {
	names = []string{"alpha", "beta", "gamma"}[:len(blocks)]
	files, script = map[string]string{}, map[string][]turn{}
	for i, name := range names {
		if i == len(names)-1 {
			files[name+".yaml"] = agentFile(name, can("test_net"), blocks[i])
			script[name] = []turn{useNet()}
			continue
		}
		files[name+".yaml"] = agentFile(name, can("delegate, test_net", names[i+1]), blocks[i])
		script[name] = []turn{delegateTo(names[i+1], "x")}
	}
	return names, files, script
}

// combinations returns every sequence of n policies.
func combinations(n int) [][]string {
	if n == 0 {
		return [][]string{nil}
	}
	var out [][]string
	for _, rest := range combinations(n - 1) {
		for _, p := range []string{"allow", "ask", "deny"} {
			out = append(out, append(slices.Clone(rest), p))
		}
	}
	return out
}

// checkCall fails unless the one tool call of actor made want requests and ran
// or was refused as told.
func (d *delegation) checkCall(actor string, asked []PermissionRequestPayload, want int, ran, wantRan bool) {
	d.t.Helper()
	if len(asked) != want {
		d.t.Errorf("%d permission requests, want %d", len(asked), want)
	}
	if ran != wantRan {
		d.t.Errorf("the tool ran: %v, want %v", ran, wantRan)
	}
	if got := d.want(actor, 2)[1].lastResult(); isErr(got) == wantRan {
		d.t.Errorf("the acting agent was told %q, want an error: %v", got, !wantRan)
	}
}

func TestChainPermissions_TheStrictestHolds(t *testing.T) {
	ran := spyTool(t, "test_net", core.RiskNetwork, nil)
	for _, policies := range append(combinations(2), combinations(3)...) {
		for _, answer := range answers {
			t.Run(strings.Join(policies, "-")+"/"+answer.name, func(t *testing.T) {
				ran.Store(0)
				requests, runs := 0, true
				switch {
				case slices.Contains(policies, "deny"):
					runs = false
				case slices.Contains(policies, "ask"):
					requests, runs = 1, answer.decision == AllowOnce
				}
				var blocks []string
				for _, p := range policies {
					blocks = append(blocks, toolPolicy(p))
				}
				names, files, script := linked(blocks...)
				d := newDelegation(t, files, script)
				asked := d.answering(d.build("alpha.yaml"), answer.decision)
				d.checkCall(names[len(names)-1], asked, requests, ran.Load() == 1, runs)
			})
		}
	}
}

// A call that policy.rules or policy.network refuses is refused before anyone is
// asked, whoever in the chain asks and whoever denies: one agent alone too.
func TestChainPermissions_ADenyOfAnyKindComesBeforeTheRequest(t *testing.T) {
	ran := spyTool(t, "test_net", core.RiskNetwork, nil)
	for _, deny := range []struct{ name, yaml string }{
		{"rules", "rules: [{tool: test_net, pattern: evil}]"},
		{"network deny", "network: {deny: ['*.example.com']}"},
		{"network allow", "network: {allow: [good.com]}"},
	} {
		for n := 1; n <= 3; n++ {
			for asker := range n {
				for denier := range n {
					t.Run(fmt.Sprintf("%s/%d agents, %d asks, %d denies", deny.name, n, asker, denier), func(t *testing.T) {
						ran.Store(0)
						blocks := make([]string, n)
						for i := range blocks {
							var parts []string
							if i == asker {
								parts = append(parts, "tools: {test_net: ask}")
							}
							if i == denier {
								parts = append(parts, deny.yaml)
							}
							blocks[i] = policy(strings.Join(parts, ", "))
						}
						names, files, script := linked(blocks...)
						d := newDelegation(t, files, script)
						asked := d.answering(d.build("alpha.yaml"), AllowOnce)
						d.checkCall(names[n-1], asked, 0, ran.Load() == 1, false)
					})
				}
			}
		}
	}
}

// offering is a host with the agents of d, given as name or name=file.
func (d *delegation) offering(agents ...string) BuildOption {
	host := &hostAgents{}
	for _, a := range agents {
		name, file, renamed := strings.Cut(a, "=")
		if !renamed {
			file = name
		}
		host.refs = append(host.refs, AgentRef{Name: name, Description: "about " + name, File: d.path(file + ".yaml")})
	}
	return WithAgents(host)
}

func TestChainPermissions_AToolTheCallerLacks(t *testing.T) {
	ran := spyTool(t, "test_net", core.RiskNetwork, nil)
	safe := spyTool(t, "test_safe", core.RiskNone, nil)
	const (
		has   = "delegate, test_net"
		lacks = "delegate"
	)
	byDefault := func(p string) string { return policy("tools: {delegate: allow, default: " + p + "}") }
	const (
		runs    = iota // without a request
		asks           // one request, and the answer decides
		refuses        // without a request
	)
	two := []string{"beta"}
	three := []string{"beta", "gamma"}
	for _, tc := range []struct {
		name   string
		alpha  string // blocks after the identity
		beta   string
		gamma  string
		host   []string // agents the host offers
		calls  []string // who alpha calls, who beta calls
		safe   bool     // the call is of the tool without risk
		expect int
	}{
		{"offered by the host", can(lacks), can("test_net"), "", two, two, false, asks},
		{"the called agent asks too", can(lacks), can("test_net") + toolPolicy("ask"), "", two, two, false, asks},
		{"the caller has it", can(has), can("test_net"), "", two, two, false, runs},
		{"without risk", can(lacks), can("test_safe"), "", two, two, true, runs},
		{"the called agent denies it", can(lacks), can("test_net") + toolPolicy("deny"), "", two, two, false, refuses},
		{"policy.network refuses it", can(lacks), can("test_net") + policy("network: {deny: ['*.example.com']}"), "", two, two, false, refuses},
		{"the caller allows it by name only", can(lacks) + toolPolicy("allow"), can("test_net"), "", two, two, false, asks},

		{"listed by the caller", can(lacks, "beta"), can("test_net"), "", nil, two, false, runs},
		{"listed and offered", can(lacks, "beta"), can("test_net"), "", two, two, false, runs},
		{"listed, called by the host's name", can(lacks, "beta"), can("test_net"), "", []string{"bravo=beta"}, []string{"bravo"}, false, runs},
		{"another agent is listed", can(lacks, "gamma"), can("test_net"), can("test_net"), two, two, false, asks},
		{"listed, the called agent asks", can(lacks, "beta"), can("test_net") + toolPolicy("ask"), "", nil, two, false, asks},
		{"listed, the caller asks", can(lacks, "beta") + toolPolicy("ask"), can("test_net"), "", nil, two, false, asks},
		{"listed, the caller denies", can(lacks, "beta") + toolPolicy("deny"), can("test_net"), "", nil, two, false, refuses},

		{"listed, default ask", can(lacks, "beta") + byDefault("ask"), can("test_net"), "", nil, two, false, asks},
		{"listed, default deny", can(lacks, "beta") + byDefault("deny"), can("test_net"), "", nil, two, false, refuses},
		{"offered, default allow", can(lacks) + byDefault("allow"), can("test_net"), "", two, two, false, asks},
		{"offered, default ask", can(lacks) + byDefault("ask"), can("test_net"), "", two, two, false, asks},
		{"offered, default deny", can(lacks) + byDefault("deny"), can("test_net"), "", two, two, false, refuses},

		// Every link counts, not only the last.
		{"offered, then listed", can(lacks), can(has, "gamma"), can("test_net"), two, three, false, asks},
		{"offered, then listed by one that lacks it", can(lacks), can(lacks, "gamma"), can("test_net"), two, three, false, asks},
		{"offered to one that has it, then listed by one that lacks it", can(has), can(lacks, "gamma"), can("test_net"), two, three, false, runs},
		{"listed, then offered to one that lacks it", can(has, "beta"), can(lacks), can("test_net"), three, three, false, asks},
		{"listed by one that lacks it, then offered", can(lacks, "beta"), can(has), can("test_net"), three, three, false, runs},
		{"offered twice, both lack it", can(lacks), can(lacks), can("test_net"), three, three, false, asks},
		{"offered twice, both have it", can(has), can(has), can("test_net"), three, three, false, runs},
		{"listed twice, both lack it", can(lacks, "beta"), can(lacks, "gamma"), can("test_net"), nil, three, false, runs},
	} {
		for _, answer := range answers {
			t.Run(tc.name+"/"+answer.name, func(t *testing.T) {
				ran.Store(0)
				safe.Store(0)
				call, count := useNet(), ran
				if tc.safe {
					call, count = use("test_safe", nil), safe
				}
				actor := []string{"beta", "gamma"}[len(tc.calls)-1]
				script := map[string][]turn{"alpha": {delegateTo(tc.calls[0], "x")}}
				if len(tc.calls) == 2 {
					script["beta"] = []turn{delegateTo(tc.calls[1], "x")}
				}
				script[actor] = []turn{call}
				d := newDelegation(t, map[string]string{
					"alpha.yaml": agentFile("alpha", tc.alpha),
					"beta.yaml":  agentFile("beta", tc.beta),
					"gamma.yaml": agentFile("gamma", tc.gamma),
				}, script)
				asked := d.answering(d.build("alpha.yaml", d.offering(tc.host...)), answer.decision)

				requests, wantRan := 0, tc.expect == runs
				if tc.expect == asks {
					requests, wantRan = 1, answer.decision == AllowOnce
				}
				d.checkCall(actor, asked, requests, count.Load() == 1, wantRan)
			})
		}
	}
}

// Two subprocess tools with one name are the same tool only when they run the
// same thing. The command does not exist: allowed, it fails without a request.
func TestChainPermissions_ASubprocessToolIsItsDefinition(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	entry := func(name, more string) string {
		return "{name: " + name + ", description: d, risk: execute, schema: {type: object}, " + more + "}"
	}
	const same = "command: mani-no-such-command, args: [a, b], env: {K: v}"
	for _, tc := range []struct {
		name          string
		caller        string // the caller's tool
		called        string // the called agent's
		listed        bool
		wantRequested int
	}{
		{"identical", entry("probe", same), entry("probe", same), false, 0},
		{"another command", entry("probe", "command: mani-other-command, args: [a, b], env: {K: v}"), entry("probe", same), false, 1},
		{"other args", entry("probe", "command: mani-no-such-command, args: [a], env: {K: v}"), entry("probe", same), false, 1},
		{"other env", entry("probe", "command: mani-no-such-command, args: [a, b], env: {K: w}"), entry("probe", same), false, 1},
		{"a built-in with that name", "test_net", entry("test_net", same), false, 1},
		{"another command, listed", entry("probe", "command: mani-other-command"), entry("probe", same), true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolName := "probe"
			if tc.caller == "test_net" {
				toolName = tc.caller
			}
			var cites []string
			if tc.listed {
				cites = []string{"beta"}
			}
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate, "+tc.caller, cites...)),
				"beta.yaml":  agentFile("beta", can(tc.called)),
			}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {use(toolName, map[string]any{"url": evilURL})}})
			asked := d.answering(d.build("alpha.yaml", d.offering("beta")), Deny)
			d.checkCall("beta", asked, tc.wantRequested, false, false)
		})
	}
}

// Each caller compares its tool with that of the agent that acts, not with that
// of the agent in between.
func TestChainPermissions_ASubprocessToolIsComparedWithTheActingAgents(t *testing.T) {
	probe := func(command string) string {
		return "{name: probe, description: d, risk: execute, schema: {type: object}, command: " + command + "}"
	}
	for _, tc := range []struct {
		name          string
		beta          string
		gamma         string
		wantRequested int
	}{
		{"only the acting agent's differs", "mani-one", "mani-two", 1},
		{"only the one in between differs", "mani-two", "mani-one", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate, "+probe("mani-one"))),
				"beta.yaml":  agentFile("beta", can("delegate, "+probe(tc.beta), "gamma")),
				"gamma.yaml": agentFile("gamma", can(probe(tc.gamma))),
			}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {delegateTo("gamma", "x")}, "gamma": {use("probe", nil)}})
			asked := d.answering(d.build("alpha.yaml", d.offering("beta")), Deny)
			d.checkCall("gamma", asked, tc.wantRequested, false, false)
		})
	}
}

// Whichever manager records, a Decision reaches the journal.
func TestUsePermissionManager_RecordsTheDecision(t *testing.T) {
	rt := testRuntime(t, core.NewMock(core.RespToolCall("1", "bash", map[string]any{"command": "ls"}), core.RespText("done")))
	rt.WithTool(fakeTool("bash", core.RiskExecute, nil))
	j := journal.NewInMemory(10)
	RegisterJournal(rt, j)
	registerToolsPolicy(rt, map[string]manifest.RiskPolicy{"bash": manifest.RiskPolicyAsk})
	rt.UsePermissionManager()
	if n := drainDenyingPrompts(rt.Execute(t.Context(), "x")); n != 1 {
		t.Errorf("%d permission requests, want 1", n)
	}
	metas, err := j.List(journal.ListFilter{})
	if err != nil || len(metas) != 1 {
		t.Fatalf("runs = %+v, %v, want one", metas, err)
	}
	rec, err := j.Get(metas[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rec.Events, func(ev journal.RunEvent) bool { return ev.Kind == journal.EvPermission }) {
		t.Error("the Decision is not in the journal")
	}
}

func TestChainPermissions_AlwaysHoldsForTheWholeChain(t *testing.T) {
	ran := spyTool(t, "test_net", core.RiskNetwork, nil)
	for _, tc := range []struct {
		name        string
		alpha, beta string
	}{
		{"both ask", can("delegate, test_net", "beta") + toolPolicy("ask"), can("test_net") + toolPolicy("ask")},
		{"the caller lacks the tool", can("delegate"), can("test_net")},
	} {
		for _, answer := range []struct {
			name         string
			decision     Decision
			wantRequests int
		}{{"always", AllowAlways, 1}, {"once", AllowOnce, 2}} {
			t.Run(tc.name+"/"+answer.name, func(t *testing.T) {
				ran.Store(0)
				d := newDelegation(t, map[string]string{
					"alpha.yaml": agentFile("alpha", tc.alpha), "beta.yaml": agentFile("beta", tc.beta),
				}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {useNet(), useNet()}})
				asked := d.answering(d.build("alpha.yaml", d.offering("beta")), answer.decision)
				if len(asked) != answer.wantRequests || ran.Load() != 2 {
					t.Errorf("%d permission requests and %d runs for two calls, want %d and 2", len(asked), ran.Load(), answer.wantRequests)
				}
			})
		}
	}
}

func TestChainPermissions_ARequestIsRecordedOnce(t *testing.T) {
	spyTool(t, "test_net", core.RiskNetwork, nil)
	const inMemory = "observability:\n  journal: { enabled: true }\n"
	ask, deny := toolPolicy("ask"), toolPolicy("deny")
	_, twoAsk, scriptTwo := linked(ask, ask)
	_, threeAsk, scriptThree := linked(ask, ask, ask)
	_, lastAsks, _ := linked("", ask)
	_, lastDenies, _ := linked(ask, deny)
	lacking := map[string]string{"alpha.yaml": agentFile("alpha", can("delegate")), "beta.yaml": agentFile("beta", can("test_net"))}
	for _, tc := range []struct {
		name   string
		files  map[string]string
		script map[string][]turn
		want   int
	}{
		{"two ask", twoAsk, scriptTwo, 1},
		{"three ask", threeAsk, scriptThree, 1},
		{"only the called agent asks", lastAsks, scriptTwo, 1},
		{"the caller lacks the tool", lacking, scriptTwo, 1},
		{"no request, no event", lastDenies, scriptTwo, 0},
	} {
		for _, answer := range answers {
			t.Run(tc.name+"/"+answer.name, func(t *testing.T) {
				d := newDelegation(t, tc.files, tc.script)
				d.write("alpha.yaml", tc.files["alpha.yaml"]+inMemory)
				rt := d.build("alpha.yaml", d.offering("beta"))
				asked := d.answering(rt, answer.decision)

				metas, err := rt.journal.List(journal.ListFilter{})
				if err != nil || len(metas) != 1 {
					t.Fatalf("runs = %+v, %v, want one", metas, err)
				}
				rec, err := rt.journal.Get(metas[0].ID)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, ev := range rec.Events {
					if ev.Kind == journal.EvPermission {
						got = append(got, fmt.Sprint(ev.Data["tool"], " ", ev.Data["decision"]))
					}
				}
				want := slices.Repeat([]string{"test_net " + answer.recorded}, tc.want)
				if len(asked) != tc.want || !slices.Equal(got, want) {
					t.Errorf("%d permission requests, recorded as %q, want %d and %q", len(asked), got, tc.want, want)
				}
			})
		}
	}
}

// longConversation puts past turns before the task of a called agent. Its memory
// is fresh, so in one delegation it has no old turns to compact by itself.
type longConversation struct {
	core.LLMClient
	past []core.Message
}

func (c longConversation) Send(ctx context.Context, messages []core.Message, tools []core.ToolDefinition, h core.TokenHandler) (core.LLMResponse, error) {
	st, ok := ctx.Value(contextRunKey{}).(*contextRun)
	if !ok {
		return core.LLMResponse{}, errors.New("no context run")
	}
	head := systemHead(messages)
	history := slices.Concat(c.past, messages[head:])
	start := len(c.past)
	st.session = session.NewWithMemory("long", core.NewInMemoryFrom(history))
	st.activeStart = &start
	return c.LLMClient.Send(ctx, slices.Concat(messages[:head], history), tools, h)
}

func TestChainLimits_TokensOfACompactionCountForEveryCaller(t *testing.T) {
	const compacting = "context: {window: 2048, compaction: {enabled: true, mode: summary, keep_turns: 1}}\n"
	past := historyWithTurns(8, 1200)
	past = past[:len(past)-1]
	for _, tc := range []struct {
		name   string
		agents int
		limit  int // of alpha; the compaction costs 80
		stops  bool
	}{
		{"the caller", 2, 50, true},
		{"the caller's caller", 3, 50, true},
		{"once, for the caller", 2, 100, false},
		{"once, for the caller's caller", 3, 100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names := []string{"alpha", "beta", "gamma"}[:tc.agents]
			last := names[len(names)-1]
			files, script := map[string]string{}, map[string][]turn{}
			for i, name := range names[:len(names)-1] {
				files[name+".yaml"] = agentFile(name, can("delegate", names[i+1]))
				script[name] = []turn{delegateTo(names[i+1], "x")}
			}
			files["alpha.yaml"] += limits(fmt.Sprintf("max_tokens: %d", tc.limit))
			files[last+".yaml"] = agentFile(last, compacting, limits("max_output_tokens: 256"))
			script[last] = []turn{say("summary").costing(80)}
			d := newDelegation(t, files, script)

			rt := d.build("alpha.yaml")
			var build func(context.Context, manifest.Spec, ...BuildOption) (*Runtime, error)
			build = func(ctx context.Context, spec manifest.Spec, opts ...BuildOption) (*Runtime, error) {
				child, err := Build(ctx, spec, opts...)
				if err != nil {
					return nil, err
				}
				child.build = build
				if spec.Identity.Name == last {
					child.agent.Client = longConversation{child.agent.Client, past}
				}
				return child, nil
			}
			rt.build = build
			_, err := d.run(rt, "x")

			if got := d.of(last); len(got) == 0 || !strings.Contains(got[0].text(), "Summarize the supplied conversation") {
				t.Fatalf("%s did not compact: %+v", last, got)
			}
			switch {
			case !tc.stops && err != nil:
				t.Errorf("caller's run = %v, want it within its limit", err)
			case tc.stops && (err == nil || !strings.Contains(err.Error(), "max_tokens") || !strings.Contains(err.Error(), "limit: 50")):
				t.Errorf("caller's run = %v, want it stopped by its own max_tokens", err)
			}
		})
	}
}

// The command of a subprocess tool runs in the workspace, and may be a file of it.
func TestChainPermissions_ASubprocessToolIsTiedToItsWorkspace(t *testing.T) {
	const probe = "{name: probe, description: d, risk: execute, schema: {type: object}, command: mani-no-such-command}"
	for _, tc := range []struct {
		name          string
		shared        bool
		wantRequested int
	}{{"the same workspace", true, 0}, {"another workspace", false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			mine, its := t.TempDir(), t.TempDir()
			if tc.shared {
				its = mine
			}
			workspace := func(dir string) string { return "  workspace: '" + dir + "'\n" }
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate, "+probe), workspace(mine)),
				"beta.yaml":  agentFile("beta", can(probe), workspace(its)),
			}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {use("probe", nil)}})
			asked := d.answering(d.build("alpha.yaml", d.offering("beta")), Deny)
			d.checkCall("beta", asked, tc.wantRequested, false, false)
		})
	}
}

// An MCP tool is the same when its server is: the name the manifest gives the
// server and the other tools it takes from it do not matter.
func TestChainPermissions_AnMCPToolIsItsServer(t *testing.T) {
	one, two := fakeMCP(t, "", "search", "other"), fakeMCP(t, "", "search", "other")
	server := func(name, url, more string) string {
		return "  mcp: [{ name: " + name + ", url: '" + url + "'" + more + " }]\n"
	}
	for _, tc := range []struct {
		name          string
		caller        string
		wantRequested int
	}{
		{"the same server", server("docs", one, ""), 0},
		{"under another name, with fewer tools", server("wiki", one, ", tools: [search]"), 0},
		{"the tool is left out", server("docs", one, ", tools: [other]"), 1},
		{"another server", server("docs", two, ""), 1},
		{"no server", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelegation(t, map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate"), tc.caller),
				"beta.yaml":  agentFile("beta", "capabilities:\n"+server("docs", one, "")),
			}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {use("search", nil)}})
			asked := d.answering(d.build("alpha.yaml", d.offering("beta")), Deny)
			if len(asked) != tc.wantRequested {
				t.Errorf("%d permission requests, want %d", len(asked), tc.wantRequested)
			}
			if got := d.want("beta", 2)[1].lastResult(); isErr(got) != (tc.wantRequested == 1) {
				t.Errorf("the acting agent was told %q", got)
			}
		})
	}
}
