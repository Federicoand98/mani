package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Federicoand98/mani/config"
	"golang.org/x/oauth2"
)

// testRegistration is a Registration as Register returns it, pointing its token
// endpoint at tokenURL, with auth.json isolated.
func testRegistration(t *testing.T, tokenURL, secret string) *Registration {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg := oauth2.Config{
		ClientID: "cid", ClientSecret: secret,
		Endpoint:    oauth2.Endpoint{AuthURL: "http://127.0.0.1:9/oauth/authorize", TokenURL: tokenURL},
		RedirectURL: testRedirect,
		Scopes:      []string{"read", "write"},
	}
	if secret == "" {
		cfg.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &Registration{Config: cfg, Resource: "http://127.0.0.1:9/mcp"}
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// M7-11: the sign-in URL asks for a code with PKCE S256, for the server's
// resource (RFC 8707), with the state of the console's Connect.
func TestRegistrationAuthURL(t *testing.T) {
	reg := testRegistration(t, "http://127.0.0.1:9/oauth/token", "")
	verifier := "a-verifier-long-enough-for-pkce-0123456789-abcdefghij"

	u, err := url.Parse(reg.AuthURL("st-1", verifier))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Scheme + "://" + u.Host + u.Path; got != reg.Config.Endpoint.AuthURL {
		t.Errorf("endpoint = %q, want %q", got, reg.Config.Endpoint.AuthURL)
	}
	q := u.Query()
	for k, want := range map[string]string{
		"response_type":         "code",
		"client_id":             "cid",
		"redirect_uri":          testRedirect,
		"state":                 "st-1",
		"code_challenge":        s256(verifier),
		"code_challenge_method": "S256",
		"resource":              reg.Resource,
		"scope":                 "read write",
	} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
}

// M7-11: Exchange trades the code for a token and saves the oauth Credential,
// with what a refresh needs, under the server's url in auth.json.
func TestRegistrationExchangeSavesCredential(t *testing.T) {
	for _, tc := range []struct{ name, secret string }{
		{"public client", ""},
		{"client with secret", "s3cret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := &fakeTokenEndpoint{access: "acc-1", refresh: "ref-1"}
			ts := httptest.NewServer(tok)
			t.Cleanup(ts.Close)
			reg := testRegistration(t, ts.URL+"/token", tc.secret)
			const serverURL = "http://127.0.0.1:9/mcp"

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := reg.Exchange(ctx, serverURL, "the-code", "the-verifier"); err != nil {
				t.Fatalf("Exchange: %v", err)
			}

			forms := tok.requests()
			if len(forms) != 1 {
				t.Fatalf("token requests = %d, want 1", len(forms))
			}
			for k, want := range map[string]string{
				"grant_type":    "authorization_code",
				"code":          "the-code",
				"code_verifier": "the-verifier",
				"redirect_uri":  testRedirect,
				"resource":      reg.Resource,
			} {
				if forms[0].Get(k) != want {
					t.Errorf("token request %s = %q, want %q", k, forms[0].Get(k), want)
				}
			}

			c := loadMCPCredential(t, serverURL)
			if c.Type != config.CredOAuth || c.Access != "acc-1" || c.Refresh != "ref-1" {
				t.Errorf("credential = %+v, want oauth acc-1/ref-1", c)
			}
			if c.ExpiresAt.IsZero() {
				t.Error("expires_at not saved")
			}
			if c.ClientID != "cid" || c.ClientSecret != tc.secret || c.TokenURL != ts.URL+"/token" {
				t.Errorf("client = %q/%q token_url %q, want cid/%q %q", c.ClientID, c.ClientSecret, c.TokenURL, tc.secret, ts.URL+"/token")
			}
		})
	}
}

// A refused code or a broken token endpoint is an error, and auth.json keeps
// what it had (here the manual client typed in the console).
func TestRegistrationExchangeErrorSavesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  *fakeTokenEndpoint
	}{
		{"invalid_grant", &fakeTokenEndpoint{reject: true}},
		{"server error", &fakeTokenEndpoint{status: http.StatusInternalServerError}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(tc.tok)
			t.Cleanup(ts.Close)
			reg := testRegistration(t, ts.URL+"/token", "")
			const serverURL = "http://127.0.0.1:9/mcp"
			before := config.Credential{ClientID: "manual", ClientSecret: "kept"}
			storeMCPCredential(t, serverURL, before)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := reg.Exchange(ctx, serverURL, "bad-code", "v"); err == nil {
				t.Fatal("Exchange succeeded, want an error")
			}
			if c := loadMCPCredential(t, serverURL); c != before {
				t.Errorf("credential = %+v, want unchanged %+v", c, before)
			}
		})
	}
}
