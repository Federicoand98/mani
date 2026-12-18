package workspace

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// unauthorizedMCP is a remote MCP server that answers 401 to everything: it
// wants an OAuth token, and auth.json (isolated by newChatEnv) has none.
func unauthorizedMCP(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp"
}

// closedPort is a 127.0.0.1 url nothing listens on: connection refused.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr + "/mcp"
}

func signInCases(t *testing.T) []struct {
	name string
	url  string
	want bool
} {
	return []struct {
		name string
		url  string
		want bool
	}{
		{"server answers 401 and no Credential", unauthorizedMCP(t), true},
		{"server down", closedPort(t), false},
	}
}

// M7-11: an agent whose remote MCP server needs someone to sign in says so in
// the Agents list; any other start failure does not.
func TestAgents_ListSaysWhenAnMCPServerNeedsSignIn(t *testing.T) {
	for _, tt := range signInCases(t) {
		t.Run(tt.name, func(t *testing.T) {
			e := newAgentEnv(t)
			write(t, e.dir, "remote.yaml", mcpManifest(tt.url, ""))
			_, release, err := e.srv.acquireAgent(context.Background(), "remote.yaml")
			if release != nil {
				release()
			}
			if err == nil {
				t.Fatal("acquire succeeded, want a start failure")
			}
			var list AgentList
			if code := e.api("GET", "/api/agents", "", &list); code != 200 {
				t.Fatalf("list: %d", code)
			}
			for _, a := range list.Agents {
				if a.Path != "remote.yaml" {
					continue
				}
				if a.StartError == "" {
					t.Errorf("startError empty, want the failure (acquire err: %v)", err)
				}
				if a.NeedsSignIn != tt.want {
					t.Errorf("needsSignIn = %v, want %v (startError %q)", a.NeedsSignIn, tt.want, a.StartError)
				}
				return
			}
			t.Fatalf("remote.yaml not listed: %+v", list.Agents)
		})
	}
}

// M7-11: a daemon that cannot start because a remote MCP server needs sign-in
// stays in "error" with its message and says needsSignIn; other failures do not.
func TestSchedules_SaysWhenAnMCPServerNeedsSignIn(t *testing.T) {
	for _, tt := range signInCases(t) {
		t.Run(tt.name, func(t *testing.T) {
			e := newAgentEnv(t)
			useFakeClock(t) // no retry fires while the test reads
			write(t, e.dir, "a.yaml", triggered("a", "1h")+
				"capabilities:\n  mcp:\n    - name: docs\n      url: "+tt.url+"\n")
			e.srv.daemons.scan()
			e.srv.daemons.wg.Wait()
			eventually(t, "a error", func() bool {
				st, ok := hostState(e, "a.yaml")
				return ok && st.State == "error"
			})
			s, ok := e.schedules()["a.yaml"]
			if !ok {
				t.Fatal("a.yaml not listed")
			}
			if s.State != "error" || s.Error == "" {
				t.Errorf("state = %q, error = %q, want error with a message", s.State, s.Error)
			}
			if s.NeedsSignIn != tt.want {
				t.Errorf("needsSignIn = %v, want %v (error %q)", s.NeedsSignIn, tt.want, s.Error)
			}
		})
	}
}
