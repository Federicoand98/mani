package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
)

// bearerGate serves the MCP endpoint at /mcp only to requests carrying one of the
// accepted Bearer tokens; anything else gets 401 with WWW-Authenticate: Bearer.
// Every other path is 404, so metadata discovery finds nothing. It records every
// Authorization header seen on /mcp.
type bearerGate struct {
	next http.Handler

	forbid string // if set, rejections are 403 with this WWW-Authenticate

	mu     sync.Mutex
	accept map[string]bool
	seen   []string
}

func newBearerGate(tokens ...string) *bearerGate {
	g := &bearerGate{next: streamable(newFakeServer("echo")), accept: map[string]bool{}}
	for _, tok := range tokens {
		g.accept[tok] = true
	}
	return g
}

func (g *bearerGate) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/mcp" {
		http.NotFound(w, req)
		return
	}
	auth := req.Header.Get("Authorization")
	g.mu.Lock()
	g.seen = append(g.seen, auth)
	ok := len(auth) > len("Bearer ") && g.accept[auth[len("Bearer "):]]
	g.mu.Unlock()
	if !ok && g.forbid != "" {
		w.Header().Set("WWW-Authenticate", g.forbid)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	g.next.ServeHTTP(w, req)
}

func (g *bearerGate) authorizations() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.seen...)
}

// fakeTokenEndpoint answers refresh_token grants. With reject set it answers
// 400 invalid_grant. It records the form of every request.
type fakeTokenEndpoint struct {
	access, refresh string
	reject          bool
	status          int // if set, answer this status with no body

	mu    sync.Mutex
	forms []url.Values
}

func (f *fakeTokenEndpoint) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	_ = req.ParseForm()
	f.mu.Lock()
	f.forms = append(f.forms, req.PostForm)
	f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if f.reject {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  f.access,
		"refresh_token": f.refresh,
		"expires_in":    3600,
		"token_type":    "Bearer",
	})
}

func (f *fakeTokenEndpoint) requests() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.forms...)
}

// oauthFixture starts the gated MCP server and the token endpoint, and points
// auth.json at a temporary directory.
func oauthFixture(t *testing.T, gate *bearerGate, tok *fakeTokenEndpoint) (mcpURL, tokenURL string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ms := httptest.NewServer(gate)
	t.Cleanup(ms.Close)
	ts := httptest.NewServer(tok)
	t.Cleanup(ts.Close)
	return ms.URL + "/mcp", ts.URL + "/token"
}

func storeMCPCredential(t *testing.T, key string, cred config.Credential) {
	t.Helper()
	err := config.UpdateAuth(func(a *config.Auth) {
		if a.MCP == nil {
			a.MCP = map[string]config.Credential{}
		}
		a.MCP[key] = cred
	})
	if err != nil {
		t.Fatalf("UpdateAuth: %v", err)
	}
}

func loadMCPCredential(t *testing.T, key string) config.Credential {
	t.Helper()
	a, err := config.LoadAuth()
	if err != nil {
		t.Fatalf("LoadAuth: %v", err)
	}
	return a.MCP[key]
}

func connectOAuth(t *testing.T, mcpURL string) (*Session, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := Connect(ctx, ServerSpec{Name: "remote", URL: mcpURL})
	if err == nil {
		t.Cleanup(func() { sess.Close() })
	}
	return sess, err
}

func assertSawBearer(t *testing.T, gate *bearerGate, token string) {
	t.Helper()
	want := "Bearer " + token
	for _, a := range gate.authorizations() {
		if a == want {
			return
		}
	}
	t.Errorf("server never saw %q; saw %q", want, gate.authorizations())
}

// A valid Credential in auth.json for the server URL is sent as a Bearer token.
func TestOAuthSendsStoredCredential(t *testing.T) {
	gate := newBearerGate("good")
	tok := &fakeTokenEndpoint{access: "unused", refresh: "unused"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "good", Refresh: "r1",
		ExpiresAt: time.Now().Add(time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	sess, err := connectOAuth(t, mcpURL)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if out := callFirst(t, sess); out != "ran echo" {
		t.Errorf("Execute = %q, want %q", out, "ran echo")
	}
	for _, a := range gate.authorizations() {
		if a != "Bearer good" {
			t.Errorf("request with Authorization %q, want %q", a, "Bearer good")
		}
	}
	if n := len(tok.requests()); n != 0 {
		t.Errorf("token endpoint called %d times with a valid Credential", n)
	}
}

// An expired access token is refreshed before connecting, and the new tokens
// are saved to auth.json.
func TestOAuthRefreshesExpiredCredential(t *testing.T) {
	gate := newBearerGate("new-access")
	tok := &fakeTokenEndpoint{access: "new-access", refresh: "new-refresh"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "old-access", Refresh: "old-refresh",
		ExpiresAt: time.Now().Add(-time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	if _, err := connectOAuth(t, mcpURL); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	assertSawBearer(t, gate, "new-access")

	reqs := tok.requests()
	if len(reqs) == 0 {
		t.Fatal("token endpoint never called")
	}
	form := reqs[0]
	for k, want := range map[string]string{
		"grant_type": "refresh_token", "refresh_token": "old-refresh", "client_id": "cid",
	} {
		if got := form.Get(k); got != want {
			t.Errorf("refresh form %s = %q, want %q", k, got, want)
		}
	}

	saved := loadMCPCredential(t, mcpURL)
	if saved.Access != "new-access" || saved.Refresh != "new-refresh" {
		t.Errorf("auth.json not updated: access=%q refresh=%q", saved.Access, saved.Refresh)
	}
	if !saved.ExpiresAt.After(time.Now()) {
		t.Errorf("saved ExpiresAt %v is not in the future", saved.ExpiresAt)
	}
	if saved.ClientID != "cid" || saved.TokenURL != tokenURL {
		t.Errorf("refresh lost the client: client_id=%q token_url=%q", saved.ClientID, saved.TokenURL)
	}
}

// A server that answers 401 while auth.json holds no Credential for it fails
// with ErrNeedsSignIn (and never opens a browser).
func TestOAuthNoCredentialNeedsSignIn(t *testing.T) {
	gate := newBearerGate("good")
	tok := &fakeTokenEndpoint{access: "good", refresh: "r"}
	mcpURL, _ := oauthFixture(t, gate, tok)

	_, err := connectOAuth(t, mcpURL)
	if !errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("Connect err = %v, want ErrNeedsSignIn", err)
	}
}

// A refresh rejected by the token endpoint fails with ErrNeedsSignIn.
func TestOAuthRefreshRejectedNeedsSignIn(t *testing.T) {
	gate := newBearerGate("good")
	tok := &fakeTokenEndpoint{reject: true}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "old", Refresh: "revoked-refresh",
		ExpiresAt: time.Now().Add(-time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	_, err := connectOAuth(t, mcpURL)
	if !errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("Connect err = %v, want ErrNeedsSignIn", err)
	}
	if len(tok.requests()) == 0 {
		t.Error("token endpoint never called: the refresh was not attempted")
	}
}

// The server rejects a not yet expired access token (revoked): mani refreshes
// once, retries and connects with the new token.
func TestOAuthRevokedAccessRefreshesAndRetries(t *testing.T) {
	gate := newBearerGate("new-access")
	tok := &fakeTokenEndpoint{access: "new-access", refresh: "new-refresh"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "revoked", Refresh: "r1",
		ExpiresAt: time.Now().Add(time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	sess, err := connectOAuth(t, mcpURL)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if out := callFirst(t, sess); out != "ran echo" {
		t.Errorf("Execute = %q, want %q", out, "ran echo")
	}
	assertSawBearer(t, gate, "revoked")
	assertSawBearer(t, gate, "new-access")
	if n := len(tok.requests()); n != 1 {
		t.Errorf("token endpoint called %d times, want 1", n)
	}
	if saved := loadMCPCredential(t, mcpURL); saved.Access != "new-access" {
		t.Errorf("auth.json access = %q, want new-access", saved.Access)
	}
}

// A Credential stored under another server URL is never sent.
func TestOAuthCredentialOfOtherURLNotSent(t *testing.T) {
	gate := newBearerGate("good")
	tok := &fakeTokenEndpoint{access: "good", refresh: "r"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, "https://other.example/mcp", config.Credential{
		Type: config.CredOAuth, Access: "good", Refresh: "r1",
		ExpiresAt: time.Now().Add(time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	_, err := connectOAuth(t, mcpURL)
	if !errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("Connect err = %v, want ErrNeedsSignIn", err)
	}
	for _, a := range gate.authorizations() {
		if a == "Bearer good" {
			t.Error("the Credential of another URL was sent")
		}
	}
}

// A token endpoint that does not answer (5xx) is an outage, not a revoked
// refresh token: the error must not ask for sign-in.
func TestOAuthRefreshOutageIsNotSignIn(t *testing.T) {
	gate := newBearerGate("good")
	tok := &fakeTokenEndpoint{status: http.StatusServiceUnavailable}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "old", Refresh: "r1",
		ExpiresAt: time.Now().Add(-time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	_, err := connectOAuth(t, mcpURL)
	if err == nil || errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("Connect err = %v, want an error that is not ErrNeedsSignIn", err)
	}
	if saved := loadMCPCredential(t, mcpURL); saved.Refresh != "r1" {
		t.Errorf("refresh token changed to %q after a failed refresh", saved.Refresh)
	}
}

// Two sessions to the same server with an expired token spend the refresh
// token once: the second reads the token the first saved.
func TestOAuthConcurrentSessionsRefreshOnce(t *testing.T) {
	gate := newBearerGate("new-access")
	tok := &fakeTokenEndpoint{access: "new-access", refresh: "new-refresh"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "old", Refresh: "r1",
		ExpiresAt: time.Now().Add(-time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = connectOAuth(t, mcpURL)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
	}
	if n := len(tok.requests()); n != 1 {
		t.Errorf("token endpoint called %d times, want 1", n)
	}
}

// A 403 asking for more scope needs sign-in; a plain 403 is just forbidden.
func TestOAuthForbidden(t *testing.T) {
	for _, tc := range []struct {
		name, challenge string
		signIn          bool
	}{
		{"insufficient scope", `Bearer error="insufficient_scope", scope="admin"`, true},
		{"plain", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := newBearerGate("nobody")
			gate.forbid = tc.challenge
			if gate.forbid == "" {
				gate.forbid = "Basic"
			}
			mcpURL, tokenURL := oauthFixture(t, gate, &fakeTokenEndpoint{})
			storeMCPCredential(t, mcpURL, config.Credential{
				Type: config.CredOAuth, Access: "good", Refresh: "r1",
				ExpiresAt: time.Now().Add(time.Hour), ClientID: "cid", TokenURL: tokenURL,
			})

			_, err := connectOAuth(t, mcpURL)
			if err == nil {
				t.Fatal("Connect succeeded on 403")
			}
			if got := errors.Is(err, ErrNeedsSignIn); got != tc.signIn {
				t.Errorf("errors.Is(err, ErrNeedsSignIn) = %v, want %v (err: %v)", got, tc.signIn, err)
			}
		})
	}
}

// A manifest that sets Authorization itself keeps mani's OAuth out: a 401 is
// the server's answer, not a request to sign in.
func TestOAuthManifestAuthorizationWins(t *testing.T) {
	gate := newBearerGate("static")
	tok := &fakeTokenEndpoint{access: "x", refresh: "y"}
	mcpURL, tokenURL := oauthFixture(t, gate, tok)
	storeMCPCredential(t, mcpURL, config.Credential{
		Type: config.CredOAuth, Access: "oauth", Refresh: "r1",
		ExpiresAt: time.Now().Add(time.Hour), ClientID: "cid", TokenURL: tokenURL,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Connect(ctx, ServerSpec{Name: "remote", URL: mcpURL, Headers: map[string]string{"authorization": "Bearer wrong"}})
	if err == nil || errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("Connect err = %v, want a plain 401 error", err)
	}
	for _, a := range gate.authorizations() {
		if a != "Bearer wrong" {
			t.Errorf("server saw Authorization %q, want only the manifest's", a)
		}
	}
	if n := len(tok.requests()); n != 0 {
		t.Errorf("token endpoint called %d times: mani's OAuth ran next to the manifest's header", n)
	}
}
