package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// oauthServer is a remote MCP server and its OAuth authorization server on one
// loopback origin (M7-15). /mcp accepts only the Bearer token its token endpoint
// issues for the code "good-code"; dcr says whether the auth server metadata
// offers Dynamic Client Registration.
type oauthServer struct {
	url string
	dcr bool

	mu    sync.Mutex
	forms []url.Values // token requests
}

const issuedAccess = "issued-access"

func newOAuthServer(t *testing.T, dcr bool) *oauthServer {
	t.Helper()
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	s.AddTool(&mcpsdk.Tool{Name: "alpha", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{}, nil
		})
	h := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	o := &oauthServer{dcr: dcr}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case r.URL.Path == "/mcp":
			if r.Header.Get("Authorization") != "Bearer "+issuedAccess {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		case r.URL.Path == "/.well-known/oauth-protected-resource/mcp":
			writeJSON(map[string]any{"resource": o.url + "/mcp", "authorization_servers": []string{o.url}})
		case r.URL.Path == "/.well-known/oauth-authorization-server":
			meta := map[string]any{
				"issuer":                           o.url,
				"authorization_endpoint":           o.url + "/oauth/authorize",
				"token_endpoint":                   o.url + "/oauth/token",
				"response_types_supported":         []string{"code"},
				"code_challenge_methods_supported": []string{"S256"},
			}
			if o.dcr {
				meta["registration_endpoint"] = o.url + "/register"
			}
			writeJSON(meta)
		case o.dcr && r.URL.Path == "/register" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "dcr-client", "redirect_uris": body["redirect_uris"]})
		case r.URL.Path == "/oauth/token" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			o.mu.Lock()
			o.forms = append(o.forms, r.PostForm)
			o.mu.Unlock()
			if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != "good-code" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			writeJSON(map[string]any{
				"access_token": issuedAccess, "refresh_token": "issued-refresh",
				"expires_in": 3600, "token_type": "Bearer",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	o.url = ts.URL
	return o
}

func (o *oauthServer) tokenRequests() []url.Values {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]url.Values(nil), o.forms...)
}

func connectBody(text, path, server, extra string) string {
	return `{"text":` + quote(text) + `,"path":` + quote(path) + `,"server":` + quote(server) + extra + `}`
}

// callback is the auth server's redirect landing on mani web: a plain browser
// navigation with no session cookie.
func (e *chatEnv) callback(query string) (int, string, string) {
	e.t.Helper()
	res, err := http.Get(e.base + "/oauth/callback?" + query)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Content-Type"), string(body)
}

func (e *chatEnv) connectStatus(id string) MCPConnectStatus {
	e.t.Helper()
	var st MCPConnectStatus
	if code := e.api("GET", "/api/mcp/connect/"+id, "", &st); code != 200 {
		e.t.Fatalf("GET connect status: %d %+v", code, st)
	}
	return st
}

func storedMCP(t *testing.T, key string) (config.Credential, bool) {
	t.Helper()
	a, err := config.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	c, ok := a.MCP[key]
	return c, ok
}

// startConnect posts a Connect and wants a sign-in URL back.
func startConnect(t *testing.T, e *chatEnv, body string) (MCPConnectResult, url.Values) {
	t.Helper()
	var res MCPConnectResult
	if code := e.api("POST", "/api/mcp/connect", body, &res); code != 200 {
		t.Fatalf("POST connect: %d %+v", code, res)
	}
	if res.ID == "" || res.AuthURL == "" || res.NeedsClient {
		t.Fatalf("connect = %+v, want an id and an authUrl", res)
	}
	u, err := url.Parse(res.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	return res, u.Query()
}

// M7-11: Test connection on a server that wants a token says needsSignIn, so the
// console offers Connect.
func TestMCPTest_SaysNeedsSignIn(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, true)
	var res MCPTestResult
	if code := e.api("POST", "/api/mcp/test", mcpTestBody(mcpManifest(o.url+"/mcp", ""), "remote.yaml", "docs"), &res); code != 200 {
		t.Fatalf("POST test: %d %+v", code, res)
	}
	if res.OK || !res.NeedsSignIn {
		t.Errorf("result = %+v, want ok:false needsSignIn:true", res)
	}
}

// M7-10, M7-11: Connect with DCR gives a sign-in URL whose redirect is mani web's
// own /oauth/callback on 127.0.0.1; the callback, without the session cookie,
// saves the Credential, the agents rebuild and Test connection now lists tools.
func TestMCPConnect_DCRSignInEndToEnd(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, true)
	mcpURL := o.url + "/mcp"
	text := mcpManifest(mcpURL, "")
	gen := e.srv.agents.generation()

	res, q := startConnect(t, e, connectBody(text, "remote.yaml", "docs", ""))
	base, _ := url.Parse(e.base)
	wantRedirect := "http://127.0.0.1:" + base.Port() + "/oauth/callback"
	for k, want := range map[string]string{
		"redirect_uri":          wantRedirect,
		"state":                 res.ID,
		"client_id":             "dcr-client",
		"code_challenge_method": "S256",
		"resource":              mcpURL,
	} {
		if q.Get(k) != want {
			t.Errorf("authUrl %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if q.Get("code_challenge") == "" {
		t.Error("authUrl has no code_challenge")
	}
	if !strings.HasPrefix(res.AuthURL, o.url+"/oauth/authorize?") {
		t.Errorf("authUrl = %q, want the auth server's authorization endpoint", res.AuthURL)
	}
	if st := e.connectStatus(res.ID); st.State != "pending" {
		t.Errorf("status before the callback = %+v, want pending", st)
	}

	code, ctype, _ := e.callback("code=good-code&state=" + url.QueryEscape(res.ID))
	if code != 200 || !strings.HasPrefix(ctype, "text/html") {
		t.Fatalf("callback = %d %q, want 200 HTML", code, ctype)
	}

	forms := o.tokenRequests()
	if len(forms) != 1 {
		t.Fatalf("token requests = %d, want 1", len(forms))
	}
	sum := sha256.Sum256([]byte(forms[0].Get("code_verifier")))
	if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != q.Get("code_challenge") {
		t.Errorf("code_verifier does not match the code_challenge of the authUrl")
	}
	if forms[0].Get("redirect_uri") != wantRedirect {
		t.Errorf("token redirect_uri = %q, want %q", forms[0].Get("redirect_uri"), wantRedirect)
	}

	c, ok := storedMCP(t, mcpURL)
	if !ok || c.Type != config.CredOAuth || c.Access != issuedAccess || c.Refresh != "issued-refresh" ||
		c.ClientID != "dcr-client" || c.TokenURL != o.url+"/oauth/token" || c.ExpiresAt.IsZero() {
		t.Errorf("auth.json mcp[%s] = %+v (present %v), want the issued oauth Credential", mcpURL, c, ok)
	}
	if st := e.connectStatus(res.ID); st.State != "done" {
		t.Errorf("status after the callback = %+v, want done", st)
	}
	if g := e.srv.agents.generation(); g <= gen {
		t.Errorf("agents generation = %d, want more than %d: daemons must restart", g, gen)
	}

	var tr MCPTestResult
	if code := e.api("POST", "/api/mcp/test", mcpTestBody(text, "remote.yaml", "docs"), &tr); code != 200 || !tr.OK || tr.NeedsSignIn {
		t.Errorf("test after sign-in = %d %+v, want ok", code, tr)
	}
}

// M7-10: without DCR and without a client in auth.json the console must ask for
// one; with the client typed in, Connect signs in with it, and auth.json keeps
// it only once the sign-in succeeds, so a mistyped client never sticks.
func TestMCPConnect_ManualClient(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, false)
	mcpURL := o.url + "/mcp"
	text := mcpManifest(mcpURL, "")

	var need MCPConnectResult
	if code := e.api("POST", "/api/mcp/connect", connectBody(text, "remote.yaml", "docs", ""), &need); code != 200 {
		t.Fatalf("POST connect: %d %+v", code, need)
	}
	if !need.NeedsClient || need.ID != "" || need.AuthURL != "" {
		t.Fatalf("connect = %+v, want needsClient only", need)
	}

	res, q := startConnect(t, e, connectBody(text, "remote.yaml", "docs", `,"clientId":"manual-id","clientSecret":"manual-secret"`))
	if q.Get("client_id") != "manual-id" {
		t.Errorf("authUrl client_id = %q, want manual-id", q.Get("client_id"))
	}
	if c, ok := storedMCP(t, mcpURL); ok {
		t.Errorf("auth.json mcp[%s] = %+v before the sign-in, want nothing", mcpURL, c)
	}
	var again MCPConnectResult
	if e.api("POST", "/api/mcp/connect", connectBody(text, "remote.yaml", "docs", ""), &again); !again.NeedsClient {
		t.Errorf("connect without a client before the sign-in = %+v, want needsClient: the form comes back", again)
	}

	if code, _, body := e.callback("code=good-code&state=" + url.QueryEscape(res.ID)); code != 200 {
		t.Fatalf("callback = %d %s", code, body)
	}
	c, _ := storedMCP(t, mcpURL)
	if c.Type != config.CredOAuth || c.Access != issuedAccess || c.ClientID != "manual-id" || c.ClientSecret != "manual-secret" {
		t.Errorf("auth.json mcp[%s] = %+v, want the issued token with the manual client", mcpURL, c)
	}
}

// Connect is only for a remote server of the manifest.
func TestMCPConnect_RejectsLocalAndUnknownServers(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, true)
	local := "identity:\n  name: local\n  provider: ollama\n  model: qwen3.5:9b\ncapabilities:\n  mcp:\n    - name: docs\n      command: echo\n"
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"command server", connectBody(local, "local.yaml", "docs", ""), 400},
		{"unknown server", connectBody(mcpManifest(o.url+"/mcp", ""), "remote.yaml", "nope", ""), 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res APIError
			if code := e.api("POST", "/api/mcp/connect", tc.body, &res); code != tc.want || res.Error == "" {
				t.Errorf("%d %+v, want %d with an error", code, res, tc.want)
			}
		})
	}
	var res APIError
	if code := e.api("GET", "/api/mcp/connect/no-such-id", "", &res); code != 404 {
		t.Errorf("unknown connect id: %d %+v, want 404", code, res)
	}
}

// A callback with an unknown or spent state, or with the auth server's error,
// is refused and saves nothing.
func TestMCPConnect_CallbackRefusals(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, true)
	mcpURL := o.url + "/mcp"
	text := mcpManifest(mcpURL, "")

	t.Run("unknown state", func(t *testing.T) {
		if code, _, _ := e.callback("code=good-code&state=forged"); code != 400 {
			t.Errorf("callback = %d, want 400", code)
		}
		if c, ok := storedMCP(t, mcpURL); ok {
			t.Errorf("saved %+v for an unknown state", c)
		}
		if n := len(o.tokenRequests()); n != 0 {
			t.Errorf("token requests = %d, want 0", n)
		}
	})

	t.Run("access denied", func(t *testing.T) {
		res, _ := startConnect(t, e, connectBody(text, "remote.yaml", "docs", ""))
		if code, _, _ := e.callback("error=access_denied&state=" + url.QueryEscape(res.ID)); code != 400 {
			t.Errorf("callback = %d, want 400", code)
		}
		st := e.connectStatus(res.ID)
		if st.State != "error" || !strings.Contains(st.Error, "access_denied") {
			t.Errorf("status = %+v, want error mentioning access_denied", st)
		}
		if c, ok := storedMCP(t, mcpURL); ok {
			t.Errorf("saved %+v after access_denied", c)
		}
	})

	t.Run("state used twice", func(t *testing.T) {
		res, _ := startConnect(t, e, connectBody(text, "remote.yaml", "docs", ""))
		q := "code=good-code&state=" + url.QueryEscape(res.ID)
		if code, _, body := e.callback(q); code != 200 {
			t.Fatalf("first callback = %d %s", code, body)
		}
		before := len(o.tokenRequests())
		if code, _, _ := e.callback(q); code != 400 {
			t.Errorf("second callback = %d, want 400", code)
		}
		if n := len(o.tokenRequests()); n != before {
			t.Errorf("second callback exchanged the code again (%d token requests, want %d)", n, before)
		}
	})
}

// A sign-in older than signInTTL is refused by the callback, and its status
// says so, so the console stops waiting.
func TestMCPConnect_ExpiredSignIn(t *testing.T) {
	e := newChatEnv(t)
	o := newOAuthServer(t, true)
	mcpURL := o.url + "/mcp"
	res, _ := startConnect(t, e, connectBody(mcpManifest(mcpURL, ""), "remote.yaml", "docs", ""))
	e.srv.signIns.mu.Lock()
	e.srv.signIns.m[res.ID].started = time.Now().Add(-signInTTL - time.Minute)
	e.srv.signIns.mu.Unlock()

	if st := e.connectStatus(res.ID); st.State != "error" || !strings.Contains(st.Error, "expired") {
		t.Errorf("status = %+v, want error: expired", st)
	}
	if code, _, _ := e.callback("code=good-code&state=" + url.QueryEscape(res.ID)); code != 400 {
		t.Errorf("callback = %d, want 400", code)
	}
	if len(o.tokenRequests()) != 0 {
		t.Error("the code of an expired sign-in was exchanged")
	}
	if c, ok := storedMCP(t, mcpURL); ok {
		t.Errorf("auth.json mcp[%s] = %+v, want nothing", mcpURL, c)
	}
}
