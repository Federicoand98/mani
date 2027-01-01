package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// budgetState: counter PER-RUN. Si azzera ad ogni execute. Subagents run on a
// context derived from the parent's, so they add to the same counter. An agent
// called through its manifest has a counter of its own too: its limits count
// what it uses, the caller's hooks keep counting on the caller's.
type budgetState struct {
	mu        sync.Mutex
	tokens    int
	toolCalls int
}

func (b *budgetState) usedTokens() int { return b.addTokens(0) }

// addTokens returns the total.
func (b *budgetState) addTokens(n int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens += n
	return b.tokens
}

type budgetKey struct{ rt *Runtime }

func budgetFrom(ctx context.Context, rt *Runtime) *budgetState {
	bs, _ := ctx.Value(budgetKey{rt}).(*budgetState)
	return bs
}

func RegisterBudget(rt *Runtime, spec manifest.LimitsSpec) {
	rt.maxTokens = spec.MaxTokens
	if spec.MaxTokens > 0 {
		// Counting and stopping are two hooks: in a chain of agents every budget
		// counts a reply before one of them stops the run.
		charge := func(ctx context.Context, p *core.PostLLMCallPayload) error {
			if bs := budgetFrom(ctx, rt); bs != nil {
				bs.addTokens(p.Response.Usage.InputTokens + p.Response.Usage.OutputTokens)
			}
			return nil
		}

		enforce := func(ctx context.Context, _ *core.PostLLMCallPayload) error {
			bs := budgetFrom(ctx, rt)
			if bs == nil {
				return nil
			}

			if bs.usedTokens() > spec.MaxTokens {
				return fmt.Errorf("budget: max_tokens reached (limit: %d)", spec.MaxTokens)
			}

			return nil
		}
		rt.govern(phaseCharge, func(a *core.Agent) { a.Hooks().OnPostLLMCall(charge) })
		rt.govern(phaseEnforce, func(a *core.Agent) { a.Hooks().OnPostLLMCall(enforce) })
	}

	if spec.MaxToolCalls > 0 {
		count := func(ctx context.Context, ptup *core.PreToolUsePayload) error {
			if bs := budgetFrom(ctx, rt); bs != nil {
				bs.mu.Lock()
				bs.toolCalls++
				bs.mu.Unlock()
			}
			return nil
		}

		check := func(ctx context.Context, plp *core.PreLLMCallPayload) error {
			bs := budgetFrom(ctx, rt)
			if bs == nil {
				return nil
			}

			bs.mu.Lock()
			over := bs.toolCalls > spec.MaxToolCalls
			bs.mu.Unlock()

			if over {
				return fmt.Errorf("budget: max_tool_calls reached (limit: %d)", spec.MaxToolCalls)
			}

			return nil
		}
		rt.govern(phaseCharge, func(a *core.Agent) { a.Hooks().OnPreToolUse(count) })
		rt.govern(phaseEnforce, func(a *core.Agent) { a.Hooks().OnPreLLMCall(check) })
	}
}

type timeoutTool struct {
	tool.Tool
	timeout time.Duration
}

func withToolTimeout(t tool.Tool, d time.Duration) tool.Tool {
	return &timeoutTool{
		Tool:    t,
		timeout: d,
	}
}

func (t *timeoutTool) Execute(ctx context.Context, input map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	return t.Tool.Execute(ctx, input)
}
