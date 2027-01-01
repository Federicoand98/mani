package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The output schema makes the fake provider's respond call end the run.
const delegateManifest = `
identity:
  name: lead
  provider: ollama
  model: test-model
  prompt: "coordinate"
capabilities:
  tools:
    - name: read
    - name: delegate
  subagents:
    - name: reviewer
      description: Checks a diff for mistakes
      prompt: "review"
    - name: archivist
      description: Finds old invoices by year
      prompt: "search"
output:
  schema:
    type: object
    properties:
      label: { type: string }
    required: [label]
`

// The model can only pick a subagent it was told about: names, descriptions and
// the enum must be in the request the provider receives.
func TestRun_SubagentsReachTheProvider(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // inherited by the binary
	llm := newFakeLLM(t)
	home := cliHome(t, llm.srv.URL)

	res := runMani(t, home, "run", "--config", writeManifestBody(t, delegateManifest), "--task", "check the diff")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s", res.code, res.stderr)
	}

	type function struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"parameters"`
	}
	var req struct {
		Tools []struct {
			Function function `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(llm.lastBody()), &req); err != nil {
		t.Fatalf("request body: %v\n%s", err, llm.lastBody())
	}
	var delegate *function
	for i := range req.Tools {
		if req.Tools[i].Function.Name == "delegate" {
			delegate = &req.Tools[i].Function
		}
	}
	if delegate == nil {
		t.Fatalf("delegate was not sent to the provider:\n%s", llm.lastBody())
	}

	if got, want := delegate.Parameters.Properties["agent"].Enum, []string{"reviewer", "archivist"}; !slices.Equal(got, want) {
		t.Errorf("agent enum = %q, want %q", got, want)
	}
	lines := strings.Split(delegate.Description, "\n")
	for name, description := range map[string]string{
		"reviewer":  "Checks a diff for mistakes",
		"archivist": "Finds old invoices by year",
	} {
		if !slices.ContainsFunc(lines, func(l string) bool {
			return strings.Contains(l, name) && strings.Contains(l, description)
		}) {
			t.Errorf("no line has both %q and %q:\n%s", name, description, delegate.Description)
		}
	}
}

// mani run needs nothing but the manifest: the agent it cites answers with its
// own model and prompt, and the caller goes on with that answer.
func TestRun_DelegatesToAnotherManifest(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // inherited by the binary
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"lead.yaml": "identity: { name: lead, provider: ollama, model: lead-model, prompt: coordinate }\n" +
			"capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: agents/reviewer.yaml\n",
		"agents/reviewer.yaml": "identity: { name: reviewer, description: Checks a diff, provider: ollama, model: reviewer-model, prompt: be strict }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	llm := newFakeLLM(t)
	llm.message = func(req fakeRequest) map[string]any {
		first, last := req.Messages[0], req.Messages[len(req.Messages)-1]
		msg := map[string]any{"role": "assistant"}
		switch {
		case req.Model == "reviewer-model":
			msg["content"] = "reviewed " + last.Content + " with: " + first.Content
		case last.Role == "tool":
			msg["content"] = "lead says: " + last.Content
		default:
			msg["content"] = ""
			msg["tool_calls"] = []any{map[string]any{"function": map[string]any{
				"name": "delegate", "arguments": map[string]any{"agent": "reviewer", "task": "the diff"},
			}}}
		}
		return msg
	}

	res := runMani(t, cliHome(t, llm.srv.URL), "run", "--config", filepath.Join(dir, "lead.yaml"), "--task", "check it")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s", res.code, res.stderr)
	}
	if want := "lead says: reviewed the diff with: be strict"; !strings.HasPrefix(res.stdout, want) {
		t.Errorf("stdout = %q, want %q", res.stdout, want)
	}
}
