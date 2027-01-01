package app

import (
	"context"
	"os"
	"path/filepath"

	"github.com/Federicoand98/mani/core"
)

// baseSystemPrompt is for the TUI and the agents without a prompt of their own.
const baseSystemPrompt = "You are an agent run by mani, a runtime for AI agents. " +
	"Be concise and precise. " +
	"Use your tools to find out facts and do the work instead of guessing; you can only do what your tools allow. " +
	"mani applies the user's permissions to every tool call: " +
	"if one is denied, do not work around it, say what you could not do. " +
	"If you have the `delegate` tool, use it for work that is self-contained or fits another agent better."

// RegistrerContextInjection adds a hook that puts a system message (the base
// prompt, then AGENTS.md of the workspace if there is one) before the copy of
// the messages sent at every call.
func RegistrerContextInjection(rt *Runtime, workspace string) {
	registerSystemPrompt(rt, baseSystemPrompt, workspace, true, nil)
}

// registerSystemPrompt sends prompt as the system message of every call;
// agentsMD adds the AGENTS.md of the workspace, and notes what it returns, both
// read each time. notes is nil for an agent without Notes.
func registerSystemPrompt(rt *Runtime, prompt, workspace string, agentsMD bool, notes func() string) {
	rt.OnPreLLMCall(func(ctx context.Context, p *core.PreLLMCallPayload) error {
		if len(p.Messages) > 0 && p.Messages[0].Role == core.RoleSystem {
			return nil
		}

		sys := prompt
		if agentsMD {
			if data, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md")); err == nil {
				sys += "\n\n# Project Context (AGENTS.md)\n" + string(data)
			}
		}
		if notes != nil {
			sys += notes()
		}

		p.Messages = append([]core.Message{{Role: core.RoleSystem, Content: []core.ContentBlock{core.TextBlock{Text: sys}}}}, p.Messages...)
		return nil
	})
}

// Simple compaction
// TODO: real compaction with LLM in the loop
func RegisterTrimCompaction(rt *Runtime, keepRecent int) {
	rt.OnPreLLMCall(func(ctx context.Context, p *core.PreLLMCallPayload) error {
		if len(p.Messages) <= keepRecent+1 {
			return nil
		}

		head := 0
		if p.Messages[0].Role == core.RoleSystem {
			head = 1
		}

		kept := append([]core.Message{}, p.Messages[:head]...)
		kept = append(kept, p.Messages[len(p.Messages)-keepRecent:]...)
		p.Messages = kept
		return nil
	})
}
