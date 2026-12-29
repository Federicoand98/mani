package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/core"
)

const (
	shortPrompt  = "You are an agent run by mani"
	projectNotes = "notes of this project"
)

// workspaceWithNotes is a workspace whose AGENTS.md holds projectNotes.
func workspaceWithNotes(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte(projectNotes), 0o600); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestSystemPrompt(t *testing.T) {
	const ownPrompt, noInject = "You are alpha.", "context: {inject: false}\n"
	const schema = "output:\n  schema:\n    type: object\n    properties:\n      label: { type: string }\n"
	cases := []struct {
		name, blocks         string
		own, notes, finishes bool // its own prompt, AGENTS.md, the instruction to finish with respond
	}{
		{"no prompt", "", false, true, false},
		{"no prompt, inject false", noInject, false, false, false},
		{"own prompt", "", true, true, false},
		{"own prompt, inject false", noInject, true, false, false},
		{"no prompt, schema", schema, false, true, true},
		{"no prompt, schema, inject false", schema + noInject, false, false, true},
		{"own prompt, schema", schema, true, true, true},
		{"own prompt, schema, inject false", schema + noInject, true, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := agentFile("alpha", "capabilities:\n  workspace: '"+workspaceWithNotes(t)+"'\n", tc.blocks)
			if !tc.own {
				file = strings.Replace(file, "  prompt: "+ownPrompt+"\n", "", 1)
			}
			script := map[string][]turn{}
			if tc.finishes {
				script["alpha"] = []turn{use("respond", map[string]any{"label": "spam"})}
			}
			d := newDelegation(t, map[string]string{"alpha.yaml": file}, script)
			if _, err := d.run(d.build("alpha.yaml"), "the question"); err != nil {
				t.Fatal(err)
			}

			var system []string
			for _, m := range d.want("alpha", 1)[0].Messages {
				if m.Role == "system" {
					system = append(system, m.Content)
				}
			}
			if len(system) != 1 {
				t.Fatalf("the model got %d system messages, want 1: %q", len(system), system)
			}
			if own := strings.HasPrefix(system[0], ownPrompt); own != tc.own {
				t.Errorf("opens with its own prompt = %v, want %v:\n%s", own, tc.own, system[0])
			}
			if short := strings.HasPrefix(system[0], shortPrompt); short == tc.own || strings.Count(system[0], shortPrompt) > 1 {
				t.Errorf("opens with the short prompt = %v, want %v, once:\n%s", short, !tc.own, system[0])
			}
			for text, want := range map[string]bool{projectNotes: tc.notes, "`respond`": tc.finishes} {
				if got := strings.Contains(system[0], text); got != want {
					t.Errorf("has %q = %v, want %v:\n%s", text, got, want, system[0])
				}
			}
		})
	}
}

// The TUI has no manifest: it adds the prompt to its Runtime itself.
func TestRegistrerContextInjection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	client := core.NewMock(core.RespText("ok"))
	rt := testRuntime(t, client)
	RegistrerContextInjection(rt, workspaceWithNotes(t))
	if drain(rt.Execute(t.Context(), "the question")) || len(client.Sent) != 1 {
		t.Fatalf("the run failed or sent %d requests, want 1", len(client.Sent))
	}

	var system []string
	for _, m := range client.Sent[0] {
		if m.Role == core.RoleSystem {
			system = append(system, m.Content[0].(core.TextBlock).Text)
		}
	}
	if len(system) != 1 || !strings.HasPrefix(system[0], shortPrompt) || !strings.Contains(system[0], projectNotes) {
		t.Errorf("system messages = %q, want one with the short prompt and AGENTS.md", system)
	}
}
