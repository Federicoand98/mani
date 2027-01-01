package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// testRuntime costruisce un Runtime offline con un client mock iniettato.
func testRuntime(t *testing.T, client core.LLMClient) *Runtime {
	t.Helper()
	cfg := config.Config{
		Provider:      "ollama",
		Providers:     map[string]config.ProviderConfig{"ollama": {BaseURL: "http://x", Model: "m"}},
		MaxIterations: 10,
	}
	rt := NewFromConfig(cfg)
	rt.agent.Client = client
	return rt
}

func drain(ch <-chan Event) (gotError bool) {
	for ev := range ch {
		if ev.Type == EventError {
			gotError = true
		}
	}
	return
}

func fakeTool(name string, risk core.RiskLevel, ran *bool) tool.Tool {
	return tool.New(
		tool.ToolSchema{Name: name, InputSchema: tool.InputSchema{Type: "object"}},
		risk,
		func(context.Context, map[string]any) (string, error) {
			if ran != nil {
				*ran = true
			}
			return "ok", nil
		},
	)
}

// deny: un pattern che matcha l'input deve bloccare il tool (executor mai chiamato).
func TestPolicyRules_DenyBlocksTool(t *testing.T) {
	ran := false
	client := core.NewMock(
		core.RespToolCall("1", "bash", map[string]any{"command": "rm -rf /tmp"}),
		core.RespText("fatto"),
	)
	rt := testRuntime(t, client)
	rt.WithTool(fakeTool("bash", core.RiskExecute, &ran))
	RegisterPolicyRules(rt, manifest.PolicySpec{
		Rules: []manifest.RuleSpec{{Tool: "bash", Pattern: `rm\s+-rf`, Label: "rm ricorsivo"}},
	})

	drain(rt.Execute(context.Background(), "cancella /tmp"))

	if ran {
		t.Error("il guardrail doveva bloccare bash, invece è stato eseguito")
	}
}

// deny: un pattern che NON matcha lascia passare il tool.
func TestPolicyRules_DenyAllowsUnmatched(t *testing.T) {
	ran := false
	client := core.NewMock(
		core.RespToolCall("1", "bash", map[string]any{"command": "ls -la"}),
		core.RespText("fatto"),
	)
	rt := testRuntime(t, client)
	rt.WithTool(fakeTool("bash", core.RiskExecute, &ran))
	RegisterPolicyRules(rt, manifest.PolicySpec{
		Rules: []manifest.RuleSpec{{Tool: "bash", Pattern: `rm\s+-rf`}},
	})

	drain(rt.Execute(context.Background(), "elenca"))

	if !ran {
		t.Error("un comando non vietato doveva essere eseguito")
	}
}

// budget: sforare max_tokens ferma la run con un errore.
func TestBudget_MaxTokensAborts(t *testing.T) {
	client := core.NewMock(core.WithUsage(core.RespText("done"), 120000, 0))
	rt := testRuntime(t, client)
	RegisterBudget(rt, manifest.LimitsSpec{MaxTokens: 100000})

	if !drain(rt.Execute(context.Background(), "x")) {
		t.Error("atteso EventError per max_tokens superato")
	}
}

// budget PER-RUN: due Execute di fila, ognuna sotto il limite → nessun errore (reset via context).
func TestBudget_PerRunReset(t *testing.T) {
	client := core.NewMockFunc(func([]core.Message, []core.ToolDefinition) core.LLMResponse {
		return core.WithUsage(core.RespText("done"), 60000, 0)
	})
	rt := testRuntime(t, client)
	RegisterBudget(rt, manifest.LimitsSpec{MaxTokens: 100000})

	for i := 0; i < 2; i++ {
		if drain(rt.Execute(context.Background(), "x")) {
			t.Fatalf("run %d: budget non resettato (EventError con 60k < 100k)", i)
		}
	}
}

// ---------------------------------------------------------------------------
// journal.Journal: the guardrail vocabulary is a contract between producer and counter
// ---------------------------------------------------------------------------

// Every producer of a guardrail event must use a word journal.RunRecord.apply counts.
// The policy.tools hook used to write "denied" while apply counts "deny", so a tool
// blocked by policy.tools was recorded but never showed up in journal.Summary.Blocked —
// the audit trail said the run was clean.
func TestManifestPolicy_DenyIsCountedAsBlocked(t *testing.T) {
	client := core.NewMock(
		core.RespToolCall("1", "bash", map[string]any{"command": "ls"}),
		core.RespText("done"),
	)
	rt := testRuntime(t, client)

	ran := false
	rt.WithTool(fakeTool("bash", core.RiskExecute, &ran))

	j := journal.NewInMemory(10)
	RegisterJournal(rt, j)

	registerToolsPolicy(rt, map[string]manifest.RiskPolicy{"bash": manifest.RiskPolicyDeny})

	drain(rt.Execute(context.Background(), "list the files"))

	if ran {
		t.Error("policy.tools: deny did not block the tool")
	}

	metas, err := j.List(journal.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("got %d runs in the journal, want 1", len(metas))
	}

	rec, err := j.Get(metas[0].ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if rec.Summary.Blocked != 1 {
		t.Errorf("journal.Summary.Blocked = %d, want 1: a denied tool must be counted", rec.Summary.Blocked)
	}
}

// The built-in delete was called delete_file at runtime: a policy that still says
// so keeps holding, and never makes the tool freer than its own name does.
func TestPolicy_DeleteHoldsUnderBothNames(t *testing.T) {
	const allow, ask, deny = manifest.RiskPolicyAllow, manifest.RiskPolicyAsk, manifest.RiskPolicyDeny
	type tools = map[string]manifest.RiskPolicy
	for _, tc := range []struct {
		name   string
		policy manifest.PolicySpec
		asks   bool
		blocks bool
	}{
		{name: "delete: ask", policy: manifest.PolicySpec{Tools: tools{"delete": ask}}, asks: true},
		{name: "delete: deny", policy: manifest.PolicySpec{Tools: tools{"delete": deny}}, blocks: true},
		{name: "delete: allow over the default", policy: manifest.PolicySpec{Tools: tools{"delete": allow, "default": deny}}},
		{name: "old name: ask", policy: manifest.PolicySpec{Tools: tools{"delete_file": ask}}, asks: true},
		{name: "old name: deny", policy: manifest.PolicySpec{Tools: tools{"delete_file": deny}}, blocks: true},
		{name: "both names: the strictest", policy: manifest.PolicySpec{Tools: tools{"delete": allow, "delete_file": deny}}, blocks: true},
		{name: "old name: allow does not lift the default", policy: manifest.PolicySpec{Tools: tools{"delete_file": allow, "default": deny}}, blocks: true},
		{name: "rule", policy: manifest.PolicySpec{Rules: []manifest.RuleSpec{{Tool: "delete", Pattern: "keep"}}}, blocks: true},
		{name: "rule with the old name", policy: manifest.PolicySpec{Rules: []manifest.RuleSpec{{Tool: "delete_file", Pattern: "keep"}}}, blocks: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			file := filepath.Join(ws, "keep.txt")
			if err := os.WriteFile(file, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			del, err := buildTool("delete", ToolDeps{Workspace: ws})
			if err != nil {
				t.Fatal(err)
			}
			rt := testRuntime(t, core.NewMock(
				core.RespToolCall("1", del.Name(), map[string]any{"path": "keep.txt"}),
				core.RespText("done"),
			)).WithTool(del)
			RegisterPolicyRules(rt, tc.policy)
			registerToolsPolicy(rt, tc.policy.Tools)

			asked := false
			for ev := range rt.Execute(t.Context(), "delete it") {
				if p, ok := ev.Payload.(PermissionRequestPayload); ok {
					asked = true
					p.Decide(Deny, "")
				}
			}
			if asked != tc.asks {
				t.Errorf("asked = %v, want %v", asked, tc.asks)
			}
			_, err = os.Stat(file)
			if kept := err == nil; kept != (tc.asks || tc.blocks) {
				t.Errorf("file kept = %v, want %v", kept, tc.asks || tc.blocks)
			}
		})
	}
}
