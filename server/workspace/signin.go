package workspace

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Federicoand98/mani/tool/mcp"
	"golang.org/x/oauth2"
)

// signInTTL is how long a started sign-in waits for its callback.
const signInTTL = 10 * time.Minute

// signIn is one sign-in to a remote MCP server, from Connect to the callback.
// Its id is the OAuth state: random, single use, and the only thing that
// authenticates the callback (the session cookie is SameSite=Strict, so a
// redirect from the auth server does not carry it).
type signIn struct {
	url      string
	reg      *mcp.Registration
	verifier string
	started  time.Time
	state    string // pending, done, error
	err      string
}

type signIns struct {
	mu sync.Mutex
	m  map[string]*signIn
}

func (s *signIns) add(si *signIn) string {
	id := RandomToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*signIn{}
	}
	for k, v := range s.m {
		if time.Since(v.started) > signInTTL {
			delete(s.m, k)
		}
	}
	s.m[id] = si
	return id
}

// take hands the pending sign-in of id to its callback once.
func (s *signIns) take(id string) *signIn {
	s.mu.Lock()
	defer s.mu.Unlock()
	si := s.m[id]
	if si == nil || si.state != "pending" || time.Since(si.started) > signInTTL {
		return nil
	}
	si.state = "running"
	return si
}

func (s *signIns) finish(si *signIn, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	si.state, si.err = "done", ""
	if err != nil {
		si.state, si.err = "error", err.Error()
	}
}

// handleConnectMCP registers mani with the auth server of a remote MCP server
// and returns the page to sign in at (M7-10, M7-11).
func (s *Server) handleConnectMCP(w http.ResponseWriter, r *http.Request) {
	var in MCPConnectInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	server, msg, code := s.mcpServer(in.Text, in.Path, in.Server)
	if server == nil {
		if code == http.StatusOK {
			writeJSON(w, http.StatusOK, MCPConnectResult{Error: msg})
		} else {
			writeError(w, code, msg)
		}
		return
	}
	if server.URL == "" {
		writeError(w, http.StatusBadRequest, "mcp server "+server.Name+" runs a command: only a server with a url signs in")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	reg, err := mcp.RegisterWithClient(ctx, server.URL, s.callbackURL(r.Host), in.ClientID, in.ClientSecret)
	if err != nil {
		writeJSON(w, http.StatusOK, MCPConnectResult{Error: err.Error(), NeedsClient: errors.Is(err, mcp.ErrNeedsClient)})
		return
	}
	verifier := oauth2.GenerateVerifier()
	id := s.signIns.add(&signIn{url: server.URL, reg: reg, verifier: verifier, started: time.Now(), state: "pending"})
	writeJSON(w, http.StatusOK, MCPConnectResult{ID: id, AuthURL: reg.AuthURL(id, verifier)})
}

// callbackURL is the redirect on the public URL or, without one, on 127.0.0.1 at
// the port the console answers on; on ::1 when the console was opened there
// (mani web --addr [::1]:PORT).
func (sh *shared) callbackURL(hostport string) string {
	if sh.public != "" {
		return sh.public + "/oauth/callback"
	}
	host, port := "127.0.0.1", "80"
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		port = p
		if h == "::1" {
			host = h
		}
	}
	return "http://" + net.JoinHostPort(host, port) + "/oauth/callback"
}

func (s *Server) handleConnectStatus(w http.ResponseWriter, r *http.Request) {
	s.signIns.mu.Lock()
	si := s.signIns.m[r.PathValue("id")]
	var out MCPConnectStatus
	var expired bool
	if si != nil {
		out = MCPConnectStatus{State: si.state, Error: si.err}
		expired = si.state == "pending" && time.Since(si.started) > signInTTL
	}
	s.signIns.mu.Unlock()
	if si == nil {
		writeError(w, http.StatusNotFound, "no such sign-in")
		return
	}
	if out.State == "running" {
		out.State = "pending"
	}
	if out.State == "pending" && expired {
		out = MCPConnectStatus{State: "error", Error: "the sign-in expired: press Connect again"}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleOAuthCallback is where the auth server sends the browser back. The
// state names the sign-in; PKCE binds the code to it.
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	si := s.signIns.take(q.Get("state"))
	if si == nil {
		callbackPage(w, http.StatusBadRequest, "This sign-in link is not valid",
			"It expired, was already used, or was not started by this mani web. Press Connect again in the console.")
		return
	}
	host := si.url
	if u, err := url.Parse(si.url); err == nil {
		host = u.Host
	}
	if e := q.Get("error"); e != "" {
		err := errors.New("the auth server of " + host + " said " + e)
		s.signIns.finish(si, err)
		callbackPage(w, http.StatusBadRequest, "Sign-in to "+host+" did not finish", err.Error()+".")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	err := si.reg.Exchange(ctx, si.url, q.Get("code"), si.verifier)
	s.signIns.finish(si, err)
	if err != nil {
		callbackPage(w, http.StatusBadRequest, "Sign-in to "+host+" did not finish", err.Error()+".")
		return
	}
	slog.Info("[mcp] signed in", "url", si.url)
	s.active.Load().agents.invalidate() // agents and daemons start again with the token
	callbackPage(w, http.StatusOK, "Signed in to "+host, "You can close this tab and go back to mani.")
}

func callbackPage(w http.ResponseWriter, code int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>mani web</title>
<body style="font:16px/1.5 system-ui;max-width:36rem;margin:15vh auto;padding:0 1rem">
<h1 style="font-size:1.4rem">` + html.EscapeString(title) + `</h1>
<p>` + html.EscapeString(text) + `</p></body>`))
}
