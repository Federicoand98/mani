package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Federicoand98/mani/config"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// ErrNeedsClient means the auth server of a remote MCP server has no Dynamic
// Client Registration and auth.json holds no client for it: the console has to
// ask for a client_id (M7-10).
var ErrNeedsClient = errors.New("needs an OAuth client")

// Registration is what a sign-in to a remote MCP server needs: the OAuth client
// and endpoints, and the resource to ask a token for (RFC 8707).
type Registration struct {
	Config   oauth2.Config
	Resource string
}

// Register finds the auth server of the MCP server at serverURL and resolves the
// OAuth client for a sign-in: Dynamic Client Registration first, else the client
// stored in auth.json under serverURL. It writes nothing: every sign-in registers
// again, because the redirect port of `mani web` can change between sign-ins.
func Register(ctx context.Context, serverURL, redirectURL string) (*Registration, error) {
	c := &http.Client{Transport: baseTransport, Timeout: 30 * time.Second, CheckRedirect: httpsOrLoopback}

	challenges, err := signInChallenges(ctx, c, serverURL)
	if err != nil {
		return nil, err
	}
	var hint string
	var scopes []string
	for _, ch := range challenges {
		if v := ch.Params["resource_metadata"]; v != "" && hint == "" {
			hint = v
		}
		if v := ch.Params["scope"]; ch.Scheme == "bearer" && v != "" && scopes == nil {
			scopes = strings.Fields(v)
		}
	}

	prm, err := resourceMetadata(ctx, c, hint, serverURL)
	if err != nil {
		return nil, err
	}
	if len(scopes) == 0 {
		scopes = prm.ScopesSupported
	}
	issuer := prm.AuthorizationServers[0]
	asm, err := auth.GetAuthServerMetadata(ctx, issuer, c)
	if err != nil {
		return nil, fmt.Errorf("auth server metadata of %s: %w", serverURL, err)
	}
	if asm == nil {
		// 2025-03-26 fallback: default endpoints at the issuer.
		// ponytail: no default /register, so such a server needs a manual client.
		asm = &oauthex.AuthServerMeta{AuthorizationEndpoint: issuer + "/authorize", TokenEndpoint: issuer + "/token"}
	}

	var id, secret string
	if asm.RegistrationEndpoint != "" {
		resp, err := oauthex.RegisterClient(ctx, asm.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
			RedirectURIs:            []string{redirectURL},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			ClientName:              "mani",
		}, c)
		if err != nil {
			return nil, registerError(serverURL, err)
		}
		id, secret = resp.ClientID, resp.ClientSecret
	} else {
		a, err := config.LoadAuth()
		if err != nil {
			return nil, err
		}
		cred := a.MCP[serverURL]
		if cred.ClientID == "" {
			return nil, fmt.Errorf("%w: the auth server of %s has no dynamic registration", ErrNeedsClient, serverURL)
		}
		id, secret = cred.ClientID, cred.ClientSecret
	}

	cfg := oauth2.Config{
		ClientID: id, ClientSecret: secret,
		Endpoint:    oauth2.Endpoint{AuthURL: asm.AuthorizationEndpoint, TokenURL: asm.TokenEndpoint},
		RedirectURL: redirectURL,
		Scopes:      scopes,
	}
	if secret == "" {
		cfg.Endpoint.AuthStyle = oauth2.AuthStyleInParams // public client: client_id in the body
	}
	return &Registration{Config: cfg, Resource: prm.Resource}, nil
}

// registerError never quotes the registration response: the SDK copies its body
// into the error, and that body may hold a client_secret.
func registerError(serverURL string, err error) error {
	var re *oauthex.ClientRegistrationError
	if errors.As(err, &re) {
		return fmt.Errorf("the auth server of %s refused the registration of mani (%s)", serverURL, re.ErrorCode)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("registering mani with the auth server of %s: %w", serverURL, err)
	}
	return fmt.Errorf("the auth server of %s did not register mani", serverURL)
}

// httpsOrLoopback stops a redirect of a discovery or registration request to
// plain http on another host: the first hop is already checked by the SDK.
func httpsOrLoopback(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme == "https" {
		return nil
	}
	if ip := net.ParseIP(req.URL.Hostname()); (ip != nil && ip.IsLoopback()) || req.URL.Hostname() == "localhost" {
		return nil
	}
	return fmt.Errorf("refusing a redirect to %s", req.URL.Redacted())
}

// signInChallenges sends an unauthenticated initialize and returns the
// WWW-Authenticate challenges of the 401 it must get.
func signInChallenges(ctx context.Context, c *http.Client, serverURL string) ([]oauthex.Challenge, error) {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"mani","version":"0"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusUnauthorized {
		return nil, fmt.Errorf("%s does not ask for sign-in (it answered %d)", serverURL, resp.StatusCode)
	}
	return oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
}

// resourceMetadata looks for the protected resource metadata (RFC 9728): at the
// hint of the challenge, then at the server's path, then at the root. With none,
// the server's origin is its auth server (2025-03-26).
func resourceMetadata(ctx context.Context, c *http.Client, hint, serverURL string) (*oauthex.ProtectedResourceMetadata, error) {
	u, err := url.Parse(serverURL)
	if err != nil {
		return nil, err
	}
	origin := u.Scheme + "://" + u.Host
	type try struct{ meta, resource string }
	tries := []try{
		{origin + "/.well-known/oauth-protected-resource/" + strings.TrimLeft(u.Path, "/"), serverURL},
		{origin + "/.well-known/oauth-protected-resource", origin},
	}
	if hint != "" {
		tries = append([]try{{hint, serverURL}}, tries...)
	}
	for _, t := range tries {
		prm, err := oauthex.GetProtectedResourceMetadata(ctx, t.meta, t.resource, c)
		if err != nil || prm == nil {
			continue
		}
		if len(prm.AuthorizationServers) == 0 {
			return nil, fmt.Errorf("the resource metadata of %s names no auth server", serverURL)
		}
		return prm, nil
	}
	return &oauthex.ProtectedResourceMetadata{AuthorizationServers: []string{origin}, Resource: serverURL}, nil
}
