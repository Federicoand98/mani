package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool/mcp"
)

// fakeMCP serves an MCP server over Streamable HTTP whose tools are names; when
// key is set, a request without X-Api-Key: key gets 401.
func fakeMCP(t *testing.T, key string, names ...string) string {
	url, _ := fakeMCPCounting(t, key, names...)
	return url
}

// fakeMCPCounting is fakeMCP that also counts the DELETE requests (a client
// closing its session).
func fakeMCPCounting(t *testing.T, key string, names ...string) (string, *atomic.Int32) {
	t.Helper()
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	for _, n := range names {
		s.AddTool(&mcpsdk.Tool{Name: n, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "ok"}}}, nil
			})
	}
	deletes := &atomic.Int32{}
	h := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		if key != "" && r.Header.Get("X-Api-Key") != key {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(ts.CloseClientConnections) // runs first: a leaked session must fail the test, not hang ts.Close
	return ts.URL, deletes
}

func mcpSpec(t *testing.T, servers ...manifest.MCPSpec) manifest.Spec {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	spec := manifest.Default()
	spec.Identity.Provider = "ollama"
	spec.Identity.Model = "m"
	spec.Capabilities.MCP = servers
	return spec
}

func build(t *testing.T, spec manifest.Spec) (*Runtime, error) {
	t.Helper()
	rt, err := Build(context.Background(), spec)
	if rt != nil {
		t.Cleanup(rt.Close)
	}
	return rt, err
}

func TestBuild_MCPHeadersToolsRisk(t *testing.T) {
	url := fakeMCP(t, "k", "a", "b", "c")

	rt, err := build(t, mcpSpec(t, manifest.MCPSpec{
		Name: "remote", URL: url, Headers: map[string]string{"X-Api-Key": "k"}, Tools: []string{"a", "c"},
	}))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var names []string
	for _, tl := range rt.tools {
		names = append(names, tl.Name())
		if tl.RiskLevel() != core.RiskNetwork {
			t.Errorf("tool %s: risk %v, want network (default with url)", tl.Name(), tl.RiskLevel())
		}
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "a,c" {
		t.Errorf("tools = %v, want only a,c (the tools: filter)", names)
	}
}

func TestBuild_MCPExplicitRisk(t *testing.T) {
	url := fakeMCP(t, "", "a")
	rt, err := build(t, mcpSpec(t, manifest.MCPSpec{Name: "remote", URL: url, Risk: "execute"}))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := rt.tools[0].RiskLevel(); got != core.RiskExecute {
		t.Errorf("risk %v, want execute", got)
	}
}

func TestMCPRisk_Defaults(t *testing.T) {
	cases := []struct {
		m    manifest.MCPSpec
		want core.RiskLevel
	}{
		{manifest.MCPSpec{URL: "http://x"}, core.RiskNetwork},
		{manifest.MCPSpec{Command: "srv"}, core.RiskExecute},
		{manifest.MCPSpec{Command: "srv", Risk: "none"}, core.RiskNone},
		{manifest.MCPSpec{Command: "srv", Risk: "write"}, core.RiskWrite},
		{manifest.MCPSpec{URL: "http://x", Risk: "execute"}, core.RiskExecute},
	}
	for _, c := range cases {
		if got := mcpRisk(c.m); got != c.want {
			t.Errorf("mcpRisk(%+v) = %v, want %v", c.m, got, c.want)
		}
	}
}

func TestBuild_DuplicateToolNames(t *testing.T) {
	t.Run("two mcp servers", func(t *testing.T) {
		a, aDeletes := fakeMCPCounting(t, "", "search")
		b, bDeletes := fakeMCPCounting(t, "", "search")
		_, err := build(t, mcpSpec(t,
			manifest.MCPSpec{Name: "alpha", URL: a}, manifest.MCPSpec{Name: "beta", URL: b}))
		wantErr(t, err, "search", `mcp server "alpha"`, `mcp server "beta"`)
		// A failed Build must not leak the sessions already connected: the
		// trigger daemon retries it (M7-7).
		if aDeletes.Load() == 0 || bDeletes.Load() == 0 {
			t.Errorf("sessions not closed after a failed Build (DELETE: alpha %d, beta %d)", aDeletes.Load(), bDeletes.Load())
		}
	})

	t.Run("mcp server and a built-in", func(t *testing.T) {
		spec := mcpSpec(t, manifest.MCPSpec{Name: "alpha", URL: fakeMCP(t, "", "bash")})
		spec.Capabilities.Tools = []manifest.ToolRef{{Name: "bash"}}
		_, err := build(t, spec)
		wantErr(t, err, "bash", `mcp server "alpha"`, "capabilities.tools")
	})

	t.Run("built-in and subprocess", func(t *testing.T) {
		spec := mcpSpec(t)
		spec.Capabilities.Tools = []manifest.ToolRef{
			{Name: "bash"},
			{Name: "bash", Command: "echo"},
		}
		_, err := build(t, spec)
		wantErr(t, err, "bash", "capabilities.tools[0]", "capabilities.tools[1]")
	})
}

func wantErr(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("Build succeeded, want a duplicate tool error")
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q does not name %s", err, p)
		}
	}
}

// A hosted MCP server's tools take no url input: policy.network checks the
// server's own host instead of refusing every call (M7-6).
func TestNetworkPolicy_MCPToolsUseTheServerHost(t *testing.T) {
	cases := []struct {
		name    string
		network manifest.NetworkSpec
		wantErr string // "" = the call runs
	}{
		{"host allowed", manifest.NetworkSpec{Allow: []string{"127.0.0.1"}}, ""},
		{"host not in allow", manifest.NetworkSpec{Allow: []string{"example.com"}}, `host "127.0.0.1" is not in policy.network.allow`},
		{"host denied", manifest.NetworkSpec{Deny: []string{"127.0.0.1"}}, `host "127.0.0.1" is denied`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := fakeMCP(t, "", "a")
			client := core.NewMock(core.RespToolCall("1", "a", map[string]any{}), core.RespText("done"))
			rt := testRuntime(t, client)
			t.Cleanup(rt.Close)
			if err := rt.AddMCPServer(context.Background(), mcp.ServerSpec{Name: "remote", URL: url, Risk: core.RiskNetwork}); err != nil {
				t.Fatalf("AddMCPServer: %v", err)
			}
			RegisterNetworkPolicy(rt, tc.network)
			drain(rt.Execute(context.Background(), "go"))

			if len(client.Sent) < 2 {
				t.Fatalf("model called %d times, want 2", len(client.Sent))
			}
			msgs := client.Sent[1]
			res, ok := msgs[len(msgs)-1].Content[0].(core.ToolResultBlock)
			if !ok {
				t.Fatalf("last message is not a tool result: %+v", msgs[len(msgs)-1])
			}
			if res.IsError != (tc.wantErr != "") || !strings.Contains(res.Content, tc.wantErr) {
				t.Errorf("result = %q (error %v), want error %q", res.Content, res.IsError, tc.wantErr)
			}
		})
	}
}
