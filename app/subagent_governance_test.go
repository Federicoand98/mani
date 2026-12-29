package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// M6-1: a sub-agent runs under the same governance chain as its parent (policy.rules,
// policy.redact, policy.network, policy.tools, the per-run budget). Every case runs through
// both delegate flavours: anonymous (spawnChild) and named (spawnNamed).

// delegateMode registers a delegate tool on rt and returns the tool call the parent makes.
type delegateMode struct {
	name     string
	register func(rt *Runtime)
	call     func(task string) core.LLMResponse
}

var delegateModes = []delegateMode{
	{
		name:     "anonymous",
		register: func(rt *Runtime) { RegisterSubagents(rt, 1) },
		call: func(task string) core.LLMResponse {
			return core.RespToolCall("d1", "delegate", map[string]any{"task": task})
		},
	},
	{
		name: "named",
		register: func(rt *Runtime) {
			rt.subagents = map[string]manifest.SubagentSpec{"worker": {Name: "worker"}}
			rt.WithTool(newNamedDelegateTool(rt, 1, []manifest.SubagentSpec{{Name: "worker"}}))
		},
		call: func(task string) core.LLMResponse {
			return core.RespToolCall("d1", "delegate", map[string]any{"agent": "worker", "task": task})
		},
	},
}

// childScript is the shared mock script: parent delegates, child calls one tool, child
// answers, parent answers.
func childScript(m delegateMode, childCall core.LLMResponse) *core.MockClient {
	return core.NewMock(
		m.call("do it"),
		childCall,
		core.RespText("child done"),
		core.RespText("parent done"),
	)
}

// drainDenyingPrompts drains a run, answers every permission prompt with Deny (so a prompt
// cannot hang the test) and returns how many prompts were asked.
func drainDenyingPrompts(ch <-chan Event) (prompts int) {
	for ev := range ch {
		if p, ok := ev.Payload.(PermissionRequestPayload); ok && ev.Type == EventPermissionRequest {
			prompts++
			p.Respond <- Deny
		}
	}
	return
}

func TestSubagentGovernance_DenyRuleBlocksChild(t *testing.T) {
	for _, m := range delegateModes {
		t.Run(m.name, func(t *testing.T) {
			ran := false
			client := childScript(m, core.RespToolCall("1", "bash", map[string]any{"command": "rm -rf /tmp"}))
			rt := testRuntime(t, client)
			rt.WithTool(fakeTool("bash", core.RiskExecute, &ran))
			RegisterPolicyRules(rt, manifest.PolicySpec{
				Rules: []manifest.RuleSpec{{Tool: "bash", Pattern: `rm\s+-rf`, Label: "recursive rm"}},
			})
			m.register(rt)

			drain(rt.Execute(context.Background(), "clean /tmp"))

			if ran {
				t.Error("policy.rules deny must block bash in the sub-agent, but it ran")
			}
		})
	}
}

func TestSubagentGovernance_RedactMasksChildOutput(t *testing.T) {
	const secret = "sk-TOPSECRET123"
	for _, m := range delegateModes {
		t.Run(m.name, func(t *testing.T) {
			client := childScript(m, core.RespToolCall("1", "leak", map[string]any{}))
			rt := testRuntime(t, client)
			rt.WithTool(tool.New(
				tool.ToolSchema{Name: "leak", InputSchema: tool.InputSchema{Type: "object"}},
				core.RiskNone,
				func(context.Context, map[string]any) (string, error) {
					return "token=" + secret, nil
				},
			))
			RegisterPolicyRules(rt, manifest.PolicySpec{
				Redact: []manifest.RedactSpec{{Pattern: `sk-[A-Za-z0-9]+`, With: "[REDACTED]"}},
			})
			m.register(rt)

			drain(rt.Execute(context.Background(), "read the token"))

			// Every Send (parent and child) must be free of the secret: the model never sees it.
			for i, msgs := range client.Sent {
				if s := fmt.Sprintf("%+v", msgs); strings.Contains(s, secret) {
					t.Errorf("Send %d: the secret reached the model unmasked: %s", i, s)
				}
			}
		})
	}
}

func TestSubagentGovernance_ToolsPolicy(t *testing.T) {
	cases := []struct {
		name    string
		policy  manifest.RiskPolicy
		risk    core.RiskLevel
		wantRan bool
	}{
		// RiskNone: no prompt would ever stop it, only policy.tools can.
		{"deny", manifest.RiskPolicyDeny, core.RiskNone, false},
		// allow on the parent means allow on the child: no permission prompt there either.
		{"allow", manifest.RiskPolicyAllow, core.RiskExecute, true},
	}
	for _, tc := range cases {
		for _, m := range delegateModes {
			t.Run(tc.name+"/"+m.name, func(t *testing.T) {
				ran := false
				client := childScript(m, core.RespToolCall("1", "bash", map[string]any{"command": "ls"}))
				rt := testRuntime(t, client)
				rt.WithTool(fakeTool("bash", tc.risk, &ran))
				registerToolsPolicy(rt, map[string]manifest.RiskPolicy{"bash": tc.policy})
				m.register(rt)

				prompts := drainDenyingPrompts(rt.Execute(context.Background(), "list"))

				if prompts > 0 {
					t.Errorf("policy.tools bash=%s: the sub-agent asked for permission %d time(s), the parent would not", tc.policy, prompts)
				}
				if ran != tc.wantRan {
					t.Errorf("policy.tools bash=%s in the sub-agent: ran=%v, want %v", tc.policy, ran, tc.wantRan)
				}
			})
		}
	}
}

func TestSubagentGovernance_NetworkDenyBlocksChild(t *testing.T) {
	for _, m := range delegateModes {
		t.Run(m.name, func(t *testing.T) {
			ran := false
			client := childScript(m, core.RespToolCall("1", "fetch", map[string]any{"url": "https://evil.example.com/x"}))
			rt := testRuntime(t, client)
			rt.WithTool(fakeTool("fetch", core.RiskNetwork, &ran))
			RegisterNetworkPolicy(rt, manifest.NetworkSpec{Deny: []string{"*.example.com"}})
			m.register(rt)

			drain(rt.Execute(context.Background(), "fetch it"))

			if ran {
				t.Error("policy.network deny must block the fetch in the sub-agent, but it ran")
			}
		})
	}
}

func TestSubagentGovernance_BudgetSharedWithParent(t *testing.T) {
	for _, m := range delegateModes {
		t.Run(m.name, func(t *testing.T) {
			// Parent call 60k + child call 60k = 120k > 100k: each alone is under the limit.
			client := core.NewMock(
				core.WithUsage(m.call("do it"), 60000, 0),
				core.WithUsage(core.RespText("child done"), 60000, 0),
				core.RespText("parent done"),
			)
			rt := testRuntime(t, client)
			RegisterBudget(rt, manifest.LimitsSpec{MaxTokens: 100000})
			m.register(rt)

			if !drain(rt.Execute(context.Background(), "x")) {
				t.Error("expected EventError: child tokens must add to the parent's max_tokens budget")
			}
		})
	}
}

func TestSubagentGovernance_ToolCallsSharedWithParent(t *testing.T) {
	for _, m := range delegateModes {
		t.Run(m.name, func(t *testing.T) {
			// One call by the parent (delegate) and one by the child (bash): 2 > 1,
			// while each alone is within max_tool_calls.
			client := childScript(m, core.RespToolCall("1", "bash", map[string]any{"command": "ls"}))
			rt := testRuntime(t, client)
			rt.WithTool(fakeTool("bash", core.RiskNone, nil))
			RegisterBudget(rt, manifest.LimitsSpec{MaxToolCalls: 1})
			m.register(rt)

			if !drain(rt.Execute(context.Background(), "x")) {
				t.Error("expected EventError: child tool calls must add to the parent's max_tool_calls budget")
			}
		})
	}
}
