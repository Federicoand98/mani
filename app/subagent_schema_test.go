package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

// delegateDefinition builds an agent with the given subagents and returns the
// delegate tool as the model sees it.
func delegateDefinition(t *testing.T, subagents ...manifest.SubagentSpec) core.ToolDefinition {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	s := manifest.Default()
	s.Identity.Provider = "ollama"
	s.Capabilities.Tools = []manifest.ToolRef{{Name: "read"}, {Name: "delegate"}}
	s.Capabilities.Subagents = subagents

	rt, err := Build(t.Context(), s)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(func() { rt.Close() })

	for _, tl := range rt.tools {
		if tl.Name() == "delegate" {
			return tool.ToDefinition(tl)
		}
	}
	t.Fatal("delegate is declared but not registered")
	return core.ToolDefinition{}
}

// Not in alphabetical order, so a sorted enum does not pass for manifest order.
func declaredSubagents() []manifest.SubagentSpec {
	return []manifest.SubagentSpec{
		{Name: "reviewer", Description: "Checks a diff for mistakes", Prompt: "review"},
		{Name: "archivist", Description: "Finds old invoices by year", Prompt: "search"},
	}
}

func TestDelegateSchema_EnumListsTheDeclaredSubagents(t *testing.T) {
	def := delegateDefinition(t, declaredSubagents()...)

	agent, ok := def.InputSchema.Properties["agent"]
	if !ok {
		t.Fatalf("no agent property: %+v", def.InputSchema.Properties)
	}
	if want := []string{"reviewer", "archivist"}; !slices.Equal(agent.Enum, want) {
		t.Errorf("agent enum = %q, want %q", agent.Enum, want)
	}
}

func TestDelegateSchema_DescriptionPresentsEachSubagent(t *testing.T) {
	def := delegateDefinition(t, declaredSubagents()...)

	lines := strings.Split(def.Description, "\n")
	for _, sa := range declaredSubagents() {
		if !slices.ContainsFunc(lines, func(l string) bool {
			return strings.Contains(l, sa.Name) && strings.Contains(l, sa.Description)
		}) {
			t.Errorf("no line has both %q and %q:\n%s", sa.Name, sa.Description, def.Description)
		}
	}
}

func TestDelegateSchema_NamedRequiresAgentAndTask(t *testing.T) {
	def := delegateDefinition(t, declaredSubagents()...)

	for _, name := range []string{"agent", "task"} {
		if _, ok := def.InputSchema.Properties[name]; !ok {
			t.Errorf("no %s property", name)
		}
		if !slices.Contains(def.InputSchema.Required, name) {
			t.Errorf("%s is not required: %q", name, def.InputSchema.Required)
		}
	}
}

// A declared subagent brings its own prompt: offering instructions would invite
// the model to send an argument that does nothing.
func TestDelegateSchema_NamedDoesNotOfferInstructions(t *testing.T) {
	def := delegateDefinition(t, declaredSubagents()...)

	if strings.Contains(strings.ToLower(def.Description), "instructions") {
		t.Errorf("the description mentions instructions:\n%s", def.Description)
	}
	if _, ok := def.InputSchema.Properties["instructions"]; ok {
		t.Error("there is an instructions property")
	}
}

func TestDelegateSchema_GenericWithoutSubagents(t *testing.T) {
	def := delegateDefinition(t)

	for _, name := range []string{"task", "instructions"} {
		if _, ok := def.InputSchema.Properties[name]; !ok {
			t.Errorf("no %s property", name)
		}
	}
	if _, ok := def.InputSchema.Properties["agent"]; ok {
		t.Error("there is an agent property, but no subagent to name")
	}
	if want := []string{"task"}; !slices.Equal(def.InputSchema.Required, want) {
		t.Errorf("required = %q, want %q", def.InputSchema.Required, want)
	}
}

// A YAML block scalar keeps its line breaks: folded, each subagent stays one list item.
func TestDelegateSchema_MultilineDescriptionStaysOnOneLine(t *testing.T) {
	def := delegateDefinition(t, manifest.SubagentSpec{
		Name: "reviewer", Description: "Checks a diff\n- for mistakes\n", Prompt: "review",
	})

	if want := "- reviewer: Checks a diff - for mistakes"; !slices.Contains(strings.Split(def.Description, "\n"), want) {
		t.Errorf("no line is %q:\n%s", want, def.Description)
	}
}
