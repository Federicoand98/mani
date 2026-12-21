package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/config"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"
)

// ErrNeedsSignIn means a remote MCP server wants an OAuth token mani does not
// have (or can no longer refresh): someone has to sign in from the console.
// A run never opens a browser (M7-11).
var ErrNeedsSignIn = errors.New("needs sign-in")

// oauthMu serializes reading, refreshing and saving the oauth Credentials, so
// two sessions to the same server never spend one refresh token twice.
// ponytail: one lock for every server and only in this process; per URL if refreshes pile up.
var oauthMu sync.Mutex

// oauthHandler is mani's auth.OAuthHandler: the token lives in auth.json under
// the server's url, shared by every agent using that server.
type oauthHandler struct {
	url   string
	stale string // access token the server rejected: refresh it even if not expired
}

var _ auth.OAuthHandler = (*oauthHandler)(nil)

func (h *oauthHandler) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	oauthMu.Lock()
	defer oauthMu.Unlock()

	a, err := config.LoadAuth()
	if err != nil {
		return nil, err
	}
	cred, ok := a.MCP[h.url]
	if !ok || cred.Type != config.CredOAuth {
		return nil, nil // no Credential: no Authorization header
	}
	tok := &oauth2.Token{AccessToken: cred.Access, RefreshToken: cred.Refresh, Expiry: cred.ExpiresAt}
	if tok.Valid() && cred.Access != h.stale {
		return oauth2.StaticTokenSource(tok), nil
	}
	if cred.Refresh == "" {
		return nil, fmt.Errorf("%w: the token for %s expired", ErrNeedsSignIn, h.url)
	}

	cfg := oauth2.Config{
		ClientID: cred.ClientID, ClientSecret: cred.ClientSecret,
		Endpoint: oauth2.Endpoint{TokenURL: cred.TokenURL},
	}
	if cred.ClientSecret == "" {
		cfg.Endpoint.AuthStyle = oauth2.AuthStyleInParams // public client: client_id in the body
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: baseTransport, Timeout: 30 * time.Second})
	nt, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: cred.Refresh}).Token()
	if err != nil {
		return nil, refreshError(h.url, err)
	}
	cred.Access, cred.Refresh, cred.ExpiresAt = nt.AccessToken, nt.RefreshToken, nt.Expiry
	if err := config.UpdateAuth(func(a *config.Auth) {
		if a.MCP == nil {
			a.MCP = map[string]config.Credential{}
		}
		a.MCP[h.url] = cred
	}); err != nil {
		// The old refresh token may be spent already: keep using the new one here.
		slog.Warn("[mcp] oauth token refreshed but not saved", "url", h.url, "err", err)
	}
	return oauth2.StaticTokenSource(nt), nil
}

// refreshError tells a refresh the auth server refused (sign in again) from one
// that did not get through (network, 5xx: the refresh token may still be good).
// It never quotes the response body, which may carry token material.
func refreshError(serverURL string, err error) error {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return fmt.Errorf("refreshing the token for %s: %w", serverURL, err)
	}
	status := 0
	if re.Response != nil {
		status = re.Response.StatusCode
	}
	if re.ErrorCode == "invalid_grant" || re.ErrorCode == "invalid_client" ||
		status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return fmt.Errorf("%w: the auth server refused the refresh for %s (%d %s)", ErrNeedsSignIn, serverURL, status, re.ErrorCode)
	}
	return fmt.Errorf("refreshing the token for %s: auth server answered %d %s", serverURL, status, re.ErrorCode)
}

// Authorize runs on a 401 or 403. With a refresh token it marks the rejected
// token stale and lets the SDK retry once; otherwise someone has to sign in.
func (h *oauthHandler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode == http.StatusForbidden {
		if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "insufficient_scope") {
			return nil // a plain 403: the retry fails with it
		}
		return fmt.Errorf("%w: %s asks for more scope", ErrNeedsSignIn, h.url)
	}

	sent := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	oauthMu.Lock()
	defer oauthMu.Unlock()
	a, err := config.LoadAuth()
	if err != nil {
		return err
	}
	if sent == "" || a.MCP[h.url].Refresh == "" {
		return fmt.Errorf("%w: %s asks for sign-in", ErrNeedsSignIn, h.url)
	}
	h.stale = sent
	return nil
}

// hasAuthorization reports whether the manifest sets the Authorization header
// itself: then mani's OAuth stays out of the way.
func hasAuthorization(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}
