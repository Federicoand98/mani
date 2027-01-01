package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/session"
)

// delegationLog follows the delegations of one run and emits each as it changes.
// Only those of the agent of the run have an entry: the work of agents further
// down is part of the delegation it happened in.
type delegationLog struct {
	mu   sync.Mutex // held while emitting too: a snapshot never overtakes a newer one
	emit func(Event)
	all  []*delegationEntry
}

type delegationEntry struct {
	log     *delegationLog
	now     DelegationPayload
	allowed map[int]bool // by index in now.Tools: every policy let the call go
}

// unfinished is the end of a tool that got no result. Call it from update.
func (e *delegationEntry) unfinished(tool int) session.DelegationStatus {
	if e.allowed[tool] || e.now.Status == session.DelegationCancelled {
		return session.DelegationCancelled
	}
	return session.DelegationBlocked
}

type delegationLogKey struct{}
type delegationEntryKey struct{}

// DelegationID is the ID of the delegation a call happens in, as in
// DelegationPayload; "" for a call of the agent of the run itself.
func DelegationID(ctx context.Context) string {
	e, ok := ctx.Value(delegationEntryKey{}).(*delegationEntry)
	if !ok {
		return ""
	}
	e.log.mu.Lock()
	defer e.log.mu.Unlock()
	return e.now.ID
}

// update applies change and emits the result.
func (e *delegationEntry) update(change func(*DelegationPayload)) {
	e.log.mu.Lock()
	defer e.log.mu.Unlock()
	change(&e.now)
	snap := e.now
	snap.Tools = slices.Clone(e.now.Tools)
	e.log.emit(Event{Type: EventDelegation, Payload: snap})
}

// end settles the delegation, and with it the tools that never got a result.
func (e *delegationEntry) end(s session.DelegationStatus) {
	e.update(func(p *DelegationPayload) {
		p.Status = s
		for i := range p.Tools {
			if p.Tools[i].Status == session.DelegationRunning {
				p.Tools[i].Status = e.unfinished(i)
			}
		}
	})
}

// close ends what the end of the run left open.
func (l *delegationLog) close() {
	l.mu.Lock()
	all := slices.Clone(l.all)
	l.mu.Unlock()
	for _, e := range all {
		if e.now.Status == session.DelegationRunning { // nothing runs any more: no lock needed
			e.end(session.DelegationCancelled)
		}
	}
}

// recordDelegation gives a call to delegate made by the agent of the run its
// entry in the log. A call made below it is one more tool of that entry.
func recordDelegation(run func(context.Context, map[string]any) (string, error)) func(context.Context, map[string]any) (string, error) {
	return func(ctx context.Context, input map[string]any) (string, error) {
		log, _ := ctx.Value(delegationLogKey{}).(*delegationLog)
		if log == nil || depthFrom(ctx) > 0 {
			return run(ctx, input)
		}
		e := &delegationEntry{log: log}
		log.mu.Lock()
		log.all = append(log.all, e)
		log.mu.Unlock()
		e.update(func(p *DelegationPayload) {
			p.ID = cmp.Or(core.ToolUseID(ctx), newRunID())
			p.Agent, _ = input["agent"].(string)
			p.Task, _ = input["task"].(string)
			p.Status, p.Tools = session.DelegationRunning, []session.DelegationTool{}
		})

		out, err := run(context.WithValue(ctx, delegationEntryKey{}, e), input)
		switch {
		case errors.Is(err, context.Canceled):
			e.end(session.DelegationCancelled)
		case err != nil:
			e.end(session.DelegationError)
		default:
			e.end(session.DelegationDone)
		}
		return out, err
	}
}

// recordAnswers adds to each delegation what the caller's model gets back.
// Register it after the hooks that rewrite results: a secret they mask must not
// be in the log.
func recordAnswers(a *core.Agent) {
	a.Hooks().OnPostToolUse(func(ctx context.Context, p *core.PostToolUsePayload) error {
		log, _ := ctx.Value(delegationLogKey{}).(*delegationLog)
		if log == nil || p.ToolName != "delegate" || depthFrom(ctx) > 0 {
			return nil
		}
		log.mu.Lock()
		i := slices.IndexFunc(log.all, func(e *delegationEntry) bool { return e.now.ID == core.ToolUseID(ctx) })
		var e *delegationEntry
		if i >= 0 {
			e = log.all[i]
		}
		log.mu.Unlock()
		if e != nil {
			e.update(func(d *DelegationPayload) { d.Answer = p.Result })
		}
		return nil
	})
}

// watchDelegation records what a, just spawned, does in the delegation it runs
// in. govern installs the governance on a: a call that it denies is recorded, and
// told from one that was let go.
func watchDelegation(a *core.Agent, govern func()) {
	open := map[string]int{} // tool use id -> index in Tools; guarded by the log's lock
	watch := func(ctx context.Context, change func(*DelegationPayload)) {
		if e, ok := ctx.Value(delegationEntryKey{}).(*delegationEntry); ok {
			e.update(change)
		}
	}
	settle := func(id string, s session.DelegationStatus) func(*DelegationPayload) {
		return func(d *DelegationPayload) {
			if i, ok := open[id]; ok {
				d.Tools[i].Status = s
				delete(open, id)
			}
		}
	}

	a.Hooks().OnPreToolUse(func(ctx context.Context, p *core.PreToolUsePayload) error {
		who := ""
		if depthFrom(ctx) > 1 {
			who = cmp.Or(activeFrom(ctx).name, "subagent")
		}
		t := session.DelegationTool{Name: p.ToolName, Arg: toolArg(p.Input), Agent: who, Status: session.DelegationRunning}
		watch(ctx, func(d *DelegationPayload) {
			open[core.ToolUseID(ctx)] = len(d.Tools)
			d.Tools = append(d.Tools, t)
		})
		return nil
	})
	a.Hooks().OnPostToolUse(func(ctx context.Context, p *core.PostToolUsePayload) error {
		s := session.DelegationDone
		if p.IsError {
			s = session.DelegationError
		}
		watch(ctx, settle(core.ToolUseID(ctx), s))
		return nil
	})
	a.Hooks().OnPostLLMCall(func(ctx context.Context, p *core.PostLLMCallPayload) error {
		watch(ctx, func(d *DelegationPayload) {
			// The model went on: a call still open will get no result.
			e := ctx.Value(delegationEntryKey{}).(*delegationEntry)
			for id, i := range open {
				settle(id, e.unfinished(i))(d)
			}
			d.InputTokens += p.Response.Usage.InputTokens
			d.OutputTokens += p.Response.Usage.OutputTokens
		})
		return nil
	})

	govern()
	a.AddPreToolUseHook(func(ctx context.Context, _ string, _ core.RiskLevel, _ map[string]any) error {
		e, ok := ctx.Value(delegationEntryKey{}).(*delegationEntry)
		if !ok {
			return nil
		}
		e.log.mu.Lock()
		defer e.log.mu.Unlock()
		if i, ok := open[core.ToolUseID(ctx)]; ok {
			if e.allowed == nil {
				e.allowed = map[int]bool{}
			}
			e.allowed[i] = true
		}
		return nil
	})
}

const maxToolArg = 160 // runes

// toolArg is what a call acts on, on one short line.
func toolArg(input map[string]any) string {
	arg := ""
	for _, k := range []string{"command", "path", "url", "pattern", "query", "task"} {
		if v, ok := input[k].(string); ok && v != "" {
			arg = v
			break
		}
	}
	if arg == "" && len(input) > 0 {
		b, _ := json.Marshal(input)
		arg = string(b)
	}
	r := []rune(strings.Join(strings.Fields(arg), " "))
	if len(r) > maxToolArg {
		return string(r[:maxToolArg]) + "…"
	}
	return string(r)
}
