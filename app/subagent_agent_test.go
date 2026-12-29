package app

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/manifest"
)

// Temporary: until delegate can run another agent, a manifest that cites one
// must not start, or the subagent would run with the caller's tools. Delete
// this test when subagents[].agent runs (M8.5-3).
func TestBuild_RefusesSubagentsAgentForNow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	spec := manifest.Default()
	spec.Identity.Provider = "ollama"
	spec.Identity.Model = "m"
	spec.Capabilities.Workspace = t.TempDir()
	spec.Capabilities.Tools = []manifest.ToolRef{{Name: "delegate"}}
	spec.Capabilities.Subagents = []manifest.SubagentSpec{{Name: "reviewer", Description: "d", Agent: "reviewer.yaml"}}

	rt, err := Build(t.Context(), spec)
	if err == nil {
		rt.Close()
		t.Fatal("Build succeeded, want an error about subagents[].agent")
	}
	if !strings.Contains(err.Error(), "subagents") || !regexp.MustCompile(`\bagent\b`).MatchString(err.Error()) {
		t.Errorf("Build = %v, want it to mention subagents and agent", err)
	}
}
