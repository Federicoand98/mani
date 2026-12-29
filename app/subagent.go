package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

type depthKey struct{}

func depthFrom(ctx context.Context) int {
	d, _ := ctx.Value(depthKey{}).(int)
	return d
}

func withDepth(ctx context.Context, d int) context.Context {
	return context.WithValue(ctx, depthKey{}, d)
}

// activeAgent is the agent that acts, in the context of a run and of each delegation.
type activeAgent struct {
	id     string // tells agents apart: the manifest's file, plus the name of a subagent written in it
	name   string // "" for a subagent without a name
	caller string // the name of who delegated to it, "" for the agent of the run
}

type activeKey struct{}

func activeFrom(ctx context.Context) activeAgent {
	a, _ := ctx.Value(activeKey{}).(activeAgent)
	return a
}

func withActive(ctx context.Context, a activeAgent) context.Context {
	return context.WithValue(ctx, activeKey{}, a)
}

// calls returns who acts when a delegates to an agent. Without a name of its own
// a stays out of sight: the caller is the nearest agent that has one.
func (a activeAgent) calls(id, name string) activeAgent {
	caller := a.name
	if caller == "" {
		caller = a.caller
	}
	return activeAgent{id: id, name: name, caller: caller}
}

func RegisterSubagents(rt *Runtime, maxDepth int) {
	rt.WithTool(newDelegateTool(rt, maxDepth))
}

func registerSubagentsFromSpec(rt *Runtime, specs []manifest.SubagentSpec, maxDepth int, deps ToolDeps) {
	if len(specs) == 0 {
		RegisterSubagents(rt, maxDepth)
		return
	}

	rt.subagents = make(map[string]manifest.SubagentSpec, len(specs))
	for _, spec := range specs {
		rt.subagents[spec.Name] = spec
	}

	rt.WithTool(newNamedDelegateTool(rt, maxDepth, specs))
}

// AgentRef is an agent a host offers to the one it runs.
type AgentRef struct {
	Name, Description string
	File              string // what AgentSource.Load takes
}

// AgentSource is where delegate finds other agents. app looks for no file: who
// hosts the Runtime knows which agents there are and how one is made ready to run.
type AgentSource interface {
	// Agents are offered next to the subagents the manifest declares. It is
	// read once, when the Runtime is built.
	Agents() []AgentRef
	// Load reads the manifest at file at every delegation, so an edit counts
	// from the next one.
	Load(file string) (manifest.Spec, error)
}

// HostSource is an AgentSource with agents of the host's own, not only manifests:
// LoadFor takes the place of Load, and knows who calls. The tools it returns are
// added to those of the Spec: no manifest can declare them.
type HostSource interface {
	AgentSource
	LoadFor(caller *Runtime, file string) (manifest.Spec, []tool.Tool, error)
}

// fileAgents is the source of a Runtime built without WithAgents: only the
// manifests cited by subagents[].agent.
type fileAgents struct{}

func (fileAgents) Agents() []AgentRef                      { return nil }
func (fileAgents) Load(file string) (manifest.Spec, error) { return manifest.Load(file) }

// withHostAgents adds the agents of the host to the subagents of spec, which
// win over one with the same name. An agent is not offered to itself.
func withHostAgents(spec manifest.Spec, host []AgentRef) []manifest.SubagentSpec {
	out := slices.Clone(spec.Capabilities.Subagents)
	for _, a := range host {
		taken := slices.ContainsFunc(out, func(sa manifest.SubagentSpec) bool { return sa.Name == a.Name })
		if taken || sameFile(spec.Path, a.File) {
			continue
		}
		out = append(out, manifest.SubagentSpec{Name: a.Name, Description: a.Description, Agent: a.File, File: a.File})
	}
	return out
}

// chain is who is running, from the agent of the run to the one called last.
// It is in the context only below a called agent.
type chain struct {
	paths []string // of the manifests, "" for one without a file
	limit int      // the depth nobody in the chain may pass
}

type chainKey struct{}

func (r *Runtime) chainFrom(ctx context.Context, maxDepth int) chain {
	if c, ok := ctx.Value(chainKey{}).(chain); ok {
		return c
	}
	return chain{paths: []string{r.path}, limit: maxDepth}
}

func subagentDepth(declared int) int {
	if declared <= 0 {
		return 5
	}
	return declared
}

// sameFile compares the files too, not only the paths: letter case on Windows
// and links give one manifest several paths.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// agentStartTimeout bounds the start of a called agent, MCP servers included.
// A var for the tests.
var agentStartTimeout = time.Minute

// callAgent runs another manifest as a subagent: its own prompt, model, tools,
// workspace and limits, under its policy and that of every caller. The run is
// the caller's, and so is the journal.
func (r *Runtime) callAgent(ctx context.Context, sa manifest.SubagentSpec, task string, c chain) (string, error) {
	var spec manifest.Spec
	var tools []tool.Tool
	var err error
	if src, ok := r.agents.(HostSource); ok {
		spec, tools, err = src.LoadFor(r, sa.File)
	} else {
		spec, err = r.agents.Load(sa.File)
	}
	if err != nil {
		return "", err
	}
	path := spec.Path
	if path == "" {
		path = sa.File
	}
	if slices.ContainsFunc(c.paths, func(p string) bool { return sameFile(p, path) }) {
		return "", fmt.Errorf("it is already running in this chain of delegations, so it cannot be called again")
	}

	spec.Observability.Journal.Enabled = false
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	maxDuration, _ := time.ParseDuration(spec.Limits.MaxDuration)
	if maxDuration > 0 {
		var stop context.CancelFunc
		runCtx, stop = context.WithTimeout(runCtx, maxDuration)
		defer stop()
	}
	failed := func(err error) error {
		if ctx.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("max_duration reached (%s): %w", maxDuration, err)
		}
		return err
	}

	// An MCP server that never answers must not hold the caller: a timer and not
	// a deadline, which would end the connection of a slow run too.
	starting := time.AfterFunc(agentStartTimeout, cancel)
	child, err := r.build(runCtx, spec, WithAgents(r.agents), calledBy(r))
	if !starting.Stop() && ctx.Err() == nil {
		if err == nil {
			child.Close()
		}
		return "", fmt.Errorf("it did not start within %s", agentStartTimeout) // err says "cancelled", as if by the user
	}
	if err != nil {
		return "", failed(err)
	}
	for _, t := range tools {
		if err := child.addTool(t, "the host"); err != nil {
			child.Close()
			return "", err
		}
	}
	child.journal = r.journal
	defer func() {
		child.journal = nil // the caller's: Close would close it
		child.Close()
	}()
	watchDelegation(child.agent, func() {
		child.adoptGovernance(slices.ContainsFunc(r.listed, func(f string) bool { return sameFile(f, sa.File) }))
	})

	depth := depthFrom(ctx) + 1
	mem := core.NewInMemory()
	runCtx = withDepth(runCtx, depth)
	runCtx = withActive(runCtx, activeFrom(ctx).calls(path, cmp.Or(spec.Identity.Name, sa.Name)))
	runCtx = context.WithValue(runCtx, chainKey{}, chain{
		paths: append(slices.Clone(c.paths), path),
		limit: min(c.limit, depth+subagentDepth(spec.Limits.SubagentDepth)),
	})
	runCtx = context.WithValue(runCtx, budgetKey{child}, &budgetState{})
	runCtx = core.WithTokenLimits(runCtx, core.TokenLimits{OutputTokens: child.outputLimit()})
	runCtx = scopedChildContext(runCtx, mem, child.ModelName())

	res, err := child.agent.Run(runCtx, mem, task, nil)
	if err != nil {
		return "", failed(err)
	}
	if res.FinalResult != nil {
		out, err := json.Marshal(res.FinalResult)
		return string(out), err
	}
	return res.Text, nil
}

func newDelegateTool(rt *Runtime, maxDepth int) tool.Tool {
	return buildDelegateTool(rt, maxDepth, nil, true)
}

func newNamedDelegateTool(rt *Runtime, maxDepth int, specs []manifest.SubagentSpec) tool.Tool {
	return buildDelegateTool(rt, maxDepth, specs, false)
}

// buildDelegateTool delegates to the subagents in specs, already in rt.subagents,
// and with generic also to one without a name, which has the caller's tools. The
// model learns who they are from the schema alone: names in the enum, purpose in
// the description.
func buildDelegateTool(rt *Runtime, maxDepth int, specs []manifest.SubagentSpec, generic bool) tool.Tool {
	schema := tool.ToolSchema{
		Name:        "delegate",
		Description: genericDelegateDescription,
		InputSchema: tool.InputSchema{
			Type: "object",
			Properties: map[string]tool.PropertySchema{
				"task": {Type: "string", Description: "The sub-task to be performed by the sub-agent."},
			},
			Required: []string{"task"},
		},
	}
	props := schema.InputSchema.Properties
	if generic {
		props["instructions"] = tool.PropertySchema{Type: "string", Description: "The sub-agent's system prompt (optional)."}
	}
	if len(specs) > 0 {
		names := make([]string, 0, len(specs))
		for _, spec := range specs {
			names = append(names, spec.Name)
		}
		props["agent"] = tool.PropertySchema{Type: "string", Description: "The name of the sub-agent to delegate to.", Enum: &tool.EnumValues{Values: names}}
		schema.Description = namedDelegateDescription(specs)
		if generic {
			props["instructions"] = tool.PropertySchema{Type: "string", Description: "The system prompt of a sub-agent without a name (optional). Not used with 'agent'."}
			schema.Description += "\nWithout 'agent', a generic sub-agent with your same tools does the task; 'instructions' is its system prompt."
		} else {
			schema.InputSchema.Required = []string{"agent", "task"}
		}
	}

	return tool.New(schema, core.RiskNone, recordDelegation(func(ctx context.Context, input map[string]any) (string, error) {
		c := rt.chainFrom(ctx, maxDepth)
		depth := depthFrom(ctx)
		if depth >= c.limit {
			return "", fmt.Errorf("delegate: max depth reached (%d), no further delegation.", c.limit)
		}

		task, _ := input["task"].(string)
		name, _ := input["agent"].(string)
		switch {
		case task == "" && generic:
			return "", fmt.Errorf("delegate: task is required.")
		case !generic && (task == "" || name == ""):
			return "", fmt.Errorf("delegate: task and agent are required.")
		}

		var child *core.Agent
		var prompt, model string
		who := activeFrom(ctx)
		if name == "" || len(specs) == 0 {
			// no name and the caller's tools: what the caller may do, it may do
			who = who.calls(who.id, "")
			child, model = rt.spawnChild(), rt.ModelName()
			prompt, _ = input["instructions"].(string)
		} else {
			if sa := rt.subagents[name]; sa.File != "" {
				out, err := rt.callAgent(ctx, sa, task, c)
				if err != nil {
					return "", fmt.Errorf("delegate: agent %q: %w", name, err)
				}
				return out, nil
			}
			a, spec, err := rt.spawnNamed(name)
			if err != nil {
				return "", fmt.Errorf("delegate: %w", err)
			}
			file, _, _ := strings.Cut(who.id, "\x00") // the same agent, whichever subagent of the file calls it
			who = who.calls(file+"\x00"+name, name)
			child, prompt, model = a, spec.Prompt, spec.Model
		}

		mem := core.NewInMemory()
		if prompt != "" {
			mem.Add(core.Message{
				Role:    core.RoleSystem,
				Content: []core.ContentBlock{core.TextBlock{Text: prompt}},
			})
		}

		childCtx := withActive(withDepth(ctx, depth+1), who)
		childCtx = scopedChildContext(childCtx, mem, model)

		res, err := child.Run(childCtx, mem, task, nil)
		if err != nil {
			return "", fmt.Errorf("delegate: sub-agent error: %w", err)
		}
		return res.Text, nil
	}))
}

const genericDelegateDescription = "Delegates a sub-task to a sub-agent with fresh memory and the same tools. " +
	"Use it to isolate focused work (research, a narrow edit) without bloating your context. " +
	"'task' is what to do; 'instructions' (optional) is the sub-agent's system prompt. " +
	"Returns the final response from the sub-agent."

// namedDelegateDescription lists one subagent per line; a description written over
// several lines in the YAML is folded, so it cannot break the list.
func namedDelegateDescription(specs []manifest.SubagentSpec) string {
	var b strings.Builder
	b.WriteString("Delegates a sub-task to one of the sub-agents listed below and returns its final response. " +
		"The sub-agent starts with fresh memory and does not see this conversation: " +
		"put everything it needs in 'task'.\nSub-agents:")
	for _, spec := range specs {
		fmt.Fprintf(&b, "\n- %s: %s", spec.Name, strings.Join(strings.Fields(spec.Description), " "))
	}
	return b.String()
}

func lastAssistantText(mem *core.InMemory) string {
	msgs := mem.Messages()

	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == core.RoleAssistant {
			continue
		}

		for _, b := range msgs[i].Content {
			if tb, ok := b.(core.TextBlock); ok {
				return tb.Text
			}
		}
	}

	return "(subagent: no text response)"
}
