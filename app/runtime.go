// Package app is the application service that wires a runnable agent together.
//
// It owns the Runtime (agent, provider, tools, permissions, exposed as a stream of
// Event), the declarative manifest (manifest.Spec and its eight blocks), and the
// middleware composed on top of the core hooks: policy rules, limits, planning,
// compaction, subagents, tracing and the run journal. It also holds the trigger
// Daemon and the durable task queue.
//
// Library users can skip app entirely and wire core with the adapters they need.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
	"github.com/Federicoand98/mani/tool"
	"github.com/Federicoand98/mani/tool/mcp"
)

type Runtime struct {
	agent           *core.Agent
	cfg             config.Config
	thinkingEnabled bool
	permission      *PermissionManager
	store           session.Store    // prima era core.Memory
	current         *session.Session // sessione attiva
	tools           []tool.Tool
	maxDuration     time.Duration // 0 = no timeout
	maxTokens       int
	contextPolicy   *contextPolicy
	declaredWindow  int
	toolOutputLimit int // bytes a tool result may keep, 0 = no limit; subagents inherit it
	mcpSessions     []*mcp.Session
	toolFrom        map[string]string // tool name -> who defined it, for duplicate errors (see addTool)
	toolHost        map[string]string // tool name -> host of its MCP server's url, for policy.network
	toolDef         map[string]any    // tool name -> what defines it: see sameTool
	subagents       map[string]manifest.SubagentSpec
	listed          []string    // files of the agents the manifest itself lists in subagents
	workspace       string      // where the tools work
	path            string      // of the manifest, "" when it has no file: see chain
	agents          AgentSource // loads the manifests delegate calls
	// build is Build: naming it in a tool constructor is an initialization cycle.
	build      func(context.Context, manifest.Spec, ...BuildOption) (*Runtime, error)
	governance []governor             // hooks every subagent inherits, in order: see govern
	askers     []asker                // who may want a permission request, the callers' included
	caller     *Runtime               // the agent that called this one; govern waits for adoptGovernance
	networks   []manifest.NetworkSpec // policy.network in force, the callers' included
	mask       []maskRule             // policy.redact of this agent alone: see redact
	// notesReadOnly also holds for the agents this one calls: see WithReadOnlyNotes
	notesReadOnly bool
	journal       journal.Journal
	agentInfo     journal.Agent  // who runs, for the journal and parked approvals
	limitsInfo    journal.Limits // the limits in force, for the journal
	cancel        context.CancelFunc
	clientErr     error      // != nil if provider is not available
	mu            sync.Mutex // protege l'accesso a cancel
}

type runIDKey struct{}

func NewFromConfig(cfg config.Config) *Runtime {
	auth, _ := config.LoadAuth()
	// var client core.LLMClient = ollama.NewOllamaClient(cfg.OllamaBaseURL, cfg.Model)
	// client = NewRetryClient(client, 3, 500*time.Millisecond)

	client, clientErr := newLLMClient(cfg, auth)
	if clientErr != nil {
		client = unavailableClient{err: clientErr}
	}

	agent := core.NewAgent(client)
	agent.SetContextLimit(cfg.ContextWindow)
	agent.SetMaxIterations(cfg.MaxIterations)

	rt := &Runtime{
		agent:           agent,
		cfg:             cfg,
		clientErr:       clientErr,
		thinkingEnabled: cfg.Thinking,
		store:           session.NewInMemoryStore(),
		current:         session.New(cfg.ActiveModel()),
	}
	rt.agent.Client = &contextClient{inner: client, rt: rt, cfg: cfg}
	return rt
}

// WithTool adds a tool to the runtime and returns a new runtime instance.
func (r *Runtime) WithTool(t tool.Tool) *Runtime {
	r.agent.AddTool(tool.ToDefinition(t), t)
	r.tools = append(r.tools, t)
	return r
}

// addTool registers t like WithTool, but refuses a name some other source
// (from) already registered through addTool: the agent would keep only the
// last executor while the model sees both definitions.
func (r *Runtime) addTool(t tool.Tool, from string) error {
	if prev, ok := r.toolFrom[t.Name()]; ok {
		return fmt.Errorf("tool %q is defined by both %s and %s", t.Name(), prev, from)
	}
	if r.toolFrom == nil {
		r.toolFrom = map[string]string{}
	}
	r.toolFrom[t.Name()] = from
	r.WithTool(t)
	return nil
}

func (r *Runtime) AddMCPServer(ctx context.Context, spec mcp.ServerSpec) error {
	sess, err := mcp.Connect(ctx, spec)
	if err != nil {
		return err
	}
	r.mcpSessions = append(r.mcpSessions, sess)

	from := fmt.Sprintf("mcp server %q", spec.Name)
	host := ""
	if u, err := url.Parse(spec.URL); err == nil {
		host = strings.ToLower(u.Hostname())
	}
	for _, t := range sess.Tools() {
		if err := r.addTool(t, from); err != nil {
			return err
		}
		if host != "" {
			if r.toolHost == nil {
				r.toolHost = map[string]string{}
			}
			r.toolHost[t.Name()] = host
		}
		def := spec
		def.Name, def.Tools = "", nil // how the manifest calls the server and what else it takes from it
		r.defineTool(t.Name(), def)
	}

	slog.Info("[mcp] server connected", "name", spec.Name, "transport", sess.Transport(), "tools", len(sess.Tools()))
	return nil
}

func (r *Runtime) UsePermissionManager() *Runtime {
	r.permission = NewPermissionManager()
	r.permission.record = r.recordPermission
	r.addAsker(func(*Runtime, string) bool { return true })
	return r
}

// asker reports whether an agent wants a permission request before a call. It is
// told who acts: the agent of the run, or one called below it.
type asker func(acting *Runtime, toolName string) bool

// addAsker makes a one of those asked about every call. However many of them want
// a request, one hook makes a single one.
func (r *Runtime) addAsker(a asker) {
	r.askers = append(r.askers, a)
	if len(r.askers) > 1 {
		return // the hook is there
	}
	hook := func(ctx context.Context, toolName string, level core.RiskLevel, input map[string]any) error {
		if !slices.ContainsFunc(r.askers, func(wants asker) bool { return wants(r, toolName) }) {
			return nil
		}
		return r.permission.checkTool(ctx, toolName, []any{r.workspace, r.toolDef[toolName]}, level, input)
	}
	r.govern(phaseAsk, func(a *core.Agent) { a.AddPreToolUseHook(hook) })
}

func (r *Runtime) defineTool(name string, def any) {
	if r.toolDef == nil {
		r.toolDef = map[string]any{}
	}
	r.toolDef[name] = def
}

// sameTool reports whether a and b have the same tool under name. The name is
// not enough: a subprocess or an MCP server can give it to anything.
func sameTool(a, b *Runtime, name string) bool {
	da, okA := a.toolDef[name]
	db, okB := b.toolDef[name]
	return okA && okB && reflect.DeepEqual(da, db)
}

// govern installs a governance hook (policy, budget, journal, truncation) on the
// agent and records it, so that every subagent spawned later gets the same chain
// in the same order: a child must never be allowed what its parent is denied.
func (r *Runtime) govern(phase governPhase, install func(*core.Agent)) {
	if r.caller == nil {
		install(r.agent)
	}
	r.governance = append(r.governance, governor{phase, install})
}

// governPhase orders the hooks of a chain of agents, each with its own policy.
// Every phase ends for the whole chain before the next one starts: a call is in
// the journal before a policy refuses it, nobody is asked about a call that a
// policy refuses, a secret is masked before a result is cut, a reply is on every
// budget before one of them stops the run.
type governPhase int

const (
	phaseObserve governPhase = iota
	phaseDecide
	phaseNetwork // not inherited by a called agent: see adoptGovernance
	phaseAsk     // after every deny; one for the whole chain: see addAsker
	phaseMask
	phaseTruncate
	phaseRecord
	phaseCharge
	phaseEnforce
)

type governor struct {
	phase   governPhase
	install func(*core.Agent)
}

// adoptGovernance puts r, just built to be called, under the hooks of the whole
// chain. The network policies of the callers are left out: Build gave them to r
// already, since only r knows the host of its MCP servers. Their askers join r's,
// and unless the caller's manifest lists r, which authorizes it, a tool the caller
// does not have needs a request. The chain has one PermissionManager, that of the
// agent of the run, so an AllowAlways outlives r.
func (r *Runtime) adoptGovernance(listed bool) {
	caller := r.caller // acting may be further down than r: r's askers go to the agents it calls
	r.permission = caller.permission
	askers := slices.Clone(caller.askers)
	if !listed {
		askers = append(askers, func(acting *Runtime, name string) bool {
			return !sameTool(caller, acting, name)
		})
	}
	r.askers = append(askers, r.askers...)

	var all []governor
	for _, g := range caller.governance {
		if g.phase != phaseNetwork && g.phase != phaseAsk {
			all = append(all, g)
		}
	}
	all = append(all, r.governance...)
	slices.SortStableFunc(all, func(a, b governor) int { return int(a.phase - b.phase) })
	r.governance = all
	r.inheritGovernance(r.agent)
}

func (r *Runtime) inheritGovernance(child *core.Agent) {
	for _, g := range r.governance {
		g.install(child)
	}
}

func (r *Runtime) WithSessionStore(s session.Store) *Runtime {
	r.store = s
	return r
}

func (r *Runtime) UseProvider(name string) error {
	prev := r.cfg.Provider
	r.cfg.Provider = name
	if err := r.rebuildClient(); err != nil {
		r.cfg.Provider = prev
		return err
	}

	_ = config.Save(r.cfg)
	return nil
}

func (r *Runtime) UseModel(name string) error {
	prev := r.cfg.ActiveModel()
	r.cfg.SetActiveModel(name)
	if err := r.rebuildClient(); err != nil {
		r.cfg.SetActiveModel(prev)
		return err
	}

	_ = config.Save(r.cfg)
	return nil
}

func (r *Runtime) AvailableProviders() []string {
	out := make([]string, 0, len(r.cfg.Providers))
	for k := range r.cfg.Providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Runtime) ListModels(ctx context.Context) ([]string, error) {
	if ml, ok := r.agent.Client.(core.ModelLister); ok {
		return ml.ListModels(ctx)
	}
	return nil, fmt.Errorf("provider %q does not support model listing", r.cfg.Provider)
}

func (r *Runtime) Provider() string  { return r.cfg.Provider }
func (r *Runtime) ModelName() string { return r.cfg.ActiveModel() }
func (r *Runtime) ClientErr() error  { return r.clientErr }

func (r *Runtime) SetMaxIterations(n int) *Runtime {
	r.agent.SetMaxIterations(n)
	return r
}

func (r *Runtime) rebuildClient() error {
	auth, _ := config.LoadAuth()
	client, err := newLLMClient(r.cfg, auth)
	if err != nil {
		return err
	}

	client = &contextClient{inner: client, rt: r, cfg: r.cfg}
	r.agent.Client = client
	r.clientErr = nil
	return nil
}

// ------------- SUBAGENTS ----------------

func (r *Runtime) spawnChild() *core.Agent {
	child := core.NewAgent(r.agent.Client)
	child.SetContextLimit(r.cfg.ContextWindow)
	child.SetMaxIterations(r.cfg.MaxIterations)

	for _, t := range r.tools {
		child.AddTool(tool.ToDefinition(t), t)
	}

	watchDelegation(child, func() { r.inheritGovernance(child) })

	return child
}

func (r *Runtime) spawnNamed(name string) (*core.Agent, manifest.SubagentSpec, error) {
	spec, ok := r.subagents[name]
	if !ok {
		return nil, manifest.SubagentSpec{}, fmt.Errorf("subagent %s not found", name)
	}

	client := r.agent.Client
	if spec.Model != "" {
		auth, _ := config.LoadAuth()
		cfg := r.cfg
		cfg.Providers = make(map[string]config.ProviderConfig, len(r.cfg.Providers))
		for k, pc := range r.cfg.Providers {
			cfg.Providers[k] = pc
		}
		cfg.SetActiveModel(spec.Model)
		c, err := newLLMClient(cfg, auth)
		if err != nil {
			return nil, spec, fmt.Errorf("sub-agent %q: model %q: %w", name, spec.Model, err)
		}
		client = c
		client = &contextClient{inner: c, rt: r, cfg: cfg}
	}

	child := core.NewAgent(client)
	child.SetContextLimit(r.cfg.ContextWindow)

	maxIter := r.cfg.MaxIterations
	child.SetMaxIterations(maxIter)

	tools, err := r.subagentsTools(spec.Tools)
	if err != nil {
		return nil, spec, fmt.Errorf("sub-agent %q: %w", name, err)
	}

	for _, t := range tools {
		child.AddTool(tool.ToDefinition(t), t)
	}

	watchDelegation(child, func() { r.inheritGovernance(child) })

	return child, spec, nil
}

func (r *Runtime) subagentsTools(names []string) ([]tool.Tool, error) {
	if len(names) == 0 {
		out := make([]tool.Tool, 0, len(r.tools))
		for _, t := range r.tools {
			if t.Name() == "delegate" {
				continue
			}
			out = append(out, t)
		}
		return out, nil
	}

	byName := make(map[string]tool.Tool, len(r.tools))
	for _, t := range r.tools {
		byName[t.Name()] = t
	}

	out := make([]tool.Tool, 0, len(names))
	for _, name := range names {
		t, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("tool %q not found", name)
		}
		out = append(out, t)
	}
	return out, nil
}

// ------------- PLANNING ----------------

func (r *Runtime) SetPlan(steps []session.PlanStep) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.current.Plan = steps
}

func (r *Runtime) Plan() []session.PlanStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]session.PlanStep(nil), r.current.Plan...) // copia difensiva
}

// PlanText: rappresenta il piano attuale come testo, utile per TUI
func (r *Runtime) PlanText() string {
	return renderPlanText(r.Plan())
}

// ------------ HOOKS ----------------

func (r *Runtime) OnPreToolUse(fn func(context.Context, *core.PreToolUsePayload) error) *Runtime {
	r.agent.Hooks().OnPreToolUse(fn)
	return r
}

func (r *Runtime) OnPostToolUse(fn func(context.Context, *core.PostToolUsePayload) error) *Runtime {
	r.agent.Hooks().OnPostToolUse(fn)
	return r
}

func (r *Runtime) OnPreLLMCall(fn func(context.Context, *core.PreLLMCallPayload) error) *Runtime {
	r.agent.Hooks().OnPreLLMCall(fn)
	return r
}

func (r *Runtime) OnPostLLMCall(fn func(context.Context, *core.PostLLMCallPayload) error) *Runtime {
	r.agent.Hooks().OnPostLLMCall(fn)
	return r
}

func (r *Runtime) OnContextFull(fn func(context.Context, *core.ContextFullPayload) error) *Runtime {
	r.agent.Hooks().OnContextFull(fn)
	return r
}

func (r *Runtime) OnSessionStart(fn func(context.Context, *SessionEventPayload) error) *Runtime {
	r.agent.Hooks().Register(func(ctx context.Context, ev core.HookEvent) error {
		if ev.Type == HookSessionStart {
			payload := ev.Payload.(*SessionEventPayload)
			return fn(ctx, payload)
		}
		return nil
	})
	return r
}

func (r *Runtime) OnSessionEnd(fn func(context.Context, *SessionEventPayload) error) *Runtime {
	r.agent.Hooks().Register(func(ctx context.Context, ev core.HookEvent) error {
		if ev.Type == HookSessionEnd {
			payload := ev.Payload.(*SessionEventPayload)
			return fn(ctx, payload)
		}
		return nil
	})
	return r
}

// ----------------------------------

func (r *Runtime) ExecuteIn(ctx context.Context, sess *session.Session, input string, attachments ...core.ContentBlock) (<-chan Event, context.CancelFunc) {
	ch := make(chan Event, 32)

	var runCtx context.Context
	var cancel context.CancelFunc
	if r.maxDuration > 0 {
		runCtx, cancel = context.WithTimeout(ctx, r.maxDuration)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}

	runID := newRunID()
	runCtx = core.WithTokenLimits(runCtx, core.TokenLimits{OutputTokens: r.outputLimit()})
	runCtx = context.WithValue(runCtx, runIDKey{}, runID)
	runCtx = withActive(runCtx, activeAgent{id: r.path, name: r.agentInfo.Name})
	runCtx = context.WithValue(runCtx, budgetKey{r}, &budgetState{})
	source := sourceFrom(ctx)

	em := &channelEmitter{ch: ch, thinking: r.thinkingEnabled}
	var contextState *contextRun
	if _, tracked := r.agent.Client.(*contextClient); tracked {
		start := len(sess.Memory().Messages())
		contextState = &contextRun{
			session:     sess,
			activeStart: &start,
			emit:        func(ev Event) { ch <- ev },
			persist:     func() error { return r.store.Save(sess) },
		}
		runCtx = context.WithValue(runCtx, contextRunKey{}, contextState)
	}
	delegations := &delegationLog{emit: func(ev Event) { ch <- ev }}
	runCtx = context.WithValue(runCtx, delegationLogKey{}, delegations)
	runCtx = WithPermissionEmit(runCtx, func(prp PermissionRequestPayload) {
		ch <- Event{Type: EventPermissionRequest, Payload: prp}
	})

	if r.journal != nil {
		_ = r.journal.Start(journal.RunRecord{
			ID: runID, SessionID: sess.ID, Source: source, StartedAt: time.Now(), Status: "running",
			Agent: r.agentInfo, Task: clip(input, maxJournalText), Limits: r.limitsInfo,
		})
	}

	go func() {
		defer close(ch)
		defer cancel()

		res, err := r.agent.Run(runCtx, sess.Memory(), input, em, attachments...)
		delegations.close()
		if contextState != nil && contextState.initialized {
			messages, contextErr := projected(contextState.prefix, sess.Memory().Messages(), sess.Compaction)
			if contextErr == nil {
				state := "ready"
				if err != nil {
					state = "error"
				}
				contextErr = contextState.publish(messages, state, false)
			}
			err = errors.Join(err, contextErr)
		}
		if contextState != nil && contextState.trackingInitialized && !contextState.initialized {
			history := sess.Memory().Messages()
			if contextState.historyLen > len(history) {
				err = errors.Join(err, fmt.Errorf("context: history changed during the run"))
			} else {
				messages := append(append([]core.Message(nil), contextState.view...), history[contextState.historyLen:]...)
				state := "ready"
				if contextState.budget == 0 {
					state = "unknown"
				}
				if err != nil {
					state = "error"
				}
				err = errors.Join(err, contextState.publish(messages, state, false))
			}
		}
		saveErr := r.store.Save(sess)
		if saveErr != nil {
			err = errors.Join(err, fmt.Errorf("save session: %w", saveErr))
		}

		switch {
		case errors.Is(err, context.Canceled) && saveErr == nil:
			r.finishRun(runID, journal.RunOutcome{Status: "cancelled"})
			ch <- Event{Type: EventCancelled}
		case err != nil:
			r.finishRun(runID, journal.RunOutcome{Status: "error", Error: err.Error()})
			ch <- Event{Type: EventError, Payload: ErrorPayload{RunID: runID, Err: err}}
		default:
			r.finishRun(runID, journal.RunOutcome{Status: "ok", Result: res.FinalResult, Answer: clip(res.Text, maxJournalText)})
			ch <- Event{Type: EventDone, Payload: DonePayload{
				RunID:  runID,
				Result: res.FinalResult,
				Text:   res.Text,
			}}
		}
	}()

	return ch, cancel
}

// outputLimit is the most tokens one reply may have.
func (r *Runtime) outputLimit() int {
	if r.cfg.MaxOutputTokens == 0 {
		return 4096
	}
	return r.cfg.MaxOutputTokens
}

func (r *Runtime) Execute(ctx context.Context, input string, attachments ...core.ContentBlock) <-chan Event {
	ch, cancel := r.ExecuteIn(ctx, r.current, input, attachments...)

	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()

	return ch
}

func (r *Runtime) finishRun(runID string, out journal.RunOutcome) {
	if r.journal != nil {
		_ = r.journal.Finish(runID, out)
	}
}

// Cancel cancels the current turn. Safe to call concurrently.
func (r *Runtime) Cancel() {
	r.mu.Lock()
	c := r.cancel
	r.mu.Unlock()

	if c != nil {
		c()
	}
}

// Close closes all MCP sessions, the journal adapter, and clears the session list.
func (r *Runtime) Close() {
	for _, s := range r.mcpSessions {
		_ = s.Close()
	}
	r.mcpSessions = nil

	if r.journal != nil {
		_ = r.journal.Close()
	}
	r.journal = nil
}

// LastResponse returns the last response from the agent in the current session
func (r *Runtime) LastResponse() string {
	msg := r.current.Memory().Messages()

	for i := len(msg) - 1; i >= 0; i-- {
		if msg[i].Role != core.RoleAssistant {
			continue
		}

		for _, b := range msg[i].Content {
			if tb, ok := b.(core.TextBlock); ok {
				return tb.Text
			}
		}
	}

	return ""
}

// --------------- Commands ----------------

func (r *Runtime) Login(provider string, cred config.Credential) error {
	// UpdateAuth never overwrites an unreadable auth.json: its Secrets would be lost
	if err := config.UpdateAuth(func(a *config.Auth) { a.Set(provider, cred) }); err != nil {
		return err
	}

	if provider == r.cfg.Provider {
		return r.rebuildClient()
	}

	return nil
}

func (r *Runtime) Logout(provider string) error {
	return config.UpdateAuth(func(a *config.Auth) { a.Delete(provider) })
}

func (r *Runtime) ToggleThinking() bool {
	r.thinkingEnabled = !r.thinkingEnabled
	return r.thinkingEnabled
}

func (r *Runtime) ClearMemory() {
	r.current.Memory().Clear()
	r.current.Compaction = nil
	r.current.Context = nil
}

func (r *Runtime) Memory() string {
	return fmt.Sprintf("%v", r.current.Memory().Messages())
}

func (r *Runtime) ContextLimit() int {
	return r.cfg.ContextWindow
}

func (r *Runtime) NewSession() {
	r.fireSession(HookSessionEnd)
	r.current = session.New(r.cfg.ActiveModel())
	r.fireSession(HookSessionStart)
}

func (r *Runtime) SwitchSession(id string) error {
	s, err := r.store.Load(id)
	if err != nil {
		return err
	}
	r.fireSession(HookSessionEnd)
	r.current = s
	r.fireSession(HookSessionStart)
	return nil
}

func (r *Runtime) ListSessions() ([]session.Meta, error) {
	return r.store.List()
}

func (r *Runtime) CurrentSession() *session.Session {
	return r.current
}

func (r *Runtime) fireSession(t core.HookType) {
	_ = r.agent.Hooks().Fire(context.Background(), core.HookEvent{
		Type:    t,
		Payload: &SessionEventPayload{SessionID: r.current.ID, Title: r.current.Title},
	})
}

func (r *Runtime) ConfigString() string {
	return fmt.Sprintf("provider: %s\nmodel: %s\nui: %s\nthinking: %v\nbase_url: %s\n", r.cfg.Provider, r.cfg.ActiveModel(), r.cfg.UI, r.cfg.Thinking, r.cfg.ProviderBaseURL(r.cfg.Provider))
}

func (r *Runtime) IsDebugMode() bool {
	return r.cfg.Debug
}

func runIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(runIDKey{}).(string)
	return id
}

func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
