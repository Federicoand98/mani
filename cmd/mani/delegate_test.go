package main

import (
	"encoding/json"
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
