package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
)

// M7-7: the Agents list says why an agent's Runtime last failed to build,
// only while the manifest is the version that failed.
func TestAgents_ListShowsWhyTheAgentCannotStart(t *testing.T) {
	e := newAgentEnv(t)
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	fail := true
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		if fail {
			return nil, errors.New(`mcp server "docs": connection refused`)
		}
		return orig(ctx, spec, opts...)
	}
	acquire := func() {
		t.Helper()
		_, release, err := e.srv.acquireAgent(context.Background(), "agent.yaml")
		if (err != nil) != fail {
			t.Fatalf("acquire (fail=%v): %v", fail, err)
		}
		if release != nil {
			release()
		}
	}
	startError := func() string {
		t.Helper()
		var list AgentList
		if code := e.api("GET", "/api/agents", "", &list); code != 200 {
			t.Fatalf("list: %d", code)
		}
		for _, a := range list.Agents {
			if a.Path == "agent.yaml" {
				return a.StartError
			}
		}
		t.Fatalf("agent.yaml not listed: %+v", list.Agents)
		return ""
	}

	tests := []struct {
		name string
		step func()
		want string // "" = no start error; otherwise a substring
	}{
		{"the build fails", func() { fail = true; acquire() }, `mcp server "docs": connection refused`},
		{"a later build succeeds", func() { fail = false; acquire() }, ""},
		{"new settings, and it fails again", func() { e.srv.agents.invalidate(); fail = true; acquire() }, "connection refused"},
		{"new settings again", func() { e.srv.agents.invalidate() }, ""},
		{"it fails once more", func() { fail = true; acquire() }, "connection refused"},
		{"the file is edited", func() { write(t, e.dir, "agent.yaml", agentYAML+"# edited\n") }, ""},
	}
	for _, tt := range tests {
		tt.step()
		got := startError()
		if tt.want == "" && got != "" {
			t.Errorf("%s: startError = %q, want none", tt.name, got)
		}
		if tt.want != "" && !strings.Contains(got, tt.want) {
			t.Errorf("%s: startError = %q, want it to contain %q", tt.name, got, tt.want)
		}
	}
}

// A build that hangs (an MCP server that never answers) must not hang the
// Agents list, which reads the start errors while acquireAgent holds its lock.
func TestAgents_ListDoesNotWaitForAHangingBuild(t *testing.T) {
	e := newAgentEnv(t)
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	started, hang := make(chan struct{}), make(chan struct{})
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		close(started)
		<-hang
		return nil, errors.New("gave up")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.srv.acquireAgent(context.Background(), "agent.yaml")
	}()
	t.Cleanup(func() { close(hang); <-done })
	<-started

	listed := make(chan int, 1)
	go func() { listed <- e.api("GET", "/api/agents", "", &AgentList{}) }()
	select {
	case code := <-listed:
		if code != 200 {
			t.Fatalf("list: %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("GET /api/agents waited for the build")
	}
}
