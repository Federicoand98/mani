// Package mcp makes mani a Model Context Protocol client.
//
// It connects to an MCP server (stdio, Streamable HTTP or legacy HTTP+SSE), lists its tools and adapts them
// to tool.Tool, so tools written in any language become available to the agent.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/tool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerSpec represents an MCP server specification: stdio (Command) or remote (URL).
type ServerSpec struct {
	Name    string
	Command string
	Args    []string
	URL     string
	Headers map[string]string // sent on every HTTP request (url only)
	Tools   []string          // empty = every tool of the server
	Risk    core.RiskLevel    // used as given: the zero value is RiskNone
}

type Session struct {
	mu        sync.Mutex
	closed    bool
	sess      *mcpsdk.ClientSession
	client    *mcpsdk.Client
	spec      ServerSpec
	tools     []tool.Tool
	transport string
}

func (s *Session) Tools() []tool.Tool { return s.tools }

func (s *Session) Close() error {
	s.mu.Lock()
	s.closed = true
	sess := s.sess
	s.mu.Unlock()
	return sess.Close() // outside the lock: the DELETE may be slow
}

func (s *Session) current() *mcpsdk.ClientSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sess
}

// reconnect replaces old with a new session to the same URL (M7-8). If another
// call already replaced it, that session is returned.
func (s *Session) reconnect(ctx context.Context, old *mcpsdk.ClientSession) (*mcpsdk.ClientSession, error) {
	s.mu.Lock()
	closed, cur := s.closed, s.sess
	s.mu.Unlock()
	if closed {
		return nil, errors.New("session closed")
	}
	if cur != old {
		return cur, nil
	}
	// The new session outlives this call (SSE ties its stream to the connect ctx),
	// so it connects without the call's cancel; the call still stops waiting on ctx.
	type result struct {
		sess *mcpsdk.ClientSession
		err  error
	}
	done := make(chan result, 1)
	go func() {
		sess, _, err := connectURL(context.WithoutCancel(ctx), s.client, s.spec)
		done <- result{sess, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		go func() {
			if r := <-done; r.sess != nil {
				r.sess.Close()
			}
		}()
		return nil, ctx.Err()
	}
	if r.err != nil {
		return nil, r.err
	}

	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		r.sess.Close()
		return nil, errors.New("session closed")
	case s.sess != old: // another call reconnected first
		cur := s.sess
		s.mu.Unlock()
		r.sess.Close()
		return cur, nil
	}
	s.sess = r.sess
	s.mu.Unlock()
	go old.Close() // waits for calls still in flight on old
	return r.sess, nil
}

// callProbe records what happened to the first POST of a tool call, to tell a
// call the server never received from one it may have run (M7-8).
type callProbe struct {
	mu       sync.Mutex
	posted   bool
	rejected bool // 404 or dial error: the server did not run the call
}

type probeKey struct{}

func (p *callProbe) record(resp *http.Response, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.posted {
		return
	}
	p.posted = true
	var op *net.OpError
	switch {
	case err == nil:
		p.rejected = resp.StatusCode == http.StatusNotFound
	case errors.As(err, &op) && op.Op == "dial":
		p.rejected = true
	}
}

// retryable: nothing reached the server, so repeating the call cannot run it twice.
func (p *callProbe) retryable(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ctx.Err() == nil && (p.rejected || !p.posted)
}

// Transport is the transport the session uses: "streamable", "sse" or "stdio".
func (s *Session) Transport() string { return s.transport }

// baseTransport sends the HTTP requests of remote servers; tests replace it.
var baseTransport = http.DefaultTransport

// headerTransport adds the server's headers to every request and remembers the
// status of the first response (the initialize POST), to decide the SSE fallback.
type headerTransport struct {
	host    string // headers go only to the server's host, never across a redirect
	headers map[string]string
	once    sync.Once
	first   int
}

// closeTimeout bounds the DELETE that ends a session. It is a courtesy to the
// server, and the SDK sends it even after the context of Connect ended: one that
// never answers must not hold whoever closes. A var for the tests.
var closeTimeout = 2 * time.Second

func (h *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodDelete {
		ctx, cancel := context.WithTimeout(req.Context(), closeTimeout)
		defer cancel() // nobody reads the body
		req = req.WithContext(ctx)
	}
	if req.URL.Host == h.host {
		req = req.Clone(req.Context())
		for k, v := range h.headers {
			req.Header.Set(k, v)
		}
	}
	resp, err := baseTransport.RoundTrip(req)
	if p, ok := req.Context().Value(probeKey{}).(*callProbe); ok && req.Method == http.MethodPost {
		p.record(resp, err)
	}
	if err == nil {
		h.once.Do(func() { h.first = resp.StatusCode })
	}
	return resp, err
}

// connectURL tries Streamable HTTP; on 400, 404 or 405 to the initialize it falls back
// to the deprecated HTTP+SSE transport (M7-3).
func connectURL(ctx context.Context, client *mcpsdk.Client, spec ServerSpec) (*mcpsdk.ClientSession, string, error) {
	u, err := url.Parse(spec.URL)
	if err != nil {
		return nil, "", err
	}
	ht := &headerTransport{host: u.Host, headers: spec.Headers}
	st := &mcpsdk.StreamableClientTransport{Endpoint: spec.URL, HTTPClient: &http.Client{Transport: ht}}
	if !hasAuthorization(spec.Headers) {
		st.OAuthHandler = &oauthHandler{url: spec.URL}
	}
	sess, err := client.Connect(ctx, st, nil)
	if err == nil {
		return sess, "streamable", nil
	}
	switch ht.first {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
	default:
		return nil, "", err
	}
	sess, err2 := client.Connect(ctx, &mcpsdk.SSEClientTransport{
		Endpoint: spec.URL, HTTPClient: &http.Client{Transport: &headerTransport{host: u.Host, headers: spec.Headers}},
	}, nil)
	if err2 != nil {
		return nil, "", fmt.Errorf("streamable http: %w; sse fallback: %w", err, err2)
	}
	return sess, "sse", nil
}

func Connect(ctx context.Context, spec ServerSpec) (*Session, error) {
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "mani", Version: "0.1"}, nil)

	var (
		sess      *mcpsdk.ClientSession
		transport string
		err       error
	)
	switch {
	case spec.URL != "":
		sess, transport, err = connectURL(ctx, client, spec)
	case spec.Command != "":
		transport = "stdio"
		sess, err = client.Connect(ctx, &mcpsdk.CommandTransport{Command: exec.Command(spec.Command, spec.Args...)}, nil)
	default:
		return nil, fmt.Errorf("[mcp %q]: no command and url", spec.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("[mcp %q]: connect error: %w", spec.Name, err)
	}

	s := &Session{sess: sess, client: client, spec: spec, transport: transport}
	risk := spec.Risk // as given: the caller picks the default (app.mcpRisk)

	var tools []tool.Tool
	seen := map[string]bool{}
	for t, err := range sess.Tools(ctx, nil) { // every page of tools/list
		if err != nil {
			sess.Close()
			return nil, fmt.Errorf("[mcp %q]: list tools error: %w", spec.Name, err)
		}
		seen[t.Name] = true
		if len(spec.Tools) == 0 || slices.Contains(spec.Tools, t.Name) {
			tools = append(tools, newMcpTool(s, t, risk))
		}
	}
	var missing []string
	for _, n := range spec.Tools {
		if !seen[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		sess.Close()
		return nil, fmt.Errorf("[mcp %q]: tools not offered by the server: %s", spec.Name, strings.Join(missing, ", "))
	}

	s.tools = tools
	return s, nil
}

// ------------------- MCP Tool Adapter ----------------------------
type mcpTool struct {
	sess   *Session
	name   string
	desc   string
	risk   core.RiskLevel
	schema tool.ToolSchema
}

func newMcpTool(sess *Session, t *mcpsdk.Tool, risk core.RiskLevel) *mcpTool {
	return &mcpTool{
		sess: sess, name: t.Name, desc: t.Description, risk: risk,
		schema: tool.ToolSchema{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: convertSchema(t.InputSchema),
		},
	}
}

func (m *mcpTool) Name() string              { return m.name }
func (m *mcpTool) Description() string       { return m.desc }
func (m *mcpTool) RiskLevel() core.RiskLevel { return m.risk }
func (m *mcpTool) Schema() tool.ToolSchema   { return m.schema }

func (m *mcpTool) Execute(ctx context.Context, input map[string]any) (string, error) {
	params := &mcpsdk.CallToolParams{Name: m.name, Arguments: input}
	sess := m.sess.current()
	probe := &callProbe{}
	res, err := sess.CallTool(context.WithValue(ctx, probeKey{}, probe), params)
	if err != nil && m.sess.spec.URL != "" && probe.retryable(ctx) {
		// Session expired or server unreachable before sending: reconnect once (M7-8).
		if sess, rerr := m.sess.reconnect(ctx, sess); rerr != nil {
			err = fmt.Errorf("%w; reconnect: %w", err, rerr)
		} else {
			res, err = sess.CallTool(ctx, params)
		}
	}
	if err != nil {
		return "", fmt.Errorf("[mcp %q]: execute error: %w", m.name, err)
	}

	var b strings.Builder
	for _, r := range res.Content {
		if tc, ok := r.(*mcpsdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}

	out := b.String()
	if out == "" && res.StructuredContent != nil {
		if data, err := json.Marshal(res.StructuredContent); err == nil {
			out = string(data)
		}
	}
	if res.IsError {
		return "", fmt.Errorf("[mcp %q]: error: %s", m.name, out)
	}

	return out, nil
}
