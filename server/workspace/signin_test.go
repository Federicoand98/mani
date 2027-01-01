package workspace

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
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

// oauthMCP is a remote MCP server that only accepts the Bearer token "fresh",
// with a token endpoint that hands out "fresh" for a refresh grant, or answers
// invalid_grant when refreshOK is false. It returns the MCP and token urls and
// the number of requests to the token endpoint.
func oauthMCP(t *testing.T, refreshOK bool) (mcpURL, tokenURL string, refreshes *atomic.Int32) {
	t.Helper()
	refreshes = &atomic.Int32{}
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	h := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			refreshes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if !refreshOK || r.FormValue("refresh_token") != "old-refresh" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fresh", "refresh_token": "new-refresh",
				"expires_in": 3600, "token_type": "Bearer",
			})
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer fresh" {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp", ts.URL + "/token", refreshes
}

// M7-11: a scheduled agent whose stored token has expired renews it on its own
// and starts; when the renewal is refused it never opens a browser, stays in
// "error" and says needsSignIn.
func TestSchedules_AnExpiredTokenInAnUnattendedRun(t *testing.T) {
	for _, tt := range []struct {
		name      string
		refreshOK bool
	}{
		{"refresh accepted", true},
		{"refresh refused", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Started first so it closes last, after the daemon holding its stream.
			mcpURL, tokenURL, refreshes := oauthMCP(t, tt.refreshOK)
			e := newAgentEnv(t)
			useFakeClock(t) // no retry fires while the test reads
			if err := config.UpdateAuth(func(a *config.Auth) {
				a.MCP = map[string]config.Credential{mcpURL: {
					Type: config.CredOAuth, Access: "stale", Refresh: "old-refresh",
					ExpiresAt: time.Now().Add(-time.Hour), ClientID: "cid", TokenURL: tokenURL,
				}}
			}); err != nil {
				t.Fatal(err)
			}
			write(t, e.dir, "a.yaml", triggered("a", "1h")+
				"capabilities:\n  mcp:\n    - name: docs\n      url: "+mcpURL+"\n")
			e.srv.daemons.scan()

			if tt.refreshOK {
				eventually(t, "a active", activeWithNext(e, "a.yaml"))
				a, err := config.LoadAuth()
				if err != nil {
					t.Fatal(err)
				}
				if c := a.MCP[mcpURL]; c.Access != "fresh" || c.Refresh != "new-refresh" {
					t.Errorf("auth.json not renewed: access=%q refresh=%q", c.Access, c.Refresh)
				}
				if s := e.schedules()["a.yaml"]; s.NeedsSignIn || s.Error != "" {
					t.Errorf("needsSignIn = %v, error = %q, want neither", s.NeedsSignIn, s.Error)
				}
				return
			}
			eventually(t, "a error", func() bool {
				st, ok := hostState(e, "a.yaml")
				return ok && st.State == "error"
			})
			if s := e.schedules()["a.yaml"]; !s.NeedsSignIn || s.Error == "" {
				t.Errorf("needsSignIn = %v, error = %q, want needsSignIn with a message", s.NeedsSignIn, s.Error)
			}
			if refreshes.Load() == 0 {
				t.Error("token endpoint never called: the refresh was not attempted")
			}
		})
	}
}
