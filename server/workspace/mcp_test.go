package workspace

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/manifest"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeMCP serves a Streamable HTTP MCP server with alpha and beta on
// 127.0.0.1 and keeps the X-Api-Key header of the last request.
type fakeMCP struct {
	url string
	mu  sync.Mutex
	key string
}

func newFakeMCP(t *testing.T) *fakeMCP {
	t.Helper()
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	for _, tl := range []struct{ name, desc string }{{"alpha", "First tool"}, {"beta", "Second tool"}} {
		s.AddTool(&mcpsdk.Tool{Name: tl.name, Description: tl.desc, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
				return &mcpsdk.CallToolResult{}, nil
			})
	}
	h := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	m := &fakeMCP{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		if k := r.Header.Get("X-Api-Key"); k != "" {
			m.key = k
		}
		m.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	m.url = ts.URL
	return m
}

func mcpManifest(url, extra string) string {
	return "identity:\n  name: remote\n  provider: ollama\n  model: qwen3.5:9b\ncapabilities:\n  mcp:\n    - name: docs\n      url: " + url + "\n" + extra
}

func mcpTestBody(text, path, server string) string {
	return `{"text":` + quote(text) + `,"path":` + quote(path) + `,"server":` + quote(server) + `}`
}

func TestMCPTest_ListsToolsOverStreamableHTTPWithHeaders(t *testing.T) {
	f := newFixture(t)
	m := newFakeMCP(t)
	// tools: narrows the run, not the test: every tool of the server comes back.
	text := mcpManifest(m.url, "      headers:\n        X-Api-Key: k-123\n      tools: [alpha]\n")

	var res MCPTestResult
	if code := f.do("POST", "/api/mcp/test", mcpTestBody(text, "agents/remote.yaml", "docs"), &res); code != 200 {
		t.Fatalf("POST: %d %+v", code, res)
	}
	if !res.OK || res.Error != "" || res.Transport != "streamable" {
		t.Errorf("result = %+v, want ok over streamable", res)
	}
	got := map[string]string{}
	for _, tl := range res.Tools {
		got[tl.Name] = tl.Description
	}
	if len(got) != 2 || got["alpha"] != "First tool" || got["beta"] != "Second tool" {
		t.Errorf("tools = %+v, want alpha and beta with descriptions", res.Tools)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key != "k-123" {
		t.Errorf("X-Api-Key at the server = %q, want k-123", m.key)
	}
}

// A header ${VAR} the environment does not define comes from a Secret set
// through the API (M7-4), as cmd/mani wires manifest.LookupSecret.
func TestMCPTest_HeaderFromASecret(t *testing.T) {
	f := newFixture(t)
	m := newFakeMCP(t)
	t.Setenv("MANI_TEST_SECRET_KEY", "") // registers the restore
	os.Unsetenv("MANI_TEST_SECRET_KEY")
	old := manifest.LookupSecret
	manifest.LookupSecret = config.LookupSecret
	t.Cleanup(func() { manifest.LookupSecret = old })

	if code, body := f.send("PUT", "/api/secrets/MANI_TEST_SECRET_KEY", `{"value":"from-secret"}`); code != 204 {
		t.Fatalf("PUT secret: %d %s", code, body)
	}
	text := mcpManifest(m.url, "      headers:\n        X-Api-Key: ${MANI_TEST_SECRET_KEY}\n")
	var res MCPTestResult
	if code := f.do("POST", "/api/mcp/test", mcpTestBody(text, "", "docs"), &res); code != 200 || !res.OK {
		t.Fatalf("POST: %d %+v", code, res)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key != "from-secret" {
		t.Errorf("X-Api-Key at the server = %q, want the Secret's value", m.key)
	}
}

func TestMCPTest_UnknownServer(t *testing.T) {
	f := newFixture(t)
	m := newFakeMCP(t)
	var e APIError
	if code := f.do("POST", "/api/mcp/test", mcpTestBody(mcpManifest(m.url, ""), "agents/remote.yaml", "nope"), &e); code != 404 || e.Error == "" {
		t.Errorf("unknown server: %d %+v, want 404", code, e)
	}
}

func TestMCPTest_ConnectionErrorsAreAResult(t *testing.T) {
	f := newFixture(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	m := newFakeMCP(t)
	t.Setenv("MANI_TEST_UNSET_VAR", "x") // registers the restore
	os.Unsetenv("MANI_TEST_UNSET_VAR")

	for _, tc := range []struct{ name, text, want string }{
		{"refused", mcpManifest(closedURL, ""), ""},
		{"unset var", mcpManifest(m.url, "      headers:\n        X-Api-Key: ${MANI_TEST_UNSET_VAR}\n"), "MANI_TEST_UNSET_VAR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res MCPTestResult
			code := f.do("POST", "/api/mcp/test", mcpTestBody(tc.text, "agents/remote.yaml", "docs"), &res)
			if code != 200 || res.OK || res.Error == "" || !strings.Contains(res.Error, tc.want) {
				t.Errorf("%d %+v, want 200 ok:false with an error mentioning %q", code, res, tc.want)
			}
		})
	}
}

func TestMCPTest_PathStaysInsideTheWorkingDirectory(t *testing.T) {
	f := newFixture(t)
	m := newFakeMCP(t)
	var e APIError
	if code := f.do("POST", "/api/mcp/test", mcpTestBody(mcpManifest(m.url, ""), "../outside.yaml", "docs"), &e); code != 400 {
		t.Errorf("path outside: %d %+v, want 400", code, e)
	}
}
