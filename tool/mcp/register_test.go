package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
	"golang.org/x/oauth2"
)

const testRedirect = "http://127.0.0.1:5555/api/mcp/callback"

// fakeAuthServer is an MCP resource server and its authorization server on one
// loopback origin. /mcp answers 401 (or 200 with open); the protected resource
// metadata, the authorization server metadata and the registration endpoint are
// served according to the fields.
type fakeAuthServer struct {
	open            bool     // /mcp answers 200: no sign-in asked
	hint            bool     // PRM only at /custom-prm, named by resource_metadata in the challenge
	noMetadata      bool     // no PRM and no AS metadata: the 2025-03-26 fallback
	scope           string   // scope in the challenge
	scopesSupported []string // scopes_supported in the PRM
	dcr             bool     // AS metadata advertises /register
	dcrStatus       int      // if set, /register answers this status
	dcrSecret       string   // client_secret returned by /register

	url string

	mu       sync.Mutex
	regs     []map[string]any
	mcpAuths []string
}

func (f *fakeAuthServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/mcp":
		f.mu.Lock()
		f.mcpAuths = append(f.mcpAuths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if f.open {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			return
		}
		ch := `Bearer error="invalid_token"`
		if f.hint {
			ch += fmt.Sprintf(`, resource_metadata="%s/custom-prm"`, f.url)
		}
		if f.scope != "" {
			ch += fmt.Sprintf(`, scope="%s"`, f.scope)
		}
		w.Header().Set("WWW-Authenticate", ch)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	case !f.noMetadata && ((f.hint && r.URL.Path == "/custom-prm") ||
		(!f.hint && r.URL.Path == "/.well-known/oauth-protected-resource/mcp")):
		writeJSON(w, map[string]any{
			"resource":              f.url + "/mcp",
			"authorization_servers": []string{f.url},
			"scopes_supported":      f.scopesSupported,
		})
	case !f.noMetadata && r.URL.Path == "/.well-known/oauth-authorization-server":
		meta := map[string]any{
			"issuer":                           f.url,
			"authorization_endpoint":           f.url + "/oauth/authorize",
			"token_endpoint":                   f.url + "/oauth/token",
			"response_types_supported":         []string{"code"},
			"code_challenge_methods_supported": []string{"S256"},
		}
		if f.dcr {
			meta["registration_endpoint"] = f.url + "/register"
		}
		writeJSON(w, meta)
	case f.dcr && r.URL.Path == "/register" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.regs = append(f.regs, body)
		f.mu.Unlock()
		if f.dcrStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.dcrStatus)
			fmt.Fprint(w, `{"error":"invalid_client_metadata","client_secret":"leaked-secret"}`)
			return
		}
		resp := map[string]any{"client_id": "dcr-client", "redirect_uris": body["redirect_uris"]}
		if f.dcrSecret != "" {
			resp["client_secret"] = f.dcrSecret
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAuthServer) registrations() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.regs...)
}

// startAuthServer starts f on loopback, isolates auth.json and returns the MCP URL.
func startAuthServer(t *testing.T, f *fakeAuthServer) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return srv.URL + "/mcp"
}

func register(t *testing.T, mcpURL string) (*Registration, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return Register(ctx, mcpURL, testRedirect)
}

// With Dynamic Client Registration mani registers a public client for the
// console's redirect and returns a Config pointing at the metadata endpoints.
func TestRegisterDCR(t *testing.T) {
	f := &fakeAuthServer{dcr: true, scopesSupported: []string{"read"}}
	mcpURL := startAuthServer(t, f)

	reg, err := register(t, mcpURL)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	f.mu.Lock()
	auths := append([]string(nil), f.mcpAuths...)
	f.mu.Unlock()
	for _, a := range auths {
		if a != "" {
			t.Errorf("probe sent Authorization %q, want none", a)
		}
	}
	regs := f.registrations()
	if len(regs) != 1 {
		t.Fatalf("registration requests = %d, want 1", len(regs))
	}
	body := regs[0]
	for k, want := range map[string]any{
		"redirect_uris":              []any{testRedirect},
		"grant_types":                []any{"authorization_code", "refresh_token"},
		"response_types":             []any{"code"},
		"token_endpoint_auth_method": "none",
		"client_name":                "mani",
	} {
		if !reflect.DeepEqual(body[k], want) {
			t.Errorf("registration %s = %v, want %v", k, body[k], want)
		}
	}

	c := reg.Config
	if c.ClientID != "dcr-client" || c.ClientSecret != "" {
		t.Errorf("client = %q/%q, want dcr-client and no secret", c.ClientID, c.ClientSecret)
	}
	if c.Endpoint.AuthURL != f.url+"/oauth/authorize" || c.Endpoint.TokenURL != f.url+"/oauth/token" {
		t.Errorf("endpoint = %+v, want the metadata's", c.Endpoint)
	}
	if c.Endpoint.AuthStyle != oauth2.AuthStyleInParams {
		t.Errorf("AuthStyle = %v, want InParams for a client without secret", c.Endpoint.AuthStyle)
	}
	if c.RedirectURL != testRedirect {
		t.Errorf("RedirectURL = %q, want %q", c.RedirectURL, testRedirect)
	}
	if !reflect.DeepEqual(c.Scopes, []string{"read"}) {
		t.Errorf("Scopes = %v, want [read]", c.Scopes)
	}
	if reg.Resource != mcpURL {
		t.Errorf("Resource = %q, want %q", reg.Resource, mcpURL)
	}
}

// The resource_metadata hint of the challenge is followed, and the challenge's
// scope wins over scopes_supported.
func TestRegisterHintAndChallengeScope(t *testing.T) {
	f := &fakeAuthServer{dcr: true, hint: true, scope: "files:read files:write", scopesSupported: []string{"other"}}
	mcpURL := startAuthServer(t, f)

	reg, err := register(t, mcpURL)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if want := []string{"files:read", "files:write"}; !reflect.DeepEqual(reg.Config.Scopes, want) {
		t.Errorf("Scopes = %v, want %v", reg.Config.Scopes, want)
	}
	if reg.Resource != mcpURL {
		t.Errorf("Resource = %q, want %q (from the hinted metadata)", reg.Resource, mcpURL)
	}
	if reg.Config.Endpoint.TokenURL != f.url+"/oauth/token" {
		t.Errorf("TokenURL = %q, want the metadata's", reg.Config.Endpoint.TokenURL)
	}
}

// Without a scope in the challenge the PRM's scopes_supported are asked.
func TestRegisterScopesSupported(t *testing.T) {
	f := &fakeAuthServer{dcr: true, scopesSupported: []string{"a", "b"}}
	mcpURL := startAuthServer(t, f)

	reg, err := register(t, mcpURL)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if want := []string{"a", "b"}; !reflect.DeepEqual(reg.Config.Scopes, want) {
		t.Errorf("Scopes = %v, want %v", reg.Config.Scopes, want)
	}
}

// No metadata at all: the server's origin is the authorization server, and the
// client typed in the console (auth.json) is used, secret included.
func TestRegisterManualClient(t *testing.T) {
	f := &fakeAuthServer{noMetadata: true}
	mcpURL := startAuthServer(t, f)
	storeMCPCredential(t, mcpURL, config.Credential{ClientID: "manual", ClientSecret: "s3cret"})

	reg, err := register(t, mcpURL)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	c := reg.Config
	if c.ClientID != "manual" || c.ClientSecret != "s3cret" {
		t.Errorf("client = %q/%q, want manual/s3cret", c.ClientID, c.ClientSecret)
	}
	if c.Endpoint.AuthURL != f.url+"/authorize" || c.Endpoint.TokenURL != f.url+"/token" {
		t.Errorf("endpoint = %+v, want origin/authorize and origin/token", c.Endpoint)
	}
	if c.Endpoint.AuthStyle == oauth2.AuthStyleInParams {
		t.Error("AuthStyle forced to InParams for a client with a secret")
	}
	if c.RedirectURL != testRedirect {
		t.Errorf("RedirectURL = %q, want %q", c.RedirectURL, testRedirect)
	}
}

// No registration endpoint and no client in auth.json: the console must ask.
func TestRegisterNeedsClient(t *testing.T) {
	f := &fakeAuthServer{}
	mcpURL := startAuthServer(t, f)

	_, err := register(t, mcpURL)
	if !errors.Is(err, ErrNeedsClient) {
		t.Fatalf("Register err = %v, want ErrNeedsClient", err)
	}
}

// DCR wins over a client stored in auth.json; a DCR failure is an error, with
// no fallback to the stored client.
func TestRegisterDCRPreferredOverStoredClient(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		f := &fakeAuthServer{dcr: true, dcrSecret: "dcr-secret"}
		mcpURL := startAuthServer(t, f)
		storeMCPCredential(t, mcpURL, config.Credential{ClientID: "manual", ClientSecret: "s3cret"})

		reg, err := register(t, mcpURL)
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
		if reg.Config.ClientID != "dcr-client" || reg.Config.ClientSecret != "dcr-secret" {
			t.Errorf("client = %q/%q, want the registered one", reg.Config.ClientID, reg.Config.ClientSecret)
		}
	})
	t.Run("dcr fails", func(t *testing.T) {
		f := &fakeAuthServer{dcr: true, dcrStatus: http.StatusBadRequest}
		mcpURL := startAuthServer(t, f)
		storeMCPCredential(t, mcpURL, config.Credential{ClientID: "manual"})

		reg, err := register(t, mcpURL)
		if err == nil {
			t.Fatalf("Register succeeded with client %q, want the DCR error", reg.Config.ClientID)
		}
		if errors.Is(err, ErrNeedsClient) {
			t.Errorf("err = %v, a DCR failure is not ErrNeedsClient", err)
		}
	})
}

// A failed registration never quotes the response body, which may hold a secret.
func TestRegisterDCRErrorHidesBody(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		f := &fakeAuthServer{dcr: true, dcrStatus: status}
		mcpURL := startAuthServer(t, f)

		_, err := register(t, mcpURL)
		if err == nil || strings.Contains(err.Error(), "leaked-secret") {
			t.Errorf("status %d: err = %v, want an error without the body", status, err)
		}
	}
}

// A server that answers without asking for sign-in is an error, not ErrNeedsClient.
func TestRegisterServerWithoutSignIn(t *testing.T) {
	f := &fakeAuthServer{open: true, dcr: true}
	mcpURL := startAuthServer(t, f)

	_, err := register(t, mcpURL)
	if err == nil || errors.Is(err, ErrNeedsClient) {
		t.Fatalf("Register err = %v, want an error that is not ErrNeedsClient", err)
	}
	if n := len(f.registrations()); n != 0 {
		t.Errorf("registered %d clients with a server that asks no sign-in", n)
	}
}

// Register never writes auth.json: the redirect port can change at every sign-in.
func TestRegisterLeavesAuthJSONUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    *fakeAuthServer
	}{
		{"dcr", &fakeAuthServer{dcr: true, dcrSecret: "x"}},
		{"manual", &fakeAuthServer{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mcpURL := startAuthServer(t, tc.f)
			storeMCPCredential(t, mcpURL, config.Credential{ClientID: "manual"})
			before, err := os.ReadFile(config.AuthPath())
			if err != nil {
				t.Fatal(err)
			}

			if _, err := register(t, mcpURL); err != nil {
				t.Fatalf("Register: %v", err)
			}
			after, err := os.ReadFile(config.AuthPath())
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Errorf("auth.json changed:\nbefore %s\nafter  %s", before, after)
			}
			if strings.Contains(string(after), "dcr-client") {
				t.Error("the registered client was saved")
			}
		})
	}
}

// Discovery and registration follow a redirect only to https or loopback.
func TestRegisterRedirectHTTPSOrLoopback(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://auth.example.com/x": true,
		"http://127.0.0.1:9/x":       true,
		"http://localhost:9/x":       true,
		"http://auth.example.com/x":  false,
	} {
		err := httpsOrLoopback(httptest.NewRequest(http.MethodGet, u, nil), nil)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want allowed %v", u, err, ok)
		}
	}
}
