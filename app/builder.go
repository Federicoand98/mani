package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/internal/scheduler"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
	"github.com/Federicoand98/mani/tool/mcp"
)

type DaemonOption func(*daemonOptions)

type daemonOptions struct {
	insecure  bool
	approvals *Approvals
}

type BuildOption func(*buildOptions)

type buildOptions struct {
	agents        AgentSource
	caller        *Runtime // nil unless delegate builds the agent
	readOnlyNotes bool
}

// calledBy builds an agent that caller delegates to: the network policies of the
// chain hold from the start, the rest of its governance with adoptGovernance.
func calledBy(caller *Runtime) BuildOption {
	return func(o *buildOptions) {
		o.caller = caller
	}
}

// WithAgents gives the agent the other agents src offers, next to the
// subagents of its manifest, and loads every called manifest through src.
func WithAgents(src AgentSource) BuildOption {
	return func(o *buildOptions) {
		o.agents = src
	}
}

// Build builds a new Runtime from the given manifest.Spec.
func Build(ctx context.Context, spec manifest.Spec, opts ...BuildOption) (_ *Runtime, err error) {
	o := buildOptions{agents: fileAgents{}}
	for _, opt := range opts {
		opt(&o)
	}

	base, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("build: config: %w", err)
	}

	cfg := mergeConfig(base, spec)

	ws := spec.Capabilities.Workspace
	if ws == "" {
		ws, _ = os.Getwd()
	}

	rt := NewFromConfig(cfg)
	defer func() {
		if err != nil {
			rt.Close() // MCP sessions already connected
		}
	}()

	if err := rt.ClientErr(); err != nil {
		return nil, fmt.Errorf("[builder]: identity.provider %q: %w", spec.Identity.Provider, err)
	}

	var inherited []manifest.NetworkSpec
	if o.caller != nil {
		rt.caller, inherited = o.caller, o.caller.networks
	}
	rt.notesReadOnly = o.readOnlyNotes || o.caller != nil && o.caller.notesReadOnly
	rt.path, rt.workspace, rt.agents, rt.build = spec.Path, ws, o.agents, Build
	// i subagent vanno noti PRIMA di costruire il tool delegate (gli servono i nomi per l'enum)
	subagents := withHostAgents(spec, o.agents.Agents())
	rt.subagents = make(map[string]manifest.SubagentSpec, len(subagents))
	for _, sa := range subagents {
		rt.subagents[sa.Name] = sa
	}

	for _, sa := range spec.Capabilities.Subagents {
		if sa.File != "" {
			rt.listed = append(rt.listed, sa.File)
		}
	}

	deps := ToolDeps{
		Workspace:       ws,
		Runtime:         rt,
		Subagents:       subagents,
		GenericSubagent: len(spec.Capabilities.Subagents) == 0,
		Depth:           spec.Limits.SubagentDepth,
		HostAllowed:     hostAllowedFunc(append(slices.Clone(inherited), spec.Policy.Network)),
	}

	// 1. tool
	toolTimeout := 60 * time.Second
	if spec.Limits.ToolTimeout != "" {
		d, err := time.ParseDuration(spec.Limits.ToolTimeout)
		if err != nil {
			return nil, fmt.Errorf("build: limits.tool_timeout: %w", err)
		}
		toolTimeout = d
	}

	for i, ref := range spec.Capabilities.Tools {
		t, err := buildToolRef(ref, deps)
		if err != nil {
			return nil, fmt.Errorf("build: tool %q: %w", ref.Name, err)
		}
		// A delegation is a whole run: its own limits bound it, and each tool
		// the subagent uses has its timeout.
		isDelegate := ref.Name == "delegate" && !ref.IsSubprocess()
		if toolTimeout > 0 && !isDelegate {
			t = withToolTimeout(t, toolTimeout)
		}
		if err := rt.addTool(t, fmt.Sprintf("capabilities.tools[%d]", i)); err != nil {
			return nil, fmt.Errorf("build: %w", err)
		}
		if ref.IsSubprocess() {
			rt.defineTool(t.Name(), subprocessDef{ref, ws})
		} else {
			rt.defineTool(t.Name(), "built-in")
		}
	}

	var notesIndex func() string
	if spec.Context.Notes.Enabled {
		if notesIndex, err = registerNotes(rt, spec); err != nil {
			return nil, fmt.Errorf("build: %w", err)
		}
	}

	// 3. output schema (terminal tool `respond`)
	sysPrompt := spec.Identity.Prompt
	if sysPrompt == "" {
		sysPrompt = baseSystemPrompt
	}
	if spec.Output.Schema.Type != "" {
		schema := tool.ToolSchema{
			Name:        "respond",
			Description: "Return the final result according to the schema. Use this tool once, only at the end.",
			InputSchema: spec.Output.Schema,
		}
		respond := tool.New(schema, core.RiskNone, func(context.Context, map[string]any) (string, error) {
			return "", nil
		})
		if err := rt.addTool(respond, "output.schema"); err != nil {
			return nil, fmt.Errorf("build: %w", err)
		}
		rt.agent.SetFinalTool("respond")
		sysPrompt += "\n\nThis agent has an output schema: finish ALWAYS using the `respond` tool with an object matching the schema. Do not respond with plain text."
	}

	// 1. observability
	if spec.Observability.Tracing {
		RegisterTracing(rt)
	}

	// The journal's tool results are attached at the end, after the redaction
	// and truncation hooks: what it keeps is what the model saw.
	// Who runs: the journal records it, and parked approvals carry it (and Recover
	// keys on it) with or without a journal.
	rt.agentInfo = journal.Agent{Name: spec.Identity.Name, Manifest: spec.File, Provider: cfg.Provider, Model: cfg.ActiveModel()}
	var j journal.Journal
	if spec.Observability.Journal.Enabled {
		j, err = buildJournal(spec.Observability.Journal)
		if err != nil {
			return nil, fmt.Errorf("build: journal: %w", err)
		}
		rt.journal = j
		rt.govern(phaseObserve, func(a *core.Agent) { attachJournalHooks(a.Hooks(), j) })
		rt.limitsInfo = journal.Limits{MaxTokens: spec.Limits.MaxTokens, MaxToolCalls: spec.Limits.MaxToolCalls,
			MaxIterations: cfg.MaxIterations, MaxDuration: spec.Limits.MaxDuration}
	}

	// 2. context
	rt.declaredWindow = spec.Context.Window
	registerSystemPrompt(rt, sysPrompt, ws, spec.Context.Inject, notesIndex)

	if spec.Context.Compaction.Enabled {
		if spec.Context.Compaction.Mode != "summary" {
			RegisterTrimCompaction(rt, spec.Context.Compaction.Keep)
		}
	}
	if spec.Context.Compaction.Mode == "summary" {
		if err := RegisterContextManagement(rt, spec.Context.Compaction.Enabled, spec.Context.Compaction.KeepTurns, spec.Context.Window); err != nil {
			return nil, fmt.Errorf("build: %w", err)
		}
	}

	// 3. policy
	if len(spec.Policy.Rules) > 0 || len(spec.Policy.Redact) > 0 {
		RegisterPolicyRules(rt, spec.Policy)
	}

	for _, n := range inherited {
		RegisterNetworkPolicy(rt, n)
	}
	if len(spec.Policy.Network.Allow) > 0 || len(spec.Policy.Network.Deny) > 0 {
		RegisterNetworkPolicy(rt, spec.Policy.Network)
	}
	registerToolsPolicy(rt, spec.Policy.Tools) // last: it may ask, which no deny may follow

	// After the redaction rules: see RegisterToolOutputTruncation.
	RegisterToolOutputTruncation(rt, DefaultToolOutputLimit)
	recordAnswers(rt.agent)
	if j != nil {
		rt.govern(phaseRecord, func(a *core.Agent) { attachJournalResults(a.Hooks(), j) })
	}

	// 4. limits
	if spec.Limits.MaxTokens > 0 || spec.Limits.MaxToolCalls > 0 {
		RegisterBudget(rt, spec.Limits)
	}
	if spec.Limits.MaxDuration != "" {
		rt.maxDuration, _ = time.ParseDuration(spec.Limits.MaxDuration)
	}

	// 8. MCP
	callersAllow := hostAllowedFunc(inherited)
	for _, m := range spec.Capabilities.MCP {
		// Before connecting, which already sends the server its headers, and
		// whatever risk the manifest gives its tools.
		if u, err := url.Parse(m.URL); m.URL != "" && callersAllow != nil && (err != nil || !callersAllow(u.Hostname())) {
			return nil, fmt.Errorf("build: mcp server %q: its host is not allowed by policy.network of an agent that calls this one", m.Name)
		}
		if err := rt.AddMCPServer(ctx, mcp.ServerSpec{
			Name: m.Name, Command: m.Command, Args: m.Args, URL: m.URL,
			Headers: m.Headers, Tools: m.Tools, Risk: mcpRisk(m),
		}); err != nil {
			return nil, fmt.Errorf("build: %w", err) // the error names the server
		}
	}

	return rt, nil
}

// mcpRisk is the risk of every tool of an MCP server: the declared one, else
// network for a remote server and execute for a local process (M7-6).
func mcpRisk(m manifest.MCPSpec) core.RiskLevel {
	switch {
	case m.Risk != "":
		return m.Risk.Core()
	case m.URL != "":
		return core.RiskNetwork
	default:
		return core.RiskExecute
	}
}

func AllowInsecureWebhook() DaemonOption {
	return func(o *daemonOptions) {
		o.insecure = true
	}
}

// WithApprovals parks the asks of unattended runs in a until someone decides
// or run.approval_timeout passes. Without it they are DenyUnattended.
func WithApprovals(a *Approvals) DaemonOption {
	return func(o *daemonOptions) {
		o.approvals = a
	}
}

func BuildDaemon(rt *Runtime, spec manifest.Spec, opts ...DaemonOption) (*Daemon, error) {
	var o daemonOptions
	for _, opt := range opts {
		opt(&o)
	}

	q, err := buildQueue(spec.Run.Scheduler)
	if err != nil {
		return nil, fmt.Errorf("build: queue: %w", err)
	}

	d := NewTrigger(rt, q)
	d.concurrency = spec.Run.Scheduler.Concurrency
	d.approvals = o.approvals
	d.approvalWait = spec.Run.ApprovalWait()

	// il backoff arriva dal YAML come stringa: qui lo parsiamo una volta sola
	r := resolveRetry(spec.Run.Scheduler.Retry)
	backoff, err := time.ParseDuration(r.Backoff)
	if err != nil {
		return nil, fmt.Errorf("build: queue.retry.backoff %q: %w", r.Backoff, err)
	}
	d.maxAttempts = r.MaxAttempts
	d.backoff = backoff
	if spec.Run.Scheduler.Path != "" {
		d.state = loadTriggerState(filepath.Join(spec.Run.Scheduler.Path, "triggers.json"))
	} else {
		d.state = loadTriggerState("") // in RAM: nessun catch-up tra riavvii
	}

	for _, t := range spec.Run.Triggers {
		id := TriggerID(t)
		switch t.Type {
		case "every":
			dur, err := time.ParseDuration(t.Every)
			if err != nil {
				return nil, fmt.Errorf("build: invalid duration %q: %w", t.Every, err)
			}
			d.Every(id, dur, t.Prompt, t.Memory)
		case "daily":
			if _, _, err := manifest.ParseClock(t.At); err != nil {
				return nil, fmt.Errorf("build: trigger %q: %w", id, err)
			}
			d.Daily(id, t.At, t.Prompt, t.Memory, t.CatchUp)
		case "webhook":
			token := t.Token
			if token == "" {
				token = os.Getenv("MANI_WEBHOOK_TOKEN")
			}
			if token == "" && !o.insecure {
				return nil, fmt.Errorf("build: webhook trigger %q: MANI_WEBHOOK_TOKEN not set (or pass --insecure to run without authentication)", id)
			}
			if token == "" {
				slog.Warn("[daemon]: webhook trigger without authentication (insecure, dev only)", "trigger", id, "addr", t.Addr)
			}
			d.Webhook(t.Addr, webhookSpec{id: id, path: t.Path, token: token, prompt: t.Prompt, memory: t.Memory})
		default:
			return nil, fmt.Errorf("build: invalid trigger type %q", t.Type)
		}
	}
	return d, nil
}

func buildQueue(spec manifest.SchedulerSpec) (scheduler.Queue, error) {
	if spec.Path == "" {
		return scheduler.NewInMemoryQueue(spec.MaxPending), nil
	}
	return scheduler.NewFileQueue(spec.Path, spec.MaxPending)
}

// QueueBackoff is the base wait of run.scheduler.retry, 30s when unset or
// invalid (Problems reports an invalid one).
func QueueBackoff(r manifest.RetrySpec) time.Duration {
	d, err := time.ParseDuration(resolveRetry(r).Backoff)
	if err != nil || d <= 0 {
		return 30 * time.Second
	}
	return d
}

func resolveRetry(r manifest.RetrySpec) manifest.RetrySpec {
	if r.MaxAttempts <= 0 {
		r.MaxAttempts = 3
	}
	if r.Backoff == "" {
		r.Backoff = "30s"
	}
	return r
}

// mergeConfig merges spec > base config.
func mergeConfig(base config.Config, spec manifest.Spec) config.Config {
	c := base
	c.Providers = make(map[string]config.ProviderConfig, len(base.Providers))
	for name, pc := range base.Providers {
		c.Providers[name] = pc
	}
	if spec.Identity.Provider != "" {
		c.Provider = spec.Identity.Provider
	}
	if spec.Identity.Model != "" {
		c.SetActiveModel(spec.Identity.Model)
	}
	if spec.Context.Window != 0 {
		c.ContextWindow = spec.Context.Window
	}
	if spec.Limits.MaxIterations != 0 {
		c.MaxIterations = spec.Limits.MaxIterations
	}
	if spec.Limits.MaxOutputTokens != 0 {
		c.MaxOutputTokens = spec.Limits.MaxOutputTokens
	}
	return c
}

// subprocessDef tells two subprocess tools apart. The workspace counts: the
// command runs there, and may be a file of it.
type subprocessDef struct {
	Ref       manifest.ToolRef // exported for scopeOf, which encodes them
	Workspace string
}

// registerToolsPolicy installs policy.tools: allow, ask or deny per tool name.
func registerToolsPolicy(rt *Runtime, policy map[string]manifest.RiskPolicy) {
	rt.permission = NewPermissionManager()
	rt.permission.record = rt.recordPermission
	rt.govern(phaseDecide, func(a *core.Agent) { a.AddPreToolUseHook(denyHook(policy, rt)) })
	rt.addAsker(func(_ *Runtime, toolName string) bool {
		return resolvePolicy(policy, toolName) == manifest.RiskPolicyAsk
	})
}

func denyHook(policy map[string]manifest.RiskPolicy, rt *Runtime) core.PreToolUseHook {
	return func(ctx context.Context, toolName string, _ core.RiskLevel, _ map[string]any) error {
		if resolvePolicy(policy, toolName) != manifest.RiskPolicyDeny {
			return nil
		}
		rt.recordGovernance(ctx, "deny", toolName, "permission")
		return fmt.Errorf("permission: tool %q denied", toolName)
	}
}

// oldDeleteName is what the built-in delete was called at runtime, the only name
// policy used to match: manifests may still say it.
const oldDeleteName = "delete_file"

func resolvePolicy(policy map[string]manifest.RiskPolicy, name string) manifest.RiskPolicy {
	if name == "delete" {
		// The old name may only restrict: an MCP server can have a delete_file too.
		switch old := policy[oldDeleteName]; {
		case old == manifest.RiskPolicyDeny:
			return old
		case old == manifest.RiskPolicyAsk && policyFor(policy, name) != manifest.RiskPolicyDeny:
			return old
		}
	}
	return policyFor(policy, name)
}

func policyFor(policy map[string]manifest.RiskPolicy, name string) manifest.RiskPolicy {
	if p, ok := policy[name]; ok {
		return p
	}
	if d, has := policy["default"]; has {
		return d
	}
	return manifest.RiskPolicyAllow
}

func buildJournal(spec manifest.JournalSpec) (journal.Journal, error) {
	mem := journal.NewInMemory(journal.Retention(spec.Retention))

	if spec.Path == "" {
		switch strings.ToLower(strings.TrimSpace(spec.Backend)) {
		case "", "jsonl":
			return mem, nil // solo RAM
		case "sqlite":
			return nil, fmt.Errorf("sqlite journal requires path")
		default:
			return nil, fmt.Errorf("unsupported journal backend %q (jsonl|sqlite)", spec.Backend)
		}
	}

	disk, err := newPersistentJournal(spec)
	if err != nil {
		return nil, err
	}
	// InMemory primo → Get/List del daemon/CLI leggono dalla RAM.
	return journal.NewMulti(mem, disk), nil
}
